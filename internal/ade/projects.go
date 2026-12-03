package ade

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type Project struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Directory  string `json:"directory"`
	Repository string `json:"repository,omitempty"`
}
type projectRegistry struct {
	db        *sql.DB
	cloneRoot string
	cloneMu   sync.Mutex
}

func openProjects(root, demo string) (*projectRegistry, []Project, error) {
	db, err := sql.Open("sqlite3", filepath.Join(root, "projects.sqlite"))
	if err != nil {
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	r := &projectRegistry{db: db, cloneRoot: filepath.Join(root, "projects")}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS projects (id TEXT PRIMARY KEY, name TEXT NOT NULL, directory TEXT NOT NULL UNIQUE, repository TEXT NOT NULL)"); err != nil {
		db.Close()
		return nil, nil, err
	}
	if _, err = r.register("demo", demo, ""); err != nil {
		db.Close()
		return nil, nil, err
	}
	rows, err := db.Query("SELECT id, name, directory, repository FROM projects ORDER BY name, directory")
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	defer rows.Close()
	var result []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Name, &p.Directory, &p.Repository); err != nil {
			db.Close()
			return nil, nil, err
		}
		result = append(result, p)
	}
	if err := rows.Err(); err != nil {
		db.Close()
		return nil, nil, err
	}
	return r, result, nil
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
	if _, err = r.db.Exec("INSERT INTO projects(id,name,directory,repository) VALUES (?,?,?,?) ON CONFLICT(directory) DO NOTHING", id, filepath.Base(path), path, repo); err != nil {
		return p, err
	}
	err = r.db.QueryRow("SELECT id,name,directory,repository FROM projects WHERE directory=?", path).Scan(&p.ID, &p.Name, &p.Directory, &p.Repository)
	return p, err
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
		return p, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return p, err
	}
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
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
		s.projects[p.ID] = p
		s.emit("", "projects", s.projectList())
		s.mu.Unlock()
		writeJSON(w, p)
	})
}
