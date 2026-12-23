package ade

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"ez-code/internal/redact"

	"golang.org/x/sys/unix"
)

// Extensions written by ez-code live in Native's global config directory inside
// the provider profile (XDG_CONFIG_HOME=<profile>/config). Native reads it with
// the lowest priority and ez-code never regenerates it at launch.
const (
	managedExtensionDir    = "config/opencode"
	managedExtensionConfig = managedExtensionDir + "/opencode.json"
	managedSkillDir        = managedExtensionDir + "/skills"
	maxManagedConfigBytes  = 256 << 10
	maxSkillBytes          = 64 << 10
	maxSkillDescription    = 1024
	maxMCPDefinitionValues = 64
)

var (
	errExtensionReadOnly = errors.New("extension configuration is not managed by ez-code")
	errManagedConfig     = errors.New("관리 설정 파일(opencode.json)을 해석할 수 없습니다. 파일을 확인하세요.")
	errManagedSymlink    = errors.New("심볼릭 링크나 일반 파일이 아닌 경로는 편집할 수 없습니다.")

	mcpNamePattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	skillNamePattern  = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	envNamePattern    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	headerNamePattern = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,128}$")
	// A flag, variable or header name is read as words. One of the first set
	// anywhere in it names a secret value ("--token-file" too: showing less
	// is the safe mistake). The second set does so only as the last word, so
	// that "--auth-type", "--key-file" and "--monkey" stay readable.
	secretNameWords     = regexp.MustCompile(`(?i)^(token|secret|secrets|password|passwd|pwd|credential|credentials|bearer|apikey|authtoken|cookie)$`)
	secretNameLastWords = regexp.MustCompile(`(?i)^(key|auth|authorization|pass|pat|sig|signature)$`)
	nameWordPattern     = regexp.MustCompile(`[A-Za-z0-9]+`)
	// "Authorization: Bearer x" as one argument, as mcp-remote --header takes it.
	headerArgPattern = regexp.MustCompile("^([A-Za-z0-9!#$%&'*+.^_`|~-]{1,128})\\s*:\\s*\\S")
	// A credential scheme followed by its value, wherever it appears.
	schemeArgPattern = regexp.MustCompile(`(?i)\b(bearer|basic|token)\s+\S`)
)

// extensionManagement is the single predicate deciding whether ez-code may
// write a provider's MCP servers and skills. Only profiles whose Native config
// is owned by ez-code qualify; a user's own opencode.json is never written.
//
// The check is lexical: NativeConfig inside <profile>/config counts as
// managed even if that file is a symlink. Writes never follow it, because
// managedStore opens every path with RESOLVE_NO_SYMLINKS.
func extensionManagement(c Config) (bool, string) {
	if c.Management == "external" {
		return false, "외부에서 관리하는 Provider입니다. 확장은 사용자의 OpenCode 설정에서 변경하세요."
	}
	if c.Protocol != "v2" {
		return false, "OpenCode V2 Provider에서만 확장을 관리할 수 있습니다."
	}
	if !filepath.IsAbs(c.Profile) || filepath.Clean(c.Profile) != c.Profile || c.Profile == "/" {
		return false, "Provider 프로필 경로를 확인할 수 없어 읽기 전용입니다."
	}
	if native := strings.TrimSpace(c.NativeConfig); native != "" {
		base := filepath.Join(c.Profile, "config")
		target := native
		if !filepath.IsAbs(target) {
			target = filepath.Join(base, target)
		}
		rel, err := filepath.Rel(base, filepath.Clean(target))
		if err != nil || !filepath.IsLocal(rel) {
			return false, "사용자가 지정한 OpenCode 설정 파일을 사용하는 Provider는 읽기 전용입니다."
		}
	}
	return true, ""
}

// managedStore pins the provider profile directory and resolves every path
// beneath it without following symlinks or crossing mounts.
type managedStore struct {
	root *os.File
}

