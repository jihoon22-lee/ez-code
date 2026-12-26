package ade

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

//go:embed native_releases.json
var releaseCatalog []byte
var distributionPins = func() map[string]map[string]struct{ Executable string } {
	var pins map[string]map[string]struct{ Executable string }
	if err := json.Unmarshal(releaseCatalog, &pins); err != nil {
		panic(err)
	}
	return pins
}()

// verifiedExecutable reports whether the executable is now the official file
// of the version given. Nothing about the file is kept between starts: one
// replaced in place is judged as it is at the next start, whichever way it
// was registered.
func verifiedExecutable(c Config) (bool, error) {
	assets := distributionPins[c.Version]
	if len(assets) == 0 {
		return false, nil
	}
	file, err := os.Open(c.Executable)
	if err != nil {
		return false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false, errors.New("invalid provider executable")
	}
	hash := sha256.New()
	if _, err = io.Copy(hash, file); err != nil {
		return false, err
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	for _, asset := range assets {
		if asset.Executable == actual {
			return true, nil
		}
	}
	return false, nil
}

func nativeIdentityPath(c Config) string {
	db := sessionStorage(c)
	if db == filepath.Join(c.Profile, "data", "opencode", "opencode.db") {
		return filepath.Join(c.Profile, "state", "ez-code-native-identity.json")
	}
	// Version protection follows an external database across profile edits.
	return filepath.Join(Root(), "native-identities", fmt.Sprintf("%x.json", sha256.Sum256([]byte(db))))
}

func validateNativeDirectories(c Config) error {
	root, err := filepath.EvalSymlinks(c.Profile)
	if err != nil {
		return err
	}
	for _, name := range []string{"home", "config", "data", "cache", "state", "runtime", "tmp"} {
		dir := filepath.Join(root, name)
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			return errors.New("provider profile requires private directories")
		}
	}
	db := sessionStorage(c)
	for _, name := range []string{filepath.Dir(db), db, db + "-wal", db + "-shm", nativeIdentityPath(c)} {
		info, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if name == filepath.Dir(db) && !info.IsDir() || name != filepath.Dir(db) && !info.Mode().IsRegular() {
			return errors.New("invalid Native database or profile path")
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); ok && info.Mode().IsRegular() && stat.Nlink != 1 {
			return errors.New("Native database and profile identity must have a single owner")
		}
	}
	return nil
}

