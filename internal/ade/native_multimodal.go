package ade

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (p *Provider) supportsAutomations() bool {
	return p != nil && (p.Protocol == "" || p.Protocol == protocolOpenCodeV2) && p.openCodeFeatureOK("automations")
}

func (p *Provider) supportsSessionAssets() bool {
	return p != nil && (p.Protocol == "" || p.Protocol == protocolOpenCodeV2) && p.openCodeFeatureOK("sessionAssets")
}

func (p *Provider) supportsAudioGeneration() bool {
	return p != nil && (p.Protocol == "" || p.Protocol == protocolOpenCodeV2) && p.openCodeFeatureOK("audioGeneration")
}

// Hold the registration through both the ownership check and the Native
// request. A worktree and a sibling worktree can have the same Native project.
func (s *State) mediaProvider(w http.ResponseWriter, r *http.Request, project, workspace string, check func(*Provider) bool, refusal string) (*Provider, func()) {
	p := s.onlineProvider(r.PathValue("id"))
	if !check(p) {
		http.Error(w, refusal, http.StatusConflict)
		return nil, nil
	}
	if !acceptSessionStore(w, r, p.storageScope) {
		return nil, nil
	}
	if project == "" {
		http.Error(w, "프로젝트를 지정하세요.", http.StatusBadRequest)
		return nil, nil
	}
	lock := s.projectLock(project)
	if lock == nil {
		http.NotFound(w, r)
		return nil, nil
	}
	lock.RLock()
	s.mu.Lock()
	proj, ok := s.projects[project]
	if workspace == "" && len(proj.Workspaces) == 1 {
		workspace = proj.Workspaces[0].ID
	}
	ws, registered := proj.workspace(workspace)
	valid := ok && registered && ws.Directory != "" && workspace != "" && s.providers[p.ID] == p
	s.mu.Unlock()
	if !valid {
		lock.RUnlock()
		http.NotFound(w, r)
		return nil, nil
	}
	scoped := p.inWorkspace(project, ws)
	if err := scoped.untrusted(); err != nil {
		lock.RUnlock()
		nativeError(w, err)
		return nil, nil
	}
	return scoped, lock.RUnlocker()
}