func openManagedStore(c Config) (*managedStore, error) {
	if ok, _ := extensionManagement(c); !ok {
		return nil, errExtensionReadOnly
	}
	real, err := filepath.EvalSymlinks(c.Profile)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open(real, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return &managedStore{root: os.NewFile(uintptr(fd), real)}, nil
}

func (m *managedStore) Close() error { return m.root.Close() }

func (m *managedStore) path(rel string) string { return filepath.Join(m.root.Name(), rel) }

// mkdirs creates each missing component of rel (0700) beneath the pinned root.
func (m *managedStore) mkdirs(rel string) error {
	current := ""
	for _, part := range strings.Split(rel, "/") {
		next := part
		if current != "" {
			next = current + "/" + part
		}
		fd, err := workspaceOpenAt(m.root, next, unix.O_PATH|unix.O_DIRECTORY)
		if err == nil {
			unix.Close(fd)
			current = next
			continue
		}
		if !errors.Is(err, unix.ENOENT) {
			return managedPathError(err)
		}
		parent := "."
		if current != "" {
			parent = current
		}
		pfd, err := workspaceOpenAt(m.root, parent, unix.O_RDONLY|unix.O_DIRECTORY)
		if err != nil {
			return managedPathError(err)
		}
		err = unix.Mkdirat(pfd, part, 0o700)
		unix.Close(pfd)
		if err != nil && !errors.Is(err, unix.EEXIST) {
			return err
		}
		current = next
	}
	return nil
}

func managedPathError(err error) error {
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.EXDEV) || errors.Is(err, errWorkspacePath) {
		return errManagedSymlink
	}
	return err
}

// read returns the file content, or os.ErrNotExist when it is absent.
func (m *managedStore) read(rel string, limit int64) ([]byte, error) {
	// O_NONBLOCK: opening a FIFO planted at the path must not hang; the
	// regular-file check below then refuses it.
	fd, err := workspaceOpenAt(m.root, rel, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil, os.ErrNotExist
		}
		return nil, managedPathError(err)
	}
	file := os.NewFile(uintptr(fd), rel)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errManagedSymlink
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("파일이 %dKB를 초과합니다.", limit>>10)
	}
	return data, nil
}

// write replaces rel atomically (temp file + rename in the pinned parent).
func (m *managedStore) write(rel string, data []byte) error {
	dir, base := filepath.Dir(rel), filepath.Base(rel)
	if err := m.mkdirs(dir); err != nil {
		return err
	}
	if info, err := workspaceLstat(m.root, rel); err == nil && info.Mode&unix.S_IFMT != unix.S_IFREG {
		return errManagedSymlink
	} else if err != nil && !errors.Is(err, unix.ENOENT) {
		return managedPathError(err)
	}
	parent, err := workspaceOpenAt(m.root, dir, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return managedPathError(err)
	}
	defer unix.Close(parent)
	tmp := ".ez-extension-" + token()[:12]
	fd, err := unix.Openat(parent, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), tmp)
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		_ = unix.Unlinkat(parent, tmp, 0)
		return err
	}
	if err := unix.Renameat(parent, tmp, parent, base); err != nil {
		_ = unix.Unlinkat(parent, tmp, 0)
		return err
	}
	return unix.Fsync(parent)
}

// readConfig parses the managed opencode.json. A missing file is an empty document.
func (m *managedStore) readConfig() (map[string]any, error) {
	data, err := m.read(managedExtensionConfig, maxManagedConfigBytes)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string]any{}, nil
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if dec.Decode(&doc) != nil || doc == nil || dec.Decode(&struct{}{}) != io.EOF {
		return nil, errManagedConfig
	}
	return doc, nil
}

func (m *managedStore) writeConfig(doc map[string]any) error {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	if out.Len() > maxManagedConfigBytes {
		return errors.New("설정 파일이 256KB를 초과합니다.")
	}
	return m.write(managedExtensionConfig, out.Bytes())
}

// managedServers returns mcp.servers from doc, creating the maps when create is set.
func managedServers(doc map[string]any, create bool) map[string]any {
	section, _ := doc["mcp"].(map[string]any)
	if section == nil {
		if !create {
			return nil
		}
		section = map[string]any{}
		doc["mcp"] = section
	}
	servers, _ := section["servers"].(map[string]any)
	if servers == nil && create {
		servers = map[string]any{}
		section["servers"] = servers
	}
	return servers
}

func skillFile(name string) string { return managedSkillDir + "/" + name + "/SKILL.md" }

func (m *managedStore) readSkill(name string) ([]byte, error) {
	if !skillNamePattern.MatchString(name) || len(name) > 64 {
		return nil, os.ErrNotExist
	}
	// skillDocument JSON-quotes the description, which at worst doubles it.
	return m.read(skillFile(name), maxSkillBytes+2*maxSkillDescription+512)
}

func (m *managedStore) writeSkill(name string, data []byte) error {
	return m.write(skillFile(name), data)
}

