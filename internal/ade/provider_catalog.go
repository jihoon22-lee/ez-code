package ade

import (
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// Only configured paths. Do not expand user variables, resolve paths on disk,
// or include the process environment or session storage.
func catalogPath(value string, config bool) string {
	if value == "" || strings.TrimSpace(value) != value || strings.Contains(value, " -") ||
		strings.IndexFunc(value, unicode.IsControl) >= 0 || strings.ContainsAny(value, "{}[]\"'=:?&#|;`<>") ||
		filepath.Clean(value) != value || value == "/" || strings.Contains(value, "$") {
		return ""
	}
	if config {
		switch strings.ToLower(filepath.Ext(value)) {
		case ".json", ".jsonc":
			if filepath.IsLocal(value) {
				return value
			}
		default:
			return ""
		}
	}
	if !filepath.IsAbs(value) {
		return ""
	}
	return value
}

func (s *State) providerCatalog(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	providers := make([]obj, 0, len(s.providers))
	for _, id := range slices.Sorted(maps.Keys(s.providers)) {
		p := s.providers[id]
		cfg, choices := s.providerViewConfig(id, p), p.choices()
		env := map[string]string{}
		for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", agentHome, claudeHome, codexHome} {
			if path := catalogPath(cfg.Env[name], false); path != "" {
				env[name] = path
			}
		}
		allow := []string{}
		for _, name := range cfg.AllowEnv {
			if envNamePattern.MatchString(name) {
				allow = append(allow, name)
			}
		}
		lifecycle, state := "stopped", "unavailable"
		if c := s.controls[id]; c != nil {
			lifecycle, state = c.lifecycle, c.catalogState(choices)
		}
		variants := map[string][]string{}
		for _, model := range choices.models {
			if values, ok := choices.variants[model]; ok {
				variants[model] = append([]string{}, values...)
			}
		}
		providers = append(providers, obj{
			"id": id, "name": cfg.Name, "protocol": cfg.Protocol, "version": p.Version, "management": cfg.Management,
			"profile": catalogPath(cfg.Profile, false), "executable": catalogPath(cfg.Executable, false),
			"nativeConfig": catalogPath(cfg.NativeConfig, true), "env": env, "allowEnv": allow,
			"models": append([]string{}, choices.models...), "defaultModel": choices.defaultModel, "variants": variants,
			"catalogState": state, "lifecycle": lifecycle, "distribution": obj{"verified": p.upstream},
		})
	}
	s.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, obj{"features": daemonFeatures, "providers": providers})
}
