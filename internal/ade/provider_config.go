package ade

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const maxProviderConfigBytes = 256 << 10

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
		path, err := resolveProviderConfigPath(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		raw, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			writeJSON(w, obj{"id": id, "path": path, "exists": false, "content": "{}\n"})
			return
		}
		if err != nil {
			http.Error(w, "설정 파일을 읽을 수 없습니다.", http.StatusInternalServerError)
			return
		}
		if len(raw) > maxProviderConfigBytes {
			http.Error(w, "설정 파일이 256KB를 초과합니다.", http.StatusRequestEntityTooLarge)
			return
		}
		writeJSON(w, obj{"id": id, "path": path, "exists": true, "content": string(raw)})
	})

	mux.HandleFunc("PUT /api/providers/{id}/config", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		ctrl := s.control(id)
		if ctrl == nil {
			http.NotFound(w, r)
			return
		}
		var in struct {
			Content string `json:"content"`
		}
		if !inputLimit(w, r, &in, maxProviderConfigBytes+4096) {
			return
		}
		if len(in.Content) > maxProviderConfigBytes {
			http.Error(w, "설정 내용이 256KB를 초과합니다.", http.StatusRequestEntityTooLarge)
			return
		}
		var parsed map[string]any
		dec := json.NewDecoder(strings.NewReader(in.Content))
		if err := dec.Decode(&parsed); err != nil || parsed == nil {
			http.Error(w, "유효한 JSON 객체 형식이어야 합니다.", http.StatusBadRequest)
			return
		}
		var trailing any
		if dec.Decode(&trailing) == nil {
			http.Error(w, "단일 JSON 객체만 입력할 수 있습니다.", http.StatusBadRequest)
			return
		}

		s.providerFileMu.Lock()
		defer s.providerFileMu.Unlock()
		s.mu.Lock()
		cfg := ctrl.config
		s.mu.Unlock()
		path, err := resolveProviderConfigPath(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var pretty bytes.Buffer
		enc := json.NewEncoder(&pretty)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(parsed); err != nil {
			http.Error(w, "JSON을 직렬화할 수 없습니다.", http.StatusBadRequest)
			return
		}
		if err := writeAtomicPrivateFile(path, pretty.Bytes()); err != nil {
			http.Error(w, "설정 파일을 저장하지 못했습니다.", http.StatusInternalServerError)
			return
		}
		// Ensure NativeConfig is linked in providers.json if it was empty
		if cfg.NativeConfig == "" {
			if configs, readErr := readProvidersJSON(); readErr == nil {
				for i := range configs {
					if configs[i].ID == id {
						configs[i].NativeConfig = path
					}
				}
				if writeProvidersJSON(configs) == nil {
					s.mu.Lock()
					ctrl.config.NativeConfig = path
					if p := s.providers[id]; p != nil {
						p.NativeConfig = path
					}
					s.emit("", "providers", s.providerViews())
					s.mu.Unlock()
				}
			}
		}
		writeJSON(w, obj{"ok": true, "path": path, "restartRequired": true})
	})

	mux.HandleFunc("PATCH /api/providers/{id}/mcp/{name}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		name := strings.TrimSpace(r.PathValue("name"))
		if name == "" || len(name) > 128 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			http.Error(w, "올바른 MCP 서버 이름을 확인하세요.", http.StatusBadRequest)
			return
		}
		ctrl := s.control(id)
		if ctrl == nil {
			http.NotFound(w, r)
			return
		}
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if !input(w, r, &in) {
			return
		}

		s.providerFileMu.Lock()
		defer s.providerFileMu.Unlock()
		s.mu.Lock()
		cfg := ctrl.config
		s.mu.Unlock()
		path, err := resolveProviderConfigPath(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		parsed := map[string]any{}
		if raw, err := os.ReadFile(path); err == nil {
			if err := json.Unmarshal(raw, &parsed); err != nil {
				http.Error(w, "기존 opencode.json을 파싱할 수 없습니다.", http.StatusConflict)
				return
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			http.Error(w, "설정 파일을 읽을 수 없습니다.", http.StatusInternalServerError)
			return
		}
		mcpMap, _ := parsed["mcp"].(map[string]any)
		if mcpMap == nil {
			mcpMap = map[string]any{}
		}
		entry, _ := mcpMap[name].(map[string]any)
		if entry == nil {
			entry = map[string]any{}
		}
		entry["enabled"] = in.Enabled
		mcpMap[name] = entry
		parsed["mcp"] = mcpMap

		var pretty bytes.Buffer
		enc := json.NewEncoder(&pretty)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(parsed); err != nil {
			http.Error(w, "설정을 직렬화할 수 없습니다.", http.StatusInternalServerError)
			return
		}
		if err := writeAtomicPrivateFile(path, pretty.Bytes()); err != nil {
			http.Error(w, "설정 파일을 저장하지 못했습니다.", http.StatusInternalServerError)
			return
		}
		writeJSON(w, obj{"ok": true, "name": name, "enabled": in.Enabled, "restartRequired": true})
	})
}
