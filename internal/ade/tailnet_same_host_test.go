package ade

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

// A connection made on this host to the host's own tailnet address arrives
// from that same address (the kernel routes it over loopback with it as the
// source). WhoIs names the node's owner for it, whoever on the host opened
// the connection, so the tailnet listener does not take it as the owner.
func TestTheTailnetListenerDoesNotTakeThisHostsOwnAddressForTheOwner(t *testing.T) {
	const owner = "user@example.com"
	own := netip.MustParseAddr("100.64.0.5")
	asked := 0
	g := &gate{
		cfg: Access{DNS: "box.tail123.ts.net", Local: 4310, Public: 443, Owner: owner},
		own: map[netip.Addr]bool{own: true, netip.MustParseAddr("fd7a:115c:a1e0::5"): true},
		identify: func(context.Context, string) string {
			asked++
			return owner
		},
	}
	reached := 0
	h := g.handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		w.WriteHeader(http.StatusOK)
	}), true)
	call := func(method, remote string, local net.Addr) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://box.tail123.ts.net/api/state", nil)
		req.Host = "box.tail123.ts.net"
		req.RemoteAddr = remote
		if method != http.MethodGet {
			req.Header.Set("Origin", "https://box.tail123.ts.net")
		}
		if local != nil {
			req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, local))
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	listener := &net.TCPAddr{IP: net.ParseIP("100.64.0.5"), Port: 443}

	// Another node of the owner: as before.
	if rec := call("GET", "100.64.0.9:51000", listener); rec.Code != 200 || reached != 1 {
		t.Fatalf("a request from another node: %d %s", rec.Code, rec.Body)
	}
	// This host's own address, by the list of addresses the listeners hold
	// and by the address the connection was accepted on.
	for name, tc := range map[string]struct {
		remote string
		local  net.Addr
	}{
		"an address the listeners hold":           {"100.64.0.5:51000", nil},
		"the other family's address":              {"[fd7a:115c:a1e0::5]:51000", nil},
		"the address the connection came in on":   {"100.64.0.77:51000", &net.TCPAddr{IP: net.ParseIP("100.64.0.77"), Port: 443}},
		"the same address written as mapped IPv6": {"[::ffff:100.64.0.5]:51000", nil},
	} {
		for _, method := range []string{"GET", "POST"} {
			before := asked
			rec := call(method, tc.remote, tc.local)
			if rec.Code != 403 || reached != 1 {
				t.Fatalf("%s, %s: %d %s (reached the Daemon %d times)", name, method, rec.Code, rec.Body, reached)
			}
			if !strings.Contains(rec.Body.String(), "localhost:4310") {
				t.Fatalf("%s: the refusal does not name the local address: %q", name, rec.Body)
			}
			if asked != before {
				t.Fatalf("%s: tailscaled was asked who this host is", name)
			}
		}
	}
}
