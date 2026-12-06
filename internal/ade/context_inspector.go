package ade

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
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

func (s *State) contextInspectorRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/projects/{project}/usage", s.projectUsage)
	mux.HandleFunc("GET /api/sessions/{key}/extensions", s.sessionExtensions)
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
			RSSKiB:         readProcessRSSKiB(p.pid),
			ActiveSessions: activeByProvider[id],
			TotalSessions:  totalByProvider[id],
		})
	}
	replayEvents := len(s.history)
	replayBytes := s.replayBytes
	liveStreams := len(s.live)
	s.mu.Unlock()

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

	sessions := make([]sessionUsageSummary, 0, len(targets))
	var totals struct {
		InputTokens  int64   `json:"inputTokens"`
		OutputTokens int64   `json:"outputTokens"`
		Reasoning    int64   `json:"reasoningTokens"`
		CacheRead    int64   `json:"cacheReadTokens"`
		CacheWrite   int64   `json:"cacheWriteTokens"`
		TotalTokens  int64   `json:"totalTokens"`
		Cost         float64 `json:"cost"`
	}
	for _, t := range targets {
		item := sessionUsageSummary{
			Key:       t.row.Key,
			Title:     t.row.Title,
			Provider:  t.row.Provider,
			Workspace: t.row.Workspace,
			Model:     t.row.Model,
			Status:    t.row.Status,
			Updated:   t.row.Updated,
		}
		if t.p != nil {
			item.ProviderName = t.p.Name
			if raw, err := t.p.call(r.Context(), "GET", t.p.sessionPath(t.row.Native), nil); err == nil {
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
			if raw, err := t.p.call(r.Context(), "GET", t.p.sessionPath(t.row.Native)+"/context", nil); err == nil {
				if items := rows(t.p.unwrap(raw)); items != nil {
					item.ContextItems = len(items)
				}
			}
		}
		totals.InputTokens += item.InputTokens
		totals.OutputTokens += item.OutputTokens
		totals.Reasoning += item.Reasoning
		totals.CacheRead += item.CacheRead
		totals.CacheWrite += item.CacheWrite
		totals.TotalTokens += item.TotalTokens
		totals.Cost += item.Cost
		sessions = append(sessions, item)
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	slices.SortFunc(providers, func(a, b providerLoadSummary) int { return strings.Compare(a.ID, b.ID) })

	writeJSON(w, obj{
		"project":  projectID,
		"totals":   totals,
		"sessions": sessions,
		"load": obj{
			"daemonPID":    os.Getpid(),
			"daemonRSSKiB": readProcessRSSKiB(os.Getpid()),
			"heapAllocKiB": int64(mem.HeapAlloc / 1024),
			"goroutines":   runtime.NumGoroutine(),
			"liveStreams":  liveStreams,
			"replayEvents": replayEvents,
			"replayBytes":  replayBytes,
			"providers":    providers,
		},
	})
}

type extensionItem struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status,omitempty"`
	Source      string `json:"source,omitempty"`
}

