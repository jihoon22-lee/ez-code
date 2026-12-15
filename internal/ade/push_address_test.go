package ade

import (
	"net/netip"
	"strings"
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
