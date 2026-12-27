package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const defaultGitHubLatestReleaseURL = "https://api.github.com/repos/jihoon22-lee/ez-code/releases/latest"

var semverTagPattern = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:[-+].*)?$`)

type stagedReleaseInfo struct {
	Version string `json:"version"`
	Current bool   `json:"current"`
	HasBin  bool   `json:"hasBinary"`
	HasWeb  bool   `json:"hasWeb"`
	ModTime int64  `json:"modTime"`
}

type remoteReleaseInfo struct {
	Version     string `json:"version"`
	URL         string `json:"url,omitempty"`
	PublishedAt string `json:"publishedAt,omitempty"`
	Available   bool   `json:"available"`
	Error       string `json:"error,omitempty"`
}

func parseSemverTuple(v string) ([3]int, bool) {
	m := semverTagPattern.FindStringSubmatch(strings.TrimSpace(v))
	if len(m) != 4 {
		return [3]int{}, false
	}
	maj, err1 := strconv.Atoi(m[1])
	minV, err2 := strconv.Atoi(m[2])
	pat, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return [3]int{}, false
	}
	return [3]int{maj, minV, pat}, true
}

func isNewerSemver(candidate, current string) bool {
	c, ok1 := parseSemverTuple(candidate)
	cur, ok2 := parseSemverTuple(current)
	if !ok1 || !ok2 {
		return false
	}
	for i := range 3 {
		if c[i] != cur[i] {
			return c[i] > cur[i]
		}
	}
	return false
}

func listStagedReleases(root, currentVer string) []stagedReleaseInfo {
	relDir := filepath.Join(root, "releases")
	entries, err := os.ReadDir(relDir)
	if err != nil {
		return []stagedReleaseInfo{}
	}
	var out []stagedReleaseInfo
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !semverTagPattern.MatchString(name) {
			continue
		}
		full := filepath.Join(relDir, name)
		info, err := entry.Info()
		if err != nil {
			continue
		}
		_, binErr := os.Stat(filepath.Join(full, "bin", "ez-code"))
		_, webErr := os.Stat(filepath.Join(full, "web", "index.html"))
		normName := strings.TrimPrefix(name, "v")
		normCur := strings.TrimPrefix(currentVer, "v")
		out = append(out, stagedReleaseInfo{
			Version: name,
			Current: normName == normCur,
			HasBin:  binErr == nil,
			HasWeb:  webErr == nil,
			ModTime: info.ModTime().UnixMilli(),
		})
	}
	slices.SortFunc(out, func(a, b stagedReleaseInfo) int {
		if a.ModTime != b.ModTime {
			if b.ModTime > a.ModTime {
				return 1
			}
			return -1
		}
		return strings.Compare(b.Version, a.Version)
	})
	return out
}

func checkRemoteLatestRelease(ctx context.Context, currentVer string) remoteReleaseInfo {
	endpoint := strings.TrimSpace(os.Getenv("EZ_CODE_UPDATE_CHECK_URL"))
	if endpoint == "" {
		endpoint = defaultGitHubLatestReleaseURL
	}
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return remoteReleaseInfo{Error: "업데이트 확인 URL을 구성하지 못했습니다."}
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ez-code/"+currentVer)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return remoteReleaseInfo{Error: "원격 릴리스 서버에 연결하지 못했습니다."}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return remoteReleaseInfo{Error: "최신 릴리스 정보를 읽지 못했습니다 (HTTP " + strconv.Itoa(resp.StatusCode) + ")."}
	}
	var payload struct {
		TagName     string `json:"tag_name"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil || payload.TagName == "" {
		return remoteReleaseInfo{Error: "릴리스 응답 형식을 해석하지 못했습니다."}
	}
	baseline := currentVer
	if _, ok := parseSemverTuple(baseline); !ok {
		baseline = productVersion
	}
	return remoteReleaseInfo{
		Version:     payload.TagName,
		URL:         payload.HTMLURL,
		PublishedAt: payload.PublishedAt,
		Available:   isNewerSemver(payload.TagName, baseline),
	}
}

