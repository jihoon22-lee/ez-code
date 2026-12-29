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

// Keep copied arguments within the label syntax accepted by scripts/release.py.
// release activate verifies the manifest and its checksums before switching.
func stagedLabel(v string) bool {
	return validReleaseLabel(v) && !strings.Contains(v, "+") && !strings.HasSuffix(v, "-") && !strings.Contains(v, "..") && semverTagPattern.MatchString(v)
}

func stagedFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func listStagedReleases(root, currentVer string) []stagedReleaseInfo {
	relDir := filepath.Join(root, "releases")
	entries, err := os.ReadDir(relDir)
	if err != nil {
		return []stagedReleaseInfo{}
	}
	out := []stagedReleaseInfo{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !stagedLabel(name) {
			continue
		}
		full := filepath.Join(relDir, name)
		info, err := entry.Info()
		if err != nil {
			continue
		}
		web, webErr := os.Lstat(filepath.Join(full, "web"))
		normName := strings.TrimPrefix(name, "v")
		normCur := strings.TrimPrefix(currentVer, "v")
		out = append(out, stagedReleaseInfo{
			Version: name,
			Current: normName == normCur,
			HasBin:  stagedFile(filepath.Join(full, "ez-code")),
			HasWeb:  webErr == nil && web.IsDir() && stagedFile(filepath.Join(full, "web", "index.html")),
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
	if _, ok := parseSemverTuple(payload.TagName); !ok {
		return remoteReleaseInfo{Error: "릴리스 버전을 해석하지 못했습니다."}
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

func (s *State) updateStatusSummary(ctx context.Context, allowDetached, inspect bool) obj {
	current := releaseVersion()
	if current == "" {
		current = "v" + productVersion
	}
	// Checking active work contacts every Provider. The global banner and
	// settings opening use a local read only. Ask explicitly for readiness.
	blockers, detached := []string{}, 0
	if inspect {
		blockers, _, detached = s.collectUpdateBlockers(ctx, allowDetached)
	}
	mode := s.admission.mode()
	return obj{
		"currentVersion":    current,
		"productVersion":    productVersion,
		"mode":              mode,
		"draining":          mode == "paused" || mode == "draining",
		"readinessChecked":  inspect,
		"ready":             inspect && len(blockers) == 0,
		"blockers":          blockers,
		"detachedTerminals": detached,
		"detachedSupported": true,
		"stagedReleases":    listStagedReleases(Root(), current),
	}
}

func (s *State) updaterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/system/updates/state", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, obj{"mode": s.admission.mode()})
	})
	mux.HandleFunc("GET /api/system/updates", func(w http.ResponseWriter, r *http.Request) {
		allowDetached := r.URL.Query().Get("allowDetachedTerminals") != "0"
		out := s.updateStatusSummary(r.Context(), allowDetached, r.URL.Query().Get("summary") != "1")
		if r.URL.Query().Get("checkRemote") == "1" {
			cur := str(out["currentVersion"])
			out["remote"] = checkRemoteLatestRelease(r.Context(), cur)
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, out)
	})
	mux.HandleFunc("POST /api/system/updates/drain", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if !input(w, r, &in) {
			return
		}
		if in.Enabled == nil {
			http.Error(w, "일시 중지 여부를 선택하세요.", http.StatusBadRequest)
			return
		}
		if !s.admission.setDrainState(*in.Enabled) {
			http.Error(w, "다른 요청이나 버전 교체가 진행 중입니다. 상태를 확인한 뒤 다시 시도하세요.", http.StatusConflict)
			return
		}
		writeJSON(w, s.updateStatusSummary(r.Context(), true, false))
	})
	mux.HandleFunc("POST /api/system/updates/stage", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Version string `json:"version"`
		}
		if !input(w, r, &in) {
			return
		}
		ver := strings.TrimSpace(in.Version)
		if !stagedLabel(ver) {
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
				summary := s.updateStatusSummary(r.Context(), true, false)
				summary["targetVersion"] = item.Version
				summary["staged"] = true
				summary["command"] = "./scripts/dev release activate daemon " + item.Version + " --drain && ./scripts/dev release activate gateway " + item.Version
				writeJSON(w, summary)
				return
			}
		}
		http.Error(w, "로컬 releases 디렉터리에서 해당 버전을 찾지 못했습니다. 먼저 ./scripts/dev release stage로 릴리스를 준비하세요.", http.StatusNotFound)
	})
}
