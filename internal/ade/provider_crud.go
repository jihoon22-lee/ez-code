package ade

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"ez-code/internal/compat"
)

var validProviderID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

func writeProvidersJSON(configs []Config) error {
	path := filepath.Join(Root(), "providers.json")
	data, err := json.MarshalIndent(configs, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readProvidersJSON() ([]Config, error) {
	path := filepath.Join(Root(), "providers.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []Config{}, nil
	}
	if err != nil {
		return nil, err
	}
	var configs []Config
	if err := json.Unmarshal(raw, &configs); err != nil {
		return nil, err
	}
	return configs, nil
}

func ensureProfileDirs(profile string) error {
	if err := os.MkdirAll(profile, 0700); err != nil {
		return err
	}
	for _, sub := range []string{"home", "config", "data", "cache", "state", "runtime", "tmp"} {
		if err := os.MkdirAll(filepath.Join(profile, sub), 0700); err != nil {
			return err
		}
	}
	return nil
}

// pathsOverlap reports whether two resolved paths name the same directory or
// one lies inside the other.
func pathsOverlap(a, b string) bool {
	sep := string(filepath.Separator)
	return a == b || strings.HasPrefix(a, strings.TrimSuffix(b, sep)+sep) || strings.HasPrefix(b, strings.TrimSuffix(a, sep)+sep)
}

// userNativeDirs lists the user's own directories of OpenCode, Codex and Claude
// Code. Both the variable and the default location are listed, since either may
// be what the user's own tools read. The CLI that c is of the user's own uses
// its directory as they do, so that one is not among them.
func userNativeDirs(c Config) []string {
	var dirs []string
	home, _ := os.UserHomeDir()
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".config", "opencode"),
			filepath.Join(home, ".local", "share", "opencode"),
			filepath.Join(home, ".opencode"))
	}
	for _, own := range []struct{ protocol, folder, variable string }{{protocolCodex, ".codex", codexHome}, {protocolClaude, ".claude", claudeHome}} {
		if ownsProfile(c) && c.Protocol == own.protocol {
			continue
		}
		if home != "" {
			dirs = append(dirs, filepath.Join(home, own.folder))
		}
		if dir := os.Getenv(own.variable); filepath.IsAbs(dir) {
			dirs = append(dirs, dir)
		}
	}
	for _, key := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		if base := os.Getenv(key); filepath.IsAbs(base) {
			dirs = append(dirs, filepath.Join(base, "opencode"))
		}
	}
	return dirs
}

// ownsProfile: the user's own CLI, which works in the user's own profile and
// has no other there.
func ownsProfile(c Config) bool {
	return c.Management == "external" && (c.Protocol == protocolCodex || c.Protocol == protocolClaude)
}

// profileConflict explains why profile cannot be a new provider's profile, or
// returns "". The Daemon would otherwise find the overlap only at its next
// start and then mark both providers invalid; a profile that holds the
// instance root or the files of the user's own CLIs would let the provider
// rewrite them.
func profileConflict(c Config, configs []Config) string {
	profile := c.Profile
	path := resolveExistingPath(profile)
	for _, other := range configs {
		if !sharedAgentProfile(c, other) && other.Profile != "" && pathsOverlap(path, resolveExistingPath(other.Profile)) {
			return "Provider " + other.ID + "의 프로필 경로와 겹칩니다. 다른 프로필 경로를 입력하세요."
		}
	}
	// The default profiles live in the instance root's profiles folder; any
	// other place that is, holds or lies inside the root is refused.
	root := resolveExistingPath(Root())
	if pathsOverlap(path, root) && !strings.HasPrefix(path, filepath.Join(root, "profiles")+string(filepath.Separator)) {
		return "프로필 경로가 ez-code 인스턴스 디렉터리와 겹칩니다. 다른 프로필 경로를 입력하세요."
	}
	if home, _ := os.UserHomeDir(); home != "" && path == resolveExistingPath(home) {
		return "홈 디렉터리는 프로필 경로로 쓸 수 없습니다. 다른 프로필 경로를 입력하세요."
	}
	for _, dir := range userNativeDirs(c) {
		if pathsOverlap(path, resolveExistingPath(dir)) {
			return "프로필 경로가 사용자의 OpenCode, Codex 또는 Claude Code 디렉터리와 겹칩니다. 다른 프로필 경로를 입력하세요."
		}
	}
	return ""
}

