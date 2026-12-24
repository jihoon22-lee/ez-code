package ade

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// OMP can give ACP a different session ID from the public one. Resolve the
// mapping only for this store and workspace, including while OMP is stopped.
func (s *State) treeFile(ctx context.Context, p *Provider, scope historyContext) (file, native string, err error) {
	native = scope.Session
	if p.Protocol == protocolOMPACP && s.registry != nil {
		var id, directory string
		err := s.registry.db.QueryRowContext(ctx, "SELECT native,directory FROM agent_session_settings WHERE session=?", p.storedKey(scope.Key)).Scan(&id, &directory)
		if err == nil {
			var ok bool
			native, ok = strings.CutPrefix(id, p.storedKey(p.ID+"~"))
			if !ok || !historyMessageID(native) || resolveExistingPath(directory) != resolveExistingPath(scope.Directory) {
				return "", "", errors.New("different tree owner")
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return "", "", err
		}
	}
	file = findAgentSessionFile(sessionStorage(p.Config), native)
	if file != "" {
		info, err := os.Lstat(file)
		if err != nil || !info.Mode().IsRegular() {
			return "", "", errors.New("invalid tree file")
		}
		// A matching filename alone cannot identify a session.
		id, cwd, err := agentHeader(file)
		if err != nil || !treeOwner(id, cwd, native, scope.Directory) {
			return "", "", errors.New("different tree owner")
		}
	}
	return file, native, nil
}

func treeOwner(id, cwd, native, directory string) bool {
	return id == native && cwd != "" && directory != "" && resolveExistingPath(cwd) == resolveExistingPath(directory)
}

func (s *State) sessionTreeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/sessions/{key}/tree", func(w http.ResponseWriter, r *http.Request) {
		scope, p, _, _, _ := s.requestHistory(w, r)
		if p == nil {
			return
		}
		if !keepsSessionFiles(p.Protocol) {
			writeJSON(w, obj{
				"supported": false,
				"protocol":  p.Protocol,
				"nodes":     []jsonlTreeNode{},
			})
			return
		}
		file, native, err := s.treeFile(r.Context(), p, scope)
		if err != nil {
			http.Error(w, "세션 트리의 저장 위치를 확인할 수 없습니다.", http.StatusConflict)
			return
		}
		if file == "" {
			writeJSON(w, obj{
				"supported":    true,
				"protocol":     p.Protocol,
				"activeLeafId": "",
				"nodes":        []jsonlTreeNode{},
			})
			return
		}
		parsed, err := parseJSONLFile(file)
		if err != nil {
			http.Error(w, "세션 트리를 읽을 수 없습니다.", http.StatusInternalServerError)
			return
		}
		if !treeOwner(parsed.Summary.ID, parsed.Summary.CWD, native, scope.Directory) || !s.historyCurrent(scope, p) {
			http.Error(w, "세션 연결이 변경됐습니다.", http.StatusConflict)
			return
		}
		writeJSON(w, obj{
			"supported":    true,
			"protocol":     p.Protocol,
			"activeLeafId": parsed.ActiveLeafID,
			"nodes":        nonNilSlice(parsed.TreeNodes),
		})
	})

	mux.HandleFunc("POST /api/sessions/{key}/branch", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			EntryID string `json:"entryId"`
			Title   string `json:"title"`
		}
		if !input(w, r, &in) {
			return
		}
		in.EntryID = strings.TrimSpace(in.EntryID)
		if in.EntryID == "" {
			http.Error(w, "분기할 entryId를 지정하세요.", http.StatusBadRequest)
			return
		}

		scope, p, _, _, _ := s.requestHistory(w, r)
		if p == nil {
			return
		}
		lock := s.projectLock(scope.Project)
		if lock == nil {
			http.NotFound(w, r)
			return
		}
		lock.Lock()
		defer lock.Unlock()
		// Branching copies a local file and can work offline. Keep the
		// configured store fixed until the new row has been registered.
		if c := s.control(p.ID); c != nil {
			if !c.admission.TryRLock() {
				http.Error(w, "Provider 상태가 변경 중입니다.", http.StatusConflict)
				return
			}
			defer c.admission.RUnlock()
		}
		if !s.historyCurrent(scope, p) {
			http.Error(w, "세션 연결이 변경됐습니다.", http.StatusConflict)
			return
		}
		s.mu.Lock()
		row := s.sessions[scope.Key]
		s.mu.Unlock()
		if row.ReadOnlyReview {
			http.Error(w, "읽기 전용 리뷰를 일반 세션으로 분기할 수 없습니다.", http.StatusConflict)
			return
		}
		if !keepsSessionFiles(p.Protocol) {
			http.Error(w, "트리 분기는 OMP/Pi 세션에서만 지원합니다.", http.StatusBadRequest)
			return
		}

		srcFile, native, err := s.treeFile(r.Context(), p, scope)
		if err != nil {
			http.Error(w, "세션 트리의 저장 위치를 확인할 수 없습니다.", http.StatusConflict)
			return
		}
		if srcFile == "" {
			http.Error(w, "원본 세션 JSONL 파일을 찾을 수 없습니다.", http.StatusNotFound)
			return
		}
		newID, newTitle, err := branchJSONLSession(srcFile, native, scope.Directory, in.EntryID, strings.TrimSpace(in.Title), row.Title)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				http.Error(w, "지정한 분기 노드를 찾을 수 없습니다.", http.StatusNotFound)
				return
			}
			http.Error(w, "세션 분기를 만들지 못했습니다: "+err.Error(), http.StatusInternalServerError)
			return
		}

		if err := s.allowCreatedSession(scope.Workspace, p.ID, newID); err != nil {
			http.Error(w, "분기한 세션을 등록하지 못했습니다. 가져오기에서 세션을 선택하세요.", http.StatusInternalServerError)
			return
		}
		now := time.Now().UnixMilli()
		newKey := row.Provider + "~" + newID
		branched := Session{
			Key:            newKey,
			Native:         newID,
			Provider:       row.Provider,
			Project:        row.Project,
			Workspace:      scope.Workspace,
			StorageScope:   scope.StorageScope,
			storageProfile: p.storageKey(),
			Title:          newTitle,
			Agent:          row.Agent,
			Model:          row.Model,
			Status:         "idle",
			Updated:        now,
			ParentNative:   row.Native,
		}
		s.mu.Lock()
		s.markNativeChange(p.ID, scope.Workspace, newID)
		s.sessions[newKey] = branched
		s.emit("", "session", branched)
		s.mu.Unlock()

		writeJSON(w, obj{
			"key":    newKey,
			"native": newID,
			"title":  newTitle,
		})
	})
}

