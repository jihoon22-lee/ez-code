package ade

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const agentHome = "PI_CODING_AGENT_DIR"
const piSessions = "PI_CODING_AGENT_SESSION_DIR"
const claudeHome = "CLAUDE_CONFIG_DIR"
const codexHome = "CODEX_HOME"

// agentHomeVariable tells the CLI where its profile is.
func agentHomeVariable(protocol string) string {
	switch protocol {
	case protocolClaude:
		return claudeHome
	case protocolCodex:
		return codexHome
	}
	return agentHome
}

var userVariable = regexp.MustCompile(`\$USER\b|\$\{USER\}`)

func pathValue(c Config, key string) string {
	v := c.Env[key]
	if strings.Contains(v, "$") {
		u, err := user.Current()
		if err != nil {
			return ""
		}
		v = userVariable.ReplaceAllStringFunc(v, func(string) string { return u.Username })
	}
	return v
}

func validatePathEnv(c Config) error {
	for k := range c.Env {
		allowed := false
		switch k {
		case "HOME":
			allowed = !plainACP(c.Protocol)
		case "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME":
			allowed = c.Protocol != protocolPiRPC && c.Protocol != protocolClaude && c.Protocol != protocolCodex && !plainACP(c.Protocol)
		case "XDG_CONFIG_HOME", "OPENCODE_DB":
			allowed = !isAgentProtocol(c.Protocol)
		case agentHome:
			allowed = keepsSessionFiles(c.Protocol)
		case claudeHome:
			allowed = c.Protocol == protocolClaude
		case codexHome:
			allowed = c.Protocol == protocolCodex
		case piSessions:
			allowed = c.Protocol == protocolPiRPC
		}
		if !allowed {
			return fmt.Errorf("지원하지 않는 경로 환경 변수입니다: %s", k)
		}
		v := pathValue(c, k)
		if !filepath.IsAbs(v) || strings.ContainsAny(v, "$\x00\r\n") || slices.Contains(strings.Split(v, "/"), "..") || filepath.Clean(v) == "/" {
			return fmt.Errorf("%s에 절대 경로를 입력하세요. 사용자명은 $USER로 지정할 수 있습니다.", k)
		}
	}
	return nil
}

// The same path environment drives discovery, Native launch and MCP probes.
// Keep the daemon's private runtime/temp directories even for a custom HOME.
func providerPaths(c Config) map[string]string {
	paths := map[string]string{}
	if isAgentProtocol(c.Protocol) && c.Management == "external" {
		paths["HOME"], _ = os.UserHomeDir()
		paths["TMPDIR"] = os.TempDir()
		if c.Profile != "" {
			paths["EZ_CODE_PROVIDER_PROFILE"] = c.Profile
		}
	} else {
		for key, folder := range map[string]string{"HOME": "home", "XDG_CONFIG_HOME": "config", "XDG_DATA_HOME": "data", "XDG_CACHE_HOME": "cache", "XDG_STATE_HOME": "state", "TMPDIR": "tmp", "XDG_RUNTIME_DIR": "runtime"} {
			paths[key] = filepath.Join(c.Profile, folder)
		}
	}
	if home := pathValue(c, "HOME"); home != "" && !isAgentProtocol(c.Protocol) {
		for key, folder := range map[string]string{"XDG_CONFIG_HOME": ".config", "XDG_DATA_HOME": ".local/share", "XDG_CACHE_HOME": ".cache", "XDG_STATE_HOME": ".local/state"} {
			paths[key] = filepath.Join(home, folder)
		}
	}
	for key := range c.Env {
		paths[key] = pathValue(c, key)
	}
	if keepsSessionFiles(c.Protocol) || c.Protocol == protocolClaude || c.Protocol == protocolCodex {
		paths[agentHomeVariable(c.Protocol)] = resolveAgentDir(c)
	}
	return paths
}

func appendProviderPaths(env []string, c Config) []string {
	paths := providerPaths(c)
	if paths[claudeHome] == filepath.Join(paths["HOME"], ".claude") {
		// Naming even the default folder makes the CLI look for its main settings
		// in that folder and not beside it: another profile, not signed in.
		delete(paths, claudeHome)
	}
	for k, v := range paths {
		if v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func defaultStorage(c Config) string {
	paths := providerPaths(c)
	if !isAgentProtocol(c.Protocol) {
		if db := paths["OPENCODE_DB"]; db != "" {
			return db
		}
		return filepath.Join(paths["XDG_DATA_HOME"], "opencode", "opencode.db")
	}
	if plainACP(c.Protocol) {
		// Its sessions are where only the CLI knows. This stands for them.
		return filepath.Join(c.Profile, "sessions")
	}
	if dir := paths[piSessions]; dir != "" {
		return dir
	}
	agent := paths[agentHomeVariable(c.Protocol)]
	if c.Protocol == protocolClaude {
		return filepath.Join(agent, "projects")
	}
	// OMP switches to XDG only for its default agent after init-xdg.
	if c.Protocol == protocolOMPACP && filepath.Clean(agent) == filepath.Join(paths["HOME"], ".omp", "agent") && paths["XDG_DATA_HOME"] != "" {
		base := filepath.Join(paths["XDG_DATA_HOME"], "omp")
		if _, err := os.Stat(base); err == nil {
			return filepath.Join(base, "sessions")
		}
	}
	return filepath.Join(agent, "sessions")
}

func sessionStorage(c Config) string {
	if c.SessionPath != "" {
		return c.SessionPath
	}
	return defaultStorage(c)
}

// A missing suffix is normal for a new profile. An inaccessible parent or
// dangling link must not be treated as a distinct store.
func canonicalStorage(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("세션 저장소에 절대 경로가 필요합니다.")
	}
	for dir := filepath.Clean(path); ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(dir); err == nil {
			base, err := filepath.EvalSymlinks(dir)
			if err != nil {
				return "", errors.New("세션 저장소 링크를 확인할 수 없습니다.")
			}
			suffix, _ := filepath.Rel(dir, filepath.Clean(path))
			return filepath.Join(base, suffix), nil
		} else if !errors.Is(err, os.ErrNotExist) || dir == "/" {
			return "", errors.New("세션 저장소 경로를 확인할 수 없습니다.")
		}
	}
}

