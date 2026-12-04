package ade

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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
	return obj{"reasons": reasons, "jobs": jobs, "jobCancellation": additional && jobs, "nativeFirstToken": additional,
		"modelSpeed": len(speeds) > 0, "manageSessions": p.manageSessions, "scopedReview": p.nativeReviewCapability(),
		"verifiedDistribution": p.upstream}
}
