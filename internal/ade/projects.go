package ade

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"ez-code/internal/githubhost"

	_ "github.com/mattn/go-sqlite3"
)

type Workspace struct {
	Host            string `json:"host"`
	ID              string `json:"id"`
	Directory       string `json:"directory"`
	Branch          string `json:"branch,omitempty"`
	PreviousProject string `json:"previousProject,omitempty"`
}
type Project struct {
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	Directory       string      `json:"directory"`
	Repository      string      `json:"repository,omitempty"`
	DefaultProvider string      `json:"defaultProvider,omitempty"`
	DefaultModel    string      `json:"defaultModel,omitempty"`
	DefaultAgent    string      `json:"defaultAgent,omitempty"`
	Workspaces      []Workspace `json:"workspaces"`
	Order           int         `json:"order"`
	Favorite        bool        `json:"favorite"`
	// ConfigTrusted says that the user accepted the repository's own
	// OpenCode config (see configTrust). Absent from a Daemon without
	// "project-trust-v1".
	ConfigTrusted bool `json:"configTrusted" ts:"?"`
	// GitHubLogin says that ez-code may ask GitHub about this repository with
	// the account the host's gh is signed in with, also when nobody looks.
	GitHubLogin     bool   `json:"githubLogin,omitempty"`
	GitHubLoginHost string `json:"githubLoginHost,omitempty"`
	// ConfigTrustCarried says that the trust came over from before this
	// release asked about each Provider (see applyProjectConfigCarry). It
	// covers only the Providers marked configTrustCarrier.
	ConfigTrustCarried bool `json:"configTrustCarried,omitempty"`
	// ConfigTrustClaude says that the user accepted what Claude Code takes
	// from the repository (hooks, MCP servers). ConfigTrusted does not say so.
	ConfigTrustClaude bool `json:"configTrustClaude,omitempty"`
	// Auto says that the Daemon allows what the agents ask here without showing
	// it to the user (project_auto.go). Absent from a Daemon without
	// "project-auto-v1".
	Auto bool `json:"auto,omitempty"`
	// GitHooks says that a commit and a push from ez-code run the Git hooks of
	// the repository (hook_runs.go). Absent from a Daemon without
	// "git-hooks-v1".
	GitHooks bool `json:"gitHooks,omitempty"`
}

func (p Project) workspace(id string) (Workspace, bool) {
	for _, w := range p.Workspaces {
		if w.ID == id || id == "" && w.Directory == p.Directory {
			return w, true
		}
	}
	return Workspace{}, false
}

type projectRegistry struct {
	host      string
	db        *sql.DB
	cloneRoot string
	cloneMu   sync.Mutex
}
type projectReader interface {
	Query(string, ...any) (*sql.Rows, error)
}

