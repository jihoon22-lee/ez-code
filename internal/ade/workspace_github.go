package ade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"ez-code/internal/githubhost"
)

type githubViewer struct {
	endpoint string
	client   *http.Client
}

func publicGitHub() githubViewer {
	return githubViewer{githubhost.API(githubhost.Public), &http.Client{Timeout: 12 * time.Second}}
}

func githubOrigin(raw string) (string, error) {
	repo, err := githubhost.Origin(raw)
	if err != nil {
		return "", errors.New("origin에서 GitHub 저장소를 확인할 수 없습니다.")
	}
	return repo, nil
}

func workspaceRepository(ctx context.Context, ws Workspace) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	root, err := openWorkspaceRoot(ws.Directory)
	if err != nil {
		return "", errors.New("이 작업 경로에서 Git 저장소를 찾을 수 없습니다.")
	}
	defer root.Close()
	raw, err := (gitWorkspace{root: root}).git(ctx, 4096, "config", "--local", "--no-includes", "--get", "remote.origin.url")
	if err != nil {
		return "", errors.New("GitHub origin이 설정되어 있지 않습니다.")
	}
	return githubOrigin(string(raw))
}

// workspaceGitHubCommand is a host gh command that works on a workspace's
// repository. gh starts git for its fetch, checkout and push, and that git
// would honour hooks, core.sshCommand and credential helpers written into
// the repository's config. The overrides reach it through the environment,
// as they do for Pull and Push (see repositoryConfigOverrides), and a
// setting that refuses those refuses the gh command too: the error is then
// the gitRemoteRefusal.
func workspaceGitHubCommand(ctx context.Context, dir, host string, args ...string) (*exec.Cmd, error) {
	cmd, err := hostGitHubCommand(ctx, host, args...)
	if err != nil {
		return nil, err
	}
	// gh runs the git it finds on PATH; read and check with that one.
	git, err := exec.LookPath("git")
	if err != nil {
		git = "/usr/bin/git"
	}
	overrides, err := repositoryConfigOverrides(ctx, git, dir, cmd.Env)
	if refusal := gitRemoteRefusal(""); errors.As(err, &refusal) {
		return nil, refusal
	}
	if err != nil {
		return nil, errors.New("Git 설정을 확인할 수 없어 GitHub CLI를 실행하지 않았습니다.")
	}
	cmd.Dir = dir
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=https:ssh")
	cmd.Env = append(cmd.Env, overrides...)
	return cmd, nil
}

// githubCommandStatus is the status of a request whose gh command was not
// started: a setting of the repository that refuses it is for the user to
// resolve, anything else is the host's.
func githubCommandStatus(err error) int {
	if errors.As(err, new(gitRemoteRefusal)) {
		return http.StatusConflict
	}
	return http.StatusBadGateway
}

var (
	errGitRemoteEnv   = errors.New("cannot build the environment of a remote Git command")
	errGitRemoteFetch = errors.New("the fetch failed")
)

// fetchPullRequestHead fetches the head of pull request number from origin,
// where GitHub keeps it as refs/pull/<number>/head, in the environment of
// ez-code's own Fetch, and returns the commit. out is what a fetch that
// failed printed. Where a setting of the repository refuses that Fetch, the
// fetch does not start and the error is the gitRemoteRefusal.
func fetchPullRequestHead(ctx context.Context, dir string, number int) (head string, out []byte, err error) {
	env, err := remoteGitEnv(ctx, dir)
	if refusal := gitRemoteRefusal(""); errors.As(err, &refusal) {
		return "", nil, refusal
	}
	if err != nil {
		return "", nil, errGitRemoteEnv
	}
	if out, err := remoteGit(ctx, dir, env, "fetch", "--no-tags", "origin", "refs/pull/"+strconv.Itoa(number)+"/head"); err != nil {
		return "", out, errGitRemoteFetch
	}
	heads, err := fetchedHeads(ctx, dir)
	if err == nil && len(heads) != 1 {
		err = errors.New("the fetch of a pull request's head marked no single commit")
	}
	if err != nil {
		return "", nil, err
	}
	return heads[0], nil, nil
}

type githubRecord struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	State   string `json:"state"`
	Updated string `json:"updated_at"`
	User    struct {
		Login string `json:"login"`
	} `json:"user"`
	Body        string          `json:"body"`
	PullRequest json.RawMessage `json:"pull_request"`
	Head        struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

func (record githubRecord) view(repository, kind string, detail bool) obj {
	segment := "issues"
	if kind == "pulls" {
		segment = "pull"
	}
	item := obj{"number": record.Number, "title": record.Title, "state": record.State, "updated": record.Updated, "author": record.User.Login, "url": fmt.Sprintf("%s/%s/%d", githubhost.Web(repository), segment, record.Number)}
	if detail {
		item["body"] = record.Body
	}
	return item
}