// managedSkills lists skill directory names that contain a SKILL.md.
func (m *managedStore) managedSkills() []string {
	fd, err := workspaceOpenAt(m.root, managedSkillDir, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return nil
	}
	dir := os.NewFile(uintptr(fd), managedSkillDir)
	defer dir.Close()
	entries, _ := dir.ReadDir(512)
	var names []string
	for _, entry := range entries {
		if entry.IsDir() && skillNamePattern.MatchString(entry.Name()) {
			if info, err := workspaceLstat(m.root, skillFile(entry.Name())); err == nil && info.Mode&unix.S_IFMT == unix.S_IFREG {
				names = append(names, entry.Name())
			}
		}
	}
	slices.Sort(names)
	return names
}

// deleteSkill removes skills/<name> recursively without following links.
func (m *managedStore) deleteSkill(name string) error {
	if !skillNamePattern.MatchString(name) || len(name) > 64 {
		return os.ErrNotExist
	}
	parent, err := workspaceOpenAt(m.root, managedSkillDir, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return os.ErrNotExist
		}
		return managedPathError(err)
	}
	defer unix.Close(parent)
	// Walk once without deleting so a too-large tree is refused whole
	// instead of being left half deleted.
	budget := 2048
	if err := removeTreeAt(parent, name, 0, &budget, true); err != nil {
		return err
	}
	return removeTreeAt(parent, name, 0, nil, false)
}

// removeTreeAt deletes name under parent without following links. With dry
// set it only checks the size and depth limits against budget.
func removeTreeAt(parent int, name string, depth int, budget *int, dry bool) error {
	var st unix.Stat_t
	if err := unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return os.ErrNotExist
		}
		return err
	}
	if dry {
		*budget--
		if *budget < 0 || depth > 8 {
			return errors.New("스킬 디렉터리에 파일이 너무 많아 삭제하지 않았습니다.")
		}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		if dry {
			return nil
		}
		return unix.Unlinkat(parent, name, 0)
	}
	fd, err := unix.Openat2(parent, name, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: workspacePathResolution | unix.RESOLVE_NO_XDEV})
	if err != nil {
		return managedPathError(err)
	}
	dir := os.NewFile(uintptr(fd), name)
	entries, err := dir.ReadDir(-1)
	if err != nil {
		dir.Close()
		return err
	}
	for _, entry := range entries {
		if err := removeTreeAt(fd, entry.Name(), depth+1, budget, dry); err != nil && !errors.Is(err, os.ErrNotExist) {
			dir.Close()
			return err
		}
	}
	dir.Close()
	if dry {
		return nil
	}
	return unix.Unlinkat(parent, name, unix.AT_REMOVEDIR)
}

// mcpInput is an add/edit request. A nil secret value keeps the stored value.
type mcpInput struct {
	Type        string             `json:"type"`
	Command     []string           `json:"command,omitempty"`
	Environment map[string]*string `json:"environment,omitempty"`
	URL         string             `json:"url,omitempty"`
	Headers     map[string]*string `json:"headers,omitempty"`
	Disabled    *bool              `json:"disabled,omitempty"`
	Timeout     *mcpTimeout        `json:"timeout,omitempty"`
}

type mcpTimeout struct {
	Startup   *int64 `json:"startup,omitempty"`
	Catalog   *int64 `json:"catalog,omitempty"`
	Execution *int64 `json:"execution,omitempty"`
}

func validMCPName(name string) bool { return mcpNamePattern.MatchString(name) }

func plainText(value string, limit int, allowSpace bool) bool {
	if value == "" || len(value) > limit || !utf8.ValidString(value) {
		return false
	}
	return strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && !(allowSpace && r == '\t')
	}) < 0
}

