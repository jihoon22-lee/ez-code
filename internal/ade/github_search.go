package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"ez-code/internal/githubhost"
)

type repositoryMatch struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Private     bool   `json:"private"`
}

func (s *State) searchRepositories(w http.ResponseWriter, r *http.Request) {
	var inputBody struct {
		Query, GitHubHost string
		UseGitHubLogin    bool
	}
	if !input(w, r, &inputBody) {
		return
	}
	if !inputBody.UseGitHubLogin {
		http.Error(w, "호스트의 GitHub 로그인을 사용하도록 선택하세요.", http.StatusForbidden)
		return
	}
	host, ok := s.selectedGitHub(w, r, inputBody.GitHubHost)
	if !ok {
		return
	}
	query := strings.TrimSpace(inputBody.Query)
	if len(query) > 200 || strings.ContainsAny(query, "\n\r\x00") {
		http.Error(w, "검색어를 확인하세요.", 400)
		return
	}
	args := []string{"search", "repos", "--limit", "30", "--json", "fullName,description,isPrivate", "--", query}
	if query == "" {
		args = []string{"repo", "list", "--limit", "30", "--json", "nameWithOwner,description,isPrivate"}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	cmd, err := hostGitHubCommand(ctx, host, args...)
	if err != nil {
		http.Error(w, "GitHub CLI 홈 디렉터리를 찾을 수 없습니다.", http.StatusServiceUnavailable)
		return
	}
	raw, err := cmd.Output()
	if err != nil {
		http.Error(w, "GitHub 저장소를 조회하지 못했습니다. 호스트의 GitHub CLI 설치와 로그인을 확인하세요.", http.StatusBadGateway)
		return
	}
	var matches []struct {
		FullName, NameWithOwner, Description string
		IsPrivate                            bool
	}
	if json.Unmarshal(raw, &matches) != nil {
		http.Error(w, "GitHub 저장소 목록을 읽을 수 없습니다.", http.StatusBadGateway)
		return
	}
	result := make([]repositoryMatch, 0, len(matches))
	for _, m := range matches {
		name := m.FullName
		if query == "" {
			name = m.NameWithOwner
		}
		if _, err := repositoryName(name); err != nil {
			continue
		}
		result = append(result, repositoryMatch{name, m.Description, m.IsPrivate})
	}
	writeJSON(w, obj{"repositories": result})
}

func hostGitHubCommand(ctx context.Context, host string, args ...string) (*exec.Cmd, error) {
	if domain, err := githubhost.Domain(host); err != nil || domain != host {
		return nil, githubhost.ErrHost
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	config := os.Getenv("GH_CONFIG_DIR")
	if config == "" {
		config = filepath.Join(home, ".config", "gh")
	}
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = "/" // No repository may select the account or override the chosen host.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GH_CONFIG_DIR=" + config, "GH_HOST=" + host, "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "LANG=C.UTF-8"}
	return cmd, nil
}
