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

func verifiedExecutable(c Config) (bool, error) {
	assets := distributionPins[c.Version]
	if len(assets) == 0 && c.ExecutableSHA256 == "" {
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
	if c.ExecutableSHA256 != "" && c.ExecutableSHA256 != actual {
		return false, errors.New("registered executable hash changed")
	}
	for _, asset := range assets {
		if asset.Executable == actual {
			return true, nil
		}
	}
	return false, nil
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
	for _, name := range []string{"data/opencode", "data/opencode/opencode.db", "data/opencode/opencode.db-wal", "data/opencode/opencode.db-shm", "state/ez-code-native-identity.json"} {
		info, err := os.Lstat(filepath.Join(root, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if name == "data/opencode" && !info.IsDir() || name != "data/opencode" && !info.Mode().IsRegular() {
			return errors.New("invalid Native database or profile path")
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); ok && info.Mode().IsRegular() && stat.Nlink != 1 {
			return errors.New("Native database and profile identity must have a single owner")
		}
	}
	return nil
}

// Bind a version before Native opens its database. Legacy profiles acquire this
// marker on their first verified launch under the existing registration.
func bindNativeProfile(c Config) error {
	identity := struct{ ID, Protocol, Version string }{c.ID, c.Protocol, c.Version}
	data, _ := json.Marshal(identity)
	name := filepath.Join(c.Profile, "state", "ez-code-native-identity.json")
	match := func() error {
		current, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if string(current) != string(data) {
			return errors.New("Native profile is registered to a different provider or version")
		}
		return nil
	}
	if err := match(); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if c.Version == "2.2.5" || c.Management == "external" {
		_, err := os.Lstat(filepath.Join(c.Profile, "data", "opencode", "opencode.db"))
		if !errors.Is(err, os.ErrNotExist) {
			return errors.New("existing Native database has no verified version binding")
		}
	}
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
	if err = os.Link(temp.Name(), name); errors.Is(err, os.ErrExist) {
		return match()
	}
	return err
}

func (p *Provider) verifyExternalAuthentication(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.address+p.path("/session?limit=1", "/api/session?limit=1"), nil)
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

func externalEnvironment(c Config) ([]string, error) {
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
	if c.Management != "external" && len(c.AllowEnv) > 0 {
		return nil, errors.New("inherited environment requires an external provider")
	}
	if c.Management == "external" && !filepath.IsAbs(c.NativeConfig) {
		return nil, errors.New("external Native config requires an absolute path")
	}
	var env []string
	for _, key := range c.AllowEnv {
		if strings.HasPrefix(key, "OPENCODE_") || strings.HasPrefix(key, "EZ_") {
			return nil, errors.New("reserved Native environment")
		}
		switch key {
		case "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS":
		default:
			if !credentialEnv.MatchString(key) {
				return nil, fmt.Errorf("unsupported external environment name %q", key)
			}
		}
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env, nil
}

func (p *Provider) nativeCapabilities() obj {
	jobs := p.jobSupport != nil && p.jobSupport.Load() == 1
	additional := p.upstream && p.v2() && p.Version == "2.4.3"
	reasons := map[string]string{}
	if !p.manageSessions {
		reasons["manageSessions"] = "A verified distribution and matching server version are required."
	}
	if !jobs {
		reasons["jobs"] = "The job list has not been confirmed by this server."
	}
	if !additional {
		for _, feature := range []string{"jobCancellation", "nativeFirstToken", "modelSpeed"} {
			reasons[feature] = "Requires a verified OpenCode 2.4.3 server."
		}
	} else if !jobs {
		reasons["jobCancellation"] = reasons["jobs"]
	}
	speeds := p.choices().speeds
	if len(speeds) == 0 {
		reasons["modelSpeed"] = "No available model reported speed metadata."
	} else {
		delete(reasons, "modelSpeed")
	}
	return obj{"nativeInputs": p.v2() && p.manageSessions, "reasons": reasons, "jobs": jobs, "jobCancellation": additional && jobs, "nativeFirstToken": additional,
		"modelSpeed": len(speeds) > 0, "manageSessions": p.manageSessions, "scopedReview": p.nativeReviewCapability(),
		"verifiedDistribution": p.upstream}
}