// buildMCPEntry validates in against the V2 Mcp.LocalConfig/RemoteConfig
// schemas and merges it into existing, keeping keys the form does not edit.
func buildMCPEntry(in mcpInput, existing map[string]any) (map[string]any, error) {
	entry := map[string]any{}
	keep := func(keys ...string) {
		for _, key := range keys {
			if v, ok := existing[key]; ok {
				entry[key] = v
			}
		}
	}
	if existing != nil && str(existing["type"]) == in.Type {
		keep("codemode", "protocol", "pool", "timeout")
	}
	switch in.Type {
	case "local":
		if len(in.Command) == 0 || len(in.Command) > maxMCPDefinitionValues {
			return nil, errors.New("실행할 명령을 입력하세요.")
		}
		for _, arg := range in.Command {
			if len(arg) > 4096 || !utf8.ValidString(arg) || strings.IndexFunc(arg, unicode.IsControl) >= 0 {
				return nil, errors.New("명령 인자에 제어 문자를 사용할 수 없습니다.")
			}
		}
		if strings.TrimSpace(in.Command[0]) == "" {
			return nil, errors.New("실행할 명령을 입력하세요.")
		}
		var storedCommand []string
		if str(existing["type"]) == "local" {
			for _, arg := range rows(existing["command"]) {
				storedCommand = append(storedCommand, str(arg))
			}
		}
		resolved, err := resolveMCPCommand(in.Command, storedCommand)
		if err != nil {
			return nil, err
		}
		in.Command = resolved
		if in.URL != "" || in.Headers != nil {
			return nil, errors.New("로컬 서버에는 URL이나 헤더를 지정할 수 없습니다.")
		}
		if str(existing["type"]) == "local" {
			keep("cwd")
		}
		entry["type"] = "local"
		command := make([]any, len(in.Command))
		for i, arg := range in.Command {
			command[i] = arg
		}
		entry["command"] = command
		// Stored values stay with the program they were given to.
		storedEnv, retarget := object(existing["environment"]), ""
		// Bound to the whole command: launchers such as npx or uvx are the
		// usual first word, so a changed package must not inherit secrets.
		if previous := rows(existing["command"]); !slices.EqualFunc(previous, in.Command, func(a any, b string) bool { return str(a) == b }) {
			retarget = "실행 명령이 바뀌어"
		}
		env, err := mergeSecretMap(in.Environment, storedEnv, envNamePattern, "환경 변수", retarget)
		if err != nil {
			return nil, err
		}
		if len(env) > 0 {
			entry["environment"] = env
		}
	case "remote":
		storedURL := ""
		if str(existing["type"]) == "remote" {
			storedURL = str(existing["url"])
		}
		resolved, err := resolveMCPURL(in.URL, storedURL)
		if err != nil {
			return nil, err
		}
		if len(in.Command) > 0 || in.Environment != nil {
			return nil, errors.New("원격 서버에는 명령이나 환경 변수를 지정할 수 없습니다.")
		}
		if str(existing["type"]) == "remote" {
			keep("oauth")
		}
		entry["type"] = "remote"
		entry["url"] = resolved
		// Stored headers are sent only to the origin they were saved for.
		retarget := ""
		if storedURL == "" || urlOrigin(storedURL) != urlOrigin(resolved) {
			retarget = "서버 주소가 바뀌어"
		}
		headers, err := mergeSecretMap(in.Headers, object(existing["headers"]), headerNamePattern, "헤더", retarget)
		if err != nil {
			return nil, err
		}
		if len(headers) > 0 {
			entry["headers"] = headers
		}
	default:
		return nil, errors.New("서버 종류는 local 또는 remote여야 합니다.")
	}
	if in.Timeout != nil {
		timeout := map[string]any{}
		for key, value := range map[string]*int64{"startup": in.Timeout.Startup, "catalog": in.Timeout.Catalog, "execution": in.Timeout.Execution} {
			if value == nil {
				continue
			}
			if *value <= 0 || *value > 86_400_000 {
				return nil, errors.New("시간 제한은 1ms 이상 24시간 이하로 입력하세요.")
			}
			timeout[key] = *value
		}
		delete(entry, "timeout")
		if len(timeout) > 0 {
			entry["timeout"] = timeout
		}
	}
	disabled := in.Disabled != nil && *in.Disabled
	if in.Disabled == nil && existing != nil {
		disabled, _ = existing["disabled"].(bool)
	}
	if disabled {
		entry["disabled"] = true
	}
	return entry, nil
}

// urlOrigin is scheme://host:port, lowercased, with the port of an http or
// https address written out when the address leaves it to the scheme: an
// address with and one without its default port name the same server, so a
// value stored for one stays with the other.
func urlOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	scheme, port := strings.ToLower(u.Scheme), u.Port()
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// resolveMCPCommand keeps the stored command when the client sends back the
// masked view of it, as an older web client does on every save. Like stored
// environment values, a masked argument stays with the exact command it was
// given to, so any other change requires the value to be entered again.
func resolveMCPCommand(input, stored []string) ([]string, error) {
	if len(stored) > 0 && slices.Equal(input, maskCommand(stored)) {
		return stored, nil
	}
	if !slices.ContainsFunc(input, func(arg string) bool { return strings.Contains(arg, maskedValue) }) {
		return input, nil
	}
	if len(stored) == 0 || !slices.Equal(input, maskCommand(stored)) {
		return nil, errors.New("명령 인자의 " + maskedValue + "는 저장된 명령을 그대로 유지할 때만 쓸 수 있습니다. 값을 다시 입력하세요.")
	}
	return stored, nil
}

