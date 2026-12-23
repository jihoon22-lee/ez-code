package ade

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"runtime/metrics"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ez-code/internal/redact"
)

type sessionUsageSummary struct {
	Key          string  `json:"key"`
	Title        string  `json:"title"`
	Provider     string  `json:"provider"`
	ProviderName string  `json:"providerName"`
	Workspace    string  `json:"workspace"`
	Model        string  `json:"model,omitempty"`
	Status       string  `json:"status"`
	InputTokens  int64   `json:"inputTokens"`
	OutputTokens int64   `json:"outputTokens"`
	Reasoning    int64   `json:"reasoningTokens"`
	CacheRead    int64   `json:"cacheReadTokens"`
	CacheWrite   int64   `json:"cacheWriteTokens"`
	TotalTokens  int64   `json:"totalTokens"`
	Cost         float64 `json:"cost"`
	ContextItems int     `json:"contextItems"`
	Updated      int64   `json:"updated"`
	// Unavailable marks a session whose usage could not be read (offline or
	// failed Native call), instead of reporting it as zero.
	Unavailable bool `json:"unavailable,omitempty"`
}

type providerLoadSummary struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Version        string `json:"version"`
	Lifecycle      string `json:"lifecycle"`
	PID            int    `json:"pid,omitempty"`
	RSSKiB         int64  `json:"rssKiB,omitempty"`
	ActiveSessions int    `json:"activeSessions"`
	TotalSessions  int    `json:"totalSessions"`
}

func readProcessRSSKiB(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if v, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
					return v
				}
			}
		}
	}
	return 0
}

// readHeapAllocKiB reads live heap allocation via runtime/metrics with zero STW pause.
func readHeapAllocKiB() int64 {
	samples := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(samples)
	if samples[0].Value.Kind() == metrics.KindUint64 {
		return int64(samples[0].Value.Uint64() / 1024)
	}
	return 0
}

func (s *State) contextInspectorRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/projects/{project}/usage", s.projectUsage)
	mux.HandleFunc("GET /api/sessions/{key}/extensions", s.sessionExtensions)
	mux.HandleFunc("GET /api/sessions/{key}/context-usage", s.sessionContextUsage)
	mux.HandleFunc("GET /api/workspaces/{workspace}/extensions", s.workspaceExtensions)
}