// Generation runs in OpenCode's global config location. The unscoped
// catalog can list models that its generation service cannot resolve.
func (p *Provider) audioModels(ctx context.Context) (map[string][]string, error) {
	query := url.Values{"types": {"speech", "transcription"}}
	query.Set("location[directory]", filepath.Join(providerPaths(p.Config)["XDG_CONFIG_HOME"], "opencode"))
	raw, err := p.call(ctx, http.MethodGet, "/api/model?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	models := rows(p.unwrap(raw))
	if models == nil {
		return nil, errors.New("invalid audio model catalog")
	}
	choices := map[string][]string{"speech": {}, "transcription": {}}
	for _, item := range models {
		m := object(item)
		kind, provider, id := str(m["type"]), str(m["providerID"]), str(m["id"])
		if _, ok := choices[kind]; !ok || m["enabled"] != true || provider == "" || strings.Contains(provider, "/") || id == "" {
			continue
		}
		name := provider + "/" + id
		if !slices.Contains(choices[kind], name) {
			choices[kind] = append(choices[kind], name)
		}
	}
	return choices, nil
}

type audioRequest struct {
	Project   string `json:"project"`
	Workspace string `json:"workspace"`
	Model     string `json:"model"`
	Language  string `json:"language"`
	Audio     string `json:"audio"`
	Mime      string `json:"mime"`
	Text      string `json:"text"`
	Voice     string `json:"voice"`
	Format    string `json:"format"`
}

func (in audioRequest) payload(kind string) (obj, error) {
	body := obj{}
	if kind == "transcription" {
		raw, err := base64.StdEncoding.DecodeString(in.Audio)
		if err != nil || len(raw) == 0 || len(raw) > 10<<20 {
			return nil, errors.New("올바른 오디오 데이터(10MB 이하)가 아닙니다.")
		}
		mt := strings.TrimSpace(in.Mime)
		if mt == "" {
			mt = "audio/webm"
		}
		mt, _, err = mime.ParseMediaType(mt)
		if err != nil || !strings.HasPrefix(mt, "audio/") {
			return nil, errors.New("오디오 MIME 형식만 지원합니다.")
		}
		body["audio"] = obj{"data": in.Audio, "mime": mt}
	} else {
		text := strings.TrimSpace(in.Text)
		if text == "" || len(text) > 8192 {
			return nil, errors.New("음성으로 변환할 텍스트(1~8192바이트)를 입력하세요.")
		}
		body["text"] = text
		if v := strings.TrimSpace(in.Voice); v != "" {
			body["voice"] = v
		}
		if v := strings.TrimSpace(in.Format); v != "" {
			body["format"] = v
		}
	}
	if v := strings.TrimSpace(in.Language); v != "" {
		body["language"] = v
	}
	return body, nil
}

func (s *State) providerMultimodalRoutes(mux *http.ServeMux) {
	s.nativeAutomationRoutes(mux)
	mux.HandleFunc("GET /api/providers/{id}/audio/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		q := r.URL.Query()
		p, done := s.mediaProvider(w, r, q.Get("project"), q.Get("workspace"), (*Provider).supportsAudioGeneration, "실행 중인 Provider에서 음성 생성 기능을 확인할 수 없습니다.")
		if p == nil {
			return
		}
		defer done()
		models, err := p.audioModels(r.Context())
		if err != nil {
			nativeError(w, err)
			return
		}
		writeJSON(w, models)
	})
	mux.HandleFunc("POST /api/providers/{id}/audio/speech", s.audioHandler("speech"))
	mux.HandleFunc("POST /api/providers/{id}/audio/transcription", s.audioHandler("transcription"))
}
func (s *State) audioHandler(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		limit := int64(32 << 10)
		if kind == "transcription" {
			limit = 14 << 20
		}
		var in audioRequest
		if !inputLimit(w, r, &in, limit) {
			return
		}
		payload, err := in.payload(kind)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		p, done := s.mediaProvider(w, r, in.Project, in.Workspace, (*Provider).supportsAudioGeneration, "실행 중인 Provider에서 음성 생성 기능을 확인할 수 없습니다.")
		if p == nil {
			return
		}
		defer done()
		models, err := p.audioModels(r.Context())
		if err != nil {
			nativeError(w, err)
			return
		}
		// Never silently substitute another model between recording
		// and upload. Old clients omit the choice if there is only one.
		model := strings.TrimSpace(in.Model)
		if model == "" && len(models[kind]) == 1 {
			model = models[kind][0]
		}
		if !slices.Contains(models[kind], model) {
			http.Error(w, "사용 가능한 음성 모델을 다시 확인하고 선택하세요.", http.StatusConflict)
			return
		}
		provider, id, _ := strings.Cut(model, "/")
		payload["model"] = obj{"providerID": provider, "id": id}
		p.generateAudio(w, r, kind, payload)
	}
}

func (p *Provider) generateAudio(w http.ResponseWriter, r *http.Request, kind string, payload obj) {
	path := "/api/experimental/generate/" + kind
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	raw, _ := json.Marshal(payload)
	resp, err := p.request(ctx, http.MethodPost, path, bytes.NewReader(raw))
	if err != nil {
		nativeError(w, err)
		return
	}
	defer resp.Body.Close()
	if kind == "transcription" {
		var out struct {
			Data struct {
				Text *string `json:"text"`
			} `json:"data"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out) != nil || out.Data.Text == nil {
			http.Error(w, "음성 인식 결과를 해석하지 못했습니다.", http.StatusBadGateway)
			return
		}
		writeJSON(w, obj{"text": *out.Data.Text})
		return
	}
	mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(mt, "audio/") {
		http.Error(w, "음성 응답의 형식이 올바르지 않습니다.", http.StatusBadGateway)
		return
	}
	const limit = 25 << 20
	audio, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(audio) == 0 || len(audio) > limit {
		http.Error(w, "음성 응답을 온전히 읽지 못했습니다.", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", mt)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(audio)
}
