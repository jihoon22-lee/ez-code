package ade

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const nativeAutomationPath = "/api/experimental/automation"

var safeAutomationIDRe = regexp.MustCompile(`^aut_[A-Za-z0-9_-]{1,124}$`)

func (s *State) nativeAutomationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/providers/{id}/automations", s.nativeAutomation)
	mux.HandleFunc("POST /api/providers/{id}/automations", s.nativeAutomation)
	mux.HandleFunc("PATCH /api/providers/{id}/automations/{aid}", s.nativeAutomation)
	mux.HandleFunc("DELETE /api/providers/{id}/automations/{aid}", s.nativeAutomation)
	mux.HandleFunc("POST /api/providers/{id}/automations/{aid}/{action}", s.nativeAutomation)
}

// The Native directory filter includes sibling worktrees. Limit even the
// read path to the registered workspace and sessions in this provider store.
func (s *State) hasAutomationSession(p *Provider, id string) bool {
	if !nativeID(id) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.sessions[p.ID+"~"+id]
	return ok && row.Native == id && row.Provider == p.ID && row.Project == p.projectID &&
		row.Workspace == p.workspaceID && row.StorageScope == p.storageScope && !row.ReadOnlyReview && !row.Archived
}

func (s *State) automationList(ctx context.Context, p *Provider) ([]obj, error) {
	raw, err := p.call(ctx, http.MethodGet, nativeAutomationPath+"?directory="+url.QueryEscape(p.workspace), nil)
	if err != nil {
		return nil, err
	}
	entries := rows(p.unwrap(raw))
	if entries == nil {
		return nil, errors.New("invalid Native automation list")
	}
	out := make([]obj, 0, len(entries))
	for _, row := range entries {
		item := object(row)
		if item["directory"] != p.workspace || !safeAutomationIDRe.MatchString(str(item["id"])) {
			continue
		}
		if owner, ok := item["sessionID"]; ok && !s.hasAutomationSession(p, str(owner)) {
			continue
		}
		target := object(object(item["action"])["to"])
		if id, ok := target["session"]; ok && !s.hasAutomationSession(p, str(id)) {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

func (s *State) confirmAutomationSession(ctx context.Context, p *Provider, id string) bool {
	if !s.hasAutomationSession(p, id) {
		return false
	}
	raw, err := p.call(ctx, http.MethodGet, p.sessionPath(id), nil)
	info := object(p.unwrap(raw))
	return err == nil && info["id"] == id && p.sessionDirectory(info) == p.workspace &&
		object(info["location"])["workspaceID"] == nil && !readOnlyPolicy(info)
}

func (s *State) nativeAutomation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	aid, action := r.PathValue("aid"), r.PathValue("action")
	if aid != "" && !safeAutomationIDRe.MatchString(aid) || action != "" && !slices.Contains([]string{"pause", "resume", "run"}, action) {
		http.Error(w, "올바른 자동화와 작업을 지정하세요.", http.StatusBadRequest)
		return
	}
	var body obj
	if r.Method == http.MethodPatch || r.Method == http.MethodPost && aid == "" {
		if !inputLimit(w, r, &body, 256<<10) {
			return
		}
		if body == nil {
			http.Error(w, "자동화 설정을 입력하세요.", http.StatusBadRequest)
			return
		}
	}
	q := r.URL.Query()
	project, workspace := q.Get("project"), q.Get("workspace")
	if project == "" {
		project = str(body["project"])
	}
	if workspace == "" {
		workspace = str(body["workspace"])
	}
	if body["project"] != nil && body["project"] != project || body["workspace"] != nil && body["workspace"] != workspace {
		http.Error(w, "자동화의 작업 경로가 일치하지 않습니다.", http.StatusBadRequest)
		return
	}
	delete(body, "project")
	delete(body, "workspace")
	list := r.Method == http.MethodGet
	if list {
		if p := s.onlineProvider(r.PathValue("id")); !p.supportsAutomations() {
			writeJSON(w, obj{"supported": false, "reason": "실행 중인 Provider에서 자동화 기능을 확인할 수 없습니다.", "automations": []obj{}})
			return
		}
	}
	p, done := s.mediaProvider(w, r, project, workspace, (*Provider).supportsAutomations, "실행 중인 Provider에서 자동화 기능을 확인할 수 없습니다.")
	if p == nil {
		return
	}
	defer done()
	path := nativeAutomationPath
	var previous obj
	if list || aid != "" {
		items, err := s.automationList(r.Context(), p)
		if err != nil {
			if list && (nativeStatus(err) == http.StatusForbidden || nativeStatus(err) == http.StatusNotFound) {
				writeJSON(w, obj{"supported": false, "reason": "이 작업 경로에서 OpenCode 자동화가 꺼져 있거나 지원되지 않습니다.", "automations": []obj{}})
				return
			}
			nativeError(w, err)
			return
		}
		if list {
			writeJSON(w, obj{"supported": true, "automations": items})
			return
		}
		for _, item := range items {
			if item["id"] == aid {
				previous = item
				break
			}
		}
		if previous == nil {
			http.NotFound(w, r)
			return
		}
		path += "/" + aid
		if action != "" {
			path += "/" + action
		}
	}
	owner := str(previous["sessionID"])
	current := object(previous["action"])
	var payload any
	if body != nil {
		if err := prepareAutomation(body, previous, p.workspace); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if previous == nil {
			owner = str(body["sessionID"])
		}
		if body["action"] != nil {
			current = object(body["action"])
		}
		payload = body
	}
	target := str(object(current["to"])["session"])
	if owner != "" && !s.confirmAutomationSession(r.Context(), p, owner) ||
		target != "" && target != owner && !s.confirmAutomationSession(r.Context(), p, target) {
		http.Error(w, "자동화가 사용할 세션이 이 작업 경로에 속하는지 확인할 수 없습니다.", http.StatusConflict)
		return
	}
	raw, err := p.call(r.Context(), r.Method, path, payload)
	if err != nil {
		nativeError(w, err)
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	updated := object(p.unwrap(raw))
	if !safeAutomationIDRe.MatchString(str(updated["id"])) || aid != "" && updated["id"] != aid ||
		updated["directory"] != p.workspace || str(updated["sessionID"]) != owner {
		http.Error(w, "자동화 변경 결과를 확인하지 못했습니다. 목록을 새로고침하세요.", http.StatusBadGateway)
		return
	}
	writeJSON(w, obj{"data": updated})
}

// Only accept fields of the pinned create / update payload. In particular,
// the client cannot move an existing automation or supply the execution root.
func prepareAutomation(body, previous obj, workspace string) error {
	for field, v := range body {
		switch field {
		case "directory":
			if previous != nil || v != workspace {
				return errors.New("자동화 실행 경로를 변경할 수 없습니다.")
			}
		case "sessionID":
			if previous != nil {
				return errors.New("자동화 소유 세션을 변경할 수 없습니다.")
			}
		case "trigger", "action", "name", "timeout", "state", "expires":
		default:
			return errors.New("지원하지 않는 자동화 속성입니다.")
		}
	}
	if previous == nil {
		if !nativeID(body["sessionID"]) {
			return errors.New("자동화를 소유할 세션을 선택하세요.")
		}
		body["directory"] = workspace
	}
	if name, sent := body["name"]; (previous == nil || sent) && strings.TrimSpace(str(name)) == "" {
		return errors.New("자동화 이름을 입력하세요.")
	}
	if field, sent := body["trigger"]; previous == nil || sent {
		trigger := object(field)
		key := str(trigger["type"])
		if !slices.Contains([]string{"at", "every", "cron"}, key) || strings.TrimSpace(str(trigger[key])) == "" {
			return errors.New("실행 시점이나 주기를 입력하세요.")
		}
	}
	current := object(previous["action"])
	if field, sent := body["action"]; previous == nil || sent {
		current = object(field)
		kind := str(current["type"])
		key := map[string]string{"prompt": "prompt", "code": "code", "shell": "command"}[kind]
		if key == "" || strings.TrimSpace(str(current[key])) == "" {
			return errors.New("작업 종류와 실행 내용을 확인하세요.")
		}
		for k := range current {
			if k == "type" || k == key || kind == "code" && k == "args" {
				continue
			}
			if k == "to" && kind == "prompt" {
				target := object(current["to"])
				if len(target) == 1 && nativeID(target["session"]) {
					continue
				}
			}
			return errors.New("지원하지 않는 자동화 작업 속성입니다.")
		}
	}
	if v, sent := body["timeout"]; sent {
		if !(v == false && previous != nil) && (current["type"] == "prompt" || strings.TrimSpace(str(v)) == "") {
			return errors.New("코드와 셸의 시간 제한은 단위가 있는 문자열로 입력하세요.")
		}
	} else if previous["timeout"] != nil && current["type"] == "prompt" {
		body["timeout"] = false
	}
	return nil
}