func discoverStorage(ctx context.Context, c Config) (string, error) {
	if err := validatePathEnv(c); err != nil {
		return "", err
	}
	target := defaultStorage(c)
	if !isAgentProtocol(c.Protocol) && (len(c.Env) > 0 || c.Management == "external" && c.Executable != "") {
		// Use the executable's own channel and database rules, without a shell.
		tmp, err := os.MkdirTemp("", "ez-path-probe-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(tmp)
		ctx, cancel := context.WithTimeout(ctx, versionProbeTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, c.Executable, "debug", "paths", "db")
		cmd.Dir = tmp
		cmd.WaitDelay = versionProbeWaitDelay
		cmd.Env = appendProviderPaths([]string{"PATH=" + buildProviderPATH(c), "LANG=C.UTF-8", "OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_MODELS_FETCH=1"}, c)
		cmd.Env = append(cmd.Env, "TMPDIR="+tmp)
		out, err := cmd.Output()
		path := strings.TrimSpace(string(out))
		if err == nil && filepath.IsAbs(path) && !strings.ContainsAny(path, "\r\n\x00") {
			target = path
		} else if len(c.Env) > 0 || c.SessionPath != "" && c.SessionPath != resolveExistingPath(target) {
			return "", errors.New("실행 파일에서 세션 DB 경로를 확인할 수 없습니다 (debug paths db).")
		}
	}
	resolved, err := canonicalStorage(target)
	if err != nil {
		return "", err
	}
	if db := pathValue(c, "OPENCODE_DB"); db != "" && resolved != resolveExistingPath(db) {
		return "", errors.New("실행 파일이 지정한 OPENCODE_DB를 사용하지 않습니다.")
	}
	// Never hand the daemon's own registry or browser database to Native.
	root := resolveExistingPath(Root())
	if resolved == root || filepath.Dir(resolved) == root || pathsOverlap(resolved, filepath.Join(root, "native-identities")) {
		return "", errors.New("세션 저장소가 ez-code 인스턴스의 관리 경로와 겹칩니다.")
	}
	if info, err := os.Stat(resolved); err == nil {
		if isAgentProtocol(c.Protocol) && !info.IsDir() || !isAgentProtocol(c.Protocol) && !info.Mode().IsRegular() {
			return "", errors.New("세션 저장소의 파일 형식이 올바르지 않습니다.")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("세션 저장소를 확인할 수 없습니다.")
	}
	return resolved, nil
}

func storageConflict(c Config, configs []Config) string {
	path := resolveExistingPath(sessionStorage(c))
	for _, other := range configs {
		if other.ID == c.ID || other.Protocol == "v1" {
			continue
		}
		if sameACPAgent(c, other) {
			return fmt.Sprintf("Provider %s (%s)가 같은 CLI를 쓰고 있습니다. 한 CLI는 한 번만 등록할 수 있습니다.", other.Name, other.ID)
		}
		old := resolveExistingPath(sessionStorage(other))
		if pathsOverlap(path, old) || sameStorageFile(path, old) {
			return fmt.Sprintf("Provider %s (%s)와 세션 저장소가 겹칩니다. 다른 저장 위치를 지정하세요.", other.Name, other.ID)
		}
	}
	return ""
}

func sameStorageFile(a, b string) bool {
	one, err := os.Stat(a)
	if err != nil {
		return false
	}
	two, err := os.Stat(b)
	return err == nil && os.SameFile(one, two)
}

func sharedAgentProfile(a, b Config) bool {
	return keepsSessionFiles(a.Protocol) && keepsSessionFiles(b.Protocol) && a.Management == "external" && b.Management == "external" && resolveExistingPath(a.Profile) == resolveExistingPath(b.Profile)
}

// Keep legacy cache keys for registrations whose storage didn't move.
func (c Config) storageKey() string {
	if len(c.Env) == 0 && c.SessionPath == "" {
		return c.Profile
	}
	original := c
	original.Env = nil
	original.SessionPath = ""
	if sessionStorage(c) == defaultStorage(original) {
		return c.Profile
	}
	return sessionStorage(c)
}