func listProjects(db projectReader, id string) ([]Project, error) {
	rows, err := db.Query(`SELECT p.id,p.name,p.directory,p.repository,p.favorite,p.sort_order,p.default_provider,p.default_model,p.default_agent,p.config_trusted,p.github_login,p.github_login_host,p.auto,p.git_hooks,
EXISTS(SELECT 1 FROM config_trust_carried c WHERE c.project=p.id),
EXISTS(SELECT 1 FROM config_trust_claude c WHERE c.project=p.id),
w.id,w.directory,w.previous_project,(SELECT id FROM registry_host LIMIT 1)
FROM projects p JOIN workspaces w ON p.id=w.project
WHERE (?='' OR p.id=?) ORDER BY p.favorite DESC,p.sort_order,p.name,p.directory,p.id,(w.directory=p.directory) DESC,w.directory`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := []Project{}
	for rows.Next() {
		var p Project
		var w Workspace
		if err := rows.Scan(&p.ID, &p.Name, &p.Directory, &p.Repository, &p.Favorite, &p.Order, &p.DefaultProvider, &p.DefaultModel, &p.DefaultAgent, &p.ConfigTrusted, &p.GitHubLogin, &p.GitHubLoginHost, &p.Auto, &p.GitHooks, &p.ConfigTrustCarried, &p.ConfigTrustClaude, &w.ID, &w.Directory, &w.PreviousProject, &w.Host); err != nil {
			return nil, err
		}
		// Only a public login sets the legacy bit. On rollback, an older
		// Daemon must not treat Enterprise consent as consent to github.com.
		if p.GitHubLogin {
			p.GitHubLoginHost = ""
		} else if p.GitHubLoginHost != "" {
			p.GitHubLogin = true
		}
		if len(projects) == 0 || projects[len(projects)-1].ID != p.ID {
			projects = append(projects, p)
		}
		last := &projects[len(projects)-1]
		last.Workspaces = append(last.Workspaces, w)
	}
	return projects, rows.Err()
}

// Only Git worktree roots with the same canonical common Git directory and inode
// share a logical project. Separate clones and plain directories remain independent.
//
// Callers hold a project lock or a registry transaction, so a Git that hangs
// (a lock or a stalled filesystem) gives up after gitReadTimeout and the
// directory counts as no repository.
func commonGitDirectory(dir string) string {
	ctx, cancel := context.WithTimeout(context.Background(), gitReadTimeout)
	defer cancel()
	out, err := readGit(ctx, dir, 16<<10, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(lines) != 2 || lines[0] != dir {
		return ""
	}
	common, err := filepath.EvalSymlinks(lines[1])
	if err != nil {
		return ""
	}
	info, err := os.Stat(common)
	if err != nil {
		return ""
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%s:%d:%d", common, stat.Dev, stat.Ino)
}

// splitGitCommon reads a stored "path:device:inode" key from the right, since
// the path itself may contain a colon.
func splitGitCommon(key string) (path, device, inode string, ok bool) {
	i := strings.LastIndexByte(key, ':')
	if i <= 0 {
		return "", "", "", false
	}
	j := strings.LastIndexByte(key[:i], ':')
	if j <= 0 {
		return "", "", "", false
	}
	return key[:j], key[j+1 : i], key[i+1:], key[i+1:] != "" && key[j+1:i] != ""
}

// sameGitCommon compares the canonical path and inode of two keys. A device
// number is not stable across a remount or a reboot (WSL attaches its disks
// in varying order), so a stored key may differ from a fresh one only there.
func sameGitCommon(a, b string) bool {
	if a == b {
		return a != ""
	}
	pathA, _, inodeA, okA := splitGitCommon(a)
	pathB, _, inodeB, okB := splitGitCommon(b)
	return okA && okB && pathA == pathB && inodeA == inodeB
}

// refuseRegistration answers a registration that was refused, with the code
// of the refusals a client can act on.
func refuseRegistration(w http.ResponseWriter, err error) {
	if errors.Is(err, errSeparateWorkspace) {
		refuseWithCode(w, "workspace-separate-project", err.Error(), http.StatusBadRequest)
		return
	}
	if errors.Is(err, errWideProjectDirectory) {
		refuseWithCode(w, codeProjectPathWide, err.Error(), http.StatusConflict)
		return
	}
	http.Error(w, err.Error(), http.StatusBadRequest)
}

func localHostID() (string, error) {
	data, err := os.ReadFile("/etc/machine-id")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(data)) == "" {
		return "", errors.New("WSL machine-id is empty")
	}
	return fmt.Sprintf("host-%x", sha256.Sum256(append([]byte("ez-code/local-host/"), data...)))[:29], nil
}

const registryIdleTime = 8 * time.Second

// openProjects opens the registry under root. A non-empty demo registers that
// directory as the Project "demo" when the registry is created; the Daemon
// passes none (see openDaemonRegistry), tests use it for a ready Project.
func openProjects(root, demo string) (*projectRegistry, []Project, error) {
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(root, "projects.sqlite")))
	if err != nil {
		return nil, nil, err
	}
	if err = configureSQLite(db, 8); err != nil {
		db.Close()
		return nil, nil, err
	}
	// Keep all eight readers available during a burst, then retire unused
	// connections and their per-connection page caches and WAL descriptors.
	db.SetConnMaxIdleTime(registryIdleTime)
	host, err := localHostID()
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	r := &projectRegistry{db: db, host: host, cloneRoot: filepath.Join(root, "projects")}
	if err = r.migrate(demo); err != nil {
		db.Close()
		return nil, nil, err
	}
	// Additive and outside migrate: user_version stays where v0.7.1 reads it.
	if err = applyStoreSchema(db, filepath.Join(root, "providers.json")); err != nil {
		db.Close()
		return nil, nil, err
	}
	if err = initA2ATokens(db); err != nil {
		db.Close()
		return nil, nil, err
	}
	if err = pruneScopedSurfaces(db); err != nil {
		db.Close()
		return nil, nil, err
	}
	items, err := listProjects(db, "")
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	for i := range items {
		for j := range items[i].Workspaces {
			_ = workspaceGitBranch(items[i].Workspaces[j].Directory)
		}
	}
	return r, items, nil
}
func (r *projectRegistry) migrate(demo string) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if _, err = tx.Exec(registryHostTable); err != nil {
		return err
	}
	var stored string
	err = tx.QueryRow("SELECT id FROM registry_host LIMIT 1").Scan(&stored)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err = tx.Exec("INSERT INTO registry_host(id) VALUES(?)", r.host); err != nil {
			return err
		}
	case err != nil:
		return err
	case stored != r.host:
		return errors.New("이 등록 목록은 다른 호스트에 속합니다. 이 호스트에서 프로젝트를 등록하세요.")
	}
	if version > 6 {
		return errors.New("project database version is newer than this daemon")
	}
	switch version {
	case 0:
		if err = migrateLegacyProjectRows(tx, demo); err != nil {
			return err
		}
	case 1:
		// Version 1 used identical workspace rows for migrated and new registrations.
		if _, err = tx.Exec(registryWorkspacePreviousProject); err != nil {
			return err
		}
	case 6:
		return tx.Commit()
	}
	if version < 3 {
		if err = migrateProjectSettings(tx); err != nil {
			return err
		}
		if _, err = tx.Exec(registryImportTables); err != nil {
			return err
		}
	}
	for _, stmt := range []string{registrySurfaceTables, registryPlanTable, registryManagedWorktrees} {
		if _, err = tx.Exec(stmt); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("PRAGMA user_version=6"); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateLegacyProjectRows(tx *sql.Tx, demo string) error {
	_, err := tx.Exec(registryWorkspaceTables)
	if err != nil {
		return err
	}
	if demo != "" {
		if _, err = tx.Exec(`INSERT INTO projects SELECT 'demo','demo',?,''
 WHERE NOT EXISTS(SELECT 1 FROM projects);`, demo); err != nil {
			return err
		}
	}
	rows, err := tx.Query("SELECT id,directory FROM projects ORDER BY rowid")
	if err != nil {
		return err
	}
	var old []struct{ id, dir string }
	for rows.Next() {
		var item struct{ id, dir string }
		if err := rows.Scan(&item.id, &item.dir); err != nil {
			rows.Close()
			return err
		}
		old = append(old, item)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, item := range old {
		common := commonGitDirectory(item.dir)
		projectID := item.id
		previousProject := ""
		if common != "" {
			var existing string
			err = tx.QueryRow("SELECT project FROM workspaces WHERE git_common=? LIMIT 1", common).Scan(&existing)
			if err == nil {
				projectID = existing
				previousProject = item.id
				if _, err = tx.Exec("DELETE FROM projects WHERE id=?", item.id); err != nil {
					return err
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if _, err = tx.Exec("INSERT INTO workspaces(id,project,directory,git_common,previous_project) VALUES(?,?,?,?,?)", "ws-"+item.id, projectID, item.dir, common, previousProject); err != nil {
			return err
		}
	}
	return nil
}
func registeredProjectDirectory(path string) (string, error) {
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, path[2:])
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("로컬 폴더의 절대 경로를 입력하세요.")
	}
	path, err := filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return "", errors.New("로컬 폴더를 찾을 수 없습니다.")
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() || path == "/" {
		return "", errors.New("프로젝트 폴더를 선택하세요.")
	}
	return path, nil
}

// registration is what the user said about the path they register.
type registration struct {
	githubHost string // The server chosen by the user for a clone.
	trust      trusts
	// confirmWide: they were told the path is a wide one and still want it.
	confirmWide bool
}

// trusts is what the user said they accept of a repository's own settings for
// its agents. What they were not asked about, or declined, is false: it leaves
// the answer a Project has as it is.
type trusts struct {
	config bool // Project.ConfigTrusted
	claude bool // Project.ConfigTrustClaude
}

// record writes the answers down with a Project.
func (t trusts) record(tx *sql.Tx, project string) error {
	var statements []string
	if t.config {
		// Said now, about every Provider that reads it.
		statements = append(statements, "UPDATE projects SET config_trusted=1 WHERE id=?", "DELETE FROM config_trust_carried WHERE project=?")
	}
	if t.claude {
		statements = append(statements, "INSERT OR IGNORE INTO config_trust_claude(project) VALUES(?)")
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement, project); err != nil {
			return err
		}
	}
	return nil
}

// about is the answer that holds for what a Provider reads.
func (t trusts) about(p *Provider) bool {
	if p.Protocol == protocolClaude {
		return t.claude
	}
	return t.config
}

// errWideProjectDirectory refuses a path that takes in far more than one
// project until the user confirms it (codeProjectPathWide).
var errWideProjectDirectory = errors.New("홈 폴더, 그 상위 폴더 또는 시스템 폴더 전체를 등록하려고 합니다. 이 경로 아래 모든 파일이 프로젝트의 범위가 됩니다. 그대로 등록하려면 확인하세요.")

// accountsFile lists the accounts of the system and their homes.
var accountsFile = "/etc/passwd"

// homeFolders are the folders a system keeps the homes of its accounts in,
// as parts below its root: /home, /Users (macOS, and a Windows drive under
// WSL), /var/home (image-based Fedora), Documents and Settings (older
// Windows).
var homeFolders = [][]string{{"home"}, {"Users"}, {"var", "home"}, {"Documents and Settings"}}

// driveFolders are the folders drives are mounted in, as parts below the
// root; "*" is any one folder. A folder directly in one of them is the root
// of a drive, or the folder of an account's drives (/media/<user>,
// /run/media/<user>).
var driveFolders = [][]string{{"mnt"}, {"media"}, {"media", "*"}, {"run", "media"}, {"run", "media", "*"}, {"Volumes"}}

// wideProjectDirectory reports whether a resolved path is a home folder or a
// folder that contains one, a folder directly under the root, or the root of
// a mounted drive. A home is the user's own, that of any account the system
// lists, and any folder directly in a folder that holds homes, at the root
// or on a drive (/home/<name>, /Users/<name>, /mnt/c/Users/<name>). A
// session, a terminal and the file tools of a Project reach everything below
// its path.
func wideProjectDirectory(path string) bool {
	path = filepath.Clean(path)
	homes := accountHomes()
	if home, err := os.UserHomeDir(); err == nil {
		homes = append(homes, home)
	}
	for _, home := range homes {
		if resolved, err := filepath.EvalSymlinks(home); err == nil {
			home = resolved
		}
		if path == home || pathContains(path, home) {
			return true
		}
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) <= 1 || holdsHomes(parts) {
		return true
	}
	for _, folder := range driveFolders {
		if len(parts) <= len(folder) || !slices.EqualFunc(parts[:len(folder)], folder, func(part, want string) bool {
			return want == "*" || part == want
		}) {
			continue
		}
		// parts[:len(folder)+1] is the root of a drive; below it, what the
		// root of a system has.
		if below := parts[len(folder)+1:]; len(below) == 0 || holdsHomes(below) {
			return true
		}
	}
	return false
}

// holdsHomes reports whether parts, below the root of a system or a drive,
// are a folder that holds homes or a home directly in one.
func holdsHomes(parts []string) bool {
	for _, folder := range homeFolders {
		if (len(parts) == len(folder) || len(parts) == len(folder)+1) && slices.Equal(parts[:len(folder)], folder) {
			return true
		}
	}
	return false
}

// accountHomes lists the absolute homes the system's account list names,
// other than the root folder; none when it cannot be read.
func accountHomes() []string {
	raw, err := os.ReadFile(accountsFile)
	if err != nil {
		return nil
	}
	var homes []string
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Split(line, ":")
		if strings.HasPrefix(line, "#") || len(fields) < 6 || !filepath.IsAbs(fields[5]) {
			continue
		}
		if home := filepath.Clean(fields[5]); home != "/" {
			homes = append(homes, home)
		}
	}
	return homes
}

func (r *projectRegistry) register(id, path, repo string, said ...registration) (Project, error) {
	var how registration
	if len(said) > 0 {
		how = said[0]
	}
	path, err := registeredProjectDirectory(path)
	if err != nil {
		return Project{}, err
	}
	if !how.confirmWide && wideProjectDirectory(path) {
		return Project{}, errWideProjectDirectory
	}
	common := commonGitDirectory(path)
	tx, err := r.db.Begin()
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()
	_, owner, _, err := r.registerWorkspaceTx(tx, id, path, repo, common, how.trust)
	if err != nil {
		return Project{}, err
	}
	p, err := commitProject(tx, owner)
	if err == nil {
		for i := range p.Workspaces {
			_ = workspaceGitBranch(p.Workspaces[i].Directory)
		}
	}
	return p, err
}

// registerWorkspaceTx registers path as a workspace: of the Project that owns
// its Git repository, or of a new Project. What the user accepted is said of
// the owning Project, whether it is new or was there. Without it a new Project
// starts untrusted and an existing one stays as it was.
func (r *projectRegistry) registerWorkspaceTx(tx *sql.Tx, id, path, repository, common string, accepted trusts) (workspaceID, ownerProjectID string, created bool, err error) {
	err = tx.QueryRow("SELECT id,project FROM workspaces WHERE directory=?", path).Scan(&workspaceID, &ownerProjectID)
	if !errors.Is(err, sql.ErrNoRows) {
		if err == nil {
			err = accepted.record(tx, ownerProjectID)
		}
		return workspaceID, ownerProjectID, false, err
	}
	if ownerProjectID, err = registeredOwner(tx, common); err != nil {
		return "", "", false, err
	}
	if ownerProjectID == "" {
		ownerProjectID = id
		_, err = tx.Exec(`INSERT INTO projects(id,name,directory,repository,sort_order)
VALUES(?,?,?,?,(SELECT COALESCE(MAX(sort_order),-1)+1 FROM projects))`, id, filepath.Base(path), path, repository)
		if err != nil {
			return "", "", false, err
		}
	}
	if err = accepted.record(tx, ownerProjectID); err != nil {
		return "", "", false, err
	}
	workspaceID = "ws-" + id
	_, err = tx.Exec("INSERT INTO workspaces(id,project,directory,git_common) VALUES(?,?,?,?)", workspaceID, ownerProjectID, path, common)
	return workspaceID, ownerProjectID, err == nil, err
}

func pathContains(parent, child string) bool {
	return strings.HasPrefix(child, parent+string(filepath.Separator))
}

// registeredOwner finds the Project that owns a Git worktree root.
// Containing folders and subfolders are independent registrations, even
// when Git discovers a repository above them.
//
// A registered Workspace can hold an outdated key: "" when the folder was
// registered before `git init`, or another device number after a remount.
// The owner is the first Project, in ID order, whose stored key is the
// current one, as before; failing that, one whose key differs only in the
// device number; failing that, one whose keyless folder has become a worktree
// root of this repository. Outdated rows of the owner are rewritten to the
// current key so the exact comparisons elsewhere match again. Rows of another
// Project are not: an earlier version may have split the repository over two
// Projects, and giving both the key would make each refuse new worktrees.
func registeredOwner(tx *sql.Tx, common string) (string, error) {
	if common == "" {
		return "", nil
	}
	rows, err := tx.Query("SELECT id,project,directory,git_common FROM workspaces ORDER BY project,id")
	if err != nil {
		return "", err
	}
	// current is the key the directory has now where the stored one is empty.
	type registered struct{ id, project, directory, stored, current string }
	var items []registered
	for rows.Next() {
		var item registered
		if err = rows.Scan(&item.id, &item.project, &item.directory, &item.stored); err != nil {
			rows.Close()
			return "", err
		}
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return "", err
	}
	owner := ""
	for i := range items {
		items[i].current = items[i].stored
		if items[i].stored == "" {
			// Only a row without a key asks Git, once per new registration.
			items[i].current = commonGitDirectory(items[i].directory)
		}
	}
	for _, owns := range []func(registered) bool{
		func(item registered) bool { return item.stored == common },
		func(item registered) bool { return item.stored != "" && sameGitCommon(item.stored, common) },
		func(item registered) bool { return sameGitCommon(item.current, common) },
	} {
		if i := slices.IndexFunc(items, owns); i >= 0 {
			owner = items[i].project
			break
		}
	}
	for _, item := range items {
		if item.project == owner && item.stored != common && sameGitCommon(item.current, common) {
			if _, err = tx.Exec("UPDATE workspaces SET git_common=? WHERE id=?", common, item.id); err != nil {
				return "", err
			}
		}
	}
	return owner, nil
}

func (r *projectRegistry) unlink(id string, checked ...Workspace) error {
	if id == "" {
		return sql.ErrNoRows
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := listProjects(tx, id)
	if err != nil {
		return err
	}
	if len(checked) > 0 && (len(current) != 1 || !slices.Equal(current[0].Workspaces, checked)) {
		return errors.New("작업 경로가 변경되었습니다. 다시 확인하세요.")
	}
	for _, project := range current {
		for _, workspace := range project.Workspaces {
			if err = unlinkImportWorkspace(tx, workspace.ID); err != nil {
				return err
			}
			// A failed delete rolls the whole unregistration back rather
			// than leave rows of a Project that is no longer registered.
			if _, err = tx.Exec("DELETE FROM generated_surfaces WHERE project=? AND workspace=?", id, workspace.ID); err != nil {
				return err
			}
			if _, err = tx.Exec("DELETE FROM session_plans WHERE project=? AND workspace=?", id, workspace.ID); err != nil {
				return err
			}
			if _, err = tx.Exec("DELETE FROM managed_worktrees WHERE project=? AND (source=? OR child=?)", id, workspace.ID, workspace.ID); err != nil {
				return err
			}
		}
	}
	// Nothing is left to run what waits, a prompt or a schedule.
	if err = dropWaiting(tx, id, ""); err != nil {
		return err
	}
	// An A2A token never outlives its Project, and does not hold it back.
	if _, err = tx.Exec("DELETE FROM a2a_tokens WHERE project=?", id); err != nil {
		return err
	}
	// Nor do the panels of the Project and of its Workspaces.
	if _, err = tx.Exec("DELETE FROM scoped_surfaces WHERE project=?", id); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM project_boundary_grants WHERE project=? OR target=?", id, id); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM project_access WHERE project=? OR target=?", id, id); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM workspaces WHERE project=?", id); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM config_trust_carried WHERE project=?", id); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM config_trust_claude WHERE project=?", id); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM projects WHERE id=?", id); err != nil {
		return err
	}
	return tx.Commit()
}