// resolveMCPURL turns an edited URL into the value to store. A query value
// shown masked (•••) keeps the stored value for that key when the origin is
// unchanged; the mask itself is never stored or sent. Removing a parameter
// clears it and typing a value replaces it.
func resolveMCPURL(input, stored string) (string, error) {
	if stored != "" && input == maskURL(stored) {
		return stored, nil
	}
	if !strings.Contains(input, maskedValue) {
		return input, validMCPURL(input)
	}
	if err := validMCPURL(input); err != nil {
		return "", err
	}
	if stored == "" || urlOrigin(stored) != urlOrigin(input) {
		return "", errors.New("서버 주소가 바뀌어 URL의 " + maskedValue + " 값을 유지할 수 없습니다. 값을 다시 입력하세요.")
	}
	u, err := url.Parse(input)
	if err != nil {
		return "", errors.New("서버 URL 형식을 확인하세요.")
	}
	old, _ := url.Parse(stored)
	// A masked path segment or fragment keeps the stored one only while the
	// masked form is unchanged. The origin was compared above, so a stored
	// value is never put back into a URL that leads somewhere else.
	if strings.Contains(u.Path, maskedValue) && u.Path == maskURLPath(old.Path) {
		u.Path, u.RawPath = old.Path, old.RawPath
	}
	if u.Fragment == maskedValue && old.Fragment != "" {
		u.Fragment, u.RawFragment = old.Fragment, old.RawFragment
	}
	if strings.Contains(u.Host+u.Path+u.RawPath+u.Fragment, maskedValue) {
		return "", errors.New("URL의 " + maskedValue + "는 저장된 쿼리 값을 유지할 때만 쓸 수 있습니다.")
	}
	query, oldQuery := u.Query(), old.Query()
	for key, values := range query {
		if strings.Contains(key, maskedValue) {
			return "", errors.New("URL의 " + maskedValue + "는 저장된 쿼리 값을 유지할 때만 쓸 수 있습니다.")
		}
		var merged []string
		for _, value := range values {
			switch {
			case value == maskedValue:
				if len(oldQuery[key]) == 0 {
					return "", fmt.Errorf("URL의 %s 값이 저장되어 있지 않습니다. 값을 입력하세요.", clippedText(key, 40))
				}
				merged = append(merged, oldQuery[key]...)
			case strings.Contains(value, maskedValue):
				return "", fmt.Errorf("URL의 %s 값에 %s를 섞어 쓸 수 없습니다.", clippedText(key, 40), maskedValue)
			default:
				merged = append(merged, value)
			}
		}
		query[key] = merged
	}
	u.RawQuery = query.Encode()
	result := u.String()
	return result, validMCPURL(result)
}

