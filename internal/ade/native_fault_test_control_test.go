package ade

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type faultUpstream struct {
	*httptest.Server
	calls atomic.Int32
}

func newFaultUpstream(t *testing.T, handler http.HandlerFunc) *faultUpstream {
	t.Helper()
	u := &faultUpstream{}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.calls.Add(1)
		if handler != nil {
			handler(w, r)
			return
		}
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(u.Close)
	return u
}

func faultClient(c *nativeFaultControl, provider string) *http.Client {
	return &http.Client{Transport: &nativeFaultTransport{control: c, provider: provider, base: &http.Transport{}}}
}

func armFault(t *testing.T, c *nativeFaultControl, body string) {
	t.Helper()
	w := httptest.NewRecorder()
	c.arm(w, httptest.NewRequest("POST", "/ipc/test-model/native-faults", strings.NewReader(body)), func(id string) bool { return id == "p" || id == "q" })
	if w.Code != 204 {
		t.Fatalf("arm %s: %d %s", body, w.Code, w.Body)
	}
}

func faultDo(t *testing.T, client *http.Client, method, url string) (*http.Response, string, error) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(`{"x":1}`))
	response, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response, string(body), nil
}

func TestNativeTransportWrapsOnlyWithFaultControl(t *testing.T) {
	previous := nativeFaults.Swap(nil)
	t.Cleanup(func() { nativeFaults.Store(previous) })
	if _, ok := nativeTransport("p").(nativeConnections); !ok {
		t.Fatal("operating instances must keep the plain connections")
	}
	c := &nativeFaultControl{}
	nativeFaults.Store(c)
	wrapped, ok := nativeTransport("p").(*nativeFaultTransport)
	if !ok || wrapped.control != c || wrapped.provider != "p" {
		t.Fatalf("%#v", wrapped)
	}
}

func TestNativeFaultModes(t *testing.T) {
	t.Run("reject", func(t *testing.T) {
		u := newFaultUpstream(t, nil)
		c := &nativeFaultControl{}
		armFault(t, c, `{"provider":"p","method":"post","path":"^/api/session$","mode":"reject","status":502}`)
		response, body, err := faultDo(t, faultClient(c, "p"), "POST", u.URL+"/api/session?directory=x")
		if err != nil || response.StatusCode != 502 || body != `{"error":"fixture fault"}` || u.calls.Load() != 0 {
			t.Fatalf("%v %v %q calls=%d", response, err, body, u.calls.Load())
		}
	})
	t.Run("replace", func(t *testing.T) {
		u := newFaultUpstream(t, nil)
		c := &nativeFaultControl{}
		armFault(t, c, `{"provider":"p","method":"POST","path":"^/api/session$","mode":"replace"}`)
		response, body, err := faultDo(t, faultClient(c, "p"), "POST", u.URL+"/api/session")
		if err != nil || response.StatusCode != 503 || body != `{"error":"fixture fault"}` || u.calls.Load() != 1 {
			t.Fatalf("%v %v %q calls=%d", response, err, body, u.calls.Load())
		}
	})
	t.Run("own body", func(t *testing.T) {
		u := newFaultUpstream(t, nil)
		c := &nativeFaultControl{}
		const answer = `{"error":{"message":"made up by the harness"}}`
		armFault(t, c, `{"provider":"p","method":"POST","path":"^/api/session$","mode":"reject","status":500,"body":`+strconv.Quote(answer)+`,"count":2}`)
		armFault(t, c, `{"provider":"q","method":"POST","path":"^/api/session$","mode":"replace","status":500,"body":`+strconv.Quote(answer)+`}`)
		for _, provider := range []string{"p", "q"} {
			response, body, err := faultDo(t, faultClient(c, provider), "POST", u.URL+"/api/session")
			if err != nil || response.StatusCode != 500 || body != answer {
				t.Fatalf("%s: %v %v %q", provider, response, err, body)
			}
		}
		if u.calls.Load() != 1 {
			t.Fatalf("calls=%d", u.calls.Load())
		}
	})
	t.Run("lose", func(t *testing.T) {
		u := newFaultUpstream(t, nil)
		c := &nativeFaultControl{}
		armFault(t, c, `{"provider":"p","method":"POST","path":"^/api/session$","mode":"lose"}`)
		_, _, err := faultDo(t, faultClient(c, "p"), "POST", u.URL+"/api/session")
		if err == nil || u.calls.Load() != 1 {
			t.Fatalf("%v calls=%d", err, u.calls.Load())
		}
	})
	t.Run("delay", func(t *testing.T) {
		u := newFaultUpstream(t, nil)
		c := &nativeFaultControl{}
		armFault(t, c, `{"provider":"p","method":"GET","path":"^/api/session$","mode":"delay","delayMs":150,"count":2}`)
		client := faultClient(c, "p")
		start := time.Now()
		response, body, err := faultDo(t, client, "GET", u.URL+"/api/session")
		if err != nil || response.StatusCode != 200 || body != `{"ok":true}` || time.Since(start) < 150*time.Millisecond {
			t.Fatalf("%v %v %q after %s", response, err, body, time.Since(start))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "GET", u.URL+"/api/session", nil)
		if _, err := client.Do(req); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("short context: %v", err)
		}
		if u.calls.Load() != 1 {
			t.Fatalf("calls=%d", u.calls.Load())
		}
	})
}

