package ade

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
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
	if !p.manageSessions || len(opt.References) > 8 || (opt.Delivery != "" && opt.Delivery != "steer") {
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
			file, err := nativeFileReference(p.workspace, ref.Value)
			if err != nil {
				return nil, "", errNativeInput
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

// Snapshot bounded regular files through the Workspace reader before Native
// dispatch. A path reopened later by Native could refer to a different file.
func nativeFileReference(directory, path string) (obj, error) {
	if !validReviewPath(path) {
		return nil, errNativeInput
	}
	root, err := openWorkspaceRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := openWorkspaceFile(root, path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256<<10 {
		return nil, errNativeInput
	}
	data, err := io.ReadAll(io.LimitReader(file, (256<<10)+1))
	if err != nil || len(data) > 256<<10 || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return nil, errNativeInput
	}
	uri := url.URL{Scheme: "file", Path: filepath.Join(directory, path)}
	return obj{"name": path, "uri": "data:text/plain;base64," + base64.StdEncoding.EncodeToString(data), "source": obj{"type": "uri", "uri": uri.String()}}, nil
}
