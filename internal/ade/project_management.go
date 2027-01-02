package ade

import (
	"bytes"
	"cmp"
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
	"unicode"

	"ez-code/internal/githubhost"
)

// migrateProjectSettings adds the project settings columns and numbers the
// existing projects in the order they used to be listed.
func migrateProjectSettings(tx *sql.Tx) error {
	if _, err := tx.Exec(registryProjectSettingsColumns); err != nil {
		return err
	}
	_, err := tx.Exec(`
WITH old_order AS (SELECT id, ROW_NUMBER() OVER (ORDER BY name,directory,id)-1 AS position FROM projects)
UPDATE projects SET sort_order=(SELECT position FROM old_order WHERE old_order.id=projects.id);
`)
	return err
}

func compareProjects(a, b Project) int {
	if a.Favorite != b.Favorite {
		if a.Favorite {
			return -1
		}
		return 1
	}
	if n := cmp.Compare(a.Order, b.Order); n != 0 {
		return n
	}
	if n := strings.Compare(a.Name, b.Name); n != 0 {
		return n
	}
	if n := strings.Compare(a.Directory, b.Directory); n != 0 {
		return n
	}
	return strings.Compare(a.ID, b.ID)
}

func getProject(db projectReader, id string) (Project, error) {
	if id == "" {
		return Project{}, sql.ErrNoRows
	}
	projects, err := listProjects(db, id)
	if err != nil {
		return Project{}, err
	}
	if len(projects) != 1 {
		return Project{}, sql.ErrNoRows
	}
	return projects[0], nil
}

func commitProject(tx *sql.Tx, id string) (Project, error) {
	project, err := getProject(tx, id)
	if err != nil {
		return Project{}, err
	}
	if err = tx.Commit(); err != nil {
		return Project{}, err
	}
	return project, nil
}

// A re-read under State.mu prevents concurrent registrations from publishing
// an older workspace list after a newer transaction committed.
func (s *State) updatedProject(id string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Bounded for the same reason as every statement run under this lock.
	ctx, cancel := context.WithTimeout(context.Background(), stateLockSQLTimeout)
	defer cancel()
	project, err := getProject(boundedReader{s.registry.db, ctx}, id)
	if err != nil {
		return Project{}, err
	}
	before := s.projects[id]
	s.projects[id] = project
	s.projectsChanged()
	if before.Auto != project.Auto {
		s.askAgainLocked(id)
	}
	s.emit("", "projects", s.projectList())
	if before.GitHubLogin != project.GitHubLogin || before.GitHubLoginHost != project.GitHubLoginHost {
		for _, ws := range project.Workspaces {
			s.emit("", "workspace-changed", obj{"workspace": ws.ID, "kinds": []string{"github"}})
		}
		s.pulls.look()
	}
	return project, nil
}

type projectEdit[T any] struct {
	value T
	set   bool
}

func (edit *projectEdit[T]) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return errors.New("project setting cannot be null")
	}
	if err := json.Unmarshal(raw, &edit.value); err != nil {
		return err
	}
	edit.set = true
	return nil
}

// Expected contains only the fields a settings form depends on. Other
// clients (e.g. the favorite shortcut) send independent, single-field edits.
type projectExpected struct {
	Name            projectEdit[string]
	Favorite        projectEdit[bool]
	DefaultProvider projectEdit[string]
	DefaultModel    projectEdit[string]
	DefaultAgent    projectEdit[string]
}

func (e *projectExpected) matches(p Project) bool {
	return e == nil || (settingMatches(e.Name, p.Name) &&
		settingMatches(e.Favorite, p.Favorite) &&
		settingMatches(e.DefaultProvider, p.DefaultProvider) &&
		settingMatches(e.DefaultModel, p.DefaultModel) &&
		settingMatches(e.DefaultAgent, p.DefaultAgent))
}