// branchJSONLSession creates a new Pi/OMP v3 JSONL session file containing the
// session header (referencing parentSession) plus the exact ancestor chain from
// root down to targetEntryID, preserving the original session untouched.
func branchJSONLSession(srcFile, native, directory, targetEntryID, customTitle, fallbackTitle string) (string, string, error) {
	f, err := os.Open(srcFile)
	if err != nil {
		return "", "", err
	}
	defer f.Close()

	var (
		headerObj obj
		rawByID   = map[string]string{}
		parentOf  = map[string]string{}
		hasTitle  bool
	)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var m obj
		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		switch str(m["type"]) {
		case "title":
			hasTitle = true
		case "session":
			if headerObj != nil || !treeOwner(str(m["id"]), str(m["cwd"]), native, directory) {
				return "", "", errors.New("different branch owner")
			}
			headerObj = m
		default:
			if id := str(m["id"]); id != "" {
				rawByID[id] = line
				parentOf[id] = str(m["parentId"])
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", "", err
	}
	if headerObj == nil {
		return "", "", errors.New("missing branch owner")
	}
	if _, ok := rawByID[targetEntryID]; !ok {
		return "", "", os.ErrNotExist
	}

	// Collect ancestor chain from targetEntryID back to root, then reverse.
	var chain []string
	visited := map[string]bool{}
	cur := targetEntryID
	for cur != "" {
		line, ok := rawByID[cur]
		if !ok || visited[cur] {
			return "", "", errors.New("incomplete branch")
		}
		visited[cur] = true
		chain = append(chain, line)
		cur = parentOf[cur]
	}
	slices.Reverse(chain)

	now := time.Now().UTC()
	newID := "br-" + token()[:16]
	title := customTitle
	if title == "" {
		base := fallbackTitle
		if base == "" {
			base = "세션"
		}
		title = base + " (분기)"
	}

	var outLines []string
	if hasTitle {
		tLine, _ := json.Marshal(obj{
			"type":      "title",
			"v":         1,
			"title":     title,
			"updatedAt": now.Format(time.RFC3339Nano),
		})
		outLines = append(outLines, string(tLine))
	}
	newHeader := obj{
		"type":          "session",
		"version":       3,
		"id":            newID,
		"timestamp":     now.Format(time.RFC3339Nano),
		"cwd":           str(headerObj["cwd"]),
		"parentSession": srcFile,
	}
	hBytes, _ := json.Marshal(newHeader)
	outLines = append(outLines, string(hBytes))
	outLines = append(outLines, chain...)
	if !hasTitle {
		infoBytes, _ := json.Marshal(obj{
			"type":      "session_info",
			"id":        "info-" + token()[:8],
			"parentId":  targetEntryID,
			"timestamp": now.Format(time.RFC3339Nano),
			"name":      title,
		})
		outLines = append(outLines, string(infoBytes))
	}

	tsPrefix := now.Format("2006-01-02T15-04-05-000Z")
	dstFile := filepath.Join(filepath.Dir(srcFile), tsPrefix+"_"+newID+".jsonl")
	content := strings.Join(outLines, "\n") + "\n"
	if err := writeDurable(dstFile, []byte(content)); err != nil {
		return "", "", err
	}
	return newID, title, nil
}