func validMCPURL(raw string) error {
	if !plainText(raw, 2048, false) {
		return errors.New("서버 URL을 입력하세요.")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Opaque != "" {
		return errors.New("http:// 또는 https:// 로 시작하는 서버 URL을 입력하세요.")
	}
	if u.User != nil {
		return errors.New("URL에 계정 정보를 넣지 말고 헤더로 입력하세요.")
	}
	return nil
}

// mergeSecretMap applies key/value input where a nil value keeps the stored
// secret. Keys absent from the input are removed.
//
// retarget is set when the destination changed (another command or origin):
// a stored value is then not carried over and must be entered again.
func mergeSecretMap(in map[string]*string, stored map[string]any, pattern *regexp.Regexp, label, retarget string) (map[string]any, error) {
	if len(in) > maxMCPDefinitionValues {
		return nil, fmt.Errorf("%s는 %d개까지 입력할 수 있습니다.", label, maxMCPDefinitionValues)
	}
	out := map[string]any{}
	for key, value := range in {
		if !pattern.MatchString(key) {
			return nil, fmt.Errorf("%s 이름 %q 형식을 확인하세요.", label, clippedText(key, 40))
		}
		if value == nil {
			previous, ok := stored[key].(string)
			if ok && retarget != "" {
				return nil, fmt.Errorf("%s 저장된 %s %s의 값을 다시 입력하세요.", retarget, label, key)
			}
			if !ok {
				return nil, fmt.Errorf("%s %s의 값을 입력하세요.", label, key)
			}
			out[key] = previous
			continue
		}
		if len(*value) > 8192 || !utf8.ValidString(*value) || strings.ContainsAny(*value, "\x00\r\n") {
			return nil, fmt.Errorf("%s %s의 값 형식을 확인하세요.", label, key)
		}
		if strings.Contains(*value, maskedValue) {
			return nil, fmt.Errorf("%s %s의 값에 %s를 쓸 수 없습니다. 저장된 값을 유지하려면 비워 두세요.", label, key, maskedValue)
		}
		out[key] = *value
	}
	return out, nil
}

// mcpDefinitionView is a definition with every environment and header value
// removed. Secret-looking command arguments and the query values, fragment
// and credential-like path segments of a URL are masked too.
type mcpDefinitionView struct {
	Type        string   `json:"type"`
	Command     []string `json:"command,omitempty"`
	Environment []string `json:"environment,omitempty"`
	URL         string   `json:"url,omitempty"`
	Headers     []string `json:"headers,omitempty"`
	OAuth       bool     `json:"oauth,omitempty"`
	Disabled    bool     `json:"disabled,omitempty"`
	Cwd         string   `json:"cwd,omitempty"`
	Protocol    string   `json:"protocol,omitempty"`
	Timeout     obj      `json:"timeout,omitempty"`
}

const maskedValue = "•••"

func maskedMCPDefinition(entry map[string]any) *mcpDefinitionView {
	if entry == nil {
		return nil
	}
	view := &mcpDefinitionView{Type: str(entry["type"]), Cwd: str(entry["cwd"]), Protocol: str(entry["protocol"]), Timeout: object(entry["timeout"])}
	view.Disabled, _ = entry["disabled"].(bool)
	for _, arg := range rows(entry["command"]) {
		view.Command = append(view.Command, str(arg))
	}
	view.Command = maskCommand(view.Command)
	for key := range object(entry["environment"]) {
		view.Environment = append(view.Environment, key)
	}
	for key := range object(entry["headers"]) {
		view.Headers = append(view.Headers, key)
	}
	slices.Sort(view.Environment)
	slices.Sort(view.Headers)
	if raw := str(entry["url"]); raw != "" {
		view.URL = maskURL(raw)
	}
	switch oauth := entry["oauth"].(type) {
	case map[string]any:
		view.OAuth = true
	case bool:
		view.OAuth = oauth
	default:
		view.OAuth = view.Type == "remote" && entry["oauth"] == nil && len(view.Headers) == 0
	}
	return view
}

func maskURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return maskedValue
	}
	u.User = nil
	if u.Fragment != "" {
		u.Fragment, u.RawFragment = maskedValue, ""
	}
	if masked := maskURLPath(u.Path); masked != u.Path {
		u.Path, u.RawPath = masked, ""
	}
	if u.RawQuery != "" {
		query := u.Query()
		for key := range query {
			query[key] = []string{"x"}
		}
		u.RawQuery = strings.ReplaceAll(query.Encode(), "=x", "="+maskedValue)
	}
	return strings.ReplaceAll(u.String(), url.PathEscape(maskedValue), maskedValue)
}

// Most path segments are plain names a user needs to read, so only segments
// shaped like a credential are masked: a long mix of letters and digits, or a
// colon as in Telegram's /bot<id>:<token>/ form.
func credentialSegment(segment string) bool {
	if strings.Contains(segment, ":") {
		return true
	}
	return len(segment) > 20 && strings.IndexFunc(segment, unicode.IsLetter) >= 0 && strings.IndexFunc(segment, unicode.IsDigit) >= 0
}

func maskURLPath(path string) string {
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if credentialSegment(segment) {
			segments[i] = maskedValue
		}
	}
	return strings.Join(segments, "/")
}

// secretName reports whether a flag, variable or header name says that its
// value is a secret.
func secretName(name string) bool {
	words := nameWordPattern.FindAllString(name, -1)
	for i, word := range words {
		if secretNameWords.MatchString(word) || i == len(words)-1 && secretNameLastWords.MatchString(word) {
			return true
		}
	}
	return false
}

// A flag such as "--skip-auth" or "--no-token" switches something off; the
// word after it is an ordinary argument.
var switchFlagPattern = regexp.MustCompile(`(?i)^(no|skip|disable|disabled|without|enable|enabled|use|require|allow|with|ignore)$`)