func settingMatches[T comparable](edit projectEdit[T], value T) bool {
	return !edit.set || edit.value == value
}

var errProjectSettingsChanged = errors.New("저장된 프로젝트 설정이 바뀌었습니다. 변경한 값을 확인하세요.")

type projectPatch struct {
	Expected        *projectExpected
	Name            projectEdit[string]
	Favorite        projectEdit[bool]
	Order           projectEdit[int]
	DefaultProvider projectEdit[string]
	DefaultModel    projectEdit[string]
	DefaultAgent    projectEdit[string]
	// ConfigTrusted can only be set to true (see applyProjectPatch).
	ConfigTrusted projectEdit[bool]
	GitHubLogin   projectEdit[bool]
	GitHubHost    projectEdit[string]
	// ConfigTrustClaude too. Only a question that names what Claude Code runs
	// may set it.
	ConfigTrustClaude projectEdit[bool]
	// Auto is turned on by the answer to a question that says what that allows,
	// and AutoUnknown is one more box in that question (project_auto.go).
	Auto        projectEdit[bool]
	AutoUnknown projectEdit[bool]
	// GitHooks too is the answer to a question that says what runs then.
	GitHooks projectEdit[bool]
}

func applyProjectPatch(project *Project, patch projectPatch, catalogs map[string]nativeCatalog) error {
	if patch.Name.set {
		name := strings.TrimSpace(patch.Name.value)
		if name == "" || len(name) > 240 || strings.IndexFunc(name, unicode.IsControl) != -1 {
			return errors.New("프로젝트 이름을 확인하세요.")
		}
		project.Name = name
	}
	if patch.Favorite.set {
		project.Favorite = patch.Favorite.value
	}
	if patch.Order.set {
		if patch.Order.value < 0 || patch.Order.value > 1<<31-1 {
			return errors.New("프로젝트 정렬 값을 확인하세요.")
		}
		project.Order = patch.Order.value
	}
	if patch.DefaultProvider.set {
		provider := patch.DefaultProvider.value
		if _, known := catalogs[provider]; provider != "" && !known {
			return errors.New("등록된 Provider를 선택하세요.")
		}
		if provider != project.DefaultProvider {
			project.DefaultProvider, project.DefaultModel, project.DefaultAgent = provider, "", ""
		}
	}
	if patch.ConfigTrusted.set {
		// Withdrawal needs the dedicated idle and location checks. A
		// general settings edit must never take away a running job's stop.
		if !patch.ConfigTrusted.value && project.ConfigTrusted {
			return errors.New("프로젝트 설정의 신뢰 철회에서 실행 상태를 확인한 뒤 거둘 수 있습니다.")
		}
		project.ConfigTrusted = patch.ConfigTrusted.value
	}
	if patch.GitHubHost.set && !patch.GitHubLogin.value {
		return errors.New("GitHub 로그인 사용을 함께 선택하세요.")
	}
	if patch.GitHubLogin.set {
		host, err := githubhost.Selected(patch.GitHubHost.value)
		if err != nil {
			return err
		}
		project.GitHubLogin, project.GitHubLoginHost = patch.GitHubLogin.value, ""
		if host != githubhost.Public {
			project.GitHubLoginHost = host
		}
	}
	if patch.ConfigTrustClaude.set {
		if !patch.ConfigTrustClaude.value && project.ConfigTrustClaude {
			return errors.New("프로젝트 설정의 신뢰 철회에서 실행 상태를 확인한 뒤 거둘 수 있습니다.")
		}
		project.ConfigTrustClaude = patch.ConfigTrustClaude.value
	}
	if patch.AutoUnknown.set && !(patch.AutoUnknown.value && patch.Auto.value) {
		return errors.New("알 수 없는 폴더의 명령은 ‘묻지 않고 진행’을 켤 때만 함께 허락할 수 있습니다.")
	}
	if patch.Auto.set {
		project.Auto = patch.Auto.value
	}
	if patch.GitHooks.set {
		project.GitHooks = patch.GitHooks.value
	}
	catalog := catalogs[project.DefaultProvider]
	if patch.DefaultModel.set {
		model := patch.DefaultModel.value
		if model != "" && model != project.DefaultModel && !slices.Contains(catalog.models, model) {
			return errors.New("Provider에서 사용할 수 있는 모델을 선택하세요.")
		}
		project.DefaultModel = model
	}
	if patch.DefaultAgent.set {
		agent := patch.DefaultAgent.value
		if agent != "" && agent != project.DefaultAgent && !slices.Contains(catalog.agents, agent) {
			return errors.New("Provider에서 사용할 수 있는 모드를 선택하세요.")
		}
		project.DefaultAgent = agent
	}
	return nil
}

