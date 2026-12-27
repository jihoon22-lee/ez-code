package ade

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// runningDaemon is the State of the Daemon this process runs, for the few
// places that see a failure without a State at hand (nativeError). Tests that
// build a State of their own leave it nil, and those places note nothing.
var runningDaemon atomic.Pointer[State]

// diagnosticsRoutes serves what the diagnostics screen and scripts/dev
// diagnose read. GET only: any other method counts as activity after an
// update and would hold back an automatic rollback. (The store's copy
// request in storeRoutes is a POST that admission does not count.)
func (s *State) diagnosticsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/diagnostics", s.diagnostics)
}

// Provider fields that hold no text from outside ez-code. "error" is left
// out: it can end with a Provider's last output line.
// distribution says whether the executable is a pinned official file, which
// pinned version it is treated as and what its schema lacks: contract entry
// names and fixed texts, no paths.
var diagnosticProviderFields = []string{"id", "protocol", "version", "lifecycle", "health", "restarts", "nextRestartAt", "lastSeen", "catalogState", "distribution", "compatibility"}

func (s *State) diagnostics(w http.ResponseWriter, r *http.Request) {
	out := obj{"generatedAt": time.Now().UnixMilli()}
	out["daemon"] = obj{
		"version": releaseVersion(), "pid": os.Getpid(), "startedAt": s.startedAt,
		"goVersion": runtime.Version(), "isolated": isolatedInstanceRoot(),
	}
	statuses := map[string]int{}
	attention := obj{"permissions": 0, "questions": 0}
	jobs := 0
	s.mu.Lock()
	providers := []obj{}
	var ids []string
	for _, view := range s.providerViews() {
		// By JSON name, so the report repeats the row the screens get.
		data, _ := json.Marshal(view)
		var all obj
		_ = json.Unmarshal(data, &all)
		row := obj{}
		for _, field := range diagnosticProviderFields {
			if value, ok := all[field]; ok {
				row[field] = value
			}
		}
		providers = append(providers, row)
		ids = append(ids, view.ID)
	}
	permissions, questions := 0, 0
	for key, row := range s.sessions {
		statuses[row.Status]++
		permissions += row.Attention.Permissions
		questions += row.Attention.Questions
		if record := s.executions[key]; record != nil {
			p := s.providers[row.Provider]
			for _, e := range record.tracker.rows {
				if e.Kind == "job" && p != nil && e.Epoch == p.epoch && executionActive(e.Status) {
					jobs++
				}
			}
		}
	}
	s.mu.Unlock()
	attention["permissions"], attention["questions"] = permissions, questions
	activity := obj{"sessions": statuses, "attention": attention, "jobs": jobs, "queue": s.queueCounts(r)}
	if s.terminals != nil {
		activity["terminals"] = len(s.terminals.active())
	}
	if s.surfaces != nil {
		activity["surfaceInput"] = s.surfaces.hasPending("", "")
	}
	out["providers"] = providers
	// The Native events of each registered Provider by type, since the
	// Daemon started: names and numbers only (native-event-counts-v1).
	slices.Sort(ids)
	out["nativeEvents"] = obj{"since": s.startedAt, "providers": s.eventCounts.view(ids)}
	out["activity"] = activity
	if s.usage != nil {
		out["usage"] = obj{"unreadableSessions": len(s.usage.unreadable())}
	}
	if s.telemetry != nil {
		out["telemetry"] = s.telemetry.status(r.Context())
	}
	if s.push != nil {
		out["push"] = s.push.status(r.Context())
	}
	if s.registry != nil {
		out["store"] = s.storeStatus()
	}
	out["crashes"] = crashRecords(Root())
	out["resources"] = resourceLimiterStatus()
	if report := supervisorReport(Root()); report != nil {
		out["supervisor"] = report
	}
	out["events"] = s.diag.recent(100)
	writeJSON(w, out)
}

