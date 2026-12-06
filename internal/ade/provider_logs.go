package ade

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

const maxProviderLogBytes = 64 << 10

// nativeLogBuffer retains the most recent stdout/stderr bytes from an OpenCode
// child process so startup or runtime failures can be diagnosed in the UI.
type nativeLogBuffer struct {
	mu   sync.Mutex
	buf  []byte
	max  int
}

func newNativeLogBuffer() *nativeLogBuffer {
	return &nativeLogBuffer{max: maxProviderLogBytes}
}

func (b *nativeLogBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(p) >= b.max {
		b.buf = append(b.buf[:0], p[len(p)-b.max:]...)
		return len(p), nil
	}
	if over := len(b.buf) + len(p) - b.max; over > 0 {
		copy(b.buf, b.buf[over:])
		b.buf = b.buf[:len(b.buf)-over]
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *nativeLogBuffer) Text() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return sanitizeSecrets(string(b.buf))
}

func (b *nativeLogBuffer) LastLine() string {
	text := strings.TrimSpace(b.Text())
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			return clippedText(line, 240)
		}
	}
	return ""
}

var (
	secretBearerRe = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	secretKeyRe    = regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{12,}|ghp_[A-Za-z0-9]{20,}|gho_[A-Za-z0-9]{20,}|xox[baprs]-[A-Za-z0-9-]{10,})`)
	secretKVRe     = regexp.MustCompile(`(?i)("?(?:api[_-]?key|password|secret|authorization|access[_-]?token)"?\s*[:=]\s*"?)([^"\s,}]{6,})("?)`)
)

func sanitizeSecrets(text string) string {
	text = secretBearerRe.ReplaceAllString(text, "$1 <REDACTED>")
	text = secretKeyRe.ReplaceAllString(text, "<REDACTED>")
	text = secretKVRe.ReplaceAllString(text, "${1}<REDACTED>${3}")
	return text
}

func extractNativeErrorDetail(raw []byte) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ""
	}
	var payload map[string]any
	if json.Unmarshal(trimmed, &payload) != nil {
		return ""
	}
	for _, candidate := range []string{
		str(object(payload["error"])["message"]),
		str(object(object(payload["error"])["data"])["message"]),
		str(payload["message"]),
		str(payload["error"]),
		str(payload["detail"]),
	} {
		if msg := strings.TrimSpace(candidate); msg != "" {
			return clippedText(sanitizeSecrets(msg), 360)
		}
	}
	return ""
}

// buildProviderPATH preserves the developer's toolchains (go, node, pnpm, uv,
// cargo, gh, etc.) so coding agents can build and test real repositories.
func buildProviderPATH(c Config) string {
	if c.InheritPath != nil && !*c.InheritPath {
		return "/usr/bin:/bin"
	}
	seen := map[string]bool{}
	var parts []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" || !filepath.IsAbs(dir) || seen[dir] {
			return
		}
		seen[dir] = true
		parts = append(parts, dir)
	}
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		add(entry)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		add(filepath.Join(home, ".local/bin"))
		add(filepath.Join(home, "go/bin"))
		add(filepath.Join(home, ".cargo/bin"))
	}
	add("/usr/local/bin")
	add("/usr/bin")
	add("/bin")
	return strings.Join(parts, string(os.PathListSeparator))
}

func useProjectConfig(c Config) bool {
	if c.EnableProjectConfig != nil {
		return *c.EnableProjectConfig
	}
	// Production OpenCode V2 instances load project opencode.json & MCPs by default;
	// isolated demo/test runs stay hermetically isolated for deterministic tests.
	if os.Getenv("EZ_CODE_TEST_MODEL_CONTROL") == "1" && c.NativeConfig == "" && c.Management != "external" {
		return false
	}
	return true
}