func (r *projectRegistry) updateProject(id string, patch projectPatch, catalogs map[string]nativeCatalog) (Project, error) {
	tx, err := r.db.Begin()
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()
	project, err := getProject(tx, id)
	if err != nil {
		return Project{}, err
	}
	if !patch.Expected.matches(project) {
		return project, errProjectSettingsChanged
	}
	if err = applyProjectPatch(&project, patch, catalogs); err != nil {
		return Project{}, err
	}
	if project.GitHubLoginHost != "" {
		var found int
		if err := tx.QueryRow("SELECT 1 FROM github_hosts WHERE host=?", project.GitHubLoginHost).Scan(&found); err != nil {
			return Project{}, errGitHubUnregistered
		}
	}
	_, err = tx.Exec(`UPDATE projects SET name=?,favorite=?,sort_order=?,default_provider=?,default_model=?,default_agent=?,config_trusted=?,github_login=?,github_login_host=?,auto=?,git_hooks=? WHERE id=?`,
		project.Name, project.Favorite, project.Order, project.DefaultProvider, project.DefaultModel, project.DefaultAgent, project.ConfigTrusted, project.GitHubLogin && project.GitHubLoginHost == "", project.GitHubLoginHost, project.Auto, project.GitHooks, id)
	if err != nil {
		return Project{}, err
	}
	if err = (trusts{patch.ConfigTrusted.value, patch.ConfigTrustClaude.value}).record(tx, id); err != nil {
		return Project{}, err
	}
	if patch.AutoUnknown.set {
		if err = saveAccess(context.Background(), tx, time.Now().UnixMilli(), id, accessUnknown, ""); err != nil {
			return Project{}, err
		}
	}
	return commitProject(tx, id)
}

// createProjectDirectory makes a new folder and registers it. What the user
// accepts is asked here as well: the folder is empty, but the agents also read
// the settings of the folders above it, and those may be a checkout nobody
// looked at.
func (r *projectRegistry) createProjectDirectory(path string, accepted trusts) (Project, error) {
	if !filepath.IsAbs(path) {
		return Project{}, errors.New("새 폴더의 절대 경로를 입력하세요.")
	}
	path = filepath.Clean(path)
	if path == "/" {
		return Project{}, errors.New("새 프로젝트 폴더를 선택하세요.")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return Project{}, errors.New("새 폴더를 만들 상위 폴더를 찾을 수 없습니다.")
	}
	path = filepath.Join(parent, filepath.Base(path))
	tx, err := r.db.Begin()
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()
	var exists bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM workspaces WHERE directory=?)", path).Scan(&exists); err != nil {
		return Project{}, err
	}
	if exists {
		return Project{}, errors.New("이미 등록된 작업 경로입니다.")
	}
	// The user's own folder: their umask decides who else may enter it.
	if err = os.Mkdir(path, 0777); err != nil {
		return Project{}, errors.New("새 폴더를 만들 수 없습니다. 상위 폴더 및 기존 경로를 확인하세요.")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return Project{}, errors.New("새 폴더를 찾을 수 없습니다.")
	}
	committed := false
	defer func() {
		if !committed {
			// Only remove our own still-empty directory on failure.
			if current, err := os.Lstat(path); err == nil && os.SameFile(info, current) {
				_ = os.Remove(path)
			}
		}
	}()
	id := token()[:24]
	_, owner, _, err := r.registerWorkspaceTx(tx, id, path, "", "", accepted)
	if err != nil {
		return Project{}, err
	}
	project, err := commitProject(tx, owner)
	committed = err == nil
	return project, err
}

