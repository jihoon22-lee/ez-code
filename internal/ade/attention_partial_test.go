package ade

import (
	"cmp"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// waiting is what the sessions of the Daemon ask the user.
func (f *scopeFixture) waiting() (ids []string) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	for key := range f.s.inbox {
		ids = append(ids, key.ID)
	}
	slices.Sort(ids)
	return ids
}

// listing is the Provider of w1 whose Native lists ses_1, except where the
// request for a path fails.
func (f *scopeFixture) listing(fail *string) *Provider {
	scope := f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1})
	next := cmp.Or(f.p.client.Transport, http.DefaultTransport)
	scope.client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		switch r.URL.Path {
		case *fail:
			http.Error(w, "no", http.StatusBadGateway)
		case "/api/session":
			writeWrappedJSON(w, []any{f.native.session("ses_1")})
		default:
			return next.RoundTrip(r)
		}
		return w.Result(), nil
	})}
	return scope
}

func TestOneUnreadableRequestHidesNoOther(t *testing.T) {
	f := newScopeFixture(t)
	scope := f.listing(new(string))
	good := obj{"id": "per_1", "sessionID": "ses_1", "action": "bash", "resources": []any{"ls"}}
	f.native.mu.Lock()
	f.native.requests = []obj{{"id": "..", "sessionID": "ses_1"}, good, {"id": "per_2"}, good}
	f.native.mu.Unlock()
	if err := f.s.refreshScope(t.Context(), scope, false); err != nil {
		t.Fatal(err)
	}
	if got := f.waiting(); !slices.Equal(got, []string{"per_1"}) {
		t.Fatalf("shown: %v", got)
	}
	if err := f.s.refreshScope(t.Context(), scope, true); err == nil {
		t.Error("a Project is unregistered although a request could not be read")
	}
	if _, known := scope.pending(t.Context()); known {
		t.Error("the requests count as known")
	}

	f.s.mu.Lock()
	entry := *f.s.inbox[attentionKey{f.row.Key, "permission", "per_1"}]
	f.s.mu.Unlock()
	if status, err := f.s.dispatchAttention(t.Context(), t.Context(), scope, attentionKey{f.row.Key, "permission", "per_1"}, entry.AttentionRequest, AttentionReply{Action: "once"}, nil); err != nil {
		t.Errorf("the answer is not sent: %s, %v", status, err)
	}
}

// A run waits for its approval whether or not the sessions can be listed.
func TestRequestsArriveWhileTheSessionsCannotBeListed(t *testing.T) {
	f := newScopeFixture(t)
	fail := ""
	scope := f.listing(&fail)
	for _, path := range []string{"/api/session", "/api/session/active"} {
		fail = path
		f.native.mu.Lock()
		f.native.requests = []obj{{"id": "per_1", "sessionID": "ses_1", "action": "bash", "resources": []any{"ls"}}, {"id": "per_2", "sessionID": "ses_unknown", "action": "bash", "resources": []any{"ls"}}}
		f.native.mu.Unlock()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		if err := f.s.refreshScope(ctx, scope, false); err == nil {
			t.Error("the failure is not reported")
		}
		f.s.mu.Lock()
		attention := f.s.sessions[f.row.Key].Attention
		f.s.mu.Unlock()
		if got := f.waiting(); !slices.Equal(got, []string{"per_1"}) || attention != (Attention{Permissions: 1, Known: true}) {
			t.Errorf("%s fails: shown %v, counted %+v", path, got, attention)
		}
		f.native.mu.Lock()
		f.native.requests = nil
		f.native.mu.Unlock()
		_ = f.s.refreshScope(ctx, scope, false)
		if got := f.waiting(); len(got) != 0 {
			t.Errorf("%s fails: still shown %v", path, got)
		}
		cancel()
	}
}

// The user can refuse whatever waits, and is told why that is all.
func TestWhatCannotBeShownCanBeRefused(t *testing.T) {
	f := newScopeFixture(t)
	f.native.mu.Lock()
	f.native.requests = []obj{{"id": "per_1", "sessionID": "ses_1", "action": "x\x1b", "resources": []any{"ls"}}, {"id": "per_2", "sessionID": "ses_1", "action": "bash", "resources": []any{"l\rs"}}}
	f.native.mu.Unlock()
	requests, err := f.listing(new(string)).attentionRequests(t.Context())
	form := AttentionRequest{Kind: "form"}
	normalizeAttentionFields(&form, obj{"fields": []any{obj{"key": "a", "type": "array"}}})
	for _, request := range append(requests, form) {
		if !slices.Equal(request.Decisions, []string{"reject"}) || request.Prompt == "" {
			t.Errorf("%+v (%v)", request, err)
		}
	}
	if len(requests) != 2 {
		t.Errorf("%d requests", len(requests))
	}
}
