package ade

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var validProviderID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

func writeProvidersJSON(configs []Config) error {
	path := filepath.Join(Root(), "providers.json")
	data, err := json.MarshalIndent(configs, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readProvidersJSON() ([]Config, error) {
	path := filepath.Join(Root(), "providers.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []Config{}, nil
	}
	if err != nil {
		return nil, err
	}
	var configs []Config
	if err := json.Unmarshal(raw, &configs); err != nil {
		return nil, err
	}
	return configs, nil
}

func ensureProfileDirs(profile string) error {
	if err := os.MkdirAll(profile, 0700); err != nil {
		return err
	}
	for _, sub := range []string{"home", "config", "data", "cache", "state", "runtime", "tmp"} {
		if err := os.MkdirAll(filepath.Join(profile, sub), 0700); err != nil {
			return err
		}
	}
	return nil
}

func detectOpenCodeVersion(ctx context.Context, executable string) string {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, executable, "--version")
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"TMPDIR=" + os.TempDir(),
		"LANG=C.UTF-8",
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(string(out))
	v = strings.TrimPrefix(v, "opencode v")
	v = strings.TrimPrefix(v, "v")
	return v
}

func (s *State) providerCRUDRoutes(mux *http.ServeMux, rootCtx context.Context, workspace, model string) {
	mux.HandleFunc("GET /api/providers/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		c := s.control(r.PathValue("id"))
		if c == nil {
			http.NotFound(w, r)
			return
		}
		s.mu.Lock()
		problem := c.problem
		cfgID := c.config.ID
		s.mu.Unlock()
		writeJSON(w, obj{
			"id":    cfgID,
			"logs":  c.logs.Text(),
			"error": problem,
		})
	})

	mux.HandleFunc("POST /api/providers", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID                  string   `json:"id"`
			Name                string   `json:"name"`
			Version             string   `json:"version"`
			Executable          string   `json:"executable"`
			Profile             string   `json:"profile"`
			NativeConfig        string   `json:"nativeConfig"`
			Management          string   `json:"management"`
			PluginPolicy        string   `json:"pluginPolicy"`
			StartupPolicy       string   `json:"startupPolicy"`
			AllowEnv            []string `json:"allowEnv"`
			InheritPath         *bool    `json:"inheritPath"`
			EnableProjectConfig *bool    `json:"enableProjectConfig"`
			StartNow            bool     `json:"startNow"`
		}
		if !input(w, r, &in) {
			return
		}
		in.ID = strings.TrimSpace(in.ID)
		in.Name = strings.TrimSpace(in.Name)
		in.Executable = strings.TrimSpace(in.Executable)
		in.NativeConfig = strings.TrimSpace(in.NativeConfig)
		in.Profile = strings.TrimSpace(in.Profile)
		if !validProviderID.MatchString(in.ID) {
			http.Error(w, "Provider ID는 영문·숫자·._- 조합으로 입력하세요.", 400)
			return
		}
		if !filepath.IsAbs(in.Executable) {
			http.Error(w, "OpenCode 실행 파일의 절대 경로를 입력하세요.", 400)
			return
		}
		if info, err := os.Stat(in.Executable); err != nil || !info.Mode().IsRegular() {
			http.Error(w, "지정한 실행 파일을 찾을 수 없습니다.", 400)
			return
		}
		if in.Profile == "" {
			in.Profile = filepath.Join(Root(), "profiles", in.ID)
		}
		if !filepath.IsAbs(in.Profile) {
			http.Error(w, "프로필 경로는 절대 경로여야 합니다.", 400)
			return
		}
		if in.Version == "" {
			in.Version = detectOpenCodeVersion(r.Context(), in.Executable)
		}
		if in.Version == "" {
			http.Error(w, "실행 파일의 OpenCode 버전을 확인할 수 없습니다.", 400)
			return
		}
		if in.Name == "" {
			in.Name = "OpenCode " + in.Version
		}
		mgmt := in.Management
		if mgmt == "" {
			mgmt = "external"
		}
		cfg := Config{
			ID:                  in.ID,
			Name:                in.Name,
			Version:             in.Version,
			Protocol:            "v2",
			Executable:          in.Executable,
			Profile:             in.Profile,
			Management:          mgmt,
			PluginPolicy:        in.PluginPolicy,
			StartupPolicy:       in.StartupPolicy,
			AllowEnv:            in.AllowEnv,
			InheritPath:         in.InheritPath,
			EnableProjectConfig: in.EnableProjectConfig,
		}
		nativeConfig, err := apiNativeConfig(cfg, in.NativeConfig)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		cfg.NativeConfig = nativeConfig
		if _, err := externalEnvironment(cfg); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if err := ensureProfileDirs(cfg.Profile); err != nil {
			http.Error(w, "프로필 디렉터리를 준비할 수 없습니다.", 500)
			return
		}

		s.providerFileMu.Lock()
		configs, err := readProvidersJSON()
		if err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "providers.json을 읽을 수 없습니다.", 500)
			return
		}
		for _, existing := range configs {
			if existing.ID == cfg.ID {
				s.providerFileMu.Unlock()
				http.Error(w, "이미 같은 ID의 Provider가 등록되어 있습니다.", 409)
				return
			}
		}
		configs = append(configs, cfg)
		if err := writeProvidersJSON(configs); err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "providers.json을 저장할 수 없습니다.", 500)
			return
		}
		s.providerFileMu.Unlock()

		ctrl := &providerControl{config: cfg, lifecycle: "stopped", logs: newNativeLogBuffer()}
		p := inactiveProvider(cfg)
		s.mu.Lock()
		s.controls[cfg.ID] = ctrl
		s.providers[cfg.ID] = p
		s.emit("", "providers", s.providerViews())
		s.mu.Unlock()

		if in.StartNow {
			ctrl.op.Lock()
			ctrl.admission.Lock()
			s.publish(ctrl, p, "starting", "", Health{})
			launchErr := s.launch(rootCtx, ctrl, workspace, model)
			ctrl.admission.Unlock()
			ctrl.op.Unlock()
			if launchErr != nil {
				writeJSON(w, obj{"id": cfg.ID, "lifecycle": "failed", "error": launchErr.Error()})
				return
			}
			writeJSON(w, obj{"id": cfg.ID, "lifecycle": "running"})
			return
		}
		writeJSON(w, obj{"id": cfg.ID, "lifecycle": "stopped"})
	})

	mux.HandleFunc("PATCH /api/providers/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		ctrl := s.control(id)
		if ctrl == nil {
			http.NotFound(w, r)
			return
		}
		var in struct {
			Name                *string   `json:"name"`
			Executable          *string   `json:"executable"`
			NativeConfig        *string   `json:"nativeConfig"`
			PluginPolicy        *string   `json:"pluginPolicy"`
			StartupPolicy       *string   `json:"startupPolicy"`
			AllowEnv            *[]string `json:"allowEnv"`
			InheritPath         *bool     `json:"inheritPath"`
			EnableProjectConfig *bool     `json:"enableProjectConfig"`
		}
		if !input(w, r, &in) {
			return
		}
		if !ctrl.op.TryLock() {
			http.Error(w, "다른 Provider 작업이 진행 중입니다.", 409)
			return
		}
		defer ctrl.op.Unlock()

		next := ctrl.config
		if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
			next.Name = strings.TrimSpace(*in.Name)
		}
		if in.Executable != nil {
			exe := strings.TrimSpace(*in.Executable)
			if !filepath.IsAbs(exe) {
				http.Error(w, "실행 파일은 절대 경로여야 합니다.", 400)
				return
			}
			next.Executable = exe
			if v := detectOpenCodeVersion(r.Context(), exe); v != "" {
				next.Version = v
			}
		}
		if in.NativeConfig != nil {
			// Clients send the value they were shown back with every edit. A
			// value that is already stored, such as an operator-owned path
			// registered with setup-dev-providers.py --config, stays as it is;
			// only a new value is validated, exactly like one given to POST.
			value := strings.TrimSpace(*in.NativeConfig)
			s.mu.Lock()
			shown := ""
			if p := s.providers[id]; p != nil {
				shown = p.NativeConfig
			}
			s.mu.Unlock()
			if value != next.NativeConfig && (value == "" || value != shown) {
				stored, err := apiNativeConfig(next, value)
				if err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				next.NativeConfig = stored
			}
		}
		if in.PluginPolicy != nil {
			next.PluginPolicy = strings.TrimSpace(*in.PluginPolicy)
		}
		if in.StartupPolicy != nil {
			next.StartupPolicy = strings.TrimSpace(*in.StartupPolicy)
		}
		if in.AllowEnv != nil {
			next.AllowEnv = *in.AllowEnv
		}
		if in.InheritPath != nil {
			v := *in.InheritPath
			next.InheritPath = &v
		}
		if in.EnableProjectConfig != nil {
			v := *in.EnableProjectConfig
			next.EnableProjectConfig = &v
		}
		if _, err := externalEnvironment(next); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}

		s.providerFileMu.Lock()
		configs, err := readProvidersJSON()
		if err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "providers.json을 읽을 수 없습니다.", 500)
			return
		}
		found := false
		for i := range configs {
			if configs[i].ID == id {
				configs[i] = next
				found = true
				break
			}
		}
		if !found {
			configs = append(configs, next)
		}
		if err := writeProvidersJSON(configs); err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "providers.json을 저장할 수 없습니다.", 500)
			return
		}
		s.providerFileMu.Unlock()

		s.mu.Lock()
		ctrl.config = next
		// Never mutate an active running *Provider struct in-place (monitor/refresh read it lock-free).
		// When stopped/failed, swap in a fresh inactiveProvider; when running, providerViews() reads ctrl.config metadata.
		if ctrl.lifecycle != "running" && ctrl.lifecycle != "starting" && ctrl.lifecycle != "restarting" {
			s.providers[id] = inactiveProvider(next)
		}
		s.emit("", "providers", s.providerViews())
		s.mu.Unlock()
		writeJSON(w, obj{"id": id, "updated": true})
	})

	mux.HandleFunc("DELETE /api/providers/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		ctrl := s.control(id)
		if ctrl == nil {
			http.NotFound(w, r)
			return
		}
		if !ctrl.op.TryLock() {
			http.Error(w, "다른 Provider 작업이 진행 중입니다.", 409)
			return
		}
		defer ctrl.op.Unlock()
		ctrl.admission.Lock()
		defer ctrl.admission.Unlock()

		s.mu.Lock()
		phase := ctrl.lifecycle
		s.mu.Unlock()
		if phase == "running" || phase == "starting" || phase == "restarting" {
			http.Error(w, "실행 중인 Provider는 먼저 종료한 뒤 삭제하세요.", 409)
			return
		}

		s.providerFileMu.Lock()
		configs, err := readProvidersJSON()
		if err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "providers.json을 읽을 수 없습니다.", 500)
			return
		}
		filtered := make([]Config, 0, len(configs))
		for _, cfg := range configs {
			if cfg.ID != id {
				filtered = append(filtered, cfg)
			}
		}
		if err := writeProvidersJSON(filtered); err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "providers.json을 저장할 수 없습니다.", 500)
			return
		}
		s.providerFileMu.Unlock()

		s.mu.Lock()
		delete(s.controls, id)
		delete(s.providers, id)
		delete(s.health, id)
		delete(s.cacheDirty, id)
		for key, row := range s.sessions {
			if row.Provider == id {
				s.removeSession(key)
				delete(s.liveReasoning, key)
			}
		}
		for scopeKey := range s.scopeLocks {
			if strings.HasPrefix(scopeKey, id+"~") {
				delete(s.scopeLocks, scopeKey)
			}
		}
		s.emit("", "providers", s.providerViews())
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	s.providerConfigRoutes(mux)
}