var errSeparateWorkspace = errors.New("같은 Git 저장소의 Worktree가 아닙니다. 별도 프로젝트로 등록할 수 있습니다.")

func (r *projectRegistry) attachWorkspace(id, path string, confirmWide bool) (Project, error) {
	path, err := registeredProjectDirectory(path)
	if err != nil {
		return Project{}, err
	}
	if !confirmWide && wideProjectDirectory(path) {
		return Project{}, errWideProjectDirectory
	}
	common := commonGitDirectory(path)
	if common == "" {
		return Project{}, errSeparateWorkspace
	}
	tx, err := r.db.Begin()
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()
	project, err := getProject(tx, id)
	if err != nil {
		return Project{}, err
	}
	var matching []Workspace
	for _, workspace := range project.Workspaces {
		if commonGitDirectory(workspace.Directory) == common {
			matching = append(matching, workspace)
		}
	}
	if len(matching) == 0 {
		return Project{}, errSeparateWorkspace
	}
	var otherProject bool
	err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM workspaces WHERE git_common=? AND project<>?)", common, id).Scan(&otherProject)
	if err != nil {
		return Project{}, err
	}
	if otherProject {
		return Project{}, errors.New("다른 프로젝트에 등록된 Git 저장소입니다.")
	}
	for _, workspace := range matching {
		// A local folder may have become a Git repository after registration.
		if _, err = tx.Exec("UPDATE workspaces SET git_common=? WHERE id=?", common, workspace.ID); err != nil {
			return Project{}, err
		}
	}
	// A worktree of the Project's repository follows the Project's trust.
	_, owner, _, err := r.registerWorkspaceTx(tx, token()[:24], path, "", common, trusts{})
	if err != nil {
		return Project{}, err
	}
	if owner != id {
		return Project{}, errors.New("다른 프로젝트에 등록된 작업 경로입니다.")
	}
	if project, err = commitProject(tx, id); err == nil {
		// As register does. The list of Projects reads no files, and would
		// show the Workspace without its branch until it is asked again.
		workspaceGitBranch(path)
	}
	return project, err
}

// detachWorkspace takes one Workspace out of a Project, and with it what also
// deletes of it.
func (r *projectRegistry) detachWorkspace(id, workspaceID string, also ...func(tx *sql.Tx, project, workspace string) error) (Project, error) {
	tx, err := r.db.Begin()
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()
	project, err := getProject(tx, id)
	if err != nil {
		return Project{}, err
	}
	i := slices.IndexFunc(project.Workspaces, func(w Workspace) bool { return w.ID == workspaceID })
	if i < 0 {
		return Project{}, sql.ErrNoRows
	}
	if len(project.Workspaces) == 1 {
		return Project{}, errors.New("마지막 작업 경로는 프로젝트 등록 해제로 처리하세요.")
	}
	workspace := project.Workspaces[i]
	if workspace.Directory == project.Directory {
		next := project.Workspaces[1].Directory
		if _, err = tx.Exec("UPDATE projects SET directory=? WHERE id=?", next, id); err != nil {
			return Project{}, err
		}
	}
	if err = unlinkImportWorkspace(tx, workspaceID); err != nil {
		return Project{}, err
	}
	// As unlink does for a whole Project: the rows of a Workspace that is no
	// longer registered are reached by no route, and the folder attached
	// again gets a new ID. The managed_worktrees row stays; a reclaim detaches
	// its worktree and then records the row as archived.
	if _, err = tx.Exec("DELETE FROM generated_surfaces WHERE project=? AND workspace=?", id, workspaceID); err != nil {
		return Project{}, err
	}
	if _, err = tx.Exec("DELETE FROM session_plans WHERE project=? AND workspace=?", id, workspaceID); err != nil {
		return Project{}, err
	}
	// The Workspace's panel goes with it; the Project's stays, whichever
	// Workspace's session wrote it.
	if _, err = tx.Exec("DELETE FROM scoped_surfaces WHERE project=? AND scope='workspace' AND workspace=?", id, workspaceID); err != nil {
		return Project{}, err
	}
	if _, err = tx.Exec("DELETE FROM project_boundary_grants WHERE target=? AND workspace=?", id, workspaceID); err != nil {
		return Project{}, err
	}
	for _, drop := range also {
		if err = drop(tx, id, workspaceID); err != nil {
			return Project{}, err
		}
	}
	if _, err = tx.Exec("DELETE FROM workspaces WHERE project=? AND id=?", id, workspaceID); err != nil {
		return Project{}, err
	}
	return commitProject(tx, id)
}

