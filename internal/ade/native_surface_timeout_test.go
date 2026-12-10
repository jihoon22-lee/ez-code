package ade

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The plugin's call to the Daemon sits idle while the user fills in a form.
// If its socket timeout is shorter than the time the Daemon keeps the form,
// an answer given in between is refused as expired.
func TestSurfacePluginWaitsLongerThanTheDaemonKeepsAForm(t *testing.T) {
	source, err := nativeSurfaceAssets.ReadFile("native_surface/transport.mjs")
	if err != nil {
		t.Fatal(err)
	}
	timeouts := regexp.MustCompile(`\.setTimeout\(([^,)]*)`).FindAllSubmatch(source, -1)
	if len(timeouts) != 1 {
		t.Fatalf("transport.mjs sets %d socket timeouts; this test reads exactly one", len(timeouts))
	}
	expression := string(timeouts[0][1])
	idle := time.Millisecond
	for _, factor := range strings.Split(expression, "*") {
		value, err := strconv.Atoi(strings.TrimSpace(factor))
		if err != nil || value <= 0 {
			t.Fatalf("the socket timeout %q is not a product of whole numbers of milliseconds", expression)
		}
		idle *= time.Duration(value)
	}
	if idle < surfaceFormLifetime+time.Minute {
		t.Fatalf("the plugin gives up after %v, but the Daemon keeps a form for %v", idle, surfaceFormLifetime)
	}
	// The installed copy is replaced only when it starts with the managed
	// marker, so an edit must keep it.
	if !strings.HasPrefix(string(source), managedNativeSurface) {
		t.Fatal("transport.mjs lost its managed marker; existing profiles would refuse the update")
	}
}