// Version probes run while provider locks are held. Tests shorten them.
var (
	versionProbeTimeout       = 5 * time.Second
	nativeVersionProbeTimeout = 10 * time.Second
)

// A wrapper script can leave a child that inherited its stdout. This is how
// long that output is waited for once the probed executable itself is gone.
const versionProbeWaitDelay = time.Second

// probeVersion runs executable --version and returns its output.
func probeVersion(ctx context.Context, timeout time.Duration, executable string, env []string, dir string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "--version")
	cmd.Env = env
	cmd.Dir = dir
	cmd.WaitDelay = versionProbeWaitDelay
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrWaitDelay) {
		// The executable ended normally; what it printed is its answer.
		err = nil
	}
	return out, err
}

// detectOpenCodeVersion asks the executable for its version. OpenCode makes
// folders and writes a log under its home and temporary directory even for
// --version, so the probe gives it a private directory for both and removes it
// afterwards, never the temporary directory that other users share.
func detectOpenCodeVersion(ctx context.Context, executable string) string {
	home, err := os.MkdirTemp("", "ez-code-version-probe-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(home)
	out, err := probeVersion(ctx, versionProbeTimeout, executable, []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"TMPDIR=" + home,
		"LANG=C.UTF-8",
	}, "")
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(string(out))
	v = strings.TrimPrefix(v, "opencode v")
	v = strings.TrimPrefix(v, "v")
	return v
}

