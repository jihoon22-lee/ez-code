package ade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

func Root() string {
	if dir := os.Getenv("EZ_CODE_INSTANCE_ROOT"); dir != "" && filepath.IsAbs(dir) {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		panic(err)
	}
	return filepath.Join(home, ".local/share/ez-code-dev")
}
func socket() string { return filepath.Join(Root(), "daemon.sock") }
func writeJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}
func input(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil || dec.Decode(&struct{}{}) != io.EOF {
		http.Error(w, "요청 형식을 확인하세요.", 400)
		return false
	}
	return true
}
func Daemon(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	lock, err := os.OpenFile(filepath.Join(Root(), "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("daemon already running")
	}
	os.Remove(socket())
	l, err := net.Listen("unix", socket())
	if err != nil {
		return err
	}
	defer l.Close()
	if err = os.Chmod(socket(), 0600); err != nil {
		return err
	}
	s := newState()
	demoDir := filepath.Join(Root(), "test-workspaces/demo")
	registry, projects, err := openProjects(Root(), demoDir)
	if err != nil {
		return err
	}
	defer registry.db.Close()
	s.registry = registry
	for _, project := range projects {
		s.projects[project.ID] = project
	}
	model, err := demoModel(ctx, &s.requests)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(Root(), "providers.json"))
	if err != nil {
		return err
	}
	var configs []Config
	if err = json.Unmarshal(b, &configs); err != nil {
		return err
	}
	for _, c := range configs {
		if c.ID == "" || strings.ContainsAny(c.ID, "~/") || s.providers[c.ID] != nil {
			return errors.New("invalid provider id")
		}
		p, err := startProvider(ctx, c, filepath.Join(Root(), "test-workspaces/demo"), model)
		if err != nil {
			return err
		}
		for attempt := 0; attempt < 80; attempt++ {
			err = p.choices(ctx)
			if err == nil {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if err != nil {
			return err
		}
		if _, err = p.call(ctx, "GET", p.path("/project", "/api/project"), nil); err != nil {
			return err
		}
		if err = s.reconcile(ctx, p); err != nil {
			return err
		}
		s.providers[c.ID] = p
		s.health[c.ID] = Health{Process: true, API: true}
	}
	// Verify both servers reject credentials for another profile on a protected resource.
	for _, p := range s.providers {
		for _, other := range s.providers {
			if p == other {
				continue
			}
			probe := *p
			probe.password = other.password
			req, _ := http.NewRequestWithContext(ctx, "GET", probe.address+p.path("/session", "/api/session"), nil)
			req.SetBasicAuth("opencode", probe.password)
			res, err := probe.client.Do(req)
			if err != nil {
				return err
			}
			res.Body.Close()
			if res.StatusCode != 401 && res.StatusCode != 403 {
				return fmt.Errorf("%s accepted foreign credentials (%d)", p.ID, res.StatusCode)
			}
		}
	}
	for _, p := range s.providers {
		go s.monitor(ctx, p)
	}
	mux := http.NewServeMux()
	s.projectRoutes(mux, ctx)
	mux.HandleFunc("GET /ipc", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, obj{"version": 1, "features": []string{"session", "sse", "a2ui-1.0"}, "epoch": s.generation, "pid": os.Getpid(), "modelRequests": s.requests.Load()})
	})
	mux.HandleFunc("POST /ipc/check", func(w http.ResponseWriter, r *http.Request) {
		if err := s.checkNative(ctx); err != nil {
			nativeError(w, err)
			return
		}
		writeJSON(w, obj{"crud": true, "isolated": true})
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		snapshot := s.snapshot()
		s.mu.Unlock()
		writeJSON(w, snapshot)
	})
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("POST /api/sessions", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Provider, Title, Agent, Model, Project string }
		if !input(w, r, &in) {
			return
		}
		p := s.providers[in.Provider]
		if p == nil || !slices.Contains(p.agents, in.Agent) || !slices.Contains(p.models, in.Model) || len(in.Title) > 240 {
			http.Error(w, "선택 항목을 확인하세요.", 400)
			return
		}
		if strings.TrimSpace(in.Title) == "" {
			in.Title = "새 세션"
		}
		if in.Project == "" {
			in.Project = "demo"
		}
		s.mu.Lock()
		project, ok := s.projects[in.Project]
		s.mu.Unlock()
		if !ok {
			http.Error(w, "등록된 프로젝트를 선택하세요.", 400)
			return
		}
		if _, err := os.Stat(project.Directory); err != nil {
			http.Error(w, "프로젝트 폴더를 찾을 수 없습니다.", 409)
			return
		}
		p = p.inProject(project)
		m, err := p.create(ctx, in.Title, in.Agent, in.Model)
		if err != nil {
			nativeError(w, err)
			return
		}
		if str(m["id"]) == "" {
			nativeError(w, errors.New("missing native session id"))
			return
		}
		if str(m["agent"]) == "" {
			m["agent"] = in.Agent
		}
		s.save(p, m, "")
		writeJSON(w, obj{"key": p.ID + "~" + str(m["id"])})
	})
	lookup := func(w http.ResponseWriter, r *http.Request) (Session, *Provider) {
		s.mu.Lock()
		defer s.mu.Unlock()
		row, ok := s.sessions[r.PathValue("key")]
		if !ok {
			http.NotFound(w, r)
			return row, nil
		}
		return row, s.providers[row.Provider].inProject(s.projects[row.Project])
	}
	mux.HandleFunc("GET /api/sessions/{key}", func(w http.ResponseWriter, r *http.Request) {
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		msgs, err := p.messages(r.Context(), row.Native)
		if err != nil {
			nativeError(w, err)
			return
		}
		s.mu.Lock()
		live, ok := s.live[row.Key]
		rev := s.revision
		s.mu.Unlock()
		if ok {
			found := false
			for i, m := range msgs {
				if m.ID == live.ID {
					found = true
					if len(live.Text) > len(m.Text) {
						msgs[i] = live
					}
					break
				}
			}
			if !found {
				msgs = append(msgs, live)
			}
		}
		writeJSON(w, obj{"messages": msgs, "session": row, "revision": rev})
	})
	mux.HandleFunc("GET /api/sessions/{key}/surface", func(w http.ResponseWriter, r *http.Request) {
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		s.mu.Lock()
		h := s.health[p.ID]
		s.mu.Unlock()
		writeJSON(w, surface(row, !h.API, r.URL.Query().Get("delta") != "1"))
	})
	mux.HandleFunc("POST /api/sessions/{key}/prompt", func(w http.ResponseWriter, r *http.Request) {
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		var in struct{ Text string }
		if !input(w, r, &in) {
			return
		}
		if strings.TrimSpace(in.Text) == "" {
			http.Error(w, "메시지를 입력하세요.", 400)
			return
		}
		if err := p.prompt(ctx, row.Native, in.Text, row.Agent); err != nil {
			nativeError(w, err)
			return
		}
		w.WriteHeader(202)
	})
	mux.HandleFunc("POST /api/sessions/{key}/interrupt", func(w http.ResponseWriter, r *http.Request) {
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		_, err := p.call(ctx, "POST", p.sessionPath(row.Native)+p.path("/abort", "/interrupt"), obj{})
		if err != nil {
			nativeError(w, err)
			return
		}
		w.WriteHeader(204)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() { <-ctx.Done(); srv.Close() }()
	log.Print("daemon ready")
	err = srv.Serve(l)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
func nativeError(w http.ResponseWriter, err error) {
	log.Printf("native API: %v", err)
	http.Error(w, "Provider 요청에 실패했습니다.", 502)
}
