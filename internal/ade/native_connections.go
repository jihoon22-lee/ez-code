package ade

import "net/http"

// nativeConnections sends only reads over connections that were used before.
// OpenCode closes one that was idle for 5 seconds (2.2.5 to 2.6.3; 60 in 2.6.7).
// What arrives while it is too busy to get to that is lost with the connection.
// http.Transport repeats a read then. It cannot repeat anything else, since nobody
// knows whether that was carried out.
type nativeConnections struct{ reads, writes *http.Transport }

func newNativeConnections() nativeConnections {
	return nativeConnections{
		reads:  &http.Transport{MaxIdleConnsPerHost: 8},
		writes: &http.Transport{DisableKeepAlives: true},
	}
}

func (c nativeConnections) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet {
		return c.reads.RoundTrip(r)
	}
	return c.writes.RoundTrip(r)
}

func (c nativeConnections) CloseIdleConnections() { c.reads.CloseIdleConnections() }