func (s *State) projectManagementRoutes(mux *http.ServeMux) {
	mux.HandleFunc("DELETE /api/projects/{project}/config-trust/{kind}", s.withdrawConfigTrust)
	mux.HandleFunc("GET /api/boundary/removal-impact", s.boundaryRemovalImpact)
	writeProject := func(w http.ResponseWriter, project Project, err error) {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "등록된 프로젝트를 찾을 수 없습니다.", http.StatusNotFound)
			return
		}
		if err != nil {
			refuseRegistration(w, err)
			return
		}
		project, err = s.updatedProject(project.ID)
		if err != nil {
			http.Error(w, "등록 목록을 조회하지 못했습니다.", http.StatusInternalServerError)
			return
		}
		writeJSON(w, project)
	}
	mux.HandleFunc("PATCH /api/projects/{project}", func(w http.ResponseWriter, r *http.Request) {
		var patch *projectPatch
		if !input(w, r, &patch) {
			return
		}
		if patch == nil {
			http.Error(w, "프로젝트 설정을 확인하세요.", http.StatusBadRequest)
			return
		}
		id := r.PathValue("project")
		lock := s.projectLock(id)
		if lock == nil {
			http.NotFound(w, r)
			return
		}
		lock.Lock()
		defer lock.Unlock()
		s.mu.Lock()
		catalogs := make(map[string]nativeCatalog, len(s.providers))
		for id, p := range s.providers {
			catalogs[id] = p.choices()
		}
		s.mu.Unlock()
		project, err := s.registry.updateProject(id, *patch, catalogs)
		if errors.Is(err, errProjectSettingsChanged) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			writeJSON(w, obj{"message": err.Error(), "project": project})
			return
		}
		if err == nil && patch.AutoUnknown.set {
			s.keepAccess(id, accessUnknown, time.Now().UnixMilli(), "")
		}
		writeProject(w, project, err)
	})
	mux.HandleFunc("POST /api/projects/new", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Directory          string
			Trust, TrustClaude bool
		}
		if !input(w, r, &request) {
			return
		}
		project, err := s.registry.createProjectDirectory(request.Directory, trusts{request.Trust, request.TrustClaude})
		writeProject(w, project, err)
	})
	mux.HandleFunc("POST /api/projects/{project}/workspaces", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Directory   string
			ConfirmWide bool
		}
		if !input(w, r, &request) {
			return
		}
		id := r.PathValue("project")
		lock := s.projectLock(id)
		if lock == nil {
			http.NotFound(w, r)
			return
		}
		lock.Lock()
		defer lock.Unlock()
		project, err := s.registry.attachWorkspace(id, request.Directory, request.ConfirmWide)
		writeProject(w, project, err)
	})
}