// queueCounts counts queued prompts by state. The text is never read.
func (s *State) queueCounts(r *http.Request) obj {
	counts := obj{}
	if s.registry == nil {
		return counts
	}
	rows, err := s.registry.db.QueryContext(r.Context(), "SELECT state, count(*) FROM prompt_queue GROUP BY state")
	if err != nil {
		counts["unreadable"] = true
		return counts
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var n int
		if rows.Scan(&state, &n) == nil {
			counts[state] = n
		}
	}
	return counts
}

// releaseVersion is the version of the release this executable belongs to,
// from the manifest next to it, or "development" for a build of a checkout.
func releaseVersion() string {
	executable, err := os.Executable()
	if err != nil {
		return "development"
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(executable), "manifest.json"))
	if err != nil {
		return "development"
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &manifest) != nil || !validReleaseLabel(manifest.Version) {
		return "development"
	}
	return manifest.Version
}

func validReleaseLabel(label string) bool {
	if label == "" || len(label) > 64 {
		return false
	}
	for _, r := range label {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_' || r == '+') {
			return false
		}
	}
	return true
}

type crashSummary struct {
	Role string `json:"role"`
	At   int64  `json:"at"`
	Kind string `json:"kind"` // handler-panic, lock-stall or runtime
}

// crashRecords lists the crash records of both roles: when and what kind.
// The rest of a record (stacks, a panic value) stays in the file.
func crashRecords(root string) []crashSummary {
	out := []crashSummary{}
	for _, role := range []string{"daemon", "gateway"} {
		for _, name := range []string{role + "-crash.log", role + "-crash.log.1"} {
			if record, ok := readCrashRecord(filepath.Join(root, name), role); ok {
				out = append(out, record)
			}
		}
	}
	slices.SortFunc(out, func(a, b crashSummary) int { return cmp.Compare(b.At, a.At) })
	return out
}

func readCrashRecord(path, role string) (crashSummary, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return crashSummary{}, false
	}
	file, err := os.Open(path)
	if err != nil {
		return crashSummary{}, false
	}
	defer file.Close()
	line, _ := bufio.NewReader(file).ReadString('\n')
	record := crashSummary{Role: role, At: info.ModTime().UnixMilli(), Kind: "runtime"}
	// recordFatal writes "<RFC 3339 time> pid <n>: <reason>".
	stamp, rest, found := strings.Cut(line, " pid ")
	if found {
		if at, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
			record.At = at.UnixMilli()
		}
		_, reason, _ := strings.Cut(rest, ": ")
		switch {
		case strings.HasPrefix(reason, "handler panic"):
			record.Kind = "handler-panic"
		case strings.Contains(reason, " held for "):
			record.Kind = "lock-stall"
		}
	}
	return record, true
}

// supervisorCode is the shape of a reason code the supervisor writes.
var supervisorCode = regexp.MustCompile(`^[a-z][a-z-]{0,39}$`)

// supervisorReport is what the supervisor last wrote, without the paths
// its notes may name.
func supervisorReport(root string) obj {
	raw, err := os.ReadFile(filepath.Join(root, "supervisor.json"))
	if err != nil {
		return nil
	}
	var report struct {
		Updated       float64           `json:"updated"`
		Roles         map[string]string `json:"roles"`
		RoleCodes     map[string]string `json:"roleCodes"`
		StandingBy    string            `json:"standingBy"`
		StandingCode  string            `json:"standingByCode"`
		DaemonAnswers *bool             `json:"daemonAnswers"`
	}
	if json.Unmarshal(raw, &report) != nil {
		return nil
	}
	out := obj{"updated": int64(report.Updated * 1000)}
	roles := obj{}
	for role, note := range report.Roles {
		if role == "daemon" || role == "gateway" {
			roles[role] = scrubPaths(note, root)
		}
	}
	out["roles"] = roles
	// The codes are the supervisor's own tokens; the screen turns them into
	// words. Anything of another shape is dropped, and a record that has none
	// (an older supervisor wrote it) stays without.
	if report.RoleCodes != nil {
		codes := obj{}
		for role, code := range report.RoleCodes {
			if (role == "daemon" || role == "gateway") && supervisorCode.MatchString(code) {
				codes[role] = code
			}
		}
		out["roleCodes"] = codes
	}
	if report.StandingBy != "" {
		out["standingBy"] = scrubPaths(report.StandingBy, root)
		if supervisorCode.MatchString(report.StandingCode) {
			out["standingByCode"] = report.StandingCode
		}
	}
	if report.DaemonAnswers != nil {
		out["daemonAnswers"] = *report.DaemonAnswers
	}
	return out
}

