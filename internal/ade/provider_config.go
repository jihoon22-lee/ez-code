package ade

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"ez-code/internal/compat"

	"github.com/tailscale/hujson"
)

const maxProviderConfigBytes = 256 << 10

var (
	errNativeConfigScope   = errors.New("설정 파일은 Provider 프로필의 config 폴더 안의 파일이거나, 인스턴스 폴더 밖에 있는 .json 또는 .jsonc 파일의 절대 경로여야 합니다.")
	errNativeConfigMissing = errors.New("지정한 설정 파일을 찾을 수 없습니다.")
	errNativeConfigKind    = errors.New("심볼릭 링크나 일반 파일이 아닌 경로는 설정 파일로 지정할 수 없습니다.")
)

// insideRealDirectory reports whether path, with every symlink resolved, lies
// below base with every symlink resolved.
func insideRealDirectory(base, path string) bool {
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return false
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(realBase, realPath)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

// apiNativeConfig validates a nativeConfig that arrived through the HTTP API
// and returns the value to store. The config routes read and overwrite
// whatever file this names, so a client may name only
//
//   - an existing regular file inside <profile>/config, by a name relative to
//     that folder or by its absolute path, never through "..", a symlink or a
//     linked folder; or
//   - a team or user config kept outside the instance root, by its clean
//     absolute path: an existing regular file, not a symlink, named *.json
//     or *.jsonc.
//
// The second form is what "+ Provider 추가" registers. Its name rule keeps
// keys, shell profiles and other non-config files out of the config routes;
// it does not tell one JSON file of the user from another.
//
// An external Provider is started with an absolute config path, so its value
// is stored resolved; other Providers keep a name relative to their folder.
func apiNativeConfig(cfg Config, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if !filepath.IsAbs(cfg.Profile) {
		return "", errNativeConfigScope
	}
	base := filepath.Join(cfg.Profile, "config")
	rel := value
	if filepath.IsAbs(value) {
		if filepath.Clean(value) != value {
			return "", errNativeConfigScope
		}
		inside, err := filepath.Rel(base, value)
		if err != nil || inside != "." && !filepath.IsLocal(inside) {
			return outsideNativeConfig(value)
		}
		rel = inside
	} else if strings.Contains(value, "..") {
		return "", errNativeConfigScope
	}
	rel = filepath.Clean(rel)
	if rel == "." || !filepath.IsLocal(rel) {
		return "", errNativeConfigScope
	}
	target := filepath.Join(base, rel)
	info, err := os.Lstat(target)
	if err != nil {
		return "", errNativeConfigMissing
	}
	if !info.Mode().IsRegular() {
		return "", errNativeConfigKind
	}
	if !insideRealDirectory(base, target) {
		return "", errNativeConfigScope
	}
	if cfg.Management == "external" {
		return target, nil
	}
	return rel, nil
}

// outsideNativeConfig accepts a config file kept outside the profile.
func outsideNativeConfig(path string) (string, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".json", ".jsonc":
	default:
		return "", errNativeConfigScope
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", errNativeConfigMissing
	}
	if !info.Mode().IsRegular() {
		return "", errNativeConfigKind
	}
	// The instance root holds the Daemon's own state: the Provider registry,
	// access settings and every profile.
	if insideRealDirectory(Root(), path) {
		return "", errNativeConfigScope
	}
	return path, nil
}