func (s *State) sessionExtensions(w http.ResponseWriter, r *http.Request) {
	scope, p, _, _, online := s.historyReady(r.PathValue("key"))
	if p == nil {
		http.NotFound(w, r)
		return
	}
	if !online {
		writeJSON(w, obj{
			"online":   false,
			"provider": p.ID,
			"mcp":      []extensionItem{},
			"skills":   []extensionItem{},
			"plugins":  []extensionItem{},
			"agents":   []extensionItem{},
			"commands": []extensionItem{},
		})
		return
	}
	writeJSON(w, queryProviderExtensions(r.Context(), p, scope.Directory))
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
	var chosen *Provider
	if found {
		if providerID != "" {
			if p := s.providers[providerID]; p != nil && s.health[providerID].API {
				chosen = p.inWorkspace(projID, ws)
			}
		}
		if chosen == nil {
			for id, p := range s.providers {
				if p != nil && s.health[id].API {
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
	writeJSON(w, queryProviderExtensions(r.Context(), chosen, ws.Directory))
}

func queryProviderExtensions(ctx context.Context, p *Provider, directory string) obj {
	q := "?location%5Bdirectory%5D=" + url.QueryEscape(directory)
	mcps := []extensionItem{}
	skills := []extensionItem{}
	plugins := []extensionItem{}
	agents := []extensionItem{}
	commands := []extensionItem{}

	// 1) MCP servers (/api/mcp)
	if raw, err := p.call(ctx, "GET", "/api/mcp"+q, nil); err == nil {
		data := p.unwrap(raw)
		if m := object(data); m != nil {
			for name, entry := range m {
				e := object(entry)
				status := str(e["status"])
				if status == "" {
					if errStr := str(e["error"]); errStr != "" {
						status = "error"
					} else {
						status = "configured"
					}
				}
				mcps = append(mcps, extensionItem{
					Name:        name,
					Status:      status,
					Description: clippedText(str(e["error"]), 200),
				})
			}
		} else if list := rows(data); list != nil {
			for _, rawItem := range list {
				e := object(rawItem)
				name := str(e["name"])
				if name == "" {
					name = str(e["id"])
				}
				if name != "" {
					mcps = append(mcps, extensionItem{Name: name, Status: str(e["status"]), Description: clippedText(str(e["error"]), 200)})
				}
			}
		}
	}

	// 2) Skills (/api/skill)
	if raw, err := p.call(ctx, "GET", "/api/skill"+q, nil); err == nil {
		for _, rawItem := range rows(p.unwrap(raw)) {
			e := object(rawItem)
			name := str(e["name"])
			if name == "" {
				name = str(e["id"])
			}
			if name != "" {
				skills = append(skills, extensionItem{
					Name:        name,
					Description: clippedText(str(e["description"]), 240),
					Source:      clippedText(str(e["location"]), 200),
				})
			}
		}
	}

	// 3) Agents (/api/agent)
	if raw, err := p.call(ctx, "GET", "/api/agent"+q, nil); err == nil {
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
				agents = append(agents, extensionItem{
					Name:        name,
					Description: clippedText(str(e["description"]), 240),
					Status:      str(e["mode"]),
				})
			}
		}
	}

	// 4) Commands (/api/command)
	if raw, err := p.call(ctx, "GET", "/api/command"+q, nil); err == nil {
		for _, rawItem := range rows(p.unwrap(raw)) {
			e := object(rawItem)
			name := str(e["name"])
			if name == "" {
				name = str(e["id"])
			}
			if name != "" {
				commands = append(commands, extensionItem{
					Name:        name,
					Description: clippedText(str(e["description"]), 240),
					Source:      str(e["source"]),
				})
			}
		}
	}

	// 5) Plugins & configured MCP fallback from /api/config
	if raw, err := p.call(ctx, "GET", "/api/config"+q, nil); err == nil {
		cfg := object(p.unwrap(raw))
		for _, rawPlugin := range rows(cfg["plugins"]) {
			if name := str(rawPlugin); name != "" {
				plugins = append(plugins, extensionItem{Name: name, Status: "loaded"})
			} else if objPlugin := object(rawPlugin); objPlugin != nil {
				if name := str(objPlugin["name"]); name != "" {
					plugins = append(plugins, extensionItem{Name: name, Status: "loaded"})
				}
			}
		}
		if len(mcps) == 0 {
			for name, entry := range object(cfg["mcp"]) {
				e := object(entry)
				status := "enabled"
				if enabled, ok := e["enabled"].(bool); ok && !enabled {
					status = "disabled"
				}
				mcps = append(mcps, extensionItem{Name: name, Status: status, Source: str(e["type"])})
			}
		}
	}

	sortExt := func(items []extensionItem) {
		slices.SortFunc(items, func(a, b extensionItem) int { return strings.Compare(a.Name, b.Name) })
	}
	sortExt(mcps)
	sortExt(skills)
	sortExt(plugins)
	sortExt(agents)
	sortExt(commands)

	return obj{
		"online":   true,
		"provider": p.ID,
		"name":     p.Name,
		"version":  p.Version,
		"mcp":      mcps,
		"skills":   skills,
		"plugins":  plugins,
		"agents":   agents,
		"commands": commands,
	}
}
