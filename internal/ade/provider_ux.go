package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var safeMediaHashRe = regexp.MustCompile(`^[A-Za-z0-9._-]{4,128}$`)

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
func (p *Provider) supportsSessionAssets() bool {
	if p == nil || isAgentProtocol(p.Protocol) {
		return false
	}
	v := p.Version
	if !p.upstream && p.treatedAs != "" {
		v = p.treatedAs
	}
	return compareSemver(v, "2.6.3") >= 0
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
			writeJSON(w, obj{"supported": ctrl.config.Protocol == protocolOMPACP, "online": false, "extensions": []obj{}})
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
			writeJSON(w, obj{"supported": ctrl.config.Protocol == protocolOMPACP, "online": false, "provider": id, "reports": []any{}})
			return
		}
		if p.Protocol != protocolOMPACP {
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

func (s *State) sessionAssetRoutes(mux *http.ServeMux, lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) {
	mux.HandleFunc("GET /api/sessions/{key}/assets", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		if !p.supportsSessionAssets() {
			writeJSON(w, obj{"supported": false, "assets": []obj{}})
			return
		}
		s.mu.Lock()
		ws, ok := s.projects[row.Project].workspace(row.Workspace)
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		scoped := p.inWorkspace(row.Project, ws)
		endpoint := "/api/experimental/session/" + url.PathEscape(row.Native) + "/asset"
		if t := strings.TrimSpace(r.URL.Query().Get("type")); t != "" {
			endpoint += "?type=" + url.QueryEscape(t)
		}
		resp, err := scoped.request(r.Context(), http.MethodGet, endpoint, nil)
		if err != nil {
			var ne *nativeHTTPError
			if errors.As(err, &ne) && ne.status == http.StatusNotFound {
				writeJSON(w, obj{"supported": false, "assets": []obj{}})
				return
			}
			http.Error(w, "세션 미디어 에셋을 불러오지 못했습니다.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		var raw obj
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&raw); err != nil {
			http.Error(w, "세션 미디어 에셋을 해석하지 못했습니다.", http.StatusBadGateway)
			return
		}
		list := rows(raw["data"])
		assets := make([]obj, 0, len(list))
		for _, item := range list {
			a := object(item)
			if a == nil {
				continue
			}
			hash := str(a["hash"])
			if hash == "" {
				hash = str(object(a["media"])["hash"])
			}
			entry := obj{
				"id":        str(a["id"]),
				"messageId": str(a["messageID"]),
				"callId":    str(a["callID"]),
				"type":      str(a["type"]),
				"source":    str(a["source"]),
				"mime":      str(a["mime"]),
				"name":      str(a["name"]),
				"path":      str(a["path"]),
				"hash":      hash,
			}
			if wv, ok := a["width"].(float64); ok && wv > 0 {
				entry["width"] = int(wv)
			}
			if hv, ok := a["height"].(float64); ok && hv > 0 {
				entry["height"] = int(hv)
			}
			if bv, ok := a["bytes"].(float64); ok && bv > 0 {
				entry["bytes"] = int64(bv)
			}
			if tm := object(a["time"]); tm != nil {
				if c, ok := tm["created"].(float64); ok {
					entry["created"] = int64(c)
				}
				if u, ok := tm["updated"].(float64); ok {
					entry["updated"] = int64(u)
				}
			}
			if status := str(a["status"]); status != "" {
				entry["status"] = status
			}
			if prog, ok := a["progress"].(float64); ok {
				entry["progress"] = prog
			}
			if safeMediaHashRe.MatchString(hash) {
				entry["contentUrl"] = "/api/sessions/" + url.PathEscape(row.Key) + "/assets/" + url.PathEscape(hash) + "/content"
			}
			assets = append(assets, entry)
		}
		writeJSON(w, obj{
			"supported": true,
			"assets":    assets,
			"counts":    raw["counts"],
		})
	})

	mux.HandleFunc("GET /api/sessions/{key}/assets/{hash}/content", func(w http.ResponseWriter, r *http.Request) {
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		if !p.supportsSessionAssets() {
			http.NotFound(w, r)
			return
		}
		hash := r.PathValue("hash")
		if !safeMediaHashRe.MatchString(hash) || strings.Contains(hash, "..") {
			http.Error(w, "올바른 미디어 식별자가 아닙니다.", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		ws, ok := s.projects[row.Project].workspace(row.Workspace)
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		scoped := p.inWorkspace(row.Project, ws)
		resp, err := scoped.request(r.Context(), http.MethodGet, "/api/experimental/media/"+url.PathEscape(hash), nil)
		if err != nil {
			http.Error(w, "미디어 콘텐츠를 읽지 못했습니다.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
		if !allowedAssetContentType(ct) {
			ct = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=300")
		if ct == "application/octet-stream" {
			w.Header().Set("Content-Disposition", "attachment")
		}
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 50<<20))
	})
}

func allowedAssetContentType(ct string) bool {
	base, _, _ := strings.Cut(strings.ToLower(ct), ";")
	base = strings.TrimSpace(base)
	switch {
	case strings.HasPrefix(base, "image/png"),
		strings.HasPrefix(base, "image/jpeg"),
		strings.HasPrefix(base, "image/webp"),
		strings.HasPrefix(base, "image/gif"),
		strings.HasPrefix(base, "image/avif"),
		base == "video/mp4",
		base == "video/webm",
		base == "audio/mpeg",
		base == "audio/wav",
		base == "audio/ogg",
		base == "audio/mp4",
		base == "audio/webm",
		base == "application/pdf":
		return true
	default:
		return false
	}
}