// maskedArgument returns command[i] as it may be shown and the parts of it
// that must not be. It hides:
//   - what follows "=" in "--token=v" and "API_KEY=v";
//   - the word after a bare flag such as "--api-key";
//   - the value of a header given as one argument ("Authorization: Bearer v");
//   - a credential after "Bearer", "Basic" or "token" anywhere else;
//   - the secret parts of an argument that is an http(s) URL.
//
// A single-letter flag ("-p v") says nothing about its value and is shown.
func maskedArgument(command []string, i int) (string, []string) {
	arg := command[i]
	if name, value, found := strings.Cut(arg, "="); found && value != "" {
		flag := strings.TrimLeft(name, "-")
		if flag != "" && (flag != name || envNamePattern.MatchString(name)) && secretName(flag) {
			return name + "=" + maskedValue, []string{value}
		}
		// A value after a bare flag may itself hold "=", as base64 does.
	}
	if i > 0 && arg != "" && !strings.HasPrefix(arg, "-") {
		previous := command[i-1]
		flag := strings.TrimLeft(previous, "-")
		words := nameWordPattern.FindAllString(flag, -1)
		if flag != previous && len(flag) > 1 && !strings.Contains(previous, "=") && secretName(flag) &&
			(len(words) < 2 || !switchFlagPattern.MatchString(words[0])) {
			return maskedValue, []string{arg}
		}
	}
	if u, err := url.Parse(arg); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		masked := maskURL(arg)
		if u.User != nil {
			// maskURL drops the user and password. Here their place stays
			// visible, so that saving the shown command cannot silently
			// store it without them.
			masked = strings.Replace(masked, "://", "://"+maskedValue+"@", 1)
		}
		if masked != arg {
			return masked, urlSecrets(arg)
		}
		return arg, nil
	}
	if match := headerArgPattern.FindStringSubmatchIndex(arg); match != nil && secretName(arg[match[2]:match[3]]) {
		at := match[1] - 1
		return arg[:at] + maskedValue, []string{arg[at:]}
	}
	if match := schemeArgPattern.FindStringIndex(arg); match != nil {
		at := match[1] - 1
		return arg[:at] + maskedValue, []string{arg[at:]}
	}
	return arg, nil
}

func maskCommand(command []string) []string {
	out := slices.Clone(command)
	for i := range command {
		out[i], _ = maskedArgument(command, i)
	}
	return out
}

// definitionSecrets lists values that must never leave the Daemon.
func definitionSecrets(entry map[string]any) []string {
	var out []string
	var command []string
	for _, arg := range rows(entry["command"]) {
		command = append(command, str(arg))
	}
	for i := range command {
		_, hidden := maskedArgument(command, i)
		for _, value := range hidden {
			// "Bearer <token>": scrub the token alone too.
			out = append(out, secretTokens(strings.TrimSpace(value))...)
		}
	}
	for _, value := range object(entry["environment"]) {
		if text := str(value); len(text) >= 3 {
			out = append(out, text)
		}
	}
	// Header values carry schemes ("Bearer <token>"): scrub the token alone too.
	for _, value := range object(entry["headers"]) {
		out = append(out, secretTokens(str(value))...)
	}
	if oauth := object(entry["oauth"]); oauth != nil {
		if secret := str(oauth["client_secret"]); len(secret) >= 3 {
			out = append(out, secret)
		}
	}
	return append(out, urlSecrets(str(entry["url"]))...)
}

// urlSecrets lists the parts of a URL that maskURL hides.
func urlSecrets(raw string) []string {
	var out []string
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	keep := func(value string) {
		if len(value) >= 3 {
			out = append(out, value)
		}
	}
	for _, values := range u.Query() {
		for _, value := range values {
			keep(value)
		}
	}
	if u.User != nil {
		keep(u.User.Username())
		if password, ok := u.User.Password(); ok {
			keep(password)
		}
	}
	keep(u.Fragment)
	if values, err := url.ParseQuery(u.Fragment); err == nil {
		for _, list := range values {
			for _, value := range list {
				keep(value)
			}
		}
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if credentialSegment(segment) {
			keep(segment)
		}
	}
	return out
}

// scrubSecrets replaces every known secret value, longest first.
func scrubSecrets(text string, secrets []string) string {
	ordered := slices.Clone(secrets)
	slices.SortFunc(ordered, func(a, b string) int { return len(b) - len(a) })
	for _, secret := range ordered {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, maskedValue)
		}
	}
	return redact.Secrets(text)
}

// skillDocument renders SKILL.md with YAML frontmatter. JSON string syntax is
// valid YAML, so name and description are always safely quoted.
func skillDocument(name, description, body string) ([]byte, error) {
	if !skillNamePattern.MatchString(name) || len(name) > 64 {
		return nil, errors.New("스킬 이름은 영문 소문자·숫자·하이픈(-) 조합, 64자 이하로 입력하세요.")
	}
	description = strings.TrimSpace(description)
	if !plainText(description, maxSkillDescription, false) {
		return nil, errors.New("스킬 설명을 한 줄(1024자 이하)로 입력하세요.")
	}
	if !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		return nil, errors.New("스킬 본문 형식을 확인하세요.")
	}
	if len(body) > maxSkillBytes {
		return nil, errors.New("스킬 본문은 64KB 이하로 입력하세요.")
	}
	quote := func(v string) string {
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(v)
		return strings.TrimSuffix(out.String(), "\n")
	}
	body = strings.TrimLeft(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	doc := "---\nname: " + quote(name) + "\ndescription: " + quote(description) + "\n---\n\n" + body
	if !strings.HasSuffix(doc, "\n") {
		doc += "\n"
	}
	return []byte(doc), nil
}

