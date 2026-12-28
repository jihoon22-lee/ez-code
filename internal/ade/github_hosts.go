package ade

import (
	"context"
	"errors"
	"net/http"
	"time"

	"ez-code/internal/githubhost"
)

var errGitHubUnregistered = errors.New("먼저 설정에서 이 GitHub 서버를 등록하세요.")

// Recognizing a remote never opts a host in. Older clients only ever selected
// github.com, including for a project's background pull request watch.
func (r *projectRegistry) githubRegistered(ctx context.Context, host string) bool {
	if host == githubhost.Public {
		return true
	}
	var found int
	return r != nil && r.db != nil && r.db.QueryRowContext(ctx, "SELECT 1 FROM github_hosts WHERE host=?", host).Scan(&found) == nil
}

func (p Project) githubConnected(repository string) bool {
	host, _ := githubhost.Split(repository)
	return repository != "" && p.GitHubLogin && (p.GitHubLoginHost == host || p.GitHubLoginHost == "" && host == githubhost.Public)
}

func (s *State) selectedGitHub(w http.ResponseWriter, r *http.Request, input string) (string, bool) {
	host, err := githubhost.Selected(input)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return "", false
	}
	if !s.registry.githubRegistered(r.Context(), host) {
		http.Error(w, errGitHubUnregistered.Error(), http.StatusForbidden)
		return "", false
	}
	return host, true
}

// A previously opened tab must not operate on the same issue or PR number
// in another repository if origin has changed in the meantime.
func (s *State) checkGitHubRepository(w http.ResponseWriter, r *http.Request, current, expected string) bool {
	host, _ := githubhost.Split(current)
	if _, ok := s.selectedGitHub(w, r, host); !ok {
		return false
	}
	if current != expected && (expected != "" || host != githubhost.Public) {
		http.Error(w, "GitHub 저장소가 변경되었습니다. 새로고침한 뒤 다시 시도하세요.", http.StatusConflict)
		return false
	}
	return true
}

func (s *State) githubHostRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/github/repositories", s.searchRepositories)
	mux.HandleFunc("GET /api/github/hosts", func(w http.ResponseWriter, r *http.Request) {
		hosts := []string{githubhost.Public}
		rows, err := s.registry.db.QueryContext(r.Context(), "SELECT host FROM github_hosts ORDER BY host")
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var host string
				if err = rows.Scan(&host); err != nil {
					break
				}
				hosts = append(hosts, host)
			}
			if err == nil {
				err = rows.Err()
			}
		}
		if err != nil {
			http.Error(w, "GitHub 서버 목록을 읽지 못했습니다.", http.StatusInternalServerError)
			return
		}
		writeJSON(w, obj{"hosts": hosts})
	})
	mux.HandleFunc("POST /api/github/hosts", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Host string }
		if !input(w, r, &in) {
			return
		}
		host, err := githubhost.Domain(in.Host)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if host != githubhost.Public {
			if _, err := s.registry.db.ExecContext(r.Context(), "INSERT OR IGNORE INTO github_hosts(host) VALUES(?)", host); err != nil {
				http.Error(w, "GitHub 서버를 등록하지 못했습니다.", http.StatusInternalServerError)
				return
			}
			s.mu.Lock()
			s.emit("", "github-hosts", obj{"host": host})
			s.mu.Unlock()
		}
		writeJSON(w, obj{"host": host})
	})
	mux.HandleFunc("DELETE /api/github/hosts/{host}", func(w http.ResponseWriter, r *http.Request) {
		host, err := githubhost.Domain(r.PathValue("host"))
		if err != nil || host == githubhost.Public {
			http.Error(w, "직접 추가한 GitHub 서버만 삭제할 수 있습니다.", http.StatusBadRequest)
			return
		}
		if err := s.removeGitHubHost(r.Context(), host); err != nil {
			http.Error(w, "GitHub 서버 등록을 해제하지 못했습니다.", http.StatusInternalServerError)
			return
		}
		writeJSON(w, obj{"ok": true})
	})
	mux.HandleFunc("POST /api/github/hosts/{host}/check", func(w http.ResponseWriter, r *http.Request) {
		host, ok := s.selectedGitHub(w, r, r.PathValue("host"))
		if !ok {
			return
		}
		// An explicit check asks only whether the signed-in account works.
		// Neither the profile nor CLI diagnostics are returned to a browser.
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		cmd, err := hostGitHubCommand(ctx, host, "api", "--hostname", host, "--method", "GET", "--silent", "user")
		if err != nil || cmd.Run() != nil {
			http.Error(w, "연결을 확인하지 못했습니다. ez-code가 실행되는 PC에서 네트워크와 gh auth login --hostname "+host+" 로그인을 확인하세요.", http.StatusBadGateway)
			return
		}
		writeJSON(w, obj{"host": host, "ok": true})
	})
	mux.HandleFunc("GET /api/workspaces/{workspace}/github/connection", func(w http.ResponseWriter, r *http.Request) {
		project, ws, release, ok := s.acquireWorkspace(w, r)
		if !ok {
			return
		}
		defer release()
		repo, err := workspaceRepository(r.Context(), ws)
		if err != nil {
			writeJSON(w, obj{"error": err.Error()})
			return
		}
		host, _ := githubhost.Split(repo)
		registered := s.registry.githubRegistered(r.Context(), host)
		writeJSON(w, obj{"host": host, "repository": repo, "registered": registered, "login": registered && project.githubConnected(repo)})
	})
}

// Forgetting a server also withdraws permission to use its account. Adding
// it again must not silently re-enable watches. Files, links and gh stay put.
func (s *State) removeGitHubHost(ctx context.Context, host string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, stateLockSQLTimeout)
	defer cancel()
	tx, err := s.registry.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE projects SET github_login_host='' WHERE github_login_host=?", host); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM github_hosts WHERE host=?", host); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	for id, project := range s.projects {
		if project.GitHubLoginHost == host {
			project.GitHubLogin, project.GitHubLoginHost = false, ""
			s.projects[id] = project
		}
	}
	if s.pulls != nil {
		s.pulls.forgetHost(host)
	}
	s.emit("", "projects", s.projectList())
	s.emit("", "github-hosts", obj{"host": host, "removed": true})
	return nil
}