func (s *State) projectUsage(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("project")
	s.mu.Lock()
	project, ok := s.projects[projectID]
	if !ok {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	type target struct {
		row Session
		p   *Provider
		ws  Workspace
	}
	var targets []target
	activeByProvider := map[string]int{}
	totalByProvider := map[string]int{}
	for _, sess := range s.sessions {
		totalByProvider[sess.Provider]++
		if executing(sess.Status) {
			activeByProvider[sess.Provider]++
		}
		if sess.Project != projectID {
			continue
		}
		p := s.providers[sess.Provider]
		ws, hasWS := project.workspace(sess.Workspace)
		if p != nil && hasWS && s.health[sess.Provider].API {
			targets = append(targets, target{row: sess, p: p.inWorkspace(projectID, ws), ws: ws})
		} else {
			targets = append(targets, target{row: sess})
		}
	}
	providers := make([]providerLoadSummary, 0, len(s.providers))
	for id, p := range s.providers {
		lifecycle := "stopped"
		if c := s.controls[id]; c != nil {
			lifecycle = c.lifecycle
		}
		providers = append(providers, providerLoadSummary{
			ID:             id,
			Name:           p.Name,
			Version:        p.Version,
			Lifecycle:      lifecycle,
			PID:            p.pid,
			ActiveSessions: activeByProvider[id],
			TotalSessions:  totalByProvider[id],
		})
	}
	replayEvents := len(s.history)
	replayBytes := s.replayBytes
	liveStreams := len(s.live)
	s.mu.Unlock()

	// Read /proc/<pid>/status outside State.mu so disk/procfs never blocks SSE or state updates.
	for i := range providers {
		providers[i].RSSKiB = readProcessRSSKiB(providers[i].PID)
	}

	slices.SortFunc(targets, func(a, b target) int {
		if a.row.Updated != b.row.Updated {
			if a.row.Updated > b.row.Updated {
				return -1
			}
			return 1
		}
		return strings.Compare(a.row.Key, b.row.Key)
	})
	if len(targets) > 32 {
		targets = targets[:32]
	}

	// Parallelize per-session Native usage queries with a bounded worker pool of 4.
	sessions := make([]sessionUsageSummary, len(targets))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func(idx int, t target) {
			defer wg.Done()
			item := sessionUsageSummary{
				Key:       t.row.Key,
				Title:     t.row.Title,
				Provider:  t.row.Provider,
				Workspace: t.row.Workspace,
				Model:     t.row.Model,
				Status:    t.row.Status,
				Updated:   t.row.Updated,
			}
			if t.p == nil {
				item.Unavailable = true
			} else {
				sem <- struct{}{}
				defer func() { <-sem }()
				item.ProviderName = t.p.Name
				callCtx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
				defer cancel()
				raw, err := t.p.call(callCtx, "GET", t.p.sessionPath(t.row.Native), nil)
				item.Unavailable = err != nil
				if err == nil {
					info := object(t.p.unwrap(raw))
					if u := extractMessageUsage(info); u != nil {
						item.InputTokens = u.Input
						item.OutputTokens = u.Output
						item.Reasoning = u.Reasoning
						item.CacheRead = u.CacheRead
						item.CacheWrite = u.CacheWrite
						item.TotalTokens = u.Total
						item.Cost = u.Cost
					}
				}
				if raw, err := t.p.call(callCtx, "GET", t.p.sessionPath(t.row.Native)+"/context", nil); err == nil && !item.Unavailable {
					if items := rows(t.p.unwrap(raw)); items != nil {
						item.ContextItems = len(items)
					}
				}
			}
			sessions[idx] = item
		}(i, t)
	}
	wg.Wait()

	var totals struct {
		InputTokens  int64   `json:"inputTokens"`
		OutputTokens int64   `json:"outputTokens"`
		Reasoning    int64   `json:"reasoningTokens"`
		CacheRead    int64   `json:"cacheReadTokens"`
		CacheWrite   int64   `json:"cacheWriteTokens"`
		TotalTokens  int64   `json:"totalTokens"`
		Cost         float64 `json:"cost"`
	}
	for _, item := range sessions {
		totals.InputTokens += item.InputTokens
		totals.OutputTokens += item.OutputTokens
		totals.Reasoning += item.Reasoning
		totals.CacheRead += item.CacheRead
		totals.CacheWrite += item.CacheWrite
		totals.TotalTokens += item.TotalTokens
		totals.Cost += item.Cost
	}

	slices.SortFunc(providers, func(a, b providerLoadSummary) int { return strings.Compare(a.ID, b.ID) })

	writeJSON(w, obj{
		"project":  projectID,
		"totals":   totals,
		"sessions": sessions,
		"load": obj{
			"daemonPID":    os.Getpid(),
			"daemonRSSKiB": readProcessRSSKiB(os.Getpid()),
			"heapAllocKiB": readHeapAllocKiB(),
			"goroutines":   runtime.NumGoroutine(),
			"liveStreams":  liveStreams,
			"replayEvents": replayEvents,
			"replayBytes":  replayBytes,
			"providers":    providers,
		},
	})
}

type extensionItem struct {
	ID          string             `json:"id,omitempty"`
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Status      string             `json:"status,omitempty"`
	Source      string             `json:"source,omitempty"`
	Error       string             `json:"error,omitempty"`
	Type        string             `json:"type,omitempty"`
	Origin      string             `json:"origin,omitempty"`
	Editable    bool               `json:"editable,omitempty"`
	Definition  *mcpDefinitionView `json:"definition,omitempty"`
}

// extensionEnvelope adds the provider's management scope and owed-apply state.
func (s *State) extensionEnvelope(cfg Config, epoch string, body obj) obj {
	editable, reason := extensionManagement(cfg)
	body["provider"] = cfg.ID
	if body["name"] == nil {
		body["name"] = cfg.Name
		body["version"] = cfg.Version
	}
	body["management"] = obj{"editable": editable, "reason": reason}
	body["apply"] = obj{"pending": s.extensions.isPending(cfg.ID, epoch)}
	return body
}

func (s *State) sessionExtensions(w http.ResponseWriter, r *http.Request) {
	scope, p, _, _, online := s.requestHistory(w, r)
	if p == nil {
		return
	}
	if !online {
		writeJSON(w, s.extensionEnvelope(p.Config, p.epoch, offlineExtensions(p.Config)))
		return
	}
	// The list is asked of the workspace by name, which would load its config.
	if withheld(w, p, scope.Directory) {
		return
	}
	info := queryProviderExtensions(r.Context(), p, scope.Directory)
	if !s.historyCurrent(scope, p) {
		http.Error(w, "세션 연결이 변경됐습니다.", http.StatusConflict)
		return
	}
	writeJSON(w, s.extensionEnvelope(p.Config, p.epoch, info))
}