func parseSemver(v string) ([3]int, bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "opencode v")
	v = strings.TrimPrefix(v, "v")
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return [3]int{}, false
	}
	var out [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

func compareSemver(a, b string) int {
	pa, okA := parseSemver(a)
	pb, okB := parseSemver(b)
	if !okA || !okB {
		if a == b {
			return 0
		}
		if a > b {
			return 1
		}
		return -1
	}
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] > pb[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

func (p *Provider) verifyNativeVersion(health any) string {
	data := object(p.unwrap(health))
	if len(data) == 0 {
		data = object(health)
	}
	reported := strings.TrimSpace(str(data["version"]))
	reported = strings.TrimPrefix(reported, "opencode v")
	reported = strings.TrimPrefix(reported, "v")
	if reported != "" {
		p.manageSessions = true
	}
	return reported
}

// Bind a version before Native opens its database. Allows forward in-place V2
// binary upgrades for the same provider ID while refusing cross-provider reuse
// or downgrades onto a newer database.
func bindNativeProfile(c Config) error {
	type profileIdentity struct {
		ID       string
		Protocol string
		Version  string
	}
	identity := profileIdentity{c.ID, c.Protocol, c.Version}
	data, _ := json.Marshal(identity)
	name := nativeIdentityPath(c)
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	writeAtomic := func(replace bool) error {
		temp, err := os.CreateTemp(filepath.Dir(name), ".native-identity-*")
		if err != nil {
			return err
		}
		defer os.Remove(temp.Name())
		_, err = temp.Write(data)
		err = errors.Join(err, temp.Sync(), temp.Close())
		if err != nil {
			return err
		}
		if replace {
			return os.Rename(temp.Name(), name)
		}
		return os.Link(temp.Name(), name)
	}
	match := func() error {
		current, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if string(current) == string(data) {
			return nil
		}
		var prev profileIdentity
		if json.Unmarshal(current, &prev) == nil &&
			prev.ID == c.ID && prev.Protocol == "v2" && c.Protocol == "v2" &&
			compareSemver(c.Version, prev.Version) > 0 {
			return writeAtomic(true)
		}
		return errors.New("Native profile is registered to a different provider or newer version")
	}
	if err := match(); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if pin, _ := pinnedNative(c.Version); c.Management == "external" || !pin.adoptsUnboundDatabase {
		_, err := os.Lstat(sessionStorage(c))
		explicit := c.Management == "external" && c.Env["OPENCODE_DB"] != "" && sessionStorage(c) != filepath.Join(c.Profile, "data", "opencode", "opencode.db")
		if !errors.Is(err, os.ErrNotExist) && !(err == nil && explicit) {
			return errors.New("existing Native database has no verified version binding")
		}
	}
	if err := writeAtomic(false); errors.Is(err, os.ErrExist) {
		return match()
	} else {
		return err
	}
}

func (p *Provider) verifyExternalAuthentication(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.address+"/api/session?limit=1", nil)
	if err != nil {
		return err
	}
	res, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized && res.StatusCode != http.StatusForbidden {
		return errors.New("external Native API must reject unauthenticated session reads")
	}
	return nil
}

var credentialEnv = regexp.MustCompile("^[A-Z][A-Z0-9_]*_(API_KEY|TOKEN|BASE_URL|API_URL|ENDPOINT)$")
var enterpriseCloudEnv = regexp.MustCompile("^(AWS|VERTEX|AZURE|ANTHROPIC|OPENAI|BEDROCK|GCP)_[A-Z0-9_]+$")

func externalEnvironment(c Config) ([]string, error) {
	if err := validatePathEnv(c); err != nil {
		return nil, err
	}
	switch c.Management {
	case "", "managed", "external":
	default:
		return nil, errors.New("unknown provider management")
	}
	if c.StartupPolicy != "" && c.StartupPolicy != "auto" && c.StartupPolicy != "manual" {
		return nil, errors.New("unknown provider startup policy")
	}
	if c.PluginPolicy != "" && c.PluginPolicy != "disabled" && c.PluginPolicy != "managed" {
		return nil, errors.New("unknown provider plugin policy")
	}
	if c.Management == "external" && c.NativeConfig != "" && !filepath.IsAbs(c.NativeConfig) {
		return nil, errors.New("external Native config requires an absolute path")
	}
	if err := validateACPConfig(c); err != nil {
		return nil, err
	}
	var env []string
	for _, key := range c.AllowEnv {
		if strings.HasPrefix(key, "OPENCODE_") || strings.HasPrefix(key, "EZ_") {
			return nil, errors.New("reserved Native environment")
		}
		if c.Protocol == protocolClaude && (strings.HasPrefix(key, "ANTHROPIC_") || strings.HasPrefix(key, "CLAUDE")) {
			// Claude Code finds its own sign-in. These variables would replace it,
			// or be those of a Claude Code session the Daemon was started from.
			return nil, errors.New("Claude Code는 터미널에서 로그인한 계정과 설정을 그대로 사용합니다. " + key + " 환경 변수는 전달할 수 없습니다.")
		}
		switch key {
		case "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "ALL_PROXY",
			"SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
			"SSH_AUTH_SOCK",
			"GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_LOCATION",
			"OPENAI_ORG_ID", "OPENAI_PROJECT_ID":
		default:
			if !credentialEnv.MatchString(key) && !enterpriseCloudEnv.MatchString(key) {
				return nil, fmt.Errorf("unsupported external environment name %q", key)
			}
		}
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env, nil
}

func (p *Provider) nativeCapabilities() providerCapabilities {
	jobs := p.jobSupport != nil && p.jobSupport.Load() == 1
	reasons := map[string]string{}
	if !p.manageSessions {
		reasons["manageSessions"] = "OpenCode V2 서버가 준비되면 활성화됩니다."
	}
	if !jobs {
		reasons["jobs"] = "이 OpenCode 버전에서는 백그라운드 Job API가 확인되지 않았습니다."
		reasons["jobCancellation"] = reasons["jobs"]
	}
	contextUsage := p.contextUsage != nil && p.contextUsage.Load() == 1
	if !contextUsage {
		reasons["contextUsage"] = contextUsageReason(p)
	}
	speeds := p.choices().speeds
	if len(speeds) == 0 {
		reasons["modelSpeed"] = "속도 메타데이터를 보고한 모델이 없습니다."
	}
	abilities := p.sessionAbilities()
	if !isAgentProtocol(p.Protocol) {
		if !p.manageSessions {
			reasons["compaction"] = reasons["manageSessions"]
			reasons["backgroundTools"] = reasons["manageSessions"]
		} else {
			if !p.supportsCompaction() {
				if p.compatProblem != "" {
					reasons["compaction"] = p.compatProblem
				} else {
					reasons["compaction"] = "이 OpenCode 버전에서는 대화 압축 API가 확인되지 않았습니다."
				}
			}
			if !p.supportsBackgroundTools() {
				if p.compatProblem != "" {
					reasons["backgroundTools"] = p.compatProblem
				} else {
					reasons["backgroundTools"] = "이 OpenCode 버전에서는 백그라운드 전환 API가 확인되지 않았습니다."
				}
			}
		}
		if !p.supportsAutomations() {
			reasons["automations"] = "이 OpenCode 버전에서는 네이티브 자동화 API가 확인되지 않았습니다."
		}
		if !p.supportsSessionAssets() {
			reasons["sessionAssets"] = "이 OpenCode 버전에서는 세션 미디어 자산 API가 확인되지 않았습니다."
		}
		if !p.supportsAudioGeneration() {
			reasons["audioGeneration"] = "이 OpenCode 버전에서는 음성 생성 API가 확인되지 않았습니다."
		}
	} else {
		reasons["backgroundTools"] = "이 CLI에는 해당 기능이 없습니다."
		if !abilities.compact {
			reasons["compaction"] = "이 CLI가 대화 압축 명령을 알려 주지 않았습니다."
		}
	}
	if !p.steers() {
		reasons["steering"] = "이 CLI는 실행 중에 지시를 더 받지 않습니다. 대기열에 추가하세요."
	}
	if !p.supportsReadOnlyReview() {
		if p.trustRevokedReason != "" {
			reasons["readOnlyGitReview"] = p.trustRevokedReason
		} else {
			reasons["readOnlyGitReview"] = "공식 배포 파일로 확인한 OpenCode이거나 설정에서 보안 경계 적용 신뢰를 켠 경우에만 사용할 수 있습니다."
		}
	}
	if p.Protocol == protocolClaude {
		return p.claudeCapabilities(reasons)
	}
	if p.Protocol == protocolCodex {
		return p.codexCapabilities(reasons)
	}
	todo := p.choices().todo
	return providerCapabilities{
		NativeInputs:         p.manageSessions,
		Reasons:              reasons,
		Jobs:                 jobs,
		JobCancellation:      jobs,
		NativeFirstToken:     p.manageSessions,
		ModelSpeed:           len(speeds) > 0,
		ManageSessions:       p.manageSessions,
		VerifiedDistribution: p.upstream,
		ReadOnlyGitReview:    p.supportsReadOnlyReview(),
		Compaction:           abilities.compact,
		BackgroundTools:      p.supportsBackgroundTools(),
		ContextUsage:         contextUsage,
		Automations:          p.supportsAutomations(),
		SessionAssets:        p.supportsSessionAssets(),
		AudioGeneration:      p.supportsAudioGeneration(),
		TodoTool:             todo,
		TodoToolFixed:        todo && !p.TodoTool && p.Protocol == protocolOpenCodeV2,
		Steering:             p.steers(),
		ModelSelection:       abilities.model,
		ModeSelection:        abilities.mode,
		ThinkingSelection:    abilities.thinking,
		SessionFork:          abilities.fork,
		SessionDelete:        abilities.remove,
	}
}

// todoToolReason explains the to-do tool of a running Provider where the
// stored choice (wanted) does not: p.TodoTool is what the process was started
// with, and OpenCode's own files can turn the tool on as well.
func (p *Provider) todoToolReason(wanted bool) string {
	if p.catalog == nil || p.catalog.Load() == nil {
		return ""
	}
	on := p.choices().todo
	switch {
	case p.Protocol != protocolOpenCodeV2:
		if on {
			return ""
		}
		if p.Protocol == protocolACP {
			return "이 CLI가 계획을 알려 줄 때만 진행 단계가 보입니다."
		}
		return "ez-code 도구를 쓰지 않게 등록되어 있어 할 일 목록을 만들 수 없습니다."
	case on && !p.TodoTool:
		return "OpenCode 설정 파일에서 켜 두었습니다."
	case on && !wanted:
		return "다시 시작하면 꺼집니다."
	case on:
		return ""
	case wanted && !p.TodoTool:
		return "다시 시작하면 켜집니다."
	case wanted:
		return "켰지만 OpenCode가 이 도구를 내놓지 않습니다. 설정 파일을 확인하세요."
	}
	return "꺼져 있어 세션의 진행 단계가 보이지 않습니다."
}