func (s *State) providerCRUDRoutes(mux *http.ServeMux, rootCtx context.Context, workspace, model string) {
	mux.HandleFunc("GET /api/providers/catalog", s.providerCatalog)
	mux.HandleFunc("GET /api/providers/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		c := s.control(r.PathValue("id"))
		if c == nil {
			http.NotFound(w, r)
			return
		}
		s.mu.Lock()
		problem := c.problem
		cfgID := c.config.ID
		s.mu.Unlock()
		writeJSON(w, obj{
			"id":    cfgID,
			"logs":  c.logs.Text(),
			"error": problem,
		})
	})

	register := func(w http.ResponseWriter, r *http.Request) {
		preview := r.URL.Path == "/api/providers/preview"
		var in struct {
			ID                      string            `json:"id"`
			Name                    string            `json:"name"`
			Version                 string            `json:"version"`
			Protocol                string            `json:"protocol"`
			Executable              string            `json:"executable"`
			Profile                 string            `json:"profile"`
			NativeConfig            string            `json:"nativeConfig"`
			Management              string            `json:"management"`
			PluginPolicy            string            `json:"pluginPolicy"`
			BoundaryPlugin          bool              `json:"boundaryPlugin"`
			StartupPolicy           string            `json:"startupPolicy"`
			Env                     map[string]string `json:"env"`
			AllowEnv                []string          `json:"allowEnv"`
			InheritPath             *bool             `json:"inheritPath"`
			EnableProjectConfig     *bool             `json:"enableProjectConfig"`
			TodoTool                *bool             `json:"todoTool"`
			TreatAs                 string            `json:"treatAs"`
			TrustSecurityBoundaries *bool             `json:"trustSecurityBoundaries"`
			Args                    []string          `json:"args"`
			StartNow                bool              `json:"startNow"`
		}
		if !input(w, r, &in) {
			return
		}
		in.ID = strings.TrimSpace(in.ID)
		in.Name = strings.TrimSpace(in.Name)
		in.Protocol = strings.TrimSpace(in.Protocol)
		if in.Protocol == "" {
			in.Protocol = protocolOpenCodeV2
		}
		if !validProviderProtocol(in.Protocol) {
			http.Error(w, "지원하는 프로토콜은 v2, omp-acp, pi-rpc, claude-code, codex-app-server, antigravity-acp, acp입니다.", 400)
			return
		}
		in.Executable = strings.TrimSpace(in.Executable)
		in.NativeConfig = strings.TrimSpace(in.NativeConfig)
		in.Profile = strings.TrimSpace(in.Profile)
		if !validTreatAs(w, in.TreatAs) {
			return
		}
		if !validProviderID.MatchString(in.ID) {
			http.Error(w, "Provider ID는 영문·숫자·._- 조합으로 입력하세요.", 400)
			return
		}
		if !filepath.IsAbs(in.Executable) {
			http.Error(w, "실행 파일의 절대 경로를 입력하세요.", 400)
			return
		}
		if info, err := os.Stat(in.Executable); err != nil || !info.Mode().IsRegular() {
			http.Error(w, "지정한 실행 파일을 찾을 수 없습니다.", 400)
			return
		}
		mgmt := strings.TrimSpace(in.Management)
		if mgmt == "" {
			mgmt = "external"
		}
		if in.Profile == "" {
			if isAgentProtocol(in.Protocol) && mgmt == "external" {
				in.Profile = defaultAgentProfile(in.Protocol)
				if c := (Config{Protocol: in.Protocol, Management: mgmt, Profile: in.Profile, Env: in.Env}); ownsProfile(c) {
					in.Profile = resolveAgentDir(c) // another account is another profile
				}
			}
			if in.Profile == "" {
				in.Profile = filepath.Join(Root(), "profiles", in.ID)
			}
		}
		if !filepath.IsAbs(in.Profile) {
			http.Error(w, "프로필 경로는 절대 경로여야 합니다.", 400)
			return
		}
		// "link/.." means the parent of the link's target to the system and
		// the link's own folder to the checks below. Only a path that means
		// the same to both is taken.
		if slices.Contains(strings.Split(in.Profile, string(filepath.Separator)), "..") {
			http.Error(w, "프로필 경로에 '..'을 쓸 수 없습니다. 실제 경로를 입력하세요.", 400)
			return
		}
		in.Profile = filepath.Clean(in.Profile)
		if !preview && in.Version == "" {
			in.Version = detectProviderVersion(r.Context(), in.Protocol, in.Executable)
			if in.Version == "" && in.Protocol != protocolACP { // that one says it when it starts
				http.Error(w, "실행 파일의 버전을 확인할 수 없습니다.", 400)
				return
			}
		}
		if in.Name == "" {
			in.Name = defaultProviderName(in.Protocol, in.Executable, in.Version)
		}
		cfg := Config{
			ID:                  in.ID,
			Name:                in.Name,
			Version:             in.Version,
			Protocol:            in.Protocol,
			Executable:          in.Executable,
			Profile:             in.Profile,
			Management:          mgmt,
			PluginPolicy:        in.PluginPolicy,
			BoundaryPlugin:      in.Protocol == protocolOpenCodeV2 && in.BoundaryPlugin,
			StartupPolicy:       in.StartupPolicy,
			Env:                 in.Env,
			AllowEnv:            in.AllowEnv,
			InheritPath:         in.InheritPath,
			EnableProjectConfig: in.EnableProjectConfig,
			TreatAs:             in.TreatAs,
			Args:                in.Args,
		}
		if in.Protocol == protocolOpenCodeV2 {
			// A profile of ez-code's own has nobody else to say it. One the
			// user shares keeps what its files say unless they ask.
			cfg.TodoTool = mgmt == "managed"
			if in.TodoTool != nil {
				cfg.TodoTool = *in.TodoTool
			}
			if in.TrustSecurityBoundaries != nil && *in.TrustSecurityBoundaries {
				cfg.TrustSecurityBoundaries = true
				if sv, ok := compat.ParseSemver(cfg.Version); ok && sv.Major > 0 {
					cfg.TrustSecurityMajor = sv.Major
				}
			}
		}
		if preview {
			if conflict := profileConflict(cfg, nil); conflict != "" {
				http.Error(w, conflict, http.StatusConflict)
				return
			}
			path, err := discoverStorage(r.Context(), cfg)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			_, statErr := os.Stat(path)
			writeJSON(w, obj{"sessionPath": path, "exists": statErr == nil})
			return
		}
		if !isAgentProtocol(cfg.Protocol) || in.NativeConfig != "" {
			nativeConfig, err := apiNativeConfig(cfg, in.NativeConfig)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			cfg.NativeConfig = nativeConfig
		}
		if _, err := externalEnvironment(cfg); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		s.providerFileMu.Lock()
		configs, err := readProvidersJSON()
		if err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "providers.json을 읽을 수 없습니다.", 500)
			return
		}
		for _, existing := range configs {
			if existing.ID == cfg.ID {
				s.providerFileMu.Unlock()
				http.Error(w, "이미 같은 ID의 Provider가 등록되어 있습니다.", http.StatusConflict)
				return
			}
		}
		// Nothing is created on disk until the profile is known to be free.
		if conflict := profileConflict(cfg, configs); conflict != "" {
			s.providerFileMu.Unlock()
			http.Error(w, conflict, http.StatusConflict)
			return
		}
		if !checkProviderStorage(w, r, &cfg, configs) {
			s.providerFileMu.Unlock()
			return
		}
		if cfg.Protocol == protocolClaude && cfg.Management == "external" {
			// Claude Code makes its folder itself when the user first runs it.
		} else if isAgentProtocol(cfg.Protocol) && cfg.Management == "external" {
			if err := os.MkdirAll(resolveAgentDir(cfg), 0700); err != nil {
				s.providerFileMu.Unlock()
				http.Error(w, "프로필 디렉터리를 준비할 수 없습니다.", 500)
				return
			}
		} else if err := ensureProfileDirs(cfg.Profile); err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "프로필 디렉터리를 준비할 수 없습니다.", 500)
			return
		}
		configs = append(configs, cfg)
		if err := s.bindStore(r.Context(), &cfg); err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "세션 저장소의 소유 범위를 확인할 수 없습니다.", http.StatusServiceUnavailable)
			return
		}
		if err := writeProvidersJSON(configs); err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "providers.json을 저장할 수 없습니다.", 500)
			return
		}
		s.keepCarriersNoting(configs)
		s.providerFileMu.Unlock()

		ctrl := &providerControl{config: cfg, lifecycle: "stopped", logs: newNativeLogBuffer()}
		p := inactiveProvider(cfg)
		s.mu.Lock()
		s.controls[cfg.ID] = ctrl
		s.providers[cfg.ID] = p
		s.emit("", "providers", s.providerViews())
		s.mu.Unlock()

		if in.StartNow {
			ctrl.op.Lock()
			ctrl.admission.Lock()
			s.publish(ctrl, p, "starting", "", Health{})
			launchErr := s.launch(rootCtx, ctrl, workspace, model)
			ctrl.admission.Unlock()
			ctrl.op.Unlock()
			if launchErr != nil {
				writeJSON(w, obj{"id": cfg.ID, "lifecycle": "failed", "error": launchErr.Error()})
				return
			}
			writeJSON(w, obj{"id": cfg.ID, "lifecycle": "running"})
			return
		}
		writeJSON(w, obj{"id": cfg.ID, "lifecycle": "stopped"})
	}
	mux.HandleFunc("POST /api/providers", register)
	mux.HandleFunc("POST /api/providers/preview", register)

	mux.HandleFunc("PATCH /api/providers/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		ctrl := s.control(id)
		if ctrl == nil {
			http.NotFound(w, r)
			return
		}
		var in struct {
			Name                    *string            `json:"name"`
			Executable              *string            `json:"executable"`
			NativeConfig            *string            `json:"nativeConfig"`
			PluginPolicy            *string            `json:"pluginPolicy"`
			BoundaryPlugin          *bool              `json:"boundaryPlugin"`
			StartupPolicy           *string            `json:"startupPolicy"`
			Env                     *map[string]string `json:"env"`
			AllowEnv                *[]string          `json:"allowEnv"`
			InheritPath             *bool              `json:"inheritPath"`
			EnableProjectConfig     *bool              `json:"enableProjectConfig"`
			TodoTool                *bool              `json:"todoTool"`
			TreatAs                 *string            `json:"treatAs"`
			TrustSecurityBoundaries *bool              `json:"trustSecurityBoundaries"`
			Args                    *[]string          `json:"args"`
		}
		if !input(w, r, &in) {
			return
		}
		if in.TreatAs != nil && !validTreatAs(w, *in.TreatAs) {
			return
		}
		if !ctrl.op.TryLock() {
			http.Error(w, "다른 Provider 작업이 진행 중입니다.", http.StatusConflict)
			return
		}
		defer ctrl.op.Unlock()

		ctrl.admission.Lock()
		defer ctrl.admission.Unlock()
		next := ctrl.config
		if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
			next.Name = strings.TrimSpace(*in.Name)
		}
		if in.Executable != nil {
			exe := strings.TrimSpace(*in.Executable)
			if !filepath.IsAbs(exe) {
				http.Error(w, "실행 파일은 절대 경로여야 합니다.", 400)
				return
			}
			next.Executable = exe
			if v := detectProviderVersion(r.Context(), next.Protocol, exe); v != "" {
				next.Version = v
			}
		}
		if in.NativeConfig != nil {
			// Clients send the value they were shown back with every edit. A
			// value that is already stored, such as an operator-owned path
			// registered with setup-dev-providers.py --config, stays as it is;
			// only a new value is validated, exactly like one given to POST.
			value := strings.TrimSpace(*in.NativeConfig)
			s.mu.Lock()
			shown := ""
			if p := s.providers[id]; p != nil {
				shown = p.NativeConfig
			}
			s.mu.Unlock()
			if value != next.NativeConfig && (value == "" || value != shown) {
				stored, err := apiNativeConfig(next, value)
				if err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				next.NativeConfig = stored
			}
		}
		if in.PluginPolicy != nil {
			next.PluginPolicy = strings.TrimSpace(*in.PluginPolicy)
		}
		if in.BoundaryPlugin != nil && next.Protocol == protocolOpenCodeV2 {
			next.BoundaryPlugin = *in.BoundaryPlugin
		}
		if in.StartupPolicy != nil {
			next.StartupPolicy = strings.TrimSpace(*in.StartupPolicy)
		}
		if in.Env != nil {
			next.Env = *in.Env
		}
		if in.AllowEnv != nil {
			next.AllowEnv = *in.AllowEnv
		}
		if in.InheritPath != nil {
			v := *in.InheritPath
			next.InheritPath = &v
		}
		if in.EnableProjectConfig != nil {
			v := *in.EnableProjectConfig
			next.EnableProjectConfig = &v
		}
		if in.TodoTool != nil {
			next.TodoTool = *in.TodoTool && next.Protocol == protocolOpenCodeV2
		}
		if in.TreatAs != nil {
			next.TreatAs = *in.TreatAs
		}
		if in.TrustSecurityBoundaries != nil {
			if *in.TrustSecurityBoundaries && (next.Protocol == "" || next.Protocol == protocolOpenCodeV2) {
				next.TrustSecurityBoundaries = true
				version := next.Version
				s.mu.Lock()
				if running := s.providers[id]; running != nil && running.Version != "" {
					version = running.Version
				}
				s.mu.Unlock()
				if sv, ok := compat.ParseSemver(version); ok && sv.Major > 0 {
					next.TrustSecurityMajor = sv.Major
				}
			} else {
				next.TrustSecurityBoundaries = false
				next.TrustSecurityMajor = 0
			}
		}
		if in.Args != nil {
			next.Args = *in.Args
		}
		if _, err := externalEnvironment(next); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}

		s.providerFileMu.Lock()
		configs, err := readProvidersJSON()
		if err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "providers.json을 읽을 수 없습니다.", 500)
			return
		}
		if !checkProviderStorage(w, r, &next, configs) {
			s.providerFileMu.Unlock()
			return
		}
		var cached providerSnapshot
		moved := storageIdentity(next) != storageIdentity(ctrl.config)
		if moved {
			s.mu.Lock()
			busy := ctrl.lifecycle != "stopped" && ctrl.lifecycle != "failed"
			s.mu.Unlock()
			if busy {
				s.providerFileMu.Unlock()
				http.Error(w, "세션 저장소를 변경하려면 Provider를 먼저 정지하세요.", http.StatusConflict)
				return
			}
			if s.registry != nil && s.registry.db != nil {
				if err := s.persistProvider(id, false); err != nil {
					s.providerFileMu.Unlock()
					http.Error(w, "기존 저장소의 세션 상태를 저장할 수 없습니다.", http.StatusServiceUnavailable)
					return
				}
			}
			if err := s.bindStore(r.Context(), &next); err != nil {
				s.providerFileMu.Unlock()
				http.Error(w, "새 저장소의 소유 범위를 확인할 수 없습니다.", http.StatusServiceUnavailable)
				return
			}
			if s.registry != nil && s.registry.db != nil {
				cached, err = s.readProviderSnapshot(inactiveProvider(next))
				if err != nil {
					s.providerFileMu.Unlock()
					http.Error(w, "새 저장소의 세션 상태를 읽을 수 없습니다.", http.StatusServiceUnavailable)
					return
				}
			}
		}
		found := false
		for i := range configs {
			if configs[i].ID == id {
				configs[i] = next
				found = true
				break
			}
		}
		if !found {
			configs = append(configs, next)
		}
		if err := writeProvidersJSON(configs); err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "providers.json을 저장할 수 없습니다.", 500)
			return
		}
		s.keepCarriersNoting(configs)
		s.providerFileMu.Unlock()

		s.mu.Lock()
		ctrl.config = next
		if moved {
			s.detachProviderStore(id)
			ctrl.lastSeen = 0
			ctrl.problem = ""
		}
		// Never mutate an active running *Provider struct in-place (monitor/refresh read it lock-free).
		// When stopped/failed, swap in a fresh inactiveProvider; when running, providerViews() reads ctrl.config metadata.
		if ctrl.lifecycle != "running" && ctrl.lifecycle != "starting" && ctrl.lifecycle != "restarting" {
			s.providers[id] = inactiveProvider(next)
			if moved {
				cached.apply(s, s.providers[id], ctrl)
			}
		}
		s.emit("", "providers", s.providerViews())
		if moved {
			s.emit("", "resync", nil)
		}
		s.mu.Unlock()
		writeJSON(w, obj{"id": id, "updated": true})
	})

	mux.HandleFunc("DELETE /api/providers/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		ctrl := s.control(id)
		if ctrl == nil {
			http.NotFound(w, r)
			return
		}
		if !ctrl.op.TryLock() {
			http.Error(w, "다른 Provider 작업이 진행 중입니다.", http.StatusConflict)
			return
		}
		defer ctrl.op.Unlock()
		ctrl.admission.Lock()
		defer ctrl.admission.Unlock()

		s.mu.Lock()
		phase := ctrl.lifecycle
		s.mu.Unlock()
		if phase == "running" || phase == "starting" || phase == "restarting" {
			http.Error(w, "실행 중인 Provider는 먼저 종료한 뒤 삭제하세요.", http.StatusConflict)
			return
		}

		s.providerFileMu.Lock()
		configs, err := readProvidersJSON()
		if err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "providers.json을 읽을 수 없습니다.", 500)
			return
		}
		filtered := make([]Config, 0, len(configs))
		for _, cfg := range configs {
			if cfg.ID != id {
				filtered = append(filtered, cfg)
			}
		}
		// Reusing a Provider ID must not revive its old user's grants.
		if s.registry != nil {
			if _, err := s.registry.db.ExecContext(r.Context(), "DELETE FROM project_boundary_grants WHERE provider=?", id); err != nil {
				s.providerFileMu.Unlock()
				http.Error(w, "Provider의 프로젝트 권한을 정리하지 못했습니다.", 500)
				return
			}
		}
		if err := writeProvidersJSON(filtered); err != nil {
			s.providerFileMu.Unlock()
			http.Error(w, "providers.json을 저장할 수 없습니다.", 500)
			return
		}
		s.keepCarriersNoting(filtered)
		s.providerFileMu.Unlock()

		s.mu.Lock()
		ctrl.cancelRestart()
		delete(s.controls, id)
		delete(s.providers, id)
		delete(s.health, id)
		s.detachProviderStore(id)
		maps.DeleteFunc(s.scopeLocks, func(scope string, _ *scopeRefresh) bool { return strings.HasPrefix(scope, id+"~") })
		maps.DeleteFunc(s.scopeNews, func(scope string, _ int) bool { return strings.HasPrefix(scope, id+"~") })
		s.emit("", "providers", s.providerViews())
		s.mu.Unlock()
		s.eventCounts.forget(id)
		w.WriteHeader(http.StatusNoContent)
	})
	s.providerConfigRoutes(mux)
}