func (s *State) workspaceExtensions(w http.ResponseWriter, r *http.Request) {
	wsID := r.PathValue("workspace")
	providerID := r.URL.Query().Get("provider")
	s.mu.Lock()
	var ws Workspace
	var projID string
	found := false
	for _, proj := range s.projects {
		if item, ok := proj.workspace(wsID); ok {
			ws, projID, found = item, proj.ID, true
			break
		}
	}
	var chosen, offline *Provider
	if found {
		if providerID != "" {
			if p := s.providers[providerID]; p != nil {
				if s.health[providerID].API {
					chosen = p.inWorkspace(projID, ws)
				} else {
					offline = p
				}
			}
		}
		if chosen == nil && offline == nil {
			ids := make([]string, 0, len(s.providers))
			for id := range s.providers {
				ids = append(ids, id)
			}
			slices.Sort(ids)
			for _, id := range ids {
				if p := s.providers[id]; p != nil && s.health[id].API {
					chosen = p.inWorkspace(projID, ws)
					break
				}
			}
		}
	}
	s.mu.Unlock()
	if !found {
		http.NotFound(w, r)
		return
	}
	if chosen == nil {
		if offline != nil {
			writeJSON(w, s.extensionEnvelope(offline.Config, offline.epoch, offlineExtensions(offline.Config)))
			return
		}
		writeJSON(w, obj{
			"online":   false,
			"mcp":      []extensionItem{},
			"skills":   []extensionItem{},
			"plugins":  []extensionItem{},
			"agents":   []extensionItem{},
			"commands": []extensionItem{},
		})
		return
	}
	if err := chosen.untrusted(); err != nil {
		nativeError(w, err)
		return
	}
	writeJSON(w, s.extensionEnvelope(chosen.Config, chosen.epoch, queryProviderExtensions(r.Context(), chosen, ws.Directory)))
}

// managedSnapshot reads the ez-code-owned MCP servers and skills of a profile.
func managedSnapshot(cfg Config) (servers map[string]any, skills []string) {
	store, err := openManagedStore(cfg)
	if err != nil {
		return nil, nil
	}
	defer store.Close()
	if doc, err := store.readConfig(); err == nil {
		servers = managedServers(doc, false)
	}
	return servers, store.managedSkills()
}

func managedMCPItem(name string, entry map[string]any) extensionItem {
	return extensionItem{Name: name, Type: str(entry["type"]), Origin: "managed", Editable: true, Definition: maskedMCPDefinition(entry)}
}

// offlineExtensions still lists what ez-code manages so it can be edited
// while the provider is stopped.
func offlineExtensions(cfg Config) obj {
	mcps, skills := []extensionItem{}, []extensionItem{}
	if editable, _ := extensionManagement(cfg); editable {
		servers, names := managedSnapshot(cfg)
		for name, entry := range servers {
			mcps = append(mcps, managedMCPItem(name, object(entry)))
		}
		for _, name := range names {
			skills = append(skills, extensionItem{ID: name, Name: name, Origin: "managed", Editable: true})
		}
	}
	sortExtensionItems(mcps)
	return obj{
		"online":   false,
		"mcp":      mcps,
		"skills":   skills,
		"plugins":  []extensionItem{},
		"agents":   []extensionItem{},
		"commands": []extensionItem{},
	}
}

func sortExtensionItems(items []extensionItem) {
	slices.SortFunc(items, func(a, b extensionItem) int { return strings.Compare(a.Name, b.Name) })
}

// queryProviderExtensions reads one location. Native answers a location it is
// still loading with empty lists (verified on 2.2.5 and 2.4.3); every location
// has built-in agents and plugins, so an empty list means "not loaded yet".
func queryProviderExtensions(ctx context.Context, p *Provider, directory string) obj {
	var out obj
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return out
			case <-time.After(400 * time.Millisecond):
			}
		}
		out = queryProviderExtensionsOnce(ctx, p, directory)
		if len(out["agents"].([]extensionItem)) > 0 && len(out["plugins"].([]extensionItem)) > 0 || out["incomplete"] == true {
			return out
		}
	}
	out["incomplete"] = true
	return out
}

