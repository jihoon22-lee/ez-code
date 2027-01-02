package ade

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type importFilter map[string]map[string]bool

type importState struct {
	mu      sync.Mutex
	filters map[string]importFilter
	cursor  cipher.AEAD
}

func unlinkImportWorkspace(tx *sql.Tx, workspaceID string) error {
	if _, err := tx.Exec("DELETE FROM import_sessions WHERE workspace=?", workspaceID); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM import_workspaces WHERE workspace=?", workspaceID)
	return err
}

func (s *State) initImports() error {
	filters := map[string]importFilter{}
	rows, err := s.registry.db.Query(`
SELECT scope.workspace,COALESCE(selection.provider,''),COALESCE(selection.native,'')
FROM import_workspaces scope JOIN workspaces w ON w.id=scope.workspace
LEFT JOIN import_sessions selection ON scope.workspace=selection.workspace`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var scope, provider, native string
		if err = rows.Scan(&scope, &provider, &native); err != nil {
			return err
		}
		if filters[scope] == nil {
			filters[scope] = importFilter{}
		}
		if provider != "" && native != "" {
			filters[scope].allow(provider, native)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	var key [32]byte
	if _, err = rand.Read(key[:]); err != nil {
		return err
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return err
	}
	cursor, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	s.imports = importState{filters: filters, cursor: cursor}
	return nil
}

func (f importFilter) allow(provider, native string) {
	if f[provider] == nil {
		f[provider] = map[string]bool{}
	}
	f[provider][native] = true
}

// Caller holds State.mu. An unrestricted workspace has no imported scope.
func (s *State) importAllows(workspace, provider, native string) bool {
	if p := s.providers[provider]; p != nil {
		provider = p.storedKey(provider)
	}
	scope, restricted := s.imports.filters[workspace]
	return !restricted || scope[provider][native]
}

func (s *State) forgetImports(workspaces ...Workspace) {
	for _, w := range workspaces {
		delete(s.imports.filters, w.ID)
	}
}

func (s *State) allowCreatedSession(workspace, provider, native string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.providers[provider]; p != nil {
		provider = p.storedKey(provider)
	}
	scope, restricted := s.imports.filters[workspace]
	if !restricted || scope[provider][native] {
		return nil
	}
	// Under the state lock so the filter and its stored copy change together;
	// bounded, so a registry that is busy fails this one request instead of
	// holding every other one.
	ctx, cancel := context.WithTimeout(context.Background(), stateLockSQLTimeout)
	defer cancel()
	_, err := s.registry.db.ExecContext(ctx,
		"INSERT OR IGNORE INTO import_sessions(workspace,provider,native) VALUES(?,?,?)",
		workspace, provider, native,
	)
	if err == nil {
		scope.allow(provider, native)
	}
	return err
}

type importCursor struct {
	Provider string
	Epoch    string
	Query    string
	Native   string
}

func (i *importState) sealCursor(cursor importCursor) string {
	secret, _ := json.Marshal(cursor)
	nonce := make([]byte, i.cursor.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(i.cursor.Seal(nonce, nonce, secret, nil))
}

func (i *importState) readCursor(value string, want importCursor) (string, bool) {
	if value == "" {
		return "", true
	}
	if i.cursor == nil || len(value) > 8192 {
		return "", false
	}
	envelope, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(envelope) < i.cursor.NonceSize() {
		return "", false
	}
	nonce := envelope[:i.cursor.NonceSize()]
	decoded, err := i.cursor.Open(nil, nonce, envelope[len(nonce):], nil)
	if err != nil {
		return "", false
	}
	var cursor importCursor
	if json.Unmarshal(decoded, &cursor) != nil || cursor.Provider != want.Provider ||
		cursor.Epoch != want.Epoch || cursor.Query != want.Query || cursor.Native == "" {
		return "", false
	}
	return cursor.Native, true
}

type importSelection struct {
	Native    string `json:"native,omitempty"`
	Directory string `json:"directory"`
}

type importApply struct {
	Provider string            `json:"provider"`
	Epoch    string            `json:"epoch"`
	Items    []importSelection `json:"items"`
	// The answers of a registration (see registration): an import registers
	// the folders it brings in.
	Trust       bool `json:"trust,omitempty"`
	TrustClaude bool `json:"trustClaude,omitempty"`
	ConfirmWide bool `json:"confirmWide,omitempty"`
}

type importSelections struct {
	dirs     []string
	sessions map[string][]obj
	paths    map[string]importLocalPath
}

type importLocalPath struct {
	info   os.FileInfo
	common string
}

func importPathInfo(path string) os.FileInfo {
	if !importDirectory(path) {
		return nil
	}
	// Scoped Native lists use the original directory as an exact key. A
	// canonicalized alias would register a location that cannot see these rows.
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || canonical != path {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return nil
	}
	return info
}

func (p importLocalPath) matches(path string) bool {
	info := importPathInfo(path)
	return info != nil && os.SameFile(p.info, info) && p.common == commonGitDirectory(path)
}

func (s *State) importRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/import", s.importPreview)
	mux.HandleFunc("POST /api/import", s.importSelected)
}

func (s *State) importPreview(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	p, done := s.admit(w, query.Get("provider"))
	if p == nil {
		return
	}
	defer done()
	search := strings.TrimSpace(query.Get("q"))
	if len(search) > 256 {
		http.Error(w, "검색어를 256바이트 이내로 입력하세요.", http.StatusBadRequest)
		return
	}
	cursor := importCursor{Provider: p.ID, Epoch: p.epoch, Query: search}
	native, ok := s.imports.readCursor(query.Get("cursor"), cursor)
	if !ok {
		http.Error(w, "가져오기 목록이 변경되었습니다. 처음부터 조회하세요.", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	items, next, err := p.importPage(ctx, search, native)
	if err != nil {
		http.Error(w, "Provider 세션을 조회할 수 없습니다.", http.StatusBadGateway)
		return
	}
	projects := []importCandidate{}
	if native == "" {
		projects, err = p.importProjects(ctx)
		if err != nil {
			http.Error(w, "Provider 프로젝트를 조회할 수 없습니다.", http.StatusBadGateway)
			return
		}
	}

	s.decorateImportCandidates(p, items, projects)
	result := obj{"epoch": p.epoch, "items": items, "projects": projects}
	if next != "" {
		cursor.Native = next
		result["nextCursor"] = s.imports.sealCursor(cursor)
	}
	writeJSON(w, result)
}

func (s *State) decorateImportCandidates(p *Provider, items, projects []importCandidate) {
	workspaces := map[string]string{}
	s.mu.Lock()
	for _, project := range s.projects {
		for _, workspace := range project.Workspaces {
			workspaces[workspace.Directory] = workspace.ID
		}
	}
	for _, entries := range [][]importCandidate{items, projects} {
		for i := range entries {
			item := &entries[i]
			scope := workspaces[item.Directory]
			if scope != "" {
				item.Registered = item.Native == "" || s.importAllows(scope, p.ID, item.Native)
			}
			item.Updated = s.ownWrites.shown(p.storedKey(p.ID+"~"+item.Native), item.Updated)
		}
	}
	s.mu.Unlock()
	available := map[string]bool{}
	for _, entries := range [][]importCandidate{items, projects} {
		for i := range entries {
			item := &entries[i]
			known, ok := available[item.Directory]
			if !ok {
				known = importPathInfo(item.Directory) != nil
				available[item.Directory] = known
			}
			item.Available = known
		}
	}
}

func (s *State) importSelected(w http.ResponseWriter, r *http.Request) {
	var choice importApply
	if !input(w, r, &choice) {
		return
	}
	if len(choice.Items) == 0 || len(choice.Items) > 50 {
		http.Error(w, "한 번에 1~50개 항목을 선택하세요.", http.StatusBadRequest)
		return
	}
	for _, item := range choice.Items {
		if !importDirectory(item.Directory) || item.Native != "" && !importNativeID(item.Native) {
			http.Error(w, "선택한 세션이나 폴더를 확인하세요.", http.StatusBadRequest)
			return
		}
	}
	if !choice.ConfirmWide {
		for _, item := range choice.Items {
			// Also as the registry will resolve it: a link to the home folder is the home folder.
			resolved, err := filepath.EvalSymlinks(item.Directory)
			if wideProjectDirectory(item.Directory) || err == nil && wideProjectDirectory(resolved) {
				refuseRegistration(w, errWideProjectDirectory)
				return
			}
		}
	}
	p, done := s.admit(w, choice.Provider)
	if p == nil {
		return
	}
	defer done()
	// Only the verification reads may use the answer in this request.
	// applyImport queues refreshes after registration, when unanswered
	// ancestors must still be checked against the updated registry.
	accepted := trusts{choice.Trust, choice.TrustClaude}
	reader := p
	if accepted.about(p) {
		reader = p.trusting()
	}
	if choice.Epoch != p.epoch {
		http.Error(w, "Provider가 다시 시작되었습니다. 가져오기 목록을 새로고침하세요.", http.StatusConflict)
		return
	}
	// An import names its own pair of session and folder, and the session is
	// asked for by its ID. One the Daemon knows to be in a Project without
	// the answer is not asked for under another folder's name.
	for _, item := range choice.Items {
		if item.Native != "" && reader.withholds(s.sessionDirectory(p.ID, item.Native)) {
			nativeError(w, errConfigUntrusted)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	registered := false
	if accepted.about(p) {
		// Native is asked with an answer that is recorded only when the
		// folders are registered: an import that does not register them
		// leaves nothing of them at the Provider, as with folders that left.
		defer func() {
			if !registered {
				s.forgetLeft(ctx)
			}
		}()
	}
	selected, err := reader.verifyImport(ctx, choice.Items)
	if errors.Is(err, errConfigUntrusted) {
		nativeError(w, err)
		return
	}
	if err != nil {
		http.Error(w, "선택한 세션 또는 폴더가 변경되었습니다. 목록을 다시 확인하세요.", http.StatusConflict)
		return
	}
	result, err := s.applyImport(p, selected, accepted)
	if errors.Is(err, errImportPath) {
		http.Error(w, "선택한 작업 경로가 변경되었습니다. 목록을 다시 확인하세요.", http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "선택한 세션과 프로젝트를 저장할 수 없습니다.", http.StatusInternalServerError)
		return
	}
	registered = true
	writeJSON(w, result)
}

// sessionDirectory is the workspace folder of a session the Daemon has a
// row for, or "".
func (s *State) sessionDirectory(provider, native string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, known := s.sessions[provider+"~"+native]
	if !known {
		return ""
	}
	ws, _ := s.projects[row.Project].workspace(row.Workspace)
	return ws.Directory
}

func (p *Provider) verifyImport(ctx context.Context, items []importSelection) (importSelections, error) {
	selected := importSelections{sessions: map[string][]obj{}, paths: map[string]importLocalPath{}}
	var projects map[string]bool
	seen := map[importSelection]bool{}
	for _, item := range items {
		if seen[item] {
			continue
		}
		seen[item] = true
		if _, known := selected.paths[item.Directory]; !known {
			info := importPathInfo(item.Directory)
			if info == nil {
				return selected, errImportPath
			}
			selected.dirs = append(selected.dirs, item.Directory)
			selected.paths[item.Directory] = importLocalPath{info, commonGitDirectory(item.Directory)}
		}
		if item.Native != "" {
			data, err := p.importSession(ctx, item.Native, item.Directory)
			if err != nil {
				return selected, err
			}
			selected.sessions[item.Directory] = append(selected.sessions[item.Directory], data)
			continue
		}
		if projects == nil {
			items, err := p.importProjects(ctx)
			if err != nil {
				return selected, err
			}
			projects = make(map[string]bool, len(items))
			for _, candidate := range items {
				projects[candidate.Directory] = true
			}
		}
		if !projects[item.Directory] {
			return selected, errImportPath
		}
	}
	return selected, nil
}

var errImportPath = errors.New("native import directory changed")

func (s *State) applyImport(p *Provider, selected importSelections, accepted trusts) (obj, error) {
	// Validate directories (which spawns git rev-parse) and execute the SQLite
	// transaction outside State.mu; serialize concurrent imports via imports.mu.
	s.imports.mu.Lock()
	defer s.imports.mu.Unlock()

	for _, dir := range selected.dirs {
		path := selected.paths[dir]
		if !path.matches(dir) {
			return nil, errImportPath
		}
	}

	s.mu.Lock()
	existingRestricted := make(map[string]bool, len(s.imports.filters))
	for wsID := range s.imports.filters {
		existingRestricted[wsID] = true
	}
	s.mu.Unlock()

	tx, err := s.registry.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	owners := map[string]string{}
	filtered := map[string]string{}
	projects := []Project{}
	projectsSeen := map[string]bool{}
	for _, dir := range selected.dirs {
		path := selected.paths[dir]
		workspace, project, created, err := s.registry.registerWorkspaceTx(tx, token()[:24], dir, "", path.common, accepted)
		if err != nil {
			return nil, err
		}
		owners[dir] = project
		if created {
			if _, err = tx.Exec("INSERT INTO import_workspaces(workspace) VALUES(?)", workspace); err != nil {
				return nil, err
			}
		}
		if created || existingRestricted[workspace] {
			filtered[dir] = workspace
			for _, row := range selected.sessions[dir] {
				if _, err = tx.Exec("INSERT OR IGNORE INTO import_sessions(workspace,provider,native) VALUES(?,?,?)",
					workspace, p.storedKey(p.ID), str(row["id"])); err != nil {
					return nil, err
				}
			}
		}
	}
	for _, dir := range selected.dirs {
		project := owners[dir]
		if projectsSeen[project] {
			continue
		}
		projectsSeen[project] = true
		items, err := listProjects(tx, project)
		if err != nil {
			return nil, err
		}
		if len(items) != 1 {
			return nil, errors.New("missing imported project")
		}
		projects = append(projects, items[0])
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}

	// Warm branch cache outside State.mu so projectList() stays lock-free.
	for _, pr := range projects {
		for _, ws := range pr.Workspaces {
			workspaceGitBranch(ws.Directory)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for dir, workspace := range filtered {
		scope := s.imports.filters[workspace]
		if scope == nil {
			scope = importFilter{}
			s.imports.filters[workspace] = scope
		}
		for _, row := range selected.sessions[dir] {
			scope.allow(p.storedKey(p.ID), str(row["id"]))
		}
	}
	for _, project := range projects {
		s.projects[project.ID] = project
	}
	s.projectsChanged()
	s.emit("", "projects", s.projectList())
	sessions := []string{}
	for _, dir := range selected.dirs {
		project := s.projects[owners[dir]]
		for _, ws := range project.Workspaces {
			if ws.Directory != dir {
				continue
			}
			scope := p.inWorkspace(project.ID, ws)
			for _, row := range selected.sessions[dir] {
				native := str(row["id"])
				key := p.ID + "~" + native
				existing := s.sessions[key]
				if existing.Workspace != scope.workspaceID {
					s.markNativeChange(p.ID, scope.workspaceID, native)
					s.saveSession(scope, key, row, str(row["outcome"]), nil)
				}
				sessions = append(sessions, key)
			}
			select {
			case p.refreshRequests <- scope:
			default:
			}
			break
		}
	}
	imported := map[string]bool{}
	for _, key := range sessions {
		imported[key] = true
	}
	s.queueProjectScopeLocked(func(row Session) bool { return imported[row.Key] })
	return obj{"projects": projects, "sessions": sessions}, nil
}
