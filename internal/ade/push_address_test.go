package ade

import (
	"context"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPushAddressesThatAreNotPublicAreRefused(t *testing.T) {
	for addr, want := range map[string]bool{
		// Public addresses a push service resolves to.
		"142.250.196.106":      true,
		"34.117.237.239":       true,
		"2607:f8b0:4004:c1b::": true,
		"2a04:4e42::485":       true,
		// NAT64 of a public IPv4 address (an IPv6-only network with DNS64).
		"64:ff9b::8efa:c46a": true,
		// This host.
		"127.0.0.1":        false,
		"127.8.9.10":       false,
		"::1":              false,
		"::ffff:127.0.0.1": false,
		"0.0.0.0":          false,
		"0.1.2.3":          false,
		"::":               false,
		// Private networks.
		"10.0.0.1":        false,
		"172.16.5.4":      false,
		"192.168.1.1":     false,
		"::ffff:10.1.1.1": false,
		"fd12:3456::1":    false,
		"fc00::1":         false,
		// Link-local, the cloud metadata service among them.
		"169.254.169.254": false,
		"fe80::1":         false,
		// Shared (carrier-grade NAT), protocol assignments, benchmarking,
		// documentation, reserved and broadcast.
		"100.64.0.1":      false,
		"100.127.255.254": false,
		"192.0.0.8":       false,
		"192.0.2.1":       false,
		"198.18.0.1":      false,
		"198.19.255.255":  false,
		"198.51.100.7":    false,
		"203.0.113.9":     false,
		"240.0.0.1":       false,
		"255.255.255.255": false,
		"2001:db8::1":     false,
		// Multicast.
		"224.0.0.1": false,
		"ff02::1":   false,
		// Addresses that carry an IPv4 address the rules refuse.
		"64:ff9b::a00:1":     false, // NAT64 of 10.0.0.1
		"64:ff9b::7f00:1":    false, // NAT64 of 127.0.0.1
		"64:ff9b:1::a00:1":   false, // local-use NAT64
		"2002:a00:1::1":      false, // 6to4 of 10.0.0.1
		"2001:0:4136:e378::": false, // Teredo
		"::a00:1":            false, // IPv4-compatible
	} {
		ip := netip.MustParseAddr(addr)
		if got := publicPushAddress(ip); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}
}

// The check is on the address a connection is about to be made to, after
// the name was resolved: a name that resolves to this host is refused as
// the literal address is, and nothing reaches the service behind it.
func TestPushDoesNotConnectToAnAddressThatIsNotPublic(t *testing.T) {
	h := newPushHarness(t)
	h.call("POST", "/api/push/key", nil, 200, nil)
	literal := h.register("literal", "completed")
	named := h.register("named", "completed")
	if _, err := h.db.Exec(`UPDATE push_devices SET endpoint=replace(endpoint, '127.0.0.1', 'localhost') WHERE id=?`, named); err != nil {
		t.Fatal(err)
	}
	// What a Daemon outside an isolated test instance does.
	h.p.allowLoopback = false
	h.p.post(turnEndPush(Session{Key: "p~ses_1", Title: "done"}, false))
	failure := func(id string) (status int, failure string) {
		_ = h.db.QueryRow(`SELECT failure_status, failure FROM push_devices WHERE id=?`, id).Scan(&status, &failure)
		return
	}
	pushEventually(t, "both refusals on the rows", func() bool {
		_, a := failure(literal)
		_, b := failure(named)
		return a != "" && b != ""
	})
	for _, id := range []string{literal, named} {
		status, problem := failure(id)
		if status != 0 || !strings.Contains(problem, "공개 주소가 아니어서") {
			t.Errorf("%s: %d %q", id, status, problem)
		}
	}
	// Refused once, not retried as a service that could not be reached.
	time.Sleep(1500 * time.Millisecond)
	if got := h.mock.received(""); len(got) != 0 {
		t.Fatalf("the service behind a private address got %d pushes", len(got))
	}
	if codes := h.codes(); len(codes) != 2 || codes[0] != "error push.send" || codes[1] != "error push.send" {
		t.Fatalf("diagnostics %v", codes)
	}
}

// A browser that replaced its subscription (pushsubscriptionchange) names
// the old endpoint: the new one takes over that row's name and alerts, and
// the old row goes, in one change.
func TestPushReplacedSubscriptionKeepsTheDevicesNameAndAlerts(t *testing.T) {
	h := newPushHarness(t)
	h.call("POST", "/api/push/key", nil, 200, nil)
	oldEndpoint, p256dh, auth := h.mock.device("old")
	h.call("PUT", "/api/push/devices", obj{"endpoint": oldEndpoint, "keys": obj{"p256dh": p256dh, "auth": auth}, "label": "업무 노트북", "events": []string{"attention"}}, 200, nil)
	other := h.register("other", "completed")
	newEndpoint, p256dh2, auth2 := h.mock.device("new")
	var replaced obj
	h.call("PUT", "/api/push/devices", obj{"endpoint": newEndpoint, "expirationTime": nil, "keys": obj{"p256dh": p256dh2, "auth": auth2}, "replaces": oldEndpoint}, 200, &replaced)
	if replaced["id"] != pushDeviceID(newEndpoint) || replaced["label"] != "업무 노트북" || len(replaced["events"].([]any)) != 1 || replaced["events"].([]any)[0] != "attention" {
		t.Fatalf("replaced row %v", replaced)
	}
	var ids []string
	for _, d := range h.view().Devices {
		ids = append(ids, str(d["id"]))
	}
	if len(ids) != 2 || !slices.Contains(ids, other) || !slices.Contains(ids, pushDeviceID(newEndpoint)) {
		t.Fatalf("devices after the replacement %v", ids)
	}
	// The new subscription gets the row's pushes.
	h.p.post(attentionPush(inboxEntry{AttentionRequest: AttentionRequest{ID: "per_1", Kind: "permission"}, Session: "p~s", Provider: "p"}, "t"))
	pushEventually(t, "the push to the new subscription", func() bool { return len(h.mock.received("new")) == 1 })

	// The old row is gone (turned off, or removed on another device): the
	// new subscription is not registered by itself.
	gone, p256dh3, auth3 := h.mock.device("newer")
	h.call("PUT", "/api/push/devices", obj{"endpoint": gone, "keys": obj{"p256dh": p256dh3, "auth": auth3}, "replaces": oldEndpoint}, 404, nil)
	if n := len(h.view().Devices); n != 2 {
		t.Fatalf("a replacement of a missing row registered a device: %d", n)
	}
}

// Where the Daemon's proxy environment selects a proxy for the push service,
// the push goes through it (a site whose only way out is an egress proxy),
// after the Daemon's own checks: no literal address that is not public, no
// name that can only be local, and no name the Daemon resolves to an address
// that is not public. The proxy is asked for the address that was checked,
// with the name in Host. Only a name the Daemon's resolver says does not
// exist is left to the proxy, and a lookup that fails otherwise sends
// nothing.
func TestPushThroughTheProxyTheEnvironmentSelects(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	note := func(line string) {
		mu.Lock()
		asked = append(asked, line)
		mu.Unlock()
	}
	// The push service behind the proxy: its certificate is for example.com
	// and not for any address, so a request arrives only when the name went
	// into SNI and the certificate check.
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		note("service " + r.Method + " " + r.URL.Path + " for " + r.Host)
		w.WriteHeader(201)
	}))
	t.Cleanup(service.Close)
	// The proxy: a plain request is answered here; a CONNECT is tunnelled to
	// the push service whatever address it names, and the address is noted.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			note(r.Method + " " + r.URL.String() + " for " + r.Host)
			w.WriteHeader(201)
			return
		}
		note("CONNECT " + r.Host)
		up, err := net.Dial("tcp", service.Listener.Addr().String())
		if err != nil {
			w.WriteHeader(502)
			return
		}
		down, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			up.Close()
			return
		}
		_, _ = down.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() { _, _ = io.Copy(up, down); up.Close() }()
		go func() { _, _ = io.Copy(down, up); down.Close() }()
	}))
	t.Cleanup(proxy.Close)
	proxied := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}
	h := newPushHarness(t)
	h.call("POST", "/api/push/key", nil, 200, nil)
	public := h.register("public", "completed")
	unresolved := h.register("unresolved", "completed")
	private := h.register("private", "completed")
	local := h.register("local", "completed")
	rebound := h.register("rebound", "completed")
	unclear := h.register("unclear", "completed")
	for id, endpoint := range map[string]string{
		public:     "https://example.com/push/public",
		unresolved: "http://outside.example.net/push/unresolved",
		private:    "http://10.0.0.5/push/private",
		local:      "http://localhost/push/local",
		rebound:    "http://rebound.example.com/push/rebound",
		unclear:    "http://unclear.example.org/push/unclear",
	} {
		if _, err := h.db.Exec(`UPDATE push_devices SET endpoint=? WHERE id=?`, endpoint, id); err != nil {
			t.Fatal(err)
		}
	}
	proxyURL, _ := url.Parse(proxy.URL)
	h.p.allowLoopback = false
	h.p.proxy = func(*http.Request) (*url.URL, error) { return proxyURL, nil }
	h.p.roots = x509.NewCertPool()
	h.p.roots.AddCert(service.Certificate())
	// The Daemon's own resolver: a public answer, a private one, a name
	// only the proxy can resolve, and a lookup that times out.
	h.p.resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "example.com":
			return []netip.Addr{netip.MustParseAddr("142.250.196.106")}, nil
		case "rebound.example.com":
			return []netip.Addr{netip.MustParseAddr("142.250.196.106"), netip.MustParseAddr("10.1.2.3")}, nil
		}
		if host == "unclear.example.org" {
			return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	delays := pushDelays
	pushDelays = []time.Duration{time.Millisecond}
	t.Cleanup(func() { pushDelays = delays })
	h.p.post(turnEndPush(Session{Key: "p~ses_1", Title: "done"}, false))
	failure := func(id string) (problem string, success int64) {
		_ = h.db.QueryRow(`SELECT failure, last_success FROM push_devices WHERE id=?`, id).Scan(&problem, &success)
		return
	}
	pushEventually(t, "the six outcomes", func() bool {
		_, ok := failure(public)
		_, ok2 := failure(unresolved)
		a, _ := failure(private)
		b, _ := failure(local)
		c, _ := failure(rebound)
		d, _ := failure(unclear)
		return ok > 0 && ok2 > 0 && a != "" && b != "" && c != "" && d != ""
	})
	got := proxied()
	slices.Sort(got)
	if !slices.Equal(got, []string{
		"CONNECT 142.250.196.106:443",
		"POST http://outside.example.net/push/unresolved for outside.example.net",
		"service POST /push/public for example.com",
	}) {
		t.Fatalf("the proxy was asked %v", got)
	}
	for _, id := range []string{private, local, rebound} {
		if problem, _ := failure(id); !strings.Contains(problem, "공개 주소가 아니어서") {
			t.Errorf("%s: %q", id, problem)
		}
	}
	if problem, _ := failure(unclear); !strings.Contains(problem, "확인하지 못했습니다") {
		t.Errorf("a lookup without an answer: %q", problem)
	}
	if got := h.mock.received(""); len(got) != 0 {
		t.Fatalf("the push service was reached around the proxy: %d", len(got))
	}
}

func TestPushHostsThatCanOnlyBeLocal(t *testing.T) {
	for host, local := range map[string]bool{
		"push.example.com": false, "fcm.googleapis.com": false, "142.250.196.106": false,
		"localhost": true, "LOCALHOST": true, "push.localhost": true, "printer.local": true, "metadata.google.internal": true,
		"intranet": true, "10.0.0.5": true, "127.0.0.1": true, "::1": true, "169.254.169.254": true, "": true,
	} {
		if got := onlyLocalPushHost(host); got != local {
			t.Errorf("%q: %v, want %v", host, got, local)
		}
	}
}
