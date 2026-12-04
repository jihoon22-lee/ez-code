package ade

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A capability is tied to a provider process that started with the managed
// tool assets and private broker environment.
type NativeReviewCapability struct {
	Available  bool     `json:"available"`
	Mode       string   `json:"mode,omitempty"`
	Operations []string `json:"operations,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

// Call once on the first ready health response, before publishing Provider.
func (p *Provider) verifyNativeWorkflowVersion(health any) string {
	version := str(object(health)["version"])
	if version == "" && p.v2() {
		version = str(object(p.unwrap(health))["version"])
	}
	p.upstream = p.upstream && version == p.Version
	p.manageSessions = p.upstream && version == p.Version && workflowVersion(p.Config)
	p.workflowTools = p.workflowTools && version == p.Version
	return version
}

func (p *Provider) nativeReviewCapability() NativeReviewCapability {
	if !p.workflowTools {
		return NativeReviewCapability{Reason: "A verified managed Native profile is required."}
	}
	if err := verifyNativeWorkflowProfile(p.Config); err != nil || !verifyNativeWorkflowAssets(p.Config) {
		return NativeReviewCapability{Reason: errReviewProfile.Error()}
	}
	return NativeReviewCapability{Available: true, Mode: "scoped-tools", Operations: []string{"list", "read", "search"}}
}

func workflowVersion(c Config) bool {
	return c.Protocol == "v1" && c.Version == "1.19.6" || c.Protocol == "v2" && (c.Version == "2.2.5" || c.Version == "2.4.3")
}

func verifyNativeWorkflowProfile(c Config) error {
	if c.Management == "external" || c.NativeConfig != "" || !filepath.IsAbs(c.Profile) ||
		!workflowVersion(c) {
		return errReviewProfile
	}
	// Both pinned Linux providers discover host-managed configuration here
	// outside the dedicated profile. Review needs a known configuration tree.
	if info, err := os.Lstat("/etc/opencode"); !errors.Is(err, os.ErrNotExist) {
		if err != nil || !info.IsDir() {
			return errReviewProfile
		}
		entries, err := os.ReadDir("/etc/opencode")
		if err != nil || len(entries) != 0 {
			return errReviewProfile
		}
	}
	profile, err := os.OpenRoot(c.Profile)
	if err != nil {
		return errReviewProfile
	}
	defer profile.Close()
	allowed := map[string][]string{
		"config":                          {"ez-config.json", "opencode", "ez-code-surface-kit"},
		"config/opencode":                 {"ez-code-surface", "tools", "node_modules", "package.json", "bun.lock", "package-lock.json", ".gitignore"},
		"config/opencode/tools":           {"ez_surface.ts", "ez_review.ts", "ez_delegate.ts"},
		"config/opencode/ez-code-surface": {"transport.mjs"},
		"config/ez-code-surface-kit":      {"transport.mjs", "server.mjs", "package.json"},
		"home/.opencode":                  nil,
		"home/.config":                    nil,
		"home/.agents":                    nil,
		"home/.claude":                    nil,
	}
	for directory, names := range allowed {
		entries, err := os.ReadDir(filepath.Join(c.Profile, directory))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		info, statErr := profile.Lstat(directory)
		if err != nil || statErr != nil || !info.IsDir() {
			return errReviewProfile
		}
		for _, entry := range entries {
			if !slices.Contains(names, entry.Name()) || entry.Type()&os.ModeSymlink != 0 {
				return errReviewProfile
			}
		}
	}
	return nil
}

func verifyNativeWorkflowAssets(c Config) bool {
	profile, err := os.OpenRoot(c.Profile)
	if err != nil {
		return false
	}
	defer profile.Close()
	assets := map[string]string{}
	switch c.Protocol {
	case "v1":
		assets["config/opencode/ez-code-surface/transport.mjs"] = "transport.mjs"
		for _, name := range []string{"ez_surface.ts", "ez_review.ts", "ez_delegate.ts"} {
			assets["config/opencode/tools/"+name] = name
		}
	case "v2":
		for _, name := range []string{"transport.mjs", "server.mjs"} {
			assets["config/ez-code-surface-kit/"+name] = name
		}
	default:
		return false
	}
	for path, asset := range assets {
		expected, err := nativeSurfaceAssets.ReadFile("native_surface/" + asset)
		if err != nil || !nativeWorkflowAssetMatches(profile, path, expected) {
			return false
		}
	}
	if c.Protocol == "v2" {
		return nativeWorkflowAssetMatches(profile, "config/ez-code-surface-kit/package.json", []byte(nativeSurfaceManifest+"\n"))
	}
	return true
}

func nativeWorkflowAssetMatches(profile *os.Root, path string, expected []byte) bool {
	info, err := profile.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(expected)) {
		return false
	}
	file, err := profile.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, int64(len(expected)+1)))
	return err == nil && bytes.Equal(raw, expected)
}

// Call at provider startup, with the private authenticated local broker
// already running. The caller applies env through its child allowlist.
func prepareNativeWorkflowTools(c Config, socketPath, secret string) (env []string, ready bool, err error) {
	env, err = prepareNativeSurfaceTool(c, socketPath, secret)
	if err != nil || verifyNativeWorkflowProfile(c) != nil {
		return env, false, err
	}
	if c.Protocol == "v1" {
		profile, err := os.OpenRoot(c.Profile)
		if err != nil {
			return nil, false, err
		}
		defer profile.Close()
		for _, asset := range []string{"ez_review.ts", "ez_delegate.ts"} {
			if err := installNativeSurfaceAsset(profile, "config/opencode/tools", asset); err != nil {
				return nil, false, err
			}
		}
	}
	const config = "OPENCODE_CONFIG_CONTENT="
	for i, assignment := range env {
		raw, found := strings.CutPrefix(assignment, config)
		if !found {
			continue
		}
		var overlay obj
		if err := json.Unmarshal([]byte(raw), &overlay); err != nil {
			return nil, false, err
		}
		for _, name := range []string{"ez_review", "ez_delegate"} {
			if c.Protocol == "v1" {
				object(overlay["permission"])[name] = "deny"
			} else {
				rules, _ := overlay["permissions"].([]any)
				overlay["permissions"] = append(rules, obj{"action": name, "resource": "*", "effect": "deny"})
			}
		}
		rawOverlay, err := json.Marshal(overlay)
		if err != nil {
			return nil, false, err
		}
		env[i] = config + string(rawOverlay)
		return append(env, "EZ_NATIVE_WORKFLOW_TOOLS=1"), true, nil
	}
	return nil, false, errReviewProfile
}

func (p *Provider) workflowSessionPolicy(spec nativeHandoffSpec) (string, []obj) {
	key := p.path("permission", "permissions")
	if !spec.ReviewOnly && !spec.AllowDelegation {
		return key, nil
	}
	var rules []obj
	add := func(action, effect string) {
		if p.v2() {
			rules = append(rules, obj{"action": action, "effect": effect, "resource": "*"})
		} else {
			rules = append(rules, obj{"permission": action, "action": effect, "pattern": "*"})
		}
	}
	if spec.ReviewOnly {
		add("*", "deny")
		add("ez_review", "allow")
	}
	if spec.AllowDelegation {
		add("ez_delegate", "allow")
	}
	return key, rules
}
