package ade

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

//go:embed native_surface/*
var nativeSurfaceAssets embed.FS

const managedNativeSurface = "// Managed by ez-code Native Surface integration.\n"
const nativeSurfaceManifest = `{"name":"ez-code-native-surface-kit","version":"0.0.0","type":"module","exports":{"./server":"./server.mjs"}}`

// prepareNativeSurfaceTool installs public, credential-free adapter assets in a
// Daemon-owned Native profile. Only the child environment contains the broker
// credential, and existing Native config remains in its original file.
func prepareNativeSurfaceTool(c Config, socketPath, secret string) ([]string, error) {
	if !filepath.IsAbs(c.Profile) || !filepath.IsAbs(socketPath) || len(socketPath) >= 108 ||
		strings.ContainsRune(socketPath, 0) || len(secret) < 32 || len(secret) > 128 ||
		strings.IndexFunc(secret, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return nil, errors.New("invalid Native tool broker configuration")
	}
	if c.Protocol != "v1" && c.Protocol != "v2" {
		return nil, errors.New("unsupported Native tool protocol")
	}
	dir, err := os.OpenRoot(c.Profile)
	if err != nil {
		return nil, err
	}
	defer dir.Close()

	var overlay obj
	switch c.Protocol {
	case "v1":
		if err := installNativeSurfaceAsset(dir, "config/opencode/ez-code-surface", "transport.mjs"); err != nil {
			return nil, err
		}
		if err := installNativeSurfaceAsset(dir, "config/opencode/tools", "ez_surface.ts"); err != nil {
			return nil, err
		}
		overlay = obj{"permission": obj{"ez_surface": "allow"}}
	case "v2":
		const plugin = "config/ez-code-surface-kit"
		for _, asset := range []string{"transport.mjs", "server.mjs"} {
			if err := installNativeSurfaceAsset(dir, plugin, asset); err != nil {
				return nil, err
			}
		}
		if err := writeNativeSurfaceAsset(dir, plugin+"/package.json", []byte(nativeSurfaceManifest+"\n")); err != nil {
			return nil, err
		}
		overlay = obj{
			"plugins":     []string{filepath.Join(c.Profile, plugin)},
			"permissions": []obj{{"action": "ez_surface", "resource": "*", "effect": "allow"}},
		}
	}
	config, err := json.Marshal(overlay)
	if err != nil {
		return nil, err
	}
	return []string{
		"OPENCODE_CONFIG_CONTENT=" + string(config),
		"EZ_NATIVE_TOOL_SOCKET=" + socketPath,
		"EZ_NATIVE_TOOL_SECRET=" + secret,
	}, nil
}

func installNativeSurfaceAsset(root *os.Root, dir, asset string) error {
	current := ""
	for _, part := range strings.Split(dir, "/") {
		current = filepath.Join(current, part)
		if err := root.Mkdir(current, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err := root.Lstat(current)
		if err != nil || !info.IsDir() {
			return errors.New("Native tool directory must be a private profile directory")
		}
	}
	data, err := nativeSurfaceAssets.ReadFile("native_surface/" + asset)
	if err != nil {
		return err
	}
	return writeNativeSurfaceAsset(root, filepath.Join(dir, asset), data)
}

func writeNativeSurfaceAsset(root *os.Root, path string, data []byte) error {
	info, err := root.Lstat(path)
	exists := err == nil
	if exists {
		if !info.Mode().IsRegular() {
			return errors.New("Native tool file is not a regular file")
		}
		file, err := root.Open(path)
		if err != nil {
			return err
		}
		previous, err := io.ReadAll(io.LimitReader(file, 64<<10))
		_ = file.Close()
		if err != nil {
			return err
		}
		if bytes.Equal(previous, data) {
			return nil
		}
		if !bytes.HasPrefix(previous, []byte(managedNativeSurface)) || !bytes.HasPrefix(data, []byte(managedNativeSurface)) {
			return errors.New("Native tool install conflicts with an existing profile file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	temp := path + "." + token()[:12]
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	if exists {
		return root.Rename(temp, path)
	}
	return root.Link(temp, path)
}