func (s *State) updateStatusSummary(allowDetached bool) obj {
	current := releaseVersion()
	if current == "" {
		current = "v" + productVersion
	}
	draining := false
	if s.admission != nil {
		draining = s.admission.isDraining()
	}
	// Reuse existing readiness logic via internal check.
	ready, blockers, detached := s.readinessSnapshot(allowDetached)
	return obj{
		"currentVersion":    current,
		"productVersion":    productVersion,
		"draining":          draining,
		"ready":             ready,
		"blockers":          blockers,
		"detachedTerminals": detached,
		"detachedSupported": true,
		"stagedReleases":    listStagedReleases(Root(), current),
	}
}

func (s *State) readinessSnapshot(allowDetached bool) (ready bool, blockers []string, detached int) {
	if s.terminals != nil {
		for _, t := range s.terminals.active() {
			if t.Detached {
				detached++
			}
		}
	}
	s.mu.Lock()
	activeSessions := 0
	pendingAttn := 0
	for _, row := range s.sessions {
		if row.Status == "running" {
			activeSessions++
		}
		if row.Attention.Permissions > 0 || row.Attention.Questions > 0 {
			pendingAttn++
		}
	}
	s.mu.Unlock()
	if activeSessions > 0 {
		blockers = append(blockers, "실행 중인 세션 "+strconv.Itoa(activeSessions)+"개")
	}
	if pendingAttn > 0 {
		blockers = append(blockers, "응답 대기 요청 "+strconv.Itoa(pendingAttn)+"개")
	}
	if s.terminals != nil {
		nonDetached := 0
		for _, t := range s.terminals.active() {
			if !allowDetached || !t.Detached {
				nonDetached++
			}
		}
		if nonDetached > 0 {
			blockers = append(blockers, "열린 터미널 "+strconv.Itoa(nonDetached)+"개")
		}
	}
	if blockers == nil {
		blockers = []string{}
	}
	return len(blockers) == 0, blockers, detached
}

func (s *State) updaterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/system/updates", func(w http.ResponseWriter, r *http.Request) {
		allowDetached := r.URL.Query().Get("allowDetachedTerminals") != "0"
		out := s.updateStatusSummary(allowDetached)
		if r.URL.Query().Get("checkRemote") == "1" {
			cur := str(out["currentVersion"])
			out["remote"] = checkRemoteLatestRelease(r.Context(), cur)
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, out)
	})
	mux.HandleFunc("POST /api/system/updates/drain", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if !input(w, r, &in) {
			return
		}
		if s.admission != nil {
			s.admission.setDrainState(in.Enabled)
		}
		writeJSON(w, s.updateStatusSummary(true))
	})
	mux.HandleFunc("POST /api/system/updates/stage", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Version string `json:"version"`
		}
		if !input(w, r, &in) {
			return
		}
		ver := strings.TrimSpace(in.Version)
		if !semverTagPattern.MatchString(ver) || strings.ContainsAny(ver, `/\..`) && strings.Contains(ver, "..") {
			http.Error(w, "올바른 시맨틱 버전 태그(예: v0.14.0)를 입력하세요.", http.StatusBadRequest)
			return
		}
		staged := listStagedReleases(Root(), releaseVersion())
		for _, item := range staged {
			if item.Version == ver || strings.TrimPrefix(item.Version, "v") == strings.TrimPrefix(ver, "v") {
				if !item.HasBin || !item.HasWeb {
					http.Error(w, "스테이징된 릴리스에 바이너리 또는 웹 번들이 누락되었습니다.", http.StatusConflict)
					return
				}
				summary := s.updateStatusSummary(true)
				summary["targetVersion"] = item.Version
				summary["compatible"] = true
				summary["command"] = "./scripts/dev release switch " + item.Version + " --drain"
				writeJSON(w, summary)
				return
			}
		}
		http.Error(w, "로컬 releases 디렉터리에서 해당 버전을 찾지 못했습니다. 먼저 ./scripts/dev release install로 설치하세요.", http.StatusNotFound)
	})
}
