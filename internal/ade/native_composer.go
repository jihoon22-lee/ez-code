package ade

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
)

type nativeReference struct {
	Kind      string `json:"kind"`
	Value     string `json:"value"`
	Workspace string `json:"workspace"`
}

type nativePromptOptions struct {
	Delivery   string            `json:"delivery,omitempty"`
	References []nativeReference `json:"references,omitempty"`
	// Grants name the approvals of references from another Project
	// (boundary_transfers.go).
	Grants []string `json:"grants,omitempty"`
	// Consent is the answer to the one approval in Grants, given with the
	// message: sendOnce or sendRemember. Only the prompt route reads it, which
	// has the user's own messages.
	Consent string `json:"consent,omitempty"`
	// Typed says that the user wrote the command of this message in the input
	// or picked it there. Without it Claude Code's adapter asks before it runs
	// the command: the button of a card that an agent drew can send one, and
	// the page of an earlier release does not say.
	Typed bool `json:"typed,omitempty"`
}

type nativeChoice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type workspaceChoices map[string][]nativeChoice

func (p *Provider) workspaceChoices(ctx context.Context) (workspaceChoices, error) {
	out := workspaceChoices{}
	for _, kind := range []string{"agent", "command", "skill"} {
		resp, err := p.call(ctx, "GET", "/api/"+kind+"?"+url.Values{"location[directory]": {p.workspace}}.Encode(), nil)
		if err != nil {
			return nil, err
		}
		// The adapter of an agent CLI answers for the folder it is asked about.
		if !isAgentProtocol(p.Protocol) && str(object(object(resp)["location"])["directory"]) != p.workspace {
			return nil, errors.New("Native catalog location changed")
		}
		list, ok := p.unwrap(resp).([]any)
		if !ok {
			return nil, errors.New("invalid Native catalog")
		}
		out[kind] = []nativeChoice{}
		for _, raw := range list {
			item := object(raw)
			id, name := str(item["id"]), str(item["name"])
			if kind == "command" {
				id = name
			}
			if item["hidden"] == true || id == "" || len(id) > 240 {
				continue
			}
			if name == "" {
				name = id
			}
			out[kind] = append(out[kind], nativeChoice{id, boundedInsight(name)})
		}
	}
	return out, nil
}

func (s *State) nativeComposerCatalog(w http.ResponseWriter, r *http.Request) {
	scope, p, _, _, online := s.requestHistory(w, r)
	if p == nil {
		return
	}
	if !online || !p.manageSessions {
		http.Error(w, "Native 입력을 사용할 수 없습니다.", http.StatusConflict)
		return
	}
	scoped := p.inWorkspace(scope.Project, Workspace{ID: scope.Workspace, Directory: scope.Directory})
	catalog, err := scoped.workspaceChoices(r.Context())
	if err != nil {
		nativeError(w, err)
		return
	}
	if !s.historyCurrent(scope, p) {
		http.Error(w, "세션 연결이 변경됐습니다.", http.StatusConflict)
		return
	}
	writeJSON(w, catalog)
}

var errNativeInput = errors.New("현재 작업 경로의 Native 명령·참조와 전달 방식을 확인하세요.")

func (p *Provider) nativeInput(ctx context.Context, opt nativePromptOptions) (obj, string, error) {
	body := obj{}
	if opt.Delivery == "" && len(opt.References) == 0 {
		return body, "", nil
	}
	if !p.manageSessions || len(opt.References) > referenceLimit || (opt.Delivery != "" && opt.Delivery != "steer") {
		return nil, "", errNativeInput
	}
	if opt.Delivery != "" {
		body["delivery"] = opt.Delivery
	}
	var catalog workspaceChoices
	command := ""
	for _, ref := range opt.References {
		if ref.Value == "" || ref.Workspace != p.workspaceID {
			return nil, "", errNativeInput
		}
		if ref.Kind == "file" {
			file, err := nativeFileReference(p.workspace, ref.Value, "")
			if err != nil {
				return nil, "", err
			}
			body["files"] = append(rows(body["files"]), file)
			continue
		}
		if catalog == nil {
			var err error
			catalog, err = p.workspaceChoices(ctx)
			if err != nil {
				return nil, "", err
			}
		}
		if !slices.ContainsFunc(catalog[ref.Kind], func(item nativeChoice) bool { return item.ID == ref.Value }) {
			return nil, "", errNativeInput
		}
		switch ref.Kind {
		case "command":
			if command != "" {
				return nil, "", errNativeInput
			}
			command = ref.Value
			if opt.Typed && p.Protocol == protocolClaude {
				body["typed"] = true // no other agent is asked about
			}
		case "skill":
			body["skills"] = append(rows(body["skills"]), obj{"id": ref.Value})
		case "agent":
			body["agents"] = append(rows(body["agents"]), obj{"name": ref.Value})
		default:
			return nil, "", errNativeInput
		}
	}
	return body, command, nil
}
