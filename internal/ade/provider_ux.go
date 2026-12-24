package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func (p *Provider) requestAgentAdapter(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	if p == nil || !isAgentProtocol(p.Protocol) || p.client == nil {
		return nil, errors.New("agent adapter unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, method, p.address+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if p.password != "" {
		req.SetBasicAuth("opencode", p.password)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &nativeHTTPError{provider: p.ID, method: method, path: path, status: resp.StatusCode, detail: strings.TrimSpace(string(msg))}
	}
	return resp, nil
}

// reportsQuota: the CLI says how much of the account's limits is used.
func reportsQuota(protocol string) bool {
	return protocol == protocolOMPACP || protocol == protocolClaude || protocol == protocolCodex
}

func (s *State) providerUXRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/providers/{id}/agent-extensions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		p := s.onlineProvider(id)
		if p == nil {
			ctrl := s.control(id)
			if ctrl == nil {
				http.NotFound(w, r)
				return
			}
			s.mu.Lock()
			supported := ctrl.config.Protocol == protocolOMPACP
			s.mu.Unlock()
			writeJSON(w, obj{"supported": supported, "online": false, "extensions": []obj{}})
			return
		}
		if p.Protocol != protocolOMPACP {
			writeJSON(w, obj{"supported": false, "online": true, "extensions": []obj{}})
			return
		}
		q := ""
		if project := strings.TrimSpace(r.URL.Query().Get("project")); project != "" {
			wsID := strings.TrimSpace(r.URL.Query().Get("workspace"))
			s.mu.Lock()
			if proj, ok := s.projects[project]; ok {
				if ws, ok := proj.workspace(wsID); ok && ws.Directory != "" {
					q = "?cwd=" + url.QueryEscape(ws.Directory)
				}
			}
			s.mu.Unlock()
		}
		resp, err := p.requestAgentAdapter(r.Context(), http.MethodGet, "/api/plugin"+q, nil)
		if err != nil {
			http.Error(w, "확장 목록을 읽지 못했습니다.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		var wrapped struct {
			Data []obj `json:"data"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&wrapped); err != nil {
			http.Error(w, "확장 목록을 해석하지 못했습니다.", http.StatusBadGateway)
			return
		}
		if wrapped.Data == nil {
			wrapped.Data = []obj{}
		}
		writeJSON(w, obj{"supported": true, "online": true, "extensions": wrapped.Data})
	})

	mux.HandleFunc("PATCH /api/providers/{id}/agent-extensions/{extID}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		extID := strings.TrimSpace(r.PathValue("extID"))
		if extID == "" {
			http.Error(w, "확장 ID를 지정하세요.", http.StatusBadRequest)
			return
		}
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if !input(w, r, &in) {
			return
		}
		p := s.onlineProvider(id)
		if p == nil {
			http.Error(w, "Provider가 실행 중이 아닙니다.", http.StatusConflict)
			return
		}
		if p.Protocol != protocolOMPACP {
			http.Error(w, "이 Provider는 에이전트 확장 토글을 지원하지 않습니다.", http.StatusBadRequest)
			return
		}
		rawToggle, _ := json.Marshal(obj{
			"providerId": extID,
			"enabled":    in.Enabled,
		})
		resp, err := p.requestAgentAdapter(r.Context(), http.MethodPost, "/api/plugin/toggle", bytes.NewReader(rawToggle))
		if err != nil {
			http.Error(w, "확장 상태를 변경하지 못했습니다.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		writeJSON(w, obj{"ok": true, "id": extID, "enabled": in.Enabled})
	})

	mux.HandleFunc("GET /api/providers/{id}/quota", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		p := s.onlineProvider(id)
		if p == nil {
			ctrl := s.control(id)
			if ctrl == nil {
				http.NotFound(w, r)
				return
			}
			s.mu.Lock()
			supported := reportsQuota(ctrl.config.Protocol)
			s.mu.Unlock()
			writeJSON(w, obj{"supported": supported, "online": false, "provider": id, "reports": []any{}})
			return
		}
		if !reportsQuota(p.Protocol) {
			writeJSON(w, obj{"supported": false, "online": true, "provider": id, "reports": []any{}})
			return
		}
		resp, err := p.requestAgentAdapter(r.Context(), http.MethodGet, "/api/usage/quota", nil)
		if err != nil {
			writeJSON(w, obj{"supported": true, "online": true, "provider": id, "reports": []any{}})
			return
		}
		defer resp.Body.Close()
		var wrapped struct {
			Data struct {
				Reports []any `json:"reports"`
			} `json:"data"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&wrapped); err != nil {
			writeJSON(w, obj{"supported": true, "online": true, "provider": id, "reports": []any{}})
			return
		}
		reports := wrapped.Data.Reports
		if reports == nil {
			reports = []any{}
		}
		writeJSON(w, obj{"supported": true, "online": true, "provider": id, "reports": reports})
	})
}