// resolveProviderConfigPath returns the provider-scoped opencode.json file path.
// Relative NativeConfig names (e.g. "opencode.json") resolve inside <profile>/config/
// matching native.go, and never escape via ".." or symlinks.
func resolveProviderConfigPath(cfg Config) (string, error) {
	target := strings.TrimSpace(cfg.NativeConfig)
	if target == "" {
		if !filepath.IsAbs(cfg.Profile) {
			return "", errors.New("Provider 프로필 경로를 확인할 수 없습니다.")
		}
		target = filepath.Join(cfg.Profile, "config", "opencode.json")
	} else if !filepath.IsAbs(target) {
		if !filepath.IsAbs(cfg.Profile) || strings.Contains(target, "..") {
			return "", errors.New("올바른 설정 파일 경로가 아닙니다.")
		}
		baseDir := filepath.Join(cfg.Profile, "config")
		joined := filepath.Clean(filepath.Join(baseDir, target))
		rel, err := filepath.Rel(baseDir, joined)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return "", errors.New("올바른 설정 파일 경로가 아닙니다.")
		}
		target = joined
	}
	if !filepath.IsAbs(target) || filepath.Clean(target) != target {
		return "", errors.New("올바른 설정 파일 경로가 아닙니다.")
	}
	// A file addressed inside the profile's config folder must really be
	// there: whatever runs in the profile can swap one of its folders for a
	// link after the value was stored.
	if filepath.IsAbs(cfg.Profile) {
		base := filepath.Join(cfg.Profile, "config")
		if rel, err := filepath.Rel(base, target); err == nil && filepath.IsLocal(rel) {
			parent := filepath.Dir(target)
			if _, err := os.Stat(parent); err == nil {
				if parent != base && !insideRealDirectory(base, parent) {
					return "", errNativeConfigScope
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
		}
	}
	info, err := os.Lstat(target)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", errors.New("심볼릭 링크나 일반 파일이 아닌 경로는 편집할 수 없습니다.")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return target, nil
}

func writeAtomicPrivateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".opencode-config-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func resolveAgentEditableConfig(c Config, requestedFile string) (path, format, defaultContent string, files []string, err error) {
	agentDir := resolveAgentDir(c)
	switch c.Protocol {
	case protocolAntigravity, protocolACP:
		return "", "", "", nil, errors.New("이 CLI의 설정은 CLI에서 직접 바꾸세요.")
	case protocolOMPACP:
		files = []string{"models.yml", "config.yml"}
		name := strings.TrimSpace(requestedFile)
		if name == "" {
			name = "models.yml"
		}
		if name != "models.yml" && name != "config.yml" {
			return "", "", "", nil, errors.New("OMP 설정은 models.yml 또는 config.yml만 편집할 수 있습니다.")
		}
		return filepath.Join(agentDir, name), "yaml", "# OMP " + name + "\n", files, nil
	case protocolPiRPC:
		files = []string{"models.json", "settings.json", "mcp.json"}
		name := strings.TrimSpace(requestedFile)
		if name == "" {
			name = "models.json"
		}
		if name != "models.json" && name != "settings.json" && name != "mcp.json" {
			return "", "", "", nil, errors.New("Pi 설정은 models.json, settings.json 또는 mcp.json만 편집할 수 있습니다.")
		}
		def := "{}\n"
		if name == "mcp.json" {
			def = "{\n  \"$schema\": \"https://pi.dev/schemas/mcp.schema.json\",\n  \"mcpServers\": {}\n}\n"
		}
		return filepath.Join(agentDir, name), "json", def, files, nil
	case protocolClaude:
		return "", "", "", nil, errors.New("Claude Code 설정은 ez-code에서 편집하지 않습니다. Claude Code에서 직접 바꾸세요.")
	case protocolCodex:
		// Codex writes this file itself, comments and trusted folders included.
		return "", "", "", nil, errors.New("Codex 설정은 ez-code에서 편집하지 않습니다. Codex에서 직접 바꾸세요.")
	default:
		p, err := resolveProviderConfigPath(c)
		format := "json"
		if strings.EqualFold(filepath.Ext(p), ".jsonc") {
			format = "jsonc"
		}
		return p, format, "{}\n", []string{filepath.Base(p)}, err
	}
}

// The version is scoped to the selected file, including its absence. A
// default template and an existing file with the same bytes are different.
func readEditableConfig(w http.ResponseWriter, path string) (raw []byte, exists bool, version string) {
	file, err := os.Open(path)
	target := path
	switch {
	case err == nil:
		defer file.Close()
		exists = true
		target, err = filepath.EvalSymlinks(path)
		if err == nil {
			raw, err = io.ReadAll(io.LimitReader(file, maxProviderConfigBytes+1))
		}
	case errors.Is(err, os.ErrNotExist):
		err = nil
	}
	if err != nil {
		http.Error(w, "설정 파일을 읽을 수 없습니다.", http.StatusInternalServerError)
		return nil, false, ""
	}
	if len(raw) > maxProviderConfigBytes {
		http.Error(w, "설정 파일이 256 KiB를 초과합니다.", http.StatusRequestEntityTooLarge)
		return nil, false, ""
	}
	if !utf8.Valid(raw) {
		http.Error(w, "UTF-8 설정 파일만 편집할 수 있습니다.", http.StatusBadRequest)
		return nil, false, ""
	}
	hash := sha256.New()
	hash.Write([]byte(target))
	hash.Write([]byte{0})
	if exists {
		hash.Write([]byte{1})
		hash.Write(raw)
	}
	return raw, exists, hex.EncodeToString(hash.Sum(nil))
}

