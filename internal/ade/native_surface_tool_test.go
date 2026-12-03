package ade

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestInstallNativeSurfaceToolPreservesPrivateProfile(t *testing.T) {
	for _, protocol := range []string{"v1", "v2"} {
		t.Run(protocol, func(t *testing.T) {
			profile := t.TempDir()
			if err := os.Mkdir(filepath.Join(profile, "config"), 0o700); err != nil {
				t.Fatal(err)
			}
			const original = "{\n // Existing profile configuration\n}\n"
			cfg := filepath.Join(profile, "config", "custom.jsonc")
			if err := os.WriteFile(cfg, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			c := Config{Protocol: protocol, Profile: profile, NativeConfig: cfg}
			secret := strings.Repeat("proof", 12)
			got, err := prepareNativeSurfaceTool(c, "/tmp/private.sock", secret)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(got, "EZ_NATIVE_TOOL_SECRET="+secret) ||
				!slices.Contains(got, "EZ_NATIVE_TOOL_SOCKET=/tmp/private.sock") ||
				!slices.ContainsFunc(got, func(s string) bool {
					return strings.HasPrefix(s, "OPENCODE_CONFIG_CONTENT=") && strings.Contains(s, "ez_surface")
				}) {
				t.Fatal("missing private broker or permission environment")
			}
			comparison, err := prepareNativeSurfaceTool(c, "/tmp/rotated.sock", strings.Repeat("next", 16))
			if err != nil || got[0] != comparison[0] || got[1] == comparison[1] || got[2] == comparison[2] {
				t.Fatal("provider generation credentials did not rotate")
			}
			source, err := os.ReadFile(cfg)
			if err != nil || string(source) != original {
				t.Fatal("existing profile configuration changed")
			}
			path := filepath.Join(profile, "config/opencode/tools/ez_surface.ts")
			if protocol == "v2" {
				path = filepath.Join(profile, "config/ez-code-surface-kit/server.mjs")
			}
			adapter, err := os.ReadFile(path)
			if err != nil || !strings.HasPrefix(string(adapter), managedNativeSurface) ||
				strings.Contains(string(adapter), secret) || strings.Contains(string(adapter), "/tmp/private.sock") {
				t.Fatal("adapter content missing or contains credentials")
			}
		})
	}
}

func TestInstallNativeSurfaceToolRefusesProfileSymlinkAndForeignTool(t *testing.T) {
	outside := t.TempDir()
	profile := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(profile, "config")); err != nil {
		t.Fatal(err)
	}
	c := Config{Protocol: "v1", Profile: profile}
	secret := strings.Repeat("proof", 12)
	if _, err := prepareNativeSurfaceTool(c, "/tmp/private.sock", secret); err == nil {
		t.Fatal("installer followed config symlink")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal("installer modified a different directory")
	}
	c.Profile = t.TempDir()
	tools := filepath.Join(c.Profile, "config/opencode/tools")
	if err := os.MkdirAll(tools, 0o700); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(tools, "ez_surface.ts")
	if err := os.WriteFile(existing, []byte("foreign"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareNativeSurfaceTool(c, "/tmp/private.sock", secret); err == nil {
		t.Fatal("installer overwrote a foreign tool")
	}
	got, err := os.ReadFile(existing)
	if err != nil || string(got) != "foreign" {
		t.Fatal("foreign tool content changed")
	}
}
