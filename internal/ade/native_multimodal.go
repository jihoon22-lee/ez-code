package ade

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var safeAutomationIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{3,128}$`)

func (p *Provider) supportsOpenCode263() bool {
	return p.supportsSessionAssets()
}

func (s *State) resolveScopedAutomationProvider(w http.ResponseWriter, r *http.Request, id, projectID, workspaceID string) (*Provider, Workspace, bool) {
	p := s.onlineProvider(id)
	if p == nil {
		http.Error(w, "Provider가 실행 중이 아닙니다.", http.StatusConflict)
		return nil, Workspace{}, false
	}
	if !p.supportsOpenCode263() {
		http.Error(w, "이 Provider는 OpenCode 2.6.3 자동화 기능을 지원하지 않습니다.", http.StatusConflict)
		return nil, Workspace{}, false
	}
	projectID = strings.TrimSpace(projectID)
	workspaceID = strings.TrimSpace(workspaceID)
	if projectID == "" {
		http.Error(w, "project를 지정하세요.", http.StatusBadRequest)
		return nil, Workspace{}, false
	}
	s.mu.Lock()
	proj, ok := s.projects[projectID]
	var ws Workspace
	hasWS := false
	if ok {
		if workspaceID != "" {
			ws, hasWS = proj.workspace(workspaceID)
		} else if len(proj.Workspaces) > 0 {
			ws, hasWS = proj.Workspaces[0], true
		}
	}
	s.mu.Unlock()
	if !ok || !hasWS {
		http.NotFound(w, r)
		return nil, Workspace{}, false
	}
	return p.inWorkspace(proj.ID, ws), ws, true
}

func (s *State) providerMultimodalRoutes(mux *http.ServeMux) {
	// OpenCode 2.6.3+ Native Speech-to-Text (STT)
	mux.HandleFunc("POST /api/providers/{id}/audio/transcription", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		var in struct {
			Audio     string `json:"audio"`
			Mime      string `json:"mime"`
			Model     string `json:"model"`
			Language  string `json:"language"`
			Project   string `json:"project"`
			Workspace string `json:"workspace"`
		}
		if !inputLimit(w, r, &in, 14<<20) {
			return
		}
		if strings.TrimSpace(in.Audio) == "" {
			http.Error(w, "오디오 데이터가 비어 있습니다.", http.StatusBadRequest)
			return
		}
		rawAudio, err := base64.StdEncoding.DecodeString(in.Audio)
		if err != nil || len(rawAudio) == 0 || len(rawAudio) > 10<<20 {
			http.Error(w, "올바른 오디오 데이터(10MB 이하)가 아닙니다.", http.StatusBadRequest)
			return
		}
		mime := strings.TrimSpace(strings.ToLower(in.Mime))
		if mime == "" {
			mime = "audio/webm"
		}
		if !strings.HasPrefix(mime, "audio/") {
			http.Error(w, "오디오 MIME 형식만 지원합니다.", http.StatusBadRequest)
			return
		}
		scoped, _, ok := s.resolveScopedAutomationProvider(w, r, id, in.Project, in.Workspace)
		if !ok {
			return
		}
		payload := obj{
			"audio": in.Audio,
			"mime":  mime,
		}
		if strings.TrimSpace(in.Model) != "" {
			payload["model"] = strings.TrimSpace(in.Model)
		}
		if strings.TrimSpace(in.Language) != "" {
			payload["language"] = strings.TrimSpace(in.Language)
		}
		rawReq, _ := json.Marshal(payload)
		resp, err := scoped.request(r.Context(), http.MethodPost, "/api/experimental/generate/transcription", bytes.NewReader(rawReq))
		if err != nil {
			var ne *nativeHTTPError
			if errors.As(err, &ne) && ne.status >= 400 && ne.status < 500 {
				http.Error(w, "음성 인식 요청이 거절되었습니다: "+ne.detail, ne.status)
				return
			}
			http.Error(w, "음성 인식에 실패했습니다.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		var out obj
		if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out); err != nil {
			http.Error(w, "음성 인식 결과를 해석하지 못했습니다.", http.StatusBadGateway)
			return
		}
		writeJSON(w, out)
	})

	// OpenCode 2.6.3+ Native Text-to-Speech (TTS)
	mux.HandleFunc("POST /api/providers/{id}/audio/speech", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		var in struct {
			Text      string `json:"text"`
			Voice     string `json:"voice"`
			Model     string `json:"model"`
			Format    string `json:"format"`
			Project   string `json:"project"`
			Workspace string `json:"workspace"`
		}
		if !inputLimit(w, r, &in, 32<<10) {
			return
		}
		text := strings.TrimSpace(in.Text)
		if text == "" || len(text) > 8192 {
			http.Error(w, "음성으로 변환할 텍스트(1~8192바이트)를 입력하세요.", http.StatusBadRequest)
			return
		}
		scoped, _, ok := s.resolveScopedAutomationProvider(w, r, id, in.Project, in.Workspace)
		if !ok {
			return
		}
		payload := obj{"text": text}
		if strings.TrimSpace(in.Voice) != "" {
			payload["voice"] = strings.TrimSpace(in.Voice)
		}
		if strings.TrimSpace(in.Model) != "" {
			payload["model"] = strings.TrimSpace(in.Model)
		}
		if strings.TrimSpace(in.Format) != "" {
			payload["format"] = strings.TrimSpace(in.Format)
		}
		rawReq, _ := json.Marshal(payload)
		resp, err := scoped.request(r.Context(), http.MethodPost, "/api/experimental/generate/speech", bytes.NewReader(rawReq))
		if err != nil {
			var ne *nativeHTTPError
			if errors.As(err, &ne) && ne.status >= 400 && ne.status < 500 {
				http.Error(w, "음성 생성 요청이 거절되었습니다: "+ne.detail, ne.status)
				return
			}
			http.Error(w, "음성 생성에 실패했습니다.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
		if !strings.HasPrefix(strings.ToLower(ct), "audio/") {
			ct = "audio/mpeg"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 25<<20))
	})

	// OpenCode 2.6.3+ Native Automations (List / Create / Inline PATCH / Delete / Pause / Resume / Run)
	mux.HandleFunc("GET /api/providers/{id}/automations", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		p := s.onlineProvider(id)
		if p == nil || !p.supportsOpenCode263() {
			writeJSON(w, obj{"supported": false, "automations": []obj{}})
			return
		}
		scoped, _, ok := s.resolveScopedAutomationProvider(w, r, id, r.URL.Query().Get("project"), r.URL.Query().Get("workspace"))
		if !ok {
			return
		}
		resp, err := scoped.request(r.Context(), http.MethodGet, "/api/experimental/automation", nil)
		if err != nil {
			var ne *nativeHTTPError
			if errors.As(err, &ne) && ne.status == http.StatusNotFound {
				writeJSON(w, obj{"supported": false, "automations": []obj{}})
				return
			}
			http.Error(w, "자동화 목록을 불러오지 못했습니다.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		var raw any
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&raw); err != nil {
			http.Error(w, "자동화 목록을 해석하지 못했습니다.", http.StatusBadGateway)
			return
		}
		items := rows(raw)
		if m := object(raw); m != nil {
			if data := rows(m["data"]); data != nil {
				items = data
			}
		}
		if items == nil {
			items = []any{}
		}
		writeJSON(w, obj{"supported": true, "automations": items})
	})

	mux.HandleFunc("POST /api/providers/{id}/automations", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		var body obj
		if !inputLimit(w, r, &body, 256<<10) {
			return
		}
		projectID := str(body["project"])
		workspaceID := str(body["workspace"])
		if projectID == "" {
			projectID = r.URL.Query().Get("project")
		}
		if workspaceID == "" {
			workspaceID = r.URL.Query().Get("workspace")
		}
		scoped, ws, ok := s.resolveScopedAutomationProvider(w, r, id, projectID, workspaceID)
		if !ok {
			return
		}
		delete(body, "project")
		delete(body, "workspace")
		if str(body["directory"]) == "" {
			body["directory"] = ws.Directory
		}
		rawReq, _ := json.Marshal(body)
		resp, err := scoped.request(r.Context(), http.MethodPost, "/api/experimental/automation", bytes.NewReader(rawReq))
		if err != nil {
			http.Error(w, "자동화를 만들지 못했습니다.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 2<<20))
	})

	mux.HandleFunc("PATCH /api/providers/{id}/automations/{aid}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		aid := r.PathValue("aid")
		if !safeAutomationIDRe.MatchString(aid) {
			http.Error(w, "올바른 자동화 ID가 아닙니다.", http.StatusBadRequest)
			return
		}
		var body obj
		if !inputLimit(w, r, &body, 256<<10) {
			return
		}
		projectID := str(body["project"])
		workspaceID := str(body["workspace"])
		if projectID == "" {
			projectID = r.URL.Query().Get("project")
		}
		if workspaceID == "" {
			workspaceID = r.URL.Query().Get("workspace")
		}
		scoped, _, ok := s.resolveScopedAutomationProvider(w, r, id, projectID, workspaceID)
		if !ok {
			return
		}
		delete(body, "project")
		delete(body, "workspace")
		rawReq, _ := json.Marshal(body)
		resp, err := scoped.request(r.Context(), http.MethodPatch, "/api/experimental/automation/"+url.PathEscape(aid), bytes.NewReader(rawReq))
		if err != nil {
			http.Error(w, "자동화를 수정하지 못했습니다.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 2<<20))
	})

	mux.HandleFunc("DELETE /api/providers/{id}/automations/{aid}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		aid := r.PathValue("aid")
		if !safeAutomationIDRe.MatchString(aid) {
			http.Error(w, "올바른 자동화 ID가 아닙니다.", http.StatusBadRequest)
			return
		}
		scoped, _, ok := s.resolveScopedAutomationProvider(w, r, id, r.URL.Query().Get("project"), r.URL.Query().Get("workspace"))
		if !ok {
			return
		}
		resp, err := scoped.request(r.Context(), http.MethodDelete, "/api/experimental/automation/"+url.PathEscape(aid), nil)
		if err != nil {
			http.Error(w, "자동화를 삭제하지 못했습니다.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /api/providers/{id}/automations/{aid}/{action}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		aid := r.PathValue("aid")
		action := r.PathValue("action")
		if !safeAutomationIDRe.MatchString(aid) {
			http.Error(w, "올바른 자동화 ID가 아닙니다.", http.StatusBadRequest)
			return
		}
		switch action {
		case "pause", "resume", "run":
		default:
			http.Error(w, "지원하지 않는 자동화 작업입니다.", http.StatusBadRequest)
			return
		}
		scoped, _, ok := s.resolveScopedAutomationProvider(w, r, id, r.URL.Query().Get("project"), r.URL.Query().Get("workspace"))
		if !ok {
			return
		}
		resp, err := scoped.request(r.Context(), http.MethodPost, "/api/experimental/automation/"+url.PathEscape(aid)+"/"+action, bytes.NewReader([]byte("{}")))
		if err != nil {
			http.Error(w, "자동화 작업을 실행하지 못했습니다.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 2<<20))
	})
}

func (s *State) sessionSpeedRoutes(mux *http.ServeMux, lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) {
	mux.HandleFunc("POST /api/sessions/{key}/speed", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		if p.Protocol != protocolOMPACP {
			http.Error(w, "속도 티어 전환은 OMP ACP 세션에서만 지원합니다.", http.StatusBadRequest)
			return
		}
		var in struct {
			Tier string `json:"tier"`
		}
		if !input(w, r, &in) {
			return
		}
		tier := strings.ToLower(strings.TrimSpace(in.Tier))
		switch tier {
		case "standard", "fast", "ultrafast":
		default:
			http.Error(w, "tier는 standard, fast, ultrafast 중 하나여야 합니다.", http.StatusBadRequest)
			return
		}
		rawReq, _ := json.Marshal(obj{"tier": tier})
		resp, err := p.requestAgentAdapter(r.Context(), http.MethodPost, "/api/session/"+url.PathEscape(row.Native)+"/speed", bytes.NewReader(rawReq))
		if err != nil {
			var ne *nativeHTTPError
			if errors.As(err, &ne) {
				http.Error(w, ne.detail, ne.status)
				return
			}
			http.Error(w, "속도 티어를 변경하지 못했습니다.", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		var wrapped struct {
			Data obj `json:"data"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&wrapped); err != nil || wrapped.Data == nil {
			writeJSON(w, obj{"ok": true, "tier": tier})
			return
		}
		writeJSON(w, wrapped.Data)
	})
}
