package ade

import (
	"net/netip"
	"slices"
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