func queryProviderExtensionsOnce(ctx context.Context, p *Provider, directory string) obj {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	q := "?location%5Bdirectory%5D=" + url.QueryEscape(directory)
	cfg := p.Config
	editable, _ := extensionManagement(cfg)

	var (
		nativeMCP []any
		docs      []nativeConfigDoc
		skills    = []extensionItem{}
		plugins   = []extensionItem{}
		agents    = []extensionItem{}
		commands  = []extensionItem{}
		wg        sync.WaitGroup
	)
	var failed atomic.Int32
	fetch := func(path string, use func(any)) {
		wg.Go(func() {
			if raw, err := p.call(callCtx, "GET", path+q, nil); err == nil {
				use(raw)
			} else {
				failed.Add(1)
			}
		})
	}
	// Mcp.Server: {name, status: {status, error?}, title?, integrationID?}
	fetch("/api/mcp", func(raw any) { nativeMCP = rows(p.unwrap(raw)) })
	// Config.Entry[]: documents (path?, info) and directories, lowest priority first.
	fetch("/api/config", func(raw any) {
		for _, item := range rows(raw) {
			if entry := object(item); str(entry["type"]) == "document" {
				docs = append(docs, nativeConfigDoc{path: str(entry["path"]), info: object(entry["info"])})
			}
		}
	})
	// Skill.Info: {id, name, description, path, content}; content is served per skill.
	fetch("/api/skill", func(raw any) {
		for _, rawItem := range rows(p.unwrap(raw)) {
			e := object(rawItem)
			name := str(e["name"])
			if name == "" {
				name = str(e["id"])
			}
			if name == "" {
				continue
			}
			origin := skillOrigin(cfg, str(e["path"]))
			skills = append(skills, extensionItem{
				ID: str(e["id"]), Name: name,
				Description: clippedText(str(e["description"]), 240),
				Source:      clippedText(str(e["path"]), 300),
				Origin:      origin, Editable: editable && origin == "managed",
			})
		}
	})
	// Plugin.Info: {id, source: {type, target?|path?}, features, state: {status, error?}}
	fetch("/api/plugin", func(raw any) {
		for _, rawItem := range rows(p.unwrap(raw)) {
			e := object(rawItem)
			source, state := object(e["source"]), object(e["state"])
			name := str(e["id"])
			if name == "" {
				name = str(source["target"])
			}
			if name == "" {
				continue
			}
			plugins = append(plugins, extensionItem{
				Name: name, Status: str(state["status"]), Source: str(source["type"]),
				Error: clippedText(redact.Secrets(str(state["error"])), 300),
			})
		}
	})
	fetch("/api/agent", func(raw any) {
		for _, rawItem := range rows(p.unwrap(raw)) {
			e := object(rawItem)
			if e["hidden"] == true {
				continue
			}
			name := str(e["id"])
			if name == "" {
				name = str(e["name"])
			}
			if name != "" {
				agents = append(agents, extensionItem{Name: name, Description: clippedText(str(e["description"]), 240), Status: str(e["mode"])})
			}
		}
	})
	fetch("/api/command", func(raw any) {
		for _, rawItem := range rows(p.unwrap(raw)) {
			e := object(rawItem)
			name := str(e["name"])
			if name == "" {
				name = str(e["id"])
			}
			if name != "" {
				commands = append(commands, extensionItem{Name: name, Description: clippedText(str(e["description"]), 240), Source: str(e["source"])})
			}
		}
	})
	var managed map[string]any
	if editable {
		managed, _ = managedSnapshot(cfg)
	}
	wg.Wait()

	managedPaths := managedConfigPaths(cfg)
	var secrets []string
	for _, entry := range managed {
		secrets = append(secrets, effectiveSecrets(cfg, object(entry))...)
	}
	for _, doc := range docs {
		for _, entry := range managedServers(doc.info, false) {
			secrets = append(secrets, effectiveSecrets(cfg, object(entry))...)
		}
	}
	mcps := []extensionItem{}
	seen := map[string]bool{}
	for _, rawItem := range nativeMCP {
		e := object(rawItem)
		name := str(e["name"])
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		status := object(e["status"])
		item := extensionItem{Name: name, Status: str(status["status"]), Error: clippedText(scrubSecrets(str(status["error"]), secrets), 500)}
		external := externalMCPDefinition(docs, managedPaths, name)
		switch {
		case external != nil:
			item.Origin, item.Type = "config", str(external["type"])
		case managed[name] != nil:
			entry := object(managed[name])
			item.Origin, item.Type, item.Editable, item.Definition = "managed", str(entry["type"]), editable, maskedMCPDefinition(entry)
		default:
			item.Origin = "runtime"
			for _, doc := range docs {
				if entry := object(managedServers(doc.info, false)[name]); entry != nil && slices.Contains(managedPaths, doc.path) {
					// Native loaded it from the managed file, which ez-code could not read now.
					item.Origin, item.Type = "managed", str(entry["type"])
				}
			}
		}
		mcps = append(mcps, item)
	}
	// Saved but not (yet) loaded by Native, e.g. an apply that is still owed.
	for name, entry := range managed {
		if !seen[name] {
			mcps = append(mcps, managedMCPItem(name, object(entry)))
		}
	}

	sortExtensionItems(mcps)
	sortExtensionItems(skills)
	sortExtensionItems(plugins)
	sortExtensionItems(agents)
	sortExtensionItems(commands)

	return obj{
		"online":     true,
		"incomplete": failed.Load() > 0,
		"provider":   p.ID,
		"name":       p.Name,
		"version":    p.Version,
		"mcp":        mcps,
		"skills":     skills,
		"plugins":    plugins,
		"agents":     agents,
		"commands":   commands,
	}
}
