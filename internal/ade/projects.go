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
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type Workspace struct {
	Host            string `json:"host"`
	ID              string `json:"id"`
	Directory       string `json:"directory"`
	PreviousProject string `json:"previousProject,omitempty"`
}
type Project struct {
	ID         string      `json:"id"`
	Name       string      `json:"name"`
	Directory  string      `json:"directory"`
	Repository string      `json:"repository,omitempty"`
	Workspaces []Workspace `json:"workspaces"`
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
	rows, err := db.Query(`SELECT p.id,p.name,p.directory,p.repository,w.id,w.directory,w.previous_project,(SELECT id FROM registry_host LIMIT 1)
FROM projects p JOIN workspaces w ON p.id=w.project
WHERE (?='' OR p.id=?) ORDER BY p.name,p.id,(w.directory=p.directory) DESC,w.directory`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := []Project{}
	for rows.Next() {
		var p Project
		var w Workspace
		if err := rows.Scan(&p.ID, &p.Name, &p.Directory, &p.Repository, &w.ID, &w.Directory, &w.PreviousProject, &w.Host); err != nil {
			return nil, err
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
func commonGitDirectory(dir string) string {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "LANG=C.UTF-8"}
	out, err := cmd.Output()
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
func openProjects(root, demo string) (*projectRegistry, []Project, error) {
	db, err := sql.Open("sqlite3", filepath.Join(root, "projects.sqlite"))
	if err != nil {
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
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
	items, err := listProjects(db, "")
	if err != nil {
		db.Close()
		return nil, nil, err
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
	if _, err = tx.Exec("CREATE TABLE IF NOT EXISTS registry_host(id TEXT PRIMARY KEY)"); err != nil {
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
	if version > 2 {
		return errors.New("project database version is newer than this daemon")
	}
	switch version {
	case 0:
		if err = migrateLegacyProjectRows(tx, demo); err != nil {
			return err
		}
	case 1:
		// Version 1 used identical workspace rows for migrated and new registrations.
		if _, err = tx.Exec("ALTER TABLE workspaces ADD COLUMN previous_project TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	case 2:
		return tx.Commit()
	}
	if _, err = tx.Exec("PRAGMA user_version=2"); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateLegacyProjectRows(tx *sql.Tx, demo string) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS projects(id TEXT PRIMARY KEY,name TEXT NOT NULL,directory TEXT NOT NULL UNIQUE,repository TEXT NOT NULL);
 CREATE TABLE workspaces(id TEXT PRIMARY KEY,project TEXT NOT NULL,directory TEXT UNIQUE NOT NULL,git_common TEXT NOT NULL,previous_project TEXT NOT NULL DEFAULT '');
 CREATE INDEX workspace_common ON workspaces(git_common);
 INSERT INTO projects SELECT 'demo','demo',?,''
 WHERE NOT EXISTS(SELECT 1 FROM projects);`, demo)
	if err != nil {
		return err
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
func (r *projectRegistry) register(id, path, repo string) (Project, error) {
	var p Project
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return p, err
		}
		path = filepath.Join(home, path[2:])
	}
	if !filepath.IsAbs(path) {
		return p, errors.New("로컬 폴더의 절대 경로를 입력하세요.")
	}
	path, err := filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return p, errors.New("로컬 폴더를 찾을 수 없습니다.")
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() || path == "/" {
		return p, errors.New("프로젝트 폴더를 선택하세요.")
	}
	common := commonGitDirectory(path)
	tx, err := r.db.Begin()
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	var owner string
	err = tx.QueryRow("SELECT project FROM workspaces WHERE directory=?", path).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		if common != "" {
			err = tx.QueryRow("SELECT project FROM workspaces WHERE git_common=? LIMIT 1", common).Scan(&owner)
		}
		if errors.Is(err, sql.ErrNoRows) {
			owner = id
			_, err = tx.Exec("INSERT INTO projects VALUES(?,?,?,?)", id, filepath.Base(path), path, repo)
		}
		if err == nil {
			_, err = tx.Exec("INSERT INTO workspaces(id,project,directory,git_common) VALUES(?,?,?,?)", "ws-"+id, owner, path, common)
		}
	}
	if err != nil {
		return p, err
	}
	projects, err := listProjects(tx, owner)
	if err != nil {
		return p, err
	}
	if len(projects) != 1 {
		return p, errors.New("등록한 프로젝트를 찾을 수 없습니다.")
	}
	return projects[0], tx.Commit()
}
func (r *projectRegistry) unlink(id string, checked ...Workspace) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if len(checked) > 0 {
		current, err := listProjects(tx, id)
		if err != nil {
			return err
		}
		if len(current) != 1 || !slices.Equal(current[0].Workspaces, checked) {
			return errors.New("작업 경로가 변경되었습니다. 다시 확인하세요.")
		}
	}
	if _, err = tx.Exec("DELETE FROM workspaces WHERE project=?", id); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM projects WHERE id=?", id); err != nil {
		return err
	}
	return tx.Commit()
}

var githubRepo = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,38})/[A-Za-z0-9_.-]{1,100}$`)

func repositoryName(input string) (string, error) {
	value := strings.TrimSpace(input)
	value = strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(value, "https://github.com/"), "/"), ".git")
	if !githubRepo.MatchString(value) || strings.HasSuffix(value, "/.") || strings.HasSuffix(value, "/..") {
		return "", errors.New("GitHub의 소유자/저장소 또는 HTTPS 주소를 입력하세요.")
	}
	return strings.ToLower(value), nil
}
func (r *projectRegistry) clone(ctx context.Context, input string, authenticated bool) (Project, error) {
	var p Project
	name, err := repositoryName(input)
	if err != nil {
		return p, err
	}
	r.cloneMu.Lock()
	defer r.cloneMu.Unlock()
	dest := filepath.Join(r.cloneRoot, filepath.FromSlash(name))
	err = r.db.QueryRow("SELECT id,name,directory,repository FROM projects WHERE directory=? AND repository=?", dest, name).Scan(&p.ID, &p.Name, &p.Directory, &p.Repository)
	if err == nil {
		info, statErr := os.Stat(dest)
		if statErr != nil || !info.IsDir() {
			return p, errors.New("기존 프로젝트의 복제 폴더를 찾을 수 없습니다.")
		}
		return r.register(token()[:24], dest, name)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return p, err
	}
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		if real, e := filepath.EvalSymlinks(dest); e == nil && real == dest {
			cmd := exec.Command("git", "-C", dest, "config", "--local", "--get", "remote.origin.url")
			if out, e := cmd.Output(); e == nil && strings.TrimSpace(string(out)) == "https://github.com/"+name+".git" {
				return r.register(token()[:24], dest, name)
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
	args := []string{"-c", "core.hooksPath=/dev/null", "-c", "credential.helper="}
	if authenticated {
		if _, err := exec.LookPath("gh"); err != nil {
			return p, errors.New("호스트에 GitHub CLI가 설치되어 있지 않습니다.")
		}
		args = append(args, "-c", "credential.https://github.com.helper=!gh auth git-credential")
	}
	args = append(args, "clone", "--no-recurse-submodules", "--", "https://github.com/"+name+".git", stage)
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
		cmd.Env = append(cmd.Env, "GH_CONFIG_DIR="+cfg, "GH_PROMPT_DISABLED=1", "HOME="+home)
	}
	if err := cmd.Run(); err != nil {
		return p, errors.New("복제에 실패했습니다. 저장소 주소와 접근 권한을 확인하세요.")
	}
	if err = os.Rename(stage, dest); err != nil {
		return p, errors.New("복제한 폴더를 저장하지 못했습니다.")
	}
	p, err = r.register(token()[:24], dest, name)
	if err != nil {
		os.RemoveAll(dest)
	}
	return p, err
}
func (s *State) projectList() []Project {
	result := make([]Project, 0, len(s.projects))
	for _, p := range s.projects {
		result = append(result, p)
	}
	slices.SortFunc(result, func(a, b Project) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}
		return strings.Compare(a.Directory, b.Directory)
	})
	return result
}
func (s *State) projectRoutes(mux *http.ServeMux, ctx context.Context) {
	mux.HandleFunc("POST /api/projects", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Directory, Repository string
			UseGitHubLogin        bool
		}
		if !input(w, r, &in) {
			return
		}
		if (in.Directory == "") == (in.Repository == "") {
			http.Error(w, "등록 방식을 선택하세요.", 400)
			return
		}
		var p Project
		var err error
		if in.Directory != "" {
			p, err = s.registry.register(token()[:24], in.Directory, "")
		} else {
			p, err = s.registry.clone(ctx, in.Repository, in.UseGitHubLogin)
		}
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		s.mu.Lock()
		latest, err := listProjects(s.registry.db, p.ID)
		if err != nil || len(latest) != 1 {
			s.mu.Unlock()
			http.Error(w, "등록 목록을 조회하지 못했습니다.", 500)
			return
		}
		p = latest[0]
		s.projects[p.ID] = p
		s.emit("", "projects", s.projectList())
		s.mu.Unlock()
		writeJSON(w, p)
	})
}