func (viewer githubViewer) read(ctx context.Context, host, path string, authenticated bool) ([]byte, error) {
	const maxResponse = 8 << 20
	if authenticated {
		args := []string{"api", "--hostname", host, "--method", "GET", "-H", "Accept: application/vnd.github+json"}
		if host == githubhost.Public {
			args = append(args, "-H", "X-GitHub-Api-Version: 2026-03-10")
		}
		cmd, err := hostGitHubCommand(ctx, host, append(args, path)...)
		if err != nil {
			return nil, err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		if err = cmd.Start(); err != nil {
			return nil, err
		}
		data, readErr := io.ReadAll(io.LimitReader(out, maxResponse+1))
		out.Close()
		if err = cmd.Wait(); err != nil || readErr != nil || len(data) > maxResponse {
			return nil, errors.New("GitHub CLI에서 조회하지 못했습니다. 호스트 로그인을 확인하세요.")
		}
		return data, nil
	}
	if host != githubhost.Public {
		viewer.endpoint = githubhost.API(host)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", viewer.endpoint+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ez-code")
	req.Header.Set("Accept", "application/vnd.github+json")
	if host == githubhost.Public {
		req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	}
	client := *viewer.client
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) > 2 || r.URL.Scheme != "https" || r.URL.Host != req.URL.Host || r.URL.User != nil || !strings.HasPrefix(r.URL.String(), viewer.endpoint+"/") {
			return http.ErrUseLastResponse
		}
		return nil
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, errors.New("GitHub API에 연결할 수 없습니다.")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub 조회에 실패했습니다 (HTTP %d). 공개 접근 또는 호스트 로그인을 확인하세요.", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse {
		return nil, errors.New("GitHub 응답을 읽을 수 없습니다.")
	}
	return data, nil
}

