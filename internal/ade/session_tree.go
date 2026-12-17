package ade

import (
	"bufio"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// sessionTreeRoutes exposes JSONL tree inspection and entry-level branching for
// Pi 1.6.0 (pi-rpc) and OMP 19.1.1 (omp-acp) sessions.
func (s *State) sessionTreeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/sessions/{key}/tree", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		s.mu.Lock()
		row, ok := s.sessions[key]
		var p *Provider
		if ok {
			p = s.providers[row.Provider]
		}
		s.mu.Unlock()
		if !ok || p == nil {
			http.NotFound(w, r)
			return
		}
		if !isAgentProtocol(p.Protocol) {
			writeJSON(w, obj{
				"supported": false,
				"protocol":  p.Protocol,
				"nodes":     []jsonlTreeNode{},
			})
			return
		}
		agentDir := resolveAgentDir(p.Config)
		file := findAgentSessionFile(agentDir, row.Native)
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
		writeJSON(w, obj{
			"supported":    true,
			"protocol":     p.Protocol,
			"activeLeafId": parsed.ActiveLeafID,
			"nodes":        nonNilSlice(parsed.TreeNodes),
		})
	})

	mux.HandleFunc("POST /api/sessions/{key}/branch", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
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

		s.mu.Lock()
		row, ok := s.sessions[key]
		var p *Provider
		var ws Workspace
		var hasWS bool
		if ok {
			p = s.providers[row.Provider]
			ws, hasWS = s.projects[row.Project].workspace(row.Workspace)
		}
		s.mu.Unlock()
		if !ok || p == nil || !hasWS {
			http.NotFound(w, r)
			return
		}
		if !isAgentProtocol(p.Protocol) {
			http.Error(w, "트리 분기는 OMP/Pi 세션에서만 지원합니다.", http.StatusBadRequest)
			return
		}

		agentDir := resolveAgentDir(p.Config)
		srcFile := findAgentSessionFile(agentDir, row.Native)
		if srcFile == "" {
			http.Error(w, "원본 세션 JSONL 파일을 찾을 수 없습니다.", http.StatusNotFound)
			return
		}
		newID, newTitle, err := branchJSONLSession(srcFile, in.EntryID, strings.TrimSpace(in.Title), row.Title)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				http.Error(w, "지정한 분기 노드를 찾을 수 없습니다.", http.StatusNotFound)
				return
			}
			http.Error(w, "세션 분기를 만들지 못했습니다: "+err.Error(), http.StatusInternalServerError)
			return
		}

		now := time.Now().UnixMilli()
		newKey := row.Provider + "~" + newID
		branched := Session{
			Key:          newKey,
			Native:       newID,
			Provider:     row.Provider,
			Project:      row.Project,
			Workspace:    ws.ID,
			Title:        newTitle,
			Agent:        row.Agent,
			Model:        row.Model,
			Status:       "idle",
			Updated:      now,
			ParentNative: row.Native,
		}
		s.mu.Lock()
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
func branchJSONLSession(srcFile, targetEntryID, customTitle, fallbackTitle string) (string, string, error) {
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
	if _, ok := rawByID[targetEntryID]; !ok {
		return "", "", os.ErrNotExist
	}

	// Collect ancestor chain from targetEntryID back to root, then reverse.
	var chain []string
	visited := map[string]bool{}
	cur := targetEntryID
	for cur != "" && !visited[cur] {
		visited[cur] = true
		line, ok := rawByID[cur]
		if !ok {
			break
		}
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
