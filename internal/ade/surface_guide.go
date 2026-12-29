package ade

import (
	"net/http"
	"strings"
	"sync"
)

// richUIGuideText is the concise A2UI / Mermaid usage guide offered to
// OpenCode, OMP, and Pi through their runtime tool/MCP/extension channels.
// It never modifies any user profile on disk.
const richUIGuideText = `ez-code renders interactive A2UI JSON cards and Mermaid diagrams inline in chat and in Project/Workspace panels.
- Use fenced ` + "```mermaid" + ` blocks for architecture flows, sequences, state machines, and timelines.
- Use fenced ` + "```a2ui" + ` JSON blocks (or the ez_surface tool for blocking forms and persistent workspace/project panel slots) instead of long prose when showing metrics, comparisons, charts (bar/line/pie/series), review findings (severity, path, line, fix), code/diff snippets, workflows, sortable tables, interactive plans (kind:"plan"), weighted decisions (kind:"decision"), or live reactive calculators (panel.state + slider/choice/toggle/editable_table + expr).
- Keep inline ` + "```a2ui" + ` documents valid JSON with {kind:"panel"|"table"|"review"|"form", title, fallback, ...} and include a one-sentence plain summary before the block.`

// uiGuideStore holds the Daemon's runtime Rich UI Guide toggle: a global
// default (true) plus optional per-session overrides.
type uiGuideStore struct {
	mu       sync.RWMutex
	enabled  bool
	sessions map[string]bool
	changed  func()
	owner    func(string, *http.Request) (string, bool)
}

func newUIGuideStore() *uiGuideStore {
	return &uiGuideStore{enabled: true, sessions: map[string]bool{}}
}

func (g *uiGuideStore) effective(sessionKey string) bool {
	if g == nil {
		return true
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	if sessionKey != "" {
		if v, ok := g.sessions[sessionKey]; ok {
			return v
		}
	}
	return g.enabled
}

func (g *uiGuideStore) snapshot() obj {
	g.mu.RLock()
	defer g.mu.RUnlock()
	sessions := map[string]bool{}
	for k, v := range g.sessions {
		sessions[k] = v
	}
	return obj{
		"enabled":  g.enabled,
		"sessions": sessions,
	}
}

func (g *uiGuideStore) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/ui-guide", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, g.snapshot())
	})
	mux.HandleFunc("PUT /api/ui-guide", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Enabled    *bool  `json:"enabled"`
			SessionKey string `json:"sessionKey"`
			Reset      bool   `json:"reset"`
		}
		if !input(w, r, &in) {
			return
		}
		key := strings.TrimSpace(in.SessionKey)
		if len(key) > 256 {
			http.Error(w, "세션 키가 너무 깁니다.", http.StatusBadRequest)
			return
		}
		if key != "" && g.owner != nil {
			stored, ok := g.owner(key, r)
			if !ok {
				refuseStoreChange(w)
				return
			}
			key = stored
		}
		if (in.Enabled != nil) == in.Reset || (in.Reset && key == "") {
			http.Error(w, "변경할 가이드 설정을 선택하세요.", http.StatusBadRequest)
			return
		}
		g.mu.Lock()
		if key != "" {
			if in.Reset {
				delete(g.sessions, key)
			} else if in.Enabled != nil {
				if _, known := g.sessions[key]; !known && len(g.sessions) >= 256 {
					g.mu.Unlock()
					http.Error(w, "세션별 가이드 설정 한도에 도달했습니다. 다른 세션의 설정은 유지됩니다.", http.StatusConflict)
					return
				}
				g.sessions[key] = *in.Enabled
			}
		} else if in.Enabled != nil {
			g.enabled = *in.Enabled
		}
		g.mu.Unlock()
		if g.changed != nil {
			g.changed()
		}
		writeJSON(w, g.snapshot())
	})
}