// Caller holds State.mu. The durable rows are retained for a return to
// this store. Remove transient state keyed by the public session key.
func (s *State) detachProviderStore(id string) {
	for key, row := range s.sessions {
		if row.Provider == id {
			s.detachSession(key)
		}
	}
	for key := range s.deliveries {
		if strings.HasPrefix(key.Session, id+"~") {
			delete(s.deliveries, key)
		}
	}
	for key := range s.a2aMarks {
		if strings.HasPrefix(key, id+"~") {
			delete(s.a2aMarks, key)
		}
	}
	for key := range s.progress {
		if strings.HasPrefix(key, id+"~") {
			delete(s.progress, key)
		}
	}
	for _, dirty := range []map[string]bool{s.a2aDirty, s.progressDirty, s.dirtyExecutions} {
		for key := range dirty {
			if strings.HasPrefix(key, id+"~") {
				delete(dirty, key)
			}
		}
	}
	delete(s.cacheDirty, id)

}

// validTreatAs accepts no choice or a pinned version. What the choice turns
// on is decided when the Provider starts (examineDistribution).
func validTreatAs(w http.ResponseWriter, value string) bool {
	if _, ok := pinnedNative(value); value != "" && !ok {
		http.Error(w, "'고정 버전과 같게 취급'에는 확인한 버전("+strings.Join(nativePinVersions(), ", ")+") 가운데 하나를 고르세요.", 400)
		return false
	}
	return true
}

func checkProviderStorage(w http.ResponseWriter, r *http.Request, c *Config, configs []Config) bool {
	path, err := discoverStorage(r.Context(), *c)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return false
	}
	c.SessionPath = path
	if conflict := storageConflict(*c, configs); conflict != "" {
		http.Error(w, conflict, http.StatusConflict)
		return false
	}
	if !isAgentProtocol(c.Protocol) && c.Management == "external" && len(c.Env) > 0 && c.Env["OPENCODE_DB"] == "" {
		if _, err := os.Stat(path); err == nil {
			if _, err := os.Stat(nativeIdentityPath(*c)); errors.Is(err, os.ErrNotExist) {
				http.Error(w, "기존 DB를 사용하려면 OPENCODE_DB에 해당 파일을 직접 지정하세요.", http.StatusConflict)
				return false
			}
		}
	}
	return true
}