// splitSkillDocument separates frontmatter from the body of a SKILL.md.
func splitSkillDocument(doc string) (description, body string) {
	doc = strings.ReplaceAll(doc, "\r\n", "\n")
	if !strings.HasPrefix(doc, "---\n") {
		return "", doc
	}
	end := strings.Index(doc[4:], "\n---")
	if end < 0 {
		return "", doc
	}
	front := doc[4 : 4+end]
	rest := doc[4+end+4:]
	rest = strings.TrimPrefix(strings.TrimPrefix(rest, "\n"), "\n")
	for _, line := range strings.Split(front, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(key) != "description" {
			continue
		}
		value = strings.TrimSpace(value)
		var unquoted string
		if strings.HasPrefix(value, `"`) && json.Unmarshal([]byte(value), &unquoted) == nil {
			value = unquoted
		} else {
			value = strings.Trim(value, `'"`)
		}
		description = value
	}
	return description, rest
}

// effectiveSecrets lists every value the Daemon hands to a probe child or
// sends as a header or URL: stored values, the tokens inside them, values
// resolved from {env:NAME} references and the provider's AllowEnv values.
func effectiveSecrets(c Config, entry map[string]any) []string {
	out := definitionSecrets(entry)
	allowed, _ := externalEnvironment(c)
	for _, kv := range allowed {
		key, value, ok := strings.Cut(kv, "=")
		if !ok || len(value) < 3 {
			continue
		}
		if allowEnvIsSecret(key) {
			out = append(out, value)
		} else if u, err := url.Parse(value); err == nil && u.User != nil {
			// A readable proxy URL can still carry a password.
			if password, set := u.User.Password(); set && len(password) >= 3 {
				out = append(out, password)
			}
		}
	}
	base, _ := mcpProbeEnvironment(c)
	var values []string
	for _, field := range []string{"environment", "headers"} {
		for _, value := range object(entry[field]) {
			values = append(values, str(value))
		}
	}
	for _, arg := range rows(entry["command"]) {
		values = append(values, str(arg))
	}
	values = append(values, str(entry["url"]))
	for _, value := range values {
		for _, match := range envReference.FindAllStringSubmatch(value, -1) {
			if resolved := expandEnvReferences(match[0], base); len(resolved) >= 3 {
				out = append(out, resolved)
			}
		}
	}
	return out
}

// allowEnvIsSecret decides by name whether a provider variable handed to the
// probe child is a secret, leaning to "secret". A name with a secret word
// (KEY, TOKEN, SECRET, PASSWORD, PASSWD, CREDENTIAL(S), AUTH) is a secret
// unless it names a file, directory or socket (GOOGLE_APPLICATION_CREDENTIALS,
// *_FILE, *_PATH, *_DIR, SSH_AUTH_SOCK): those hold paths. Otherwise only
// clearly non-secret kinds stay readable: URLs and endpoints (proxies
// included), region, project, location, profile, IDs of an organisation or
// project, and certificate settings. Anything else is scrubbed.
func allowEnvIsSecret(key string) bool {
	parts := strings.Split(key, "_")
	last := parts[len(parts)-1]
	if key == "GOOGLE_APPLICATION_CREDENTIALS" || slices.Contains([]string{"FILE", "PATH", "DIR", "SOCK"}, last) {
		return false
	}
	for _, part := range parts {
		switch part {
		case "KEY", "KEYS", "TOKEN", "SECRET", "PASSWORD", "PASSWD", "CREDENTIAL", "CREDENTIALS", "AUTH":
			return true
		}
	}
	switch key {
	case "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "ALL_PROXY", "NODE_EXTRA_CA_CERTS":
		return false
	}
	for _, part := range parts {
		switch part {
		case "URL", "ENDPOINT", "REGION", "PROJECT", "LOCATION", "PROFILE", "CERT":
			return false
		}
	}
	return true
}

// secretTokens returns a value and each word in it long enough to be a
// credential, so "Bearer tok-…" also scrubs a bare "tok-…" echo.
func secretTokens(value string) []string {
	var out []string
	if len(value) >= 3 {
		out = append(out, value)
	}
	for _, word := range strings.Fields(value) {
		if len(word) >= 6 && word != value && !slices.Contains([]string{"Bearer", "Basic", "Token", "Digest"}, word) {
			out = append(out, word)
		}
	}
	return out
}
