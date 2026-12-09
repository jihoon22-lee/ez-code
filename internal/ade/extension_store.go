package ade

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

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
)

// extensionManagement is the single predicate deciding whether ez-code may
// write a provider's MCP servers and skills. Only profiles whose Native config
// is owned by ez-code qualify; a user's own opencode.json is never written.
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
	fd, err := workspaceOpenAt(m.root, rel, unix.O_RDONLY|unix.O_NOFOLLOW)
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
	return m.read(skillFile(name), maxSkillBytes+maxSkillDescription+512)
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
	budget := 2048
	return removeTreeAt(parent, name, 0, &budget)
}

func removeTreeAt(parent int, name string, depth int, budget *int) error {
	var st unix.Stat_t
	if err := unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return os.ErrNotExist
		}
		return err
	}
	*budget--
	if *budget < 0 || depth > 8 {
		return errors.New("스킬 디렉터리에 파일이 너무 많아 삭제하지 않았습니다.")
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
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
		if err := removeTreeAt(fd, entry.Name(), depth+1, budget); err != nil && !errors.Is(err, os.ErrNotExist) {
			dir.Close()
			return err
		}
	}
	dir.Close()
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
		env, err := mergeSecretMap(in.Environment, object(existing["environment"]), envNamePattern, "환경 변수")
		if err != nil {
			return nil, err
		}
		if len(env) > 0 {
			entry["environment"] = env
		}
	case "remote":
		if err := validMCPURL(in.URL); err != nil {
			return nil, err
		}
		if len(in.Command) > 0 || in.Environment != nil {
			return nil, errors.New("원격 서버에는 명령이나 환경 변수를 지정할 수 없습니다.")
		}
		if str(existing["type"]) == "remote" {
			keep("oauth")
		}
		entry["type"] = "remote"
		entry["url"] = in.URL
		headers, err := mergeSecretMap(in.Headers, object(existing["headers"]), headerNamePattern, "헤더")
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
func mergeSecretMap(in map[string]*string, stored map[string]any, pattern *regexp.Regexp, label string) (map[string]any, error) {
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
			if !ok {
				return nil, fmt.Errorf("%s %s의 값을 입력하세요.", label, key)
			}
			out[key] = previous
			continue
		}
		if len(*value) > 8192 || !utf8.ValidString(*value) || strings.ContainsAny(*value, "\x00\r\n") {
			return nil, fmt.Errorf("%s %s의 값 형식을 확인하세요.", label, key)
		}
		out[key] = *value
	}
	return out, nil
}

// mcpDefinitionView is a definition with every environment and header value
// removed. Query values in a URL are masked too.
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
	if u.RawQuery != "" {
		query := u.Query()
		for key := range query {
			query[key] = []string{"x"}
		}
		u.RawQuery = strings.ReplaceAll(query.Encode(), "=x", "="+maskedValue)
	}
	return u.String()
}

// definitionSecrets lists values that must never leave the Daemon.
func definitionSecrets(entry map[string]any) []string {
	var out []string
	for _, field := range []string{"environment", "headers"} {
		for _, value := range object(entry[field]) {
			if text := str(value); len(text) >= 3 {
				out = append(out, text)
			}
		}
	}
	if oauth := object(entry["oauth"]); oauth != nil {
		if secret := str(oauth["client_secret"]); len(secret) >= 3 {
			out = append(out, secret)
		}
	}
	if u, err := url.Parse(str(entry["url"])); err == nil {
		for _, values := range u.Query() {
			for _, value := range values {
				if len(value) >= 3 {
					out = append(out, value)
				}
			}
		}
		if u.User != nil {
			if password, ok := u.User.Password(); ok && len(password) >= 3 {
				out = append(out, password)
			}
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
	return sanitizeSecrets(text)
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