func (s *State) githubRoutes(mux *http.ServeMux, viewer githubViewer) {
	s.githubHostRoutes(mux)
	mux.HandleFunc("POST /api/workspaces/{workspace}/github/{kind}", func(w http.ResponseWriter, r *http.Request) {
		kind := r.PathValue("kind")
		if kind != "issues" && kind != "pulls" {
			http.NotFound(w, r)
			return
		}
		var in struct {
			UseGitHubLogin    bool
			Page, Number      int
			State, Repository string
		}
		if !input(w, r, &in) {
			return
		}
		if in.Page == 0 {
			in.Page = 1
		}
		if in.State == "" {
			in.State = "open"
		}
		if in.Page < 1 || in.Page > 10000 || in.Number < 0 || in.State != "open" && in.State != "closed" && in.State != "all" {
			http.Error(w, "조회 범위를 확인하세요.", 400)
			return
		}
		_, ws, release, ok := s.acquireWorkspace(w, r)
		if !ok {
			return
		}
		defer release()
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		repo, err := workspaceRepository(ctx, ws)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if !s.checkGitHubRepository(w, r, repo, in.Repository) {
			return
		}
		host, slug := githubhost.Split(repo)
		read := func(path string) ([]byte, error) {
			if !s.registry.githubRegistered(ctx, host) {
				return nil, errGitHubUnregistered
			}
			return viewer.read(ctx, host, "/repos/"+slug+"/"+path, in.UseGitHubLogin)
		}
		const perPage = 30
		path := kind
		if in.Number != 0 {
			path += "/" + strconv.Itoa(in.Number)
		} else {
			path += "?" + url.Values{"state": {in.State}, "page": {strconv.Itoa(in.Page)}, "per_page": {strconv.Itoa(perPage)}, "sort": {"updated"}, "direction": {"desc"}}.Encode()
		}
		data, err := read(path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if in.Number != 0 {
			var item githubRecord
			if json.Unmarshal(data, &item) != nil || item.Number != in.Number {
				http.Error(w, "GitHub 응답을 확인할 수 없습니다.", http.StatusBadGateway)
				return
			}
			if kind == "issues" && len(item.PullRequest) > 0 {
				http.NotFound(w, r)
				return
			}
			view := item.view(repo, kind, true)
			// One extra row distinguishes exactly 20 from a partial answer.
			view["commentsUnavailable"] = true
			if rawComments, err := read("issues/" + strconv.Itoa(in.Number) + "/comments?per_page=21"); err == nil {
				var rows []struct {
					User struct {
						Login string `json:"login"`
					} `json:"user"`
					Body      string `json:"body"`
					CreatedAt string `json:"created_at"`
				}
				if json.Unmarshal(rawComments, &rows) == nil && rows != nil {
					delete(view, "commentsUnavailable")
					if len(rows) > 20 {
						view["moreComments"] = true
						rows = rows[:20]
					}
					comments := make([]obj, 0, len(rows))
					for _, c := range rows {
						comments = append(comments, obj{"author": c.User.Login, "body": c.Body, "createdAt": c.CreatedAt})
					}
					view["comments"] = comments
				}
			}
			// Best-effort fetch of PR CI check runs when head SHA is present
			if kind == "pulls" && validGitOID(item.Head.SHA) {
				view["checksUnavailable"] = true
				if rawChecks, err := read("commits/" + item.Head.SHA + "/check-runs?per_page=21"); err == nil {
					var payload struct {
						Total     int `json:"total_count"`
						CheckRuns []struct {
							Name       string `json:"name"`
							Status     string `json:"status"`
							Conclusion string `json:"conclusion"`
						} `json:"check_runs"`
					}
					if json.Unmarshal(rawChecks, &payload) == nil && payload.CheckRuns != nil {
						delete(view, "checksUnavailable")
						if len(payload.CheckRuns) > 20 || payload.Total > len(payload.CheckRuns) {
							view["moreChecks"] = true
							payload.CheckRuns = payload.CheckRuns[:min(20, len(payload.CheckRuns))]
						}
						checks := make([]obj, 0, len(payload.CheckRuns))
						for _, ck := range payload.CheckRuns {
							checks = append(checks, obj{"name": ck.Name, "status": ck.Status, "conclusion": ck.Conclusion})
						}
						view["checks"] = checks
					}
				}
			}
			writeJSON(w, obj{"repository": repo, "item": view})
			return
		}
		var rows []githubRecord
		if json.Unmarshal(data, &rows) != nil || rows == nil || len(rows) > perPage {
			http.Error(w, "GitHub 목록을 확인할 수 없습니다.", http.StatusBadGateway)
			return
		}
		items := make([]obj, 0, len(rows))
		for _, item := range rows {
			if item.Number > 0 && (kind != "issues" || len(item.PullRequest) == 0) {
				items = append(items, item.view(repo, kind, false))
			}
		}
		result := obj{"repository": repo, "items": items}
		if len(rows) == perPage {
			result["nextPage"] = in.Page + 1
		}
		writeJSON(w, result)
	})

	// Checkout a PR branch locally via host GitHub CLI
	mux.HandleFunc("POST /api/workspaces/{workspace}/github/pulls/checkout", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Number     int    `json:"number"`
			Repository string `json:"repository"`
		}
		if !input(w, r, &in) {
			return
		}
		if in.Number <= 0 {
			http.Error(w, "유효한 PR 번호를 지정하세요.", http.StatusBadRequest)
			return
		}
		_, ws, release, ok := s.lockWorkspace(w, r, true)
		if !ok {
			return
		}
		defer release()
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		// As for Pull: the user's filters run, the repository's own do not,
		// and files under one of those would be written as they are stored.
		if reason, err := gitBlocked(ctx, ws.Directory, gitGuard{remote: true, whole: true}); gitRefused(w, reason, err) {
			return
		}
		repo, err := workspaceRepository(ctx, ws)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if !s.checkGitHubRepository(w, r, repo, in.Repository) {
			return
		}
		host, _ := githubhost.Split(repo)
		// Never delegate repository selection to gh. The repo must match
		// the listing and the head judged below, including the host.
		args := []string{"pr", "checkout", strconv.Itoa(in.Number), "--repo", repo}
		// gh writes the files of the pull request's head, which is not here
		// before gh fetches it. Where a filter could refuse one of them, the
		// head is fetched first and every file of it is judged. gh fetches
		// the head again: a commit pushed to the pull request in the seconds
		// between is written without having been judged.
		what := gitGuard{remote: true}
		_, counted, err := what.counted(ctx, ws.Directory)
		if gitRefused(w, "", err) {
			return
		}
		if !counted.none() {
			head, out, err := fetchPullRequestHead(ctx, ws.Directory, in.Number)
			switch {
			case errors.As(err, new(gitRemoteRefusal)):
				http.Error(w, err.Error(), http.StatusConflict)
			case errors.Is(err, errGitRemoteEnv):
				http.Error(w, "Git 설정을 확인할 수 없어 원격 명령을 실행하지 않았습니다.", http.StatusBadGateway)
			case errors.Is(err, errGitRemoteFetch):
				gitRemoteFailed(w, out)
			case err != nil:
				gitUnavailable(w, err)
			}
			if err != nil {
				return
			}
			if reason, err := gitIncomingBlocked(ctx, ws.Directory, what, gitIncoming{tree: head}); gitRefused(w, reason, err) {
				return
			}
		}
		if !s.registry.githubRegistered(ctx, host) {
			http.Error(w, errGitHubUnregistered.Error(), http.StatusForbidden)
			return
		}
		cmd, err := workspaceGitHubCommand(ctx, ws.Directory, host, args...)
		if err != nil {
			http.Error(w, err.Error(), githubCommandStatus(err))
			return
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg == "" {
				msg = "PR 체크아웃에 실패했습니다. gh 로그인과 작업 트리 상태를 확인하세요."
			}
			http.Error(w, msg, http.StatusConflict)
			return
		}
		invalidateBranchCache(ws.Directory)
		branch := workspaceGitBranch(ws.Directory)
		s.mu.Lock()
		s.emit("", "projects", s.projectList())
		s.emit("", "workspace-changed", obj{"workspace": ws.ID, "kinds": []string{"files", "git"}, "branch": branch})
		s.mu.Unlock()
		writeJSON(w, obj{"ok": true, "branch": branch, "output": strings.TrimSpace(string(out))})
	})
}