func surfaceBlockSchema() obj {
	return obj{
		"type": "object",
		"properties": obj{
			"kind": obj{
				"type": "string",
				"enum": []string{
					"heading", "text", "markdown", "card", "badge", "status", "metric", "progress",
					"bar", "line", "series", "pie", "comparison", "checklist", "file", "diff", "code",
					"finding", "tool", "workflow", "mermaid", "tabs", "details", "grid",
					"slider", "choice", "toggle", "editable_table", "plan", "decision", "actions",
				},
			},
			"label":       obj{"type": "string"},
			"text":        obj{"type": "string"},
			"expr":        obj{"type": "string", "description": "Safe reactive expression reading $state variables (e.g. fmt($seats * 29))"},
			"bind":        obj{"type": "string", "description": "State key bound by slider, choice, toggle, or editable_table"},
			"tone":        obj{"type": "string", "enum": []string{"neutral", "good", "warn", "bad", "info"}},
			"severity":    obj{"type": "string", "enum": []string{"critical", "high", "medium", "low", "info"}},
			"path":        obj{"type": "string"},
			"line":        obj{"type": "integer"},
			"code":        obj{"type": "string"},
			"language":    obj{"type": "string"},
			"fix":         obj{"type": "string"},
			"value":       obj{"type": "number"},
			"min":         obj{"type": "number"},
			"max":         obj{"type": "number"},
			"step":        obj{"type": "number"},
			"unit":        obj{"type": "string"},
			"options":     obj{"type": "array", "items": obj{"type": "string"}},
			"multiselect": obj{"type": "boolean"},
			"keys":        obj{"type": "array", "items": obj{"type": "string"}},
			"criteria":    obj{"type": "array", "items": obj{"type": "string"}},
			"decisionOptions": obj{
				"type": "array",
				"items": obj{
					"type": "object",
					"properties": obj{
						"name":   obj{"type": "string"},
						"scores": obj{"type": "array", "items": obj{"type": "number"}},
						"pros":   obj{"type": "array", "items": obj{"type": "string"}},
						"cons":   obj{"type": "array", "items": obj{"type": "string"}},
					},
					"required": []string{"name", "scores"},
				},
			},
			"planSteps": obj{
				"type": "array",
				"items": obj{
					"type": "object",
					"properties": obj{
						"title":    obj{"type": "string"},
						"detail":   obj{"type": "string"},
						"files":    obj{"type": "array", "items": obj{"type": "string"}},
						"risk":     obj{"type": "string", "enum": []string{"low", "medium", "high"}},
						"estimate": obj{"type": "string"},
					},
					"required": []string{"title"},
				},
			},
			"actions": obj{
				"type": "array",
				"items": obj{
					"type": "object",
					"properties": obj{
						"id":      obj{"type": "string"},
						"label":   obj{"type": "string"},
						"mode":    obj{"type": "string", "enum": []string{"send", "queue", "prefill"}},
						"text":    obj{"type": "string"},
						"variant": obj{"type": "string", "enum": []string{"primary", "secondary", "destructive"}},
					},
					"required": []string{"id", "label"},
				},
			},
			"submitLabel": obj{"type": "string"},
			"labels":      obj{"type": "array", "items": obj{"type": "string"}},
			"series": obj{
				"type": "array",
				"items": obj{
					"type": "object",
					"properties": obj{
						"label":  obj{"type": "string"},
						"values": obj{"type": "array", "items": obj{"type": "number"}},
					},
					"required": []string{"label", "values"},
				},
			},
			"points": obj{
				"type": "array",
				"items": obj{
					"type": "object",
					"properties": obj{
						"label": obj{"type": "string"},
						"value": obj{"type": "number"},
					},
					"required": []string{"label", "value"},
				},
			},
			"items": obj{
				"type": "array",
				"items": obj{
					"type": "object",
					"properties": obj{
						"label": obj{"type": "string"},
						"done":  obj{"type": "boolean"},
					},
					"required": []string{"label", "done"},
				},
			},
			"steps": obj{
				"type": "array",
				"items": obj{
					"type": "object",
					"properties": obj{
						"title":  obj{"type": "string"},
						"detail": obj{"type": "string"},
						"status": obj{"type": "string", "enum": []string{"done", "current", "running", "blocked", "pending"}},
					},
					"required": []string{"title"},
				},
			},
			"tabs": obj{
				"type": "array",
				"items": obj{
					"type": "object",
					"properties": obj{
						"label":  obj{"type": "string"},
						"blocks": obj{"type": "array", "items": obj{"type": "object"}},
					},
					"required": []string{"label", "blocks"},
				},
			},
			"blocks":  obj{"type": "array", "items": obj{"type": "object"}},
			"open":    obj{"type": "boolean"},
			"columns": obj{"type": "integer"},
		},
		"required": []string{"kind", "label"},
	}
}

func surfaceDocumentSchema() obj {
	return obj{
		"type":        "object",
		"description": "A2UI surface document (kind: panel|table|review|form).",
		"properties": obj{
			"kind":     obj{"type": "string", "enum": []string{"panel", "table", "review", "form"}},
			"title":    obj{"type": "string"},
			"fallback": obj{"type": "string"},
			"layout":   obj{"type": "string", "enum": []string{"column", "row", "grid"}},
			"state":    obj{"type": "object", "description": "Initial client-side reactive state for panel expressions ($key)"},
			"blocks":   obj{"type": "array", "items": surfaceBlockSchema()},
			"actions": obj{
				"type": "array",
				"items": obj{
					"type": "object",
					"properties": obj{
						"id":      obj{"type": "string"},
						"label":   obj{"type": "string"},
						"mode":    obj{"type": "string", "enum": []string{"send", "queue", "prefill"}},
						"text":    obj{"type": "string"},
						"variant": obj{"type": "string", "enum": []string{"primary", "secondary", "destructive"}},
					},
					"required": []string{"id", "label"},
				},
			},
			"columns": obj{"type": "array", "items": obj{"type": "string"}},
			"rows":    obj{"type": "array", "items": obj{"type": "array", "items": obj{"type": "string"}}},
			"sections": obj{
				"type": "array",
				"items": obj{
					"type": "object",
					"properties": obj{
						"title": obj{"type": "string"},
						"text":  obj{"type": "string"},
					},
					"required": []string{"title", "text"},
				},
			},
			"fields": obj{
				"type": "array",
				"items": obj{
					"type": "object",
					"properties": obj{
						"id":       obj{"type": "string"},
						"label":    obj{"type": "string"},
						"type":     obj{"type": "string", "enum": []string{"text", "textarea", "radio", "select", "multiselect", "checkbox", "slider"}},
						"options":  obj{"type": "array", "items": obj{"type": "string"}},
						"min":      obj{"type": "number"},
						"max":      obj{"type": "number"},
						"step":     obj{"type": "number"},
						"required": obj{"type": "boolean"},
					},
					"required": []string{"id", "label"},
				},
			},
		},
		"required": []string{"kind", "title", "fallback"},
	}
}