func TestNativeFaultMatchingAndExhaustion(t *testing.T) {
	u := newFaultUpstream(t, nil)
	c := &nativeFaultControl{}
	armFault(t, c, `{"provider":"p","method":"POST","path":"^/api/session/[^/]+/prompt$","mode":"reject","count":2}`)
	armFault(t, c, `{"provider":"p","method":"POST","path":"prompt","mode":"reject","status":429}`)
	client := faultClient(c, "p")
	status := func(client *http.Client, method, path string) int {
		t.Helper()
		response, _, err := faultDo(t, client, method, u.URL+path)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode
	}
	// Non-matching provider, method and path pass through untouched.
	if got := status(faultClient(c, "q"), "POST", "/api/session/s1/prompt"); got != 200 {
		t.Fatal("provider", got)
	}
	if got := status(client, "GET", "/api/session/s1/prompt"); got != 200 {
		t.Fatal("method", got)
	}
	if got := status(client, "POST", "/api/session"); got != 200 {
		t.Fatal("path", got)
	}
	// The first armed rule wins until exhausted, then the next one applies.
	for i, want := range []int{503, 503, 429, 200} {
		if got := status(client, "POST", "/api/session/s1/prompt"); got != want {
			t.Fatalf("request %d: %d, want %d", i, got, want)
		}
	}
	if u.calls.Load() != 4 {
		t.Fatalf("calls=%d", u.calls.Load())
	}
	w := httptest.NewRecorder()
	c.list(w, httptest.NewRequest("GET", "/ipc/test-model/native-faults", nil))
	var view struct {
		Rules []struct {
			Provider, Method, Path, Mode string
			Remaining, Hits              int
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || len(view.Rules) != 2 ||
		view.Rules[0].Provider != "p" || view.Rules[0].Method != "POST" || view.Rules[0].Mode != "reject" || view.Rules[0].Path != "^/api/session/[^/]+/prompt$" ||
		view.Rules[0].Remaining != 0 || view.Rules[0].Hits != 2 || view.Rules[1].Remaining != 0 || view.Rules[1].Hits != 1 {
		t.Fatalf("%s %v", w.Body, err)
	}
	w = httptest.NewRecorder()
	c.clear(w, httptest.NewRequest("DELETE", "/ipc/test-model/native-faults", nil))
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
	w = httptest.NewRecorder()
	c.list(w, httptest.NewRequest("GET", "/ipc/test-model/native-faults", nil))
	if strings.TrimSpace(w.Body.String()) != `{"rules":[]}` {
		t.Fatal(w.Body)
	}
}

func TestNativeFaultPassesStreamsThroughUnbuffered(t *testing.T) {
	release := make(chan struct{})
	u := newFaultUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: first\n\n"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	c := &nativeFaultControl{}
	armFault(t, c, `{"provider":"p","method":"POST","path":"^/api/event$","mode":"replace"}`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", u.URL+"/api/event", nil)
	response, err := faultClient(c, "p").Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	line, err := bufio.NewReader(response.Body).ReadString('\n')
	if err != nil || line != "data: first\n" {
		t.Fatalf("%q %v", line, err)
	}
}

func TestNativeFaultArmValidation(t *testing.T) {
	c := &nativeFaultControl{}
	known := func(id string) bool { return id == "p" }
	for _, body := range []string{
		`{"method":"POST","path":"x","mode":"reject"}`,
		`{"provider":"missing","method":"POST","path":"x","mode":"reject"}`,
		`{"provider":"p","path":"x","mode":"reject"}`,
		`{"provider":"p","method":"POST","mode":"reject"}`,
		`{"provider":"p","method":"POST","path":"(","mode":"reject"}`,
		`{"provider":"p","method":"POST","path":"x"}`,
		`{"provider":"p","method":"POST","path":"x","mode":"explode"}`,
		`{"provider":"p","method":"POST","path":"x","mode":"reject","count":21}`,
		`{"provider":"p","method":"POST","path":"x","mode":"reject","count":-1}`,
		`{"provider":"p","method":"POST","path":"x","mode":"reject","status":200}`,
		`{"provider":"p","method":"POST","path":"x","mode":"replace","status":600}`,
		`{"provider":"p","method":"POST","path":"x","mode":"lose","status":503}`,
		`{"provider":"p","method":"POST","path":"x","mode":"delay"}`,
		`{"provider":"p","method":"POST","path":"x","mode":"delay","delayMs":120001}`,
		`{"provider":"p","method":"POST","path":"x","mode":"reject","delayMs":10}`,
		`{"provider":"p","method":"POST","path":"x","mode":"reject","extra":1}`,
		`{"provider":"p","method":"POST","path":"x","mode":"lose","body":"{}"}`,
		`{"provider":"p","method":"POST","path":"x","mode":"delay","delayMs":5,"body":"{}"}`,
		`{"provider":"p","method":"POST","path":"x","mode":"reject","body":"` + strings.Repeat("x", 4097) + `"}`,
		`not json`,
	} {
		w := httptest.NewRecorder()
		c.arm(w, httptest.NewRequest("POST", "/ipc/test-model/native-faults", strings.NewReader(body)), known)
		if w.Code != 400 {
			t.Fatalf("%s: %d", body, w.Code)
		}
	}
	if len(c.rules) != 0 {
		t.Fatalf("invalid input armed %d rules", len(c.rules))
	}
	// The mounted routes reach the same handlers.
	mux := http.NewServeMux()
	c.routes(mux, known)
	for _, step := range []struct {
		method, body string
		want         int
	}{
		{"POST", `{"provider":"p","method":"GET","path":"^/api/session$","mode":"delay","delayMs":5}`, 204},
		{"GET", "", 200},
		{"DELETE", "", 204},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(step.method, "/ipc/test-model/native-faults", strings.NewReader(step.body)))
		if w.Code != step.want {
			t.Fatalf("%s: %d", step.method, w.Code)
		}
		if step.method == "GET" && !strings.Contains(w.Body.String(), `"mode":"delay","path":"^/api/session$","provider":"p","remaining":1`) {
			t.Fatal(w.Body)
		}
	}
}

func TestNativeFaultsReachProviderRequestAsNativeOrTransportErrors(t *testing.T) {
	u := newFaultUpstream(t, nil)
	c := &nativeFaultControl{}
	p := &Provider{Config: Config{ID: "p"}, address: u.URL, exited: make(chan struct{}), client: faultClient(c, "p")}
	for _, mode := range []string{"reject", "replace"} {
		armFault(t, c, `{"provider":"p","method":"POST","path":"^/api/session$","mode":"`+mode+`","status":502}`)
		_, err := p.request(context.Background(), "POST", "/api/session?directory=secret", strings.NewReader(`{}`))
		var native *nativeHTTPError
		if !errors.As(err, &native) || native.status != 502 {
			t.Fatalf("%s: %#v", mode, err)
		}
	}
	armFault(t, c, `{"provider":"p","method":"POST","path":"^/api/session$","mode":"lose"}`)
	_, err := p.request(context.Background(), "POST", "/api/session?directory=secret", strings.NewReader(`{}`))
	var transport *url.Error
	var native *nativeHTTPError
	if !errors.As(err, &transport) || errors.As(err, &native) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("lose: %#v", err)
	}
	if u.calls.Load() != 2 {
		t.Fatalf("calls=%d", u.calls.Load())
	}
}

func TestNativeEventSamplesCountTypesAndKeepTheLast(t *testing.T) {
	c := &nativeFaultControl{}
	c.sample("p1", obj{"type": "session.retry.scheduled", "data": obj{"attempt": 1}})
	c.sample("p1", obj{"type": "session.retry.scheduled", "data": obj{"attempt": 2}})
	c.sample("p1", obj{"type": "session.status"})
	c.sample("p2", obj{"type": "session.status"})
	c.sample("p1", obj{"data": "no type"})
	var none *nativeFaultControl
	none.sample("p1", obj{"type": "ignored"})

	rec := httptest.NewRecorder()
	c.eventSamples(rec, httptest.NewRequest("GET", "/ipc/test-model/native-event-samples?provider=p1", nil))
	var got struct {
		Types map[string]struct {
			Count int
			Last  obj
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	retry := got.Types["session.retry.scheduled"]
	if len(got.Types) != 2 || retry.Count != 2 || object(retry.Last["data"])["attempt"] != float64(2) || got.Types["session.status"].Count != 1 {
		t.Fatalf("samples = %s", rec.Body)
	}
}

func TestFixtureModelFailureCanBeCleared(t *testing.T) {
	b := &modelBarrier{}
	b.failStatus, b.failRemaining = 503, 3
	rec := httptest.NewRecorder()
	b.failRoute(rec, httptest.NewRequest("DELETE", "/ipc/test-model/fail", nil))
	if rec.Code != 204 || b.takeFailure() != 0 {
		t.Fatalf("clear = %d, remaining %d", rec.Code, b.failRemaining)
	}
}

func TestAReplayedEventReachesTheProvidersStreamWithoutItsID(t *testing.T) {
	c := &nativeFaultControl{}
	replay := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c.replay(w, httptest.NewRequest("POST", "/ipc/test-model/native-event-replay", strings.NewReader(body)))
		return w
	}
	event := `{"provider":"p","event":{"id":"evt_1","type":"session.deleted","data":{"sessionID":"ses_1"}}}`
	if w := replay(event); w.Code != http.StatusNotFound {
		t.Fatalf("before the provider follows: %d %s", w.Code, w.Body)
	}
	var got []obj
	stopOld := c.follow("p", func(e obj) bool { got = append(got, obj{"old": e}); return true })
	stop := c.follow("p", func(e obj) bool { got = append(got, e); return true })
	// The stop of a process that was replaced leaves its successor's stream.
	stopOld()
	if w := replay(event); w.Code != http.StatusNoContent {
		t.Fatalf("replay: %d %s", w.Code, w.Body)
	}
	if len(got) != 1 || got[0]["id"] != nil || got[0]["type"] != "session.deleted" || object(got[0]["data"])["sessionID"] != "ses_1" {
		t.Fatalf("delivered %v", got)
	}
	for _, body := range []string{
		`{"provider":"p","event":{"data":{}}}`,
		`{"provider":"p"}`,
		`{"provider":"p","event":{"type":"session.deleted"},"extra":1}`,
	} {
		if w := replay(body); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := replay(`{"provider":"q","event":{"type":"session.deleted"}}`); w.Code != http.StatusNotFound {
		t.Fatalf("another provider: %d %s", w.Code, w.Body)
	}
	stop()
	if w := replay(event); w.Code != http.StatusNotFound || len(got) != 1 {
		t.Fatalf("after the stream ended: %d %s, delivered %v", w.Code, w.Body, got)
	}
	ended := c.follow("p", func(obj) bool { return false })
	defer ended()
	if w := replay(event); w.Code != http.StatusConflict {
		t.Fatalf("an event loop that ended: %d %s", w.Code, w.Body)
	}
	var none *nativeFaultControl
	none.follow("p", func(obj) bool { return true })()
}
