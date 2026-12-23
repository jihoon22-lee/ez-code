package ade

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"
)

// The web package and the telemetry registry cannot read the constant.
func TestTheProductVersionIsTheSameEverywhere(t *testing.T) {
	raw, err := os.ReadFile("../../web/package.json")
	if err != nil {
		t.Fatal(err)
	}
	var web struct{ Version string }
	if err := json.Unmarshal(raw, &web); err != nil || web.Version != productVersion {
		t.Errorf("web/package.json names %q, not %q (%v)", web.Version, productVersion, err)
	}
	for file, pattern := range map[string]string{
		"manifest.yaml":   `(?m)^schema_url: \S+/schemas/(\S+)$`,
		"attributes.yaml": `(?s)- id: service\.version\n.*?examples: \["([^"]+)"\]`,
	} {
		raw, err := os.ReadFile("../../telemetry/registry/" + file)
		if err != nil {
			t.Fatal(err)
		}
		found := regexp.MustCompile(pattern).FindSubmatch(raw)
		if found == nil || string(found[1]) != productVersion {
			t.Errorf("telemetry/registry/%s names %q, not %q", file, found, productVersion)
		}
	}
}
