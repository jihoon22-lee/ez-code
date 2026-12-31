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

	"ez-code/internal/tasks"
)

//go:embed native_surface/*
var nativeSurfaceAssets embed.FS

const managedNativeSurface = "// Managed by ez-code Native Surface integration.\n"
const nativeSurfaceManifest = `{"name":"ez-code-native-surface-kit","version":"0.0.0","type":"module","exports":{"./server":"./server.mjs"}}`
const surfacePluginDir = "config/ez-code-surface-kit"
const boundaryPluginDir = "config/ez-code-project-scope"
const boundaryManifest = `{"name":"ez-code-project-scope","version":"0.0.0","type":"module","exports":{"./server":"./boundary.mjs"}}`

// prepareNativeSurfaceTool installs public, credential-free adapter assets in a
// Daemon-owned Native profile. Only the child environment contains the broker
// credential, and existing Native config remains in its original file.
func prepareNativeSurfaceTool(c Config, socketPath, secret string) ([]string, error) {
	if !filepath.IsAbs(c.Profile) || !filepath.IsAbs(socketPath) || len(socketPath) >= 108 ||
		strings.ContainsRune(socketPath, 0) || len(secret) < 32 || len(secret) > 128 ||
		strings.IndexFunc(secret, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return nil, errors.New("invalid Native tool broker configuration")
	}
	if c.Protocol != "v2" {
		return nil, errors.New("unsupported Native tool protocol")
	}
	dir, err := os.OpenRoot(c.Profile)
	if err != nil {
		return nil, err
	}
	defer dir.Close()

	overlay := todoOverlay(c)
	plugins := []string{}
	if c.PluginPolicy != "disabled" {
		if err := prepareSurfaceBundle(c, dir, overlay); err != nil {
			return nil, err
		}
		plugins = append(plugins, filepath.Join(c.Profile, surfacePluginDir))
	}
	// A separate entry point lets external Providers opt in to boundary
	// checks without exposing any task, note or surface tools.
	for _, asset := range []string{"transport.mjs", "boundary.mjs"} {
		if err := installNativeSurfaceAsset(dir, boundaryPluginDir, asset); err != nil {
			return nil, err
		}
	}
	if err := writeNativeSurfaceAsset(dir, boundaryPluginDir+"/package.json", []byte(boundaryManifest+"\n")); err != nil {
		return nil, err
	}
	overlay["plugins"] = append(plugins, filepath.Join(c.Profile, boundaryPluginDir))
	return []string{
		nativeOverlay(overlay),
		"EZ_NATIVE_TOOL_SOCKET=" + socketPath,
		"EZ_NATIVE_TOOL_SECRET=" + secret,
	}, nil
}

func prepareSurfaceBundle(c Config, dir *os.Root, overlay obj) error {
	const plugin = surfacePluginDir
	for _, asset := range []string{"transport.mjs", "server.mjs"} {
		if err := installNativeSurfaceAsset(dir, plugin, asset); err != nil {
			return err
		}
	}
	if err := writeNativeSurfaceAsset(dir, plugin+"/tools.mjs", projectToolsModule()); err != nil {
		return err
	}
	if err := writeNativeSurfaceAsset(dir, plugin+"/package.json", []byte(nativeSurfaceManifest+"\n")); err != nil {
		return err
	}
	allowed := []obj{
		{"action": "ez_surface", "resource": "*", "effect": "allow"},
		{"action": "ez_surface_remove", "resource": "*", "effect": "allow"},
	}
	for _, tool := range tasks.Tools() {
		allowed = append(allowed, obj{"action": tool.Name, "resource": "*", "effect": "allow"})
	}
	overlay["permissions"] = allowed
	return nil
}

// projectToolsModule is the definition of the tools for tasks and notes as a
// module of the plugin: any JSON text is a JavaScript expression.
func projectToolsModule() []byte {
	list, _ := json.Marshal(projectToolList())
	return []byte(managedNativeSurface + "export default " + string(list) + ";\n")
}

// projectToolList is what an agent is told of the tools for tasks and notes.
func projectToolList() []obj {
	list := []obj{}
	for _, tool := range tasks.Tools() {
		list = append(list, obj{"name": tool.Name, "description": tool.Description, "input": tool.Input})
	}
	return list
}

// nativeOverlay hands OpenCode config on top of its files. It is read by the
// one process that gets it and changes no file of the user's.
func nativeOverlay(config obj) string {
	raw, _ := json.Marshal(config)
	return "OPENCODE_CONFIG_CONTENT=" + string(raw)
}

func todoOverlay(c Config) obj {
	if !c.TodoTool {
		return obj{}
	}
	return obj{"experimental": obj{"todo": true}}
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