// Validate a copy. The bytes committed to disk must retain comments,
// ordering, whitespace and the exact spelling of JSON numbers.
func validateEditableConfig(raw []byte, format string) error {
	if format == "yaml" {
		if strings.ContainsRune(string(raw), '\x00') {
			return errors.New("설정 파일에 제어 문자를 포함할 수 없습니다.")
		}
		return nil
	}
	if format == "jsonc" {
		clean, err := hujson.Standardize(bytes.Clone(raw))
		if err != nil {
			return errors.New("JSONC 문법을 확인하세요. 주석을 포함한 단일 객체를 입력할 수 있습니다.")
		}
		raw = clean
	}
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed == nil {
		return errors.New("유효한 JSON 객체 하나를 입력하세요.")
	}
	return nil
}

func (s *State) providerConfigRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/providers/{id}/config", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		ctrl := s.control(id)
		if ctrl == nil {
			http.NotFound(w, r)
			return
		}
		s.mu.Lock()
		cfg := ctrl.config
		s.mu.Unlock()
		reqFile := r.URL.Query().Get("file")
		path, format, defContent, files, err := resolveAgentEditableConfig(cfg, reqFile)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		raw, exists, version := readEditableConfig(w, path)
		if version == "" {
			return
		}
		if !exists {
			raw = []byte(defContent)
		}
		writeJSON(w, obj{"id": id, "path": path, "name": filepath.Base(path), "exists": exists,
			"content": string(raw), "format": format, "files": files, "version": version})
	})

	mux.HandleFunc("PUT /api/providers/{id}/config", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		ctrl := s.control(id)
		if ctrl == nil {
			http.NotFound(w, r)
			return
		}
		var in struct {
			Version string `json:"version"`
			Content string `json:"content"`
			File    string `json:"file"`
		}
		if !inputLimit(w, r, &in, 6*maxProviderConfigBytes+4096) {
			return
		}
		if len(in.Content) > maxProviderConfigBytes {
			http.Error(w, "설정 내용이 256 KiB를 초과합니다.", http.StatusRequestEntityTooLarge)
			return
		}
		reqFile := strings.TrimSpace(in.File)
		if reqFile == "" {
			reqFile = r.URL.Query().Get("file")
		}

		s.providerFileMu.Lock()
		defer s.providerFileMu.Unlock()
		if s.control(id) != ctrl {
			http.Error(w, "Provider 등록이 변경되었습니다. 설정을 다시 여세요.", http.StatusConflict)
			return
		}
		// The same file can be the managed extension config; share its writer
		// lock so an extension save and a raw save cannot lose each other.
		extensionWriter := s.extensions.writer(id)
		extensionWriter.Lock()
		defer extensionWriter.Unlock()
		s.mu.Lock()
		cfg := ctrl.config
		s.mu.Unlock()
		path, format, _, _, err := resolveAgentEditableConfig(cfg, reqFile)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		toWrite := []byte(in.Content)
		if err := validateEditableConfig(toWrite, format); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if in.Version == "" {
			http.Error(w, "설정 파일 버전이 필요합니다. 화면을 새로고침한 뒤 다시 여세요.", http.StatusPreconditionRequired)
			return
		}
		// Compare under both writer locks, immediately before the atomic write.
		_, _, current := readEditableConfig(w, path)
		if current == "" {
			return
		}
		if current != in.Version {
			http.Error(w, "저장된 설정이 바뀌었습니다. 내 수정본과 최신 설정을 비교하세요.", http.StatusConflict)
			return
		}
		if err := writeAtomicPrivateFile(path, toWrite); err != nil {
			http.Error(w, "설정 파일을 저장하지 못했습니다.", http.StatusInternalServerError)
			return
		}
		// Ensure NativeConfig is linked in providers.json for OpenCode V2 if it was empty.
		if cfg.NativeConfig == "" && !isAgentProtocol(cfg.Protocol) {
			if configs, readErr := readProvidersJSON(); readErr == nil {
				for i := range configs {
					if configs[i].ID == id {
						configs[i].NativeConfig = path
					}
				}
				if writeProvidersJSON(configs) == nil {
					s.mu.Lock()
					ctrl.config.NativeConfig = path
					s.emit("", "providers", s.providerViews())
					s.mu.Unlock()
				}
			}
		}
		writeJSON(w, obj{"ok": true, "path": path, "restartRequired": true})
	})

	mux.HandleFunc("GET /api/compatibility", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, compat.Default())
	})
	s.extensionRoutes(mux)
	s.providerUXRoutes(mux)
	s.providerMultimodalRoutes(mux)
}