// scrubPaths replaces the instance root and the home directory in text
// ez-code wrote itself, as written and with links resolved (the scripts
// resolve the root, a Daemon started from a shell may not), the longest
// first.
func scrubPaths(text, root string) string {
	labels := map[string]string{}
	add := func(path, label string) {
		if path == "" || path == "/" || path == "." {
			return
		}
		if _, ok := labels[path]; !ok {
			labels[path] = label
		}
		if resolved, err := filepath.EvalSymlinks(path); err == nil && resolved != "/" {
			if _, ok := labels[resolved]; !ok {
				labels[resolved] = label
			}
		}
	}
	add(root, "<root>")
	if home, err := os.UserHomeDir(); err == nil {
		add(home, "~")
	}
	paths := slices.Collect(maps.Keys(labels))
	slices.SortFunc(paths, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	for _, path := range paths {
		text = strings.ReplaceAll(text, path, labels[path])
	}
	return text
}

// nativeRouteWords are the words ez-code's Native request paths are made of.
// Any other path segment (a session, message or job ID, an MCP server name)
// is shown as {}.
var nativeRouteWords = map[string]bool{}

func init() {
	for _, word := range strings.Fields(`api app session sessions message messages part parts experimental job jobs
		cancel mcp permission permissions question questions prompt prompt_async abort interrupt event events
		config provider providers agent agents command commands file files find global health model models skill
		skills tool tools plugin plugins summary share revert unrevert fork children todo diff status reply form
		forms shell init log path project projects vcs lsp formatter auth mode modes checkout`) {
		nativeRouteWords[word] = true
	}
}

func nativePathShape(path string) string {
	path, _, _ = strings.Cut(path, "?")
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if segment != "" && !nativeRouteWords[segment] {
			segments[i] = "{}"
		}
	}
	return strings.Join(segments, "/")
}

// noteNativeFailure records a Native request that failed a browser request.
// Only the method, the shape of the path and the status are kept: Native's
// error text can repeat what was sent.
func noteNativeFailure(err error) {
	s := runningDaemon.Load()
	// A browser that went away (a reload, another session opened) ends its
	// request this way; nothing failed at the Provider.
	if s == nil || errors.Is(err, context.Canceled) {
		return
	}
	var response *nativeHTTPError
	var transport *nativeTransportError
	switch {
	case errors.As(err, &response):
		// A refusal of the request (4xx) is worth a look; a Provider that
		// failed it (5xx) or could not be reached is an error.
		level := "warn"
		if response.status >= 500 {
			level = "error"
		}
		s.note(level, "native.request", diagEvent{
			Provider: response.provider, Status: response.status,
			Message: fmt.Sprintf("Provider 요청이 실패했습니다: %s %s (HTTP %d)", response.method, nativePathShape(response.path), response.status),
		})
	case errors.As(err, &transport):
		reason := "연결 실패"
		if transport.timeout() {
			reason = "응답 시간 초과"
		}
		s.note("error", "native.request", diagEvent{
			Provider: transport.provider,
			Message:  fmt.Sprintf("Provider 요청이 실패했습니다: %s %s (%s)", transport.method, nativePathShape(transport.path), reason),
		})
	}
}
