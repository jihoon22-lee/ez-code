package ade

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// detectedCLI describes an installed official agent CLI found on PATH or
// standard user binary directories. Detection is strictly read-only and never
// inspects, reads, copies, or stores authentication or profile files.
type detectedCLI struct {
	Kind       string `json:"kind"`
	Protocol   string `json:"protocol"`
	Label      string `json:"label"`
	Binary     string `json:"binary"`
	Found      bool   `json:"found"`
	Path       string `json:"path,omitempty"`
	Version    string `json:"version,omitempty"`
	Registered bool   `json:"registered"`
}

type suggestedProject struct {
	Directory string `json:"directory"`
	Name      string `json:"name"`
	IsGit     bool   `json:"isGit"`
}

type onboardingCandidate struct {
	kind     string
	protocol string
	label    string
	binary   string
	verArgs  []string
}

var onboardingCandidates = []onboardingCandidate{
	{kind: "opencode", protocol: protocolOpenCodeV2, label: "OpenCode", binary: "opencode", verArgs: []string{"--version"}},
	{kind: "claude-code", protocol: protocolClaude, label: "Claude Code", binary: "claude", verArgs: []string{"--version"}},
	{kind: "codex", protocol: protocolCodex, label: "Codex CLI", binary: "codex", verArgs: []string{"--version"}},
	{kind: "pi", protocol: protocolPiRPC, label: "Pi Agent", binary: "pi", verArgs: []string{"--version"}},
	{kind: "omp", protocol: protocolOMPACP, label: "Oh-My-Pi (OMP)", binary: "omp", verArgs: []string{"--version"}},
	{kind: "agy", protocol: protocolAntigravity, label: "Antigravity CLI", binary: "agy", verArgs: []string{"--version"}},
	{kind: "gemini", protocol: protocolACP, label: "Gemini CLI", binary: "gemini", verArgs: []string{"--version"}},
}

func onboardingSearchDirs() []string {
	var dirs []string
	seen := map[string]bool{}
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" || seen[d] {
			return
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		add(p)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, sub := range []string{
			".local/bin",
			".opencode/bin",
			".bun/bin",
			".npm-global/bin",
			".cargo/bin",
			"bin",
		} {
			add(filepath.Join(home, sub))
		}
	}
	add("/usr/local/bin")
	add("/usr/bin")
	return dirs
}

func findExecutableInDirs(name string, dirs []string) string {
	for _, dir := range dirs {
		full := filepath.Join(dir, name)
		info, err := os.Stat(full)
		if err != nil || info.IsDir() {
			continue
		}
		if info.Mode()&0o111 != 0 {
			return full
		}
	}
	return ""
}

func probeCLIVersion(ctx context.Context, binaryPath string, args []string) string {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, binaryPath, args...)
	cmd.Env = []string{
		"PATH=" + strings.Join(onboardingSearchDirs(), string(os.PathListSeparator)),
		"LANG=C",
		"LC_ALL=C",
		"NO_COLOR=1",
	}
	if home := os.Getenv("HOME"); home != "" {
		cmd.Env = append(cmd.Env, "HOME="+home)
	}
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return ""
	}
	first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	first = strings.TrimSpace(first)
	if len(first) > 80 {
		first = first[:80]
	}
	return first
}

func (s *State) detectOnboarding(ctx context.Context, dirs []string, skipVersionProbe bool) obj {
	s.mu.Lock()
	projectsCount := len(s.projects)
	registeredProjects := map[string]bool{}
	for _, p := range s.projects {
		registeredProjects[resolveExistingPath(p.Directory)] = true
		for _, ws := range p.Workspaces {
			registeredProjects[resolveExistingPath(ws.Directory)] = true
		}
	}
	registeredProtocols := map[string]bool{}
	runningProviders := 0
	for id, ctrl := range s.controls {
		registeredProtocols[ctrl.config.Protocol] = true
		if ctrl.lifecycle == "running" || s.providers[id] != nil {
			runningProviders++
		}
	}
	for _, p := range s.providers {
		registeredProtocols[p.Config.Protocol] = true
	}
	s.mu.Unlock()

	clis := make([]detectedCLI, 0, len(onboardingCandidates))
	for _, c := range onboardingCandidates {
		item := detectedCLI{
			Kind:       c.kind,
			Protocol:   c.protocol,
			Label:      c.label,
			Binary:     c.binary,
			Registered: registeredProtocols[c.protocol],
		}
		if path := findExecutableInDirs(c.binary, dirs); path != "" {
			item.Found = true
			item.Path = path
			if !skipVersionProbe {
				item.Version = probeCLIVersion(ctx, path, c.verArgs)
			}
		}
		clis = append(clis, item)
	}

	var suggested *suggestedProject
	if cwd := strings.TrimSpace(os.Getenv("EZ_CODE_LAUNCH_CWD")); cwd != "" {
		if info, err := os.Stat(cwd); err == nil && info.IsDir() {
			resolved := resolveExistingPath(cwd)
			if !registeredProjects[resolved] {
				_, gitErr := os.Stat(filepath.Join(resolved, ".git"))
				suggested = &suggestedProject{
					Directory: resolved,
					Name:      filepath.Base(resolved),
					IsGit:     gitErr == nil,
				}
			}
		}
	}

	out := obj{
		"detectedCLIs":     clis,
		"needsOnboarding":  projectsCount == 0 || runningProviders == 0,
		"projectsCount":    projectsCount,
		"runningProviders": runningProviders,
	}
	if suggested != nil {
		out["suggestedProject"] = suggested
	}
	return out
}

func (s *State) onboardingRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/onboarding/detect", func(w http.ResponseWriter, r *http.Request) {
		skipProbe := r.URL.Query().Get("fast") == "1" || slices.Contains([]string{"1", "true"}, os.Getenv("EZ_CODE_TEST_FAST_ONBOARDING"))
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, s.detectOnboarding(r.Context(), onboardingSearchDirs(), skipProbe))
	})
}