func repositoryName(input string) (string, error) {
	return githubhost.Clone(githubhost.Public, input)
}

func (r *projectRegistry) clone(ctx context.Context, input string, authenticated bool, how registration) (Project, error) {
	var p Project
	host, err := githubhost.Selected(how.githubHost)
	if err != nil {
		return p, err
	}
	name, err := githubhost.Clone(host, input)
	if err != nil {
		return p, err
	}
	r.cloneMu.Lock()
	defer r.cloneMu.Unlock()
	if !r.githubRegistered(ctx, host) {
		return p, errGitHubUnregistered
	}
	address := githubhost.Web(name) + ".git"
	dest := filepath.Join(r.cloneRoot, filepath.FromSlash(name))
	err = r.db.QueryRow("SELECT id,name,directory,repository FROM projects WHERE directory=? AND repository=?", dest, name).Scan(&p.ID, &p.Name, &p.Directory, &p.Repository)
	if err == nil {
		info, statErr := os.Stat(dest)
		if statErr != nil || !info.IsDir() {
			return p, errors.New("기존 프로젝트의 복제 폴더를 찾을 수 없습니다.")
		}
		if origin, e := workspaceRepository(ctx, Workspace{Directory: dest}); e != nil || origin != name {
			return p, errors.New("기존 프로젝트의 origin과 선택한 저장소가 다릅니다.")
		}
		return r.register(token()[:24], dest, name, how)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return p, err
	}
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		if real, e := filepath.EvalSymlinks(dest); e == nil && real == dest {
			// Bounded: cloneMu is held, and a hung Git would stop every clone.
			check, cancel := context.WithTimeout(ctx, gitReadTimeout)
			out, e := readGit(check, dest, 4096, "config", "--local", "--no-includes", "--get", "remote.origin.url")
			cancel()
			if e == nil && strings.TrimSpace(string(out)) == address {
				return r.register(token()[:24], dest, name, how)
			}
		}
		return p, errors.New("복제 대상 경로가 이미 존재합니다. 로컬 폴더로 등록하세요.")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(dest))
	if err != nil || parent != filepath.Dir(dest) {
		return p, errors.New("복제 대상 경로를 확인하세요.")
	}
	stage, err := os.MkdirTemp(parent, ".clone-")
	if err != nil {
		return p, err
	}
	defer os.RemoveAll(stage)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	// No repository's configuration reaches the clone, so it has no URL
	// rewrite, http.* or proxy setting to refuse (see remoteConfigRefusal):
	// stage is a directory made for it just now and holds only what the
	// clone writes, Git does not read the configuration of the directory a
	// clone is started in, and the user's files are left out
	// (GIT_CONFIG_GLOBAL=/dev/null, GIT_CONFIG_NOSYSTEM=1). Its settings are
	// the options given here.
	args := []string{"-c", "core.hooksPath=/dev/null", "-c", "credential.helper=", "-c", "http.followRedirects=false"}
	if authenticated {
		if _, err := exec.LookPath("gh"); err != nil {
			return p, errors.New("호스트에 GitHub CLI가 설치되어 있지 않습니다.")
		}
		args = append(args, "-c", "credential.https://"+host+".helper=!gh auth git-credential")
	}
	args = append(args, "clone", "--no-recurse-submodules", "--", address, stage)
	cmd := exec.CommandContext(ctx, "git", args...)
	home, err := os.UserHomeDir()
	if err != nil {
		return p, err
	}
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + stage, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=https", "LANG=C.UTF-8"}
	if authenticated {
		cfg := os.Getenv("GH_CONFIG_DIR")
		if cfg == "" {
			cfg = filepath.Join(home, ".config", "gh")
		}
		cmd.Env = append(cmd.Env, "GH_HOST="+host, "GH_CONFIG_DIR="+cfg, "GH_PROMPT_DISABLED=1", "HOME="+home)
	}
	if err := cmd.Run(); err != nil {
		return p, errors.New("복제에 실패했습니다. 저장소 주소와 접근 권한을 확인하세요.")
	}
	if err = os.Rename(stage, dest); err != nil {
		return p, errors.New("복제한 폴더를 저장하지 못했습니다.")
	}
	p, err = r.register(token()[:24], dest, name, how)
	if err != nil {
		os.RemoveAll(dest)
	}
	return p, err
}
func (s *State) projectList() []Project {
	result := make([]Project, 0, len(s.projects))
	for _, p := range s.projects {
		copyProject := p
		if len(p.Workspaces) > 0 {
			copyProject.Workspaces = make([]Workspace, len(p.Workspaces))
			for i, ws := range p.Workspaces {
				if branch := workspaceGitBranchCached(ws.Directory); branch != "" {
					ws.Branch = branch
				}
				copyProject.Workspaces[i] = ws
			}
		}
		result = append(result, copyProject)
	}
	slices.SortFunc(result, compareProjects)
	return result
}
func (s *State) projectRoutes(mux *http.ServeMux, ctx context.Context) {
	s.projectManagementRoutes(mux)
	mux.HandleFunc("POST /api/projects", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Directory, Repository, GitHubHost string
			UseGitHubLogin                    bool
			// What the user answered in the registration dialog (see
			// registration). A client that does not know the questions
			// registers an untrusted Project, and one that only knows Trust
			// has not asked about Claude Code.
			Trust, TrustClaude, ConfirmWide bool
		}
		if !input(w, r, &in) {
			return
		}
		if (in.Directory == "") == (in.Repository == "") {
			http.Error(w, "등록 방식을 선택하세요.", 400)
			return
		}
		how := registration{trust: trusts{in.Trust, in.TrustClaude}, confirmWide: in.ConfirmWide, githubHost: in.GitHubHost}
		var p Project
		var err error
		if in.Directory != "" {
			p, err = s.registry.register(token()[:24], in.Directory, "", how)
		} else {
			p, err = s.registry.clone(ctx, in.Repository, in.UseGitHubLogin, how)
		}
		if err != nil {
			refuseRegistration(w, err)
			return
		}
		p, err = s.updatedProject(p.ID)
		if err != nil {
			http.Error(w, "등록 목록을 조회하지 못했습니다.", 500)
			return
		}
		writeJSON(w, p)
	})
}
