package ade

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// mockPushService is a push service that decrypts what it is sent with the
// keys of the browsers it made, and checks the VAPID token on each request.
type mockPushService struct {
	t      *testing.T
	server *httptest.Server
	mu     sync.Mutex
	ua     map[string]*ecdh.PrivateKey
	auth   map[string][]byte
	got    []mockPush
	answer map[string][]mockAnswer
	vapid  []byte // the application server's public key, once known
}

type mockPush struct {
	device  string
	header  http.Header
	payload obj
	at      time.Time
}

type mockAnswer struct {
	status     int
	retryAfter string
}

func newMockPushService(t *testing.T) *mockPushService {
	m := &mockPushService{t: t, ua: map[string]*ecdh.PrivateKey{}, auth: map[string][]byte{}, answer: map[string][]mockAnswer{}}
	m.server = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockPushService) device(name string) (endpoint, p256dh, auth string) {
	key, _ := ecdh.P256().GenerateKey(rand.Reader)
	secret := make([]byte, 16)
	rand.Read(secret)
	m.mu.Lock()
	m.ua[name], m.auth[name] = key, secret
	m.mu.Unlock()
	return m.server.URL + "/push/" + name, b64.EncodeToString(key.PublicKey().Bytes()), b64.EncodeToString(secret)
}

func (m *mockPushService) next(name string, answers ...mockAnswer) {
	m.mu.Lock()
	m.answer[name] = append(m.answer[name], answers...)
	m.mu.Unlock()
}

func (m *mockPushService) serve(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/push/")
	body := new(bytes.Buffer)
	body.ReadFrom(r.Body)
	m.mu.Lock()
	ua, auth := m.ua[name], m.auth[name]
	var answer mockAnswer
	if queue := m.answer[name]; len(queue) > 0 {
		answer, m.answer[name] = queue[0], queue[1:]
	}
	m.mu.Unlock()
	if ua == nil {
		http.NotFound(w, r)
		return
	}
	m.checkVAPID(r)
	plain, err := openWebPush(body.Bytes(), ua, auth)
	if err != nil || len(plain) == 0 || plain[len(plain)-1] != 0x02 {
		m.t.Errorf("%s: message does not decrypt: %v", name, err)
		w.WriteHeader(400)
		return
	}
	var payload obj
	if err := json.Unmarshal(plain[:len(plain)-1], &payload); err != nil {
		m.t.Errorf("%s: payload %q", name, plain)
	}
	m.mu.Lock()
	m.got = append(m.got, mockPush{device: name, header: r.Header.Clone(), payload: payload, at: time.Now()})
	m.mu.Unlock()
	if answer.retryAfter != "" {
		w.Header().Set("Retry-After", answer.retryAfter)
	}
	if answer.status != 0 {
		w.WriteHeader(answer.status)
		return
	}
	w.WriteHeader(201)
}

func (m *mockPushService) checkVAPID(r *http.Request) {
	header := r.Header.Get("Authorization")
	token, public, ok := strings.Cut(strings.TrimPrefix(header, "vapid t="), ", k=")
	parts := strings.Split(token, ".")
	if !strings.HasPrefix(header, "vapid t=") || !ok || len(parts) != 3 {
		m.t.Errorf("Authorization %q", header)
		return
	}
	key, _ := b64.DecodeString(public)
	m.mu.Lock()
	if m.vapid == nil {
		m.vapid = key
	}
	same := bytes.Equal(m.vapid, key)
	m.mu.Unlock()
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), key)
	signature, _ := b64.DecodeString(parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !same || err != nil || len(signature) != 64 ||
		!ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
		m.t.Errorf("VAPID signature does not verify")
	}
	var claims struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
	}
	raw, _ := b64.DecodeString(parts[1])
	json.Unmarshal(raw, &claims)
	if claims.Aud != m.server.URL || claims.Exp <= time.Now().Unix() || claims.Exp > time.Now().Add(24*time.Hour).Unix() {
		m.t.Errorf("VAPID claims %+v", claims)
	}
}

func (m *mockPushService) received(name string) []mockPush {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []mockPush
	for _, push := range m.got {
		if name == "" || push.device == name {
			out = append(out, push)
		}
	}
	return out
}

type pushHarness struct {
	t     *testing.T
	p     *pushService
	db    *sql.DB
	root  string
	mux   *http.ServeMux
	mock  *mockPushService
	mu    sync.Mutex
	notes []diagEvent
	stop  context.CancelFunc
}

func newPushHarness(t *testing.T) *pushHarness {
	t.Helper()
	root := t.TempDir()
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(root, "projects.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	applyTestStoreSchema(t, db)
	h := &pushHarness{t: t, db: db, root: root, mock: newMockPushService(t)}
	h.open()
	return h
}

// open starts a push service on the harness's root and database, as a
// Daemon start would.
func (h *pushHarness) open() {
	h.t.Helper()
	if h.stop != nil {
		h.stop()
	}
	p, err := openPush(h.root, h.db, func(level, code string, e diagEvent) {
		e.Level, e.Code = level, code
		h.mu.Lock()
		h.notes = append(h.notes, e)
		h.mu.Unlock()
	}, true)
	if err != nil {
		h.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.p, h.stop = p, cancel
	h.mux = http.NewServeMux()
	p.routes(h.mux)
	done := make(chan struct{})
	go func() { p.run(ctx); close(done) }()
	h.t.Cleanup(func() { cancel(); <-done })
}

func (h *pushHarness) call(method, path string, body any, want int, out any) {
	h.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	w := httptest.NewRecorder()
	h.mux.ServeHTTP(w, httptest.NewRequest(method, path, reader))
	if w.Code != want {
		h.t.Fatalf("%s %s: %d %s, want %d", method, path, w.Code, w.Body.String(), want)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			h.t.Fatalf("%s %s: %v", method, path, err)
		}
	}
}

type pushView struct {
	PublicKey string `json:"publicKey"`
	Contact   string `json:"contact"`
	Devices   []obj  `json:"devices"`
}

func (h *pushHarness) view() pushView {
	var v pushView
	h.call("GET", "/api/push", nil, 200, &v)
	return v
}

func (h *pushHarness) register(name string, events ...string) string {
	h.t.Helper()
	endpoint, p256dh, auth := h.mock.device(name)
	var device obj
	h.call("PUT", "/api/push/devices", obj{"endpoint": endpoint, "keys": obj{"p256dh": p256dh, "auth": auth}, "label": name, "events": events}, 200, &device)
	return str(device["id"])
}

func (h *pushHarness) codes() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, n := range h.notes {
		out = append(out, n.Level+" "+n.Code)
	}
	return out
}

func pushEventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestPushIsOffUntilAKeyIsMade(t *testing.T) {
	h := newPushHarness(t)
	if v := h.view(); v.PublicKey != "" || len(v.Devices) != 0 || v.Contact != "" {
		t.Fatalf("fresh view %+v", v)
	}
	if _, err := os.Stat(filepath.Join(h.root, pushFile)); !os.IsNotExist(err) {
		t.Fatalf("push.json exists before a key was asked for: %v", err)
	}
	endpoint, p256dh, auth := h.mock.device("early")
	h.call("PUT", "/api/push/devices", obj{"endpoint": endpoint, "keys": obj{"p256dh": p256dh, "auth": auth}, "events": []string{"attention"}}, 409, nil)
	if !h.p.post(pushMessage{Kind: "attention", Title: "t", Body: "b", Tag: "ez-att-x"}) {
		t.Fatal("queue refused")
	}
	var key struct{ PublicKey string }
	h.call("POST", "/api/push/key", nil, 200, &key)
	raw, err := b64.DecodeString(key.PublicKey)
	if err != nil || len(raw) != 65 || raw[0] != 4 {
		t.Fatalf("public key %q", key.PublicKey)
	}
	info, err := os.Stat(filepath.Join(h.root, pushFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("push.json: %v %v", info, err)
	}
	var again struct{ PublicKey string }
	h.call("POST", "/api/push/key", nil, 200, &again)
	if again.PublicKey != key.PublicKey || h.view().PublicKey != key.PublicKey {
		t.Fatal("the key changed when asked again")
	}
	h.open() // a restart reads it back
	if h.view().PublicKey != key.PublicKey {
		t.Fatal("the key was not kept across a restart")
	}
	if len(h.mock.received("")) != 0 {
		t.Fatal("something was sent before any browser registered")
	}
}

func TestPushDeviceValidation(t *testing.T) {
	h := newPushHarness(t)
	h.call("POST", "/api/push/key", nil, 200, nil)
	endpoint, p256dh, auth := h.mock.device("one")
	good := func() obj {
		return obj{"endpoint": endpoint, "keys": obj{"p256dh": p256dh, "auth": auth}, "label": "Chrome · Windows", "events": []string{"attention", "failed"}}
	}
	for name, change := range map[string]func(obj){
		"http elsewhere":   func(o obj) { o["endpoint"] = "http://push.example.com/x" },
		"ip literal":       func(o obj) { o["endpoint"] = "https://10.0.0.1/push/x" },
		"localhost":        func(o obj) { o["endpoint"] = "https://localhost/push/x" },
		"single label":     func(o obj) { o["endpoint"] = "https://intranet/push/x" },
		"user info":        func(o obj) { o["endpoint"] = "https://u:p@push.example.com/x" },
		"fragment":         func(o obj) { o["endpoint"] = "https://push.example.com/x#y" },
		"loopback no port": func(o obj) { o["endpoint"] = "http://127.0.0.1/push/x" },
		"too long":         func(o obj) { o["endpoint"] = "https://push.example.com/" + strings.Repeat("a", 1024) },
		"short auth":       func(o obj) { o["keys"] = obj{"p256dh": p256dh, "auth": auth[:10]} },
		"not a point":      func(o obj) { o["keys"] = obj{"p256dh": b64.EncodeToString(make([]byte, 65)), "auth": auth} },
		"unknown event":    func(o obj) { o["events"] = []string{"attention", "everything"} },
		"long label":       func(o obj) { o["label"] = strings.Repeat("가", 61) },
		"unknown field":    func(o obj) { o["extra"] = true },
		"compressed p256dh": func(o obj) {
			raw, _ := b64.DecodeString(p256dh)
			o["keys"] = obj{"p256dh": b64.EncodeToString(raw[:33]), "auth": auth}
		},
		"loopback elsewhere?": func(o obj) { o["endpoint"] = "http://127.0.0.2:9/push/x" },
	} {
		body := good()
		change(body)
		w := httptest.NewRecorder()
		raw, _ := json.Marshal(body)
		h.mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/push/devices", bytes.NewReader(raw)))
		if w.Code != 400 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	// A real push service address, and the subscription's own JSON with
	// its expirationTime and padded keys.
	public, _ := b64.DecodeString(p256dh)
	h.call("PUT", "/api/push/devices", obj{"endpoint": "https://fcm.googleapis.com/fcm/send/abc:def", "expirationTime": nil,
		"keys": obj{"p256dh": b64.EncodeToString(public) + "=", "auth": auth + "=="}, "label": "", "events": []string{}}, 200, nil)
	var device obj
	h.call("PUT", "/api/push/devices", good(), 200, &device)
	if device["id"] != pushDeviceID(endpoint) || len(str(device["id"])) != 22 || device["origin"] != h.mock.server.URL {
		t.Fatalf("device %v", device)
	}
	// What the screen sees never holds the endpoint path or the keys.
	listing, _ := json.Marshal(h.view())
	for _, secret := range []string{"/push/one", p256dh, auth, "abc:def"} {
		if strings.Contains(string(listing), secret) {
			t.Fatalf("GET /api/push holds %q: %s", secret, listing)
		}
	}
	// Registering again updates it in place and keeps when it was made.
	body := good()
	body["label"], body["events"] = "renamed", []string{"completed"}
	var updated obj
	h.call("PUT", "/api/push/devices", body, 200, &updated)
	if updated["created"] != device["created"] || updated["label"] != "renamed" || len(h.view().Devices) != 2 {
		t.Fatalf("upsert %v", updated)
	}
	id := str(device["id"])
	var patched obj
	h.call("PATCH", "/api/push/devices/"+id, obj{"events": []string{"provider", "failed", "attention"}}, 200, &patched)
	if got, _ := json.Marshal(patched["events"]); string(got) != `["attention","failed","provider"]` || patched["label"] != "renamed" {
		t.Fatalf("patched %v", patched)
	}
	h.call("PATCH", "/api/push/devices/"+id, obj{"events": []string{"failed", "attention"}}, 200, &patched)
	if got, _ := json.Marshal(patched["events"]); string(got) != `["attention","failed"]` {
		t.Fatalf("patched %v", patched)
	}
	h.call("PATCH", "/api/push/devices/"+id, obj{"label": "\u0007 Phone  "}, 200, &patched)
	if patched["label"] != "Phone" {
		t.Fatalf("label %q", patched["label"])
	}
	h.call("PATCH", "/api/push/devices/nope", obj{"label": "x"}, 404, nil)
	h.call("POST", "/api/push/devices/nope/test", nil, 404, nil)
	h.call("DELETE", "/api/push/devices/"+id, nil, 204, nil)
	if len(h.view().Devices) != 1 {
		t.Fatal("device not removed")
	}
	// At most 20 browsers; re-registering one of them is still allowed.
	for i := len(h.view().Devices); i < pushMaxDevices; i++ {
		h.register("d" + strconv.Itoa(i))
	}
	endpoint, p256dh, auth = h.mock.device("overflow")
	h.call("PUT", "/api/push/devices", obj{"endpoint": endpoint, "keys": obj{"p256dh": p256dh, "auth": auth}, "events": []string{}}, 409, nil)
	// The contact: none, a mailto: or an https: address.
	for contact, want := range map[string]int{"": 200, "mailto:ops@example.com": 200, "https://example.com/contact": 200,
		"ops@example.com": 400, "mailto:nobody": 400, "http://example.com": 400, "mailto:a b@example.com": 400, "https://": 400} {
		h.call("PUT", "/api/push/settings", obj{"contact": contact}, want, nil)
	}
	h.call("PUT", "/api/push/settings", obj{"contact": "mailto:ops@example.com"}, 200, nil)
	h.open()
	if h.view().Contact != "mailto:ops@example.com" {
		t.Fatal("contact not kept")
	}
}

func TestPushEndpointsOutsideTestInstances(t *testing.T) {
	p := &pushService{}
	for endpoint, want := range map[string]bool{
		"https://fcm.googleapis.com/fcm/send/x":         true,
		"https://updates.push.services.mozilla.com/w/x": true,
		"https://web.push.apple.com/QH":                 true,
		"http://127.0.0.1:8080/push/x":                  false,
		"https://[::1]/push":                            false,
		"https://push.localhost/x":                      false,
		// Spellings that name this host or an address without saying so.
		"https://localhost./x":            false,
		"https://push.localhost./x":       false,
		"https://push.example.com./x":     false,
		"https://0177.0.0.1/x":            false,
		"https://0x7f.0x1/x":              false,
		"https://push.123/x":              false,
		"https://push..example.com/x":     false,
		"https://push.example.xn--p1ai/x": true,
	} {
		if got := p.validPushEndpoint(endpoint); got != want {
			t.Errorf("%s: %v, want %v", endpoint, got, want)
		}
	}
}

func TestPushSendsEncryptedSignedMessagesToTheBrowsersThatWantThem(t *testing.T) {
	h := newPushHarness(t)
	h.call("POST", "/api/push/key", nil, 200, nil)
	h.call("PUT", "/api/push/settings", obj{"contact": "mailto:ops@example.com"}, 200, nil)
	all := h.register("all", "attention", "completed", "failed")
	h.register("attention-only", "attention")
	h.register("none")
	h.register("provider-only", "provider")

	long := strings.Repeat("긴 세션 제목 ", 400)
	h.p.post(turnEndPush(Session{Key: "p~ses_1", Title: long}, false))
	h.p.post(attentionPush(inboxEntry{AttentionRequest: AttentionRequest{ID: "per_1", Kind: "permission"}, Session: "p~ses 2/x", Provider: "p"}, "Fix the build"))
	h.p.post(turnEndPush(Session{Key: "p~ses_3"}, true))
	h.p.post(providerPush(Config{ID: "provider-v2", Name: "OpenCode 2.4.3"}, 5))
	pushEventually(t, "five pushes", func() bool { return len(h.mock.received("")) == 5 })
	time.Sleep(50 * time.Millisecond)
	if n := len(h.mock.received("none")); n != 0 {
		t.Fatalf("a browser that wants nothing got %d", n)
	}
	if got := h.mock.received("attention-only"); len(got) != 1 || got[0].payload["kind"] != "attention" {
		t.Fatalf("attention-only got %v", got)
	}
	byKind := map[string]mockPush{}
	for _, push := range h.mock.received("all") {
		byKind[str(push.payload["kind"])] = push
	}
	if _, ok := byKind["provider"]; ok || len(byKind) != 3 {
		t.Fatalf("the browser that did not choose provider got %v", byKind)
	}
	// A Provider that gave up: its name and the limit, opening its card.
	gaveUp := h.mock.received("provider-only")
	if len(gaveUp) != 1 {
		t.Fatalf("provider-only got %d", len(gaveUp))
	}
	if got := gaveUp[0]; got.payload["kind"] != "provider" || got.payload["title"] != "ez-code Provider 중단" ||
		got.payload["body"] != "OpenCode 2.4.3 · 10분 안에 자동 재시작을 5회 시도해 더 이상 다시 시작하지 않습니다. 로그를 확인한 뒤 시작하세요." ||
		got.payload["tag"] != "ez-provider-provider-v2" || got.payload["session"] != "" || got.payload["url"] != "/?view=providers&provider=provider-v2" ||
		got.header.Get("Urgency") != "high" || got.header.Get("TTL") != "86400" {
		t.Fatalf("provider push %v %v", got.payload, got.header)
	}
	attention := byKind["attention"]
	if attention.payload["title"] != "ez-code 응답 필요" || attention.payload["body"] != "Fix the build · 권한 승인 요청이 도착했습니다." ||
		attention.payload["tag"] != "ez-att-per_1" || attention.payload["session"] != "p~ses 2/x" ||
		attention.payload["url"] != "/?session=p~ses+2%2Fx" || attention.payload["v"] != float64(1) {
		t.Fatalf("attention payload %v", attention.payload)
	}
	if attention.header.Get("Urgency") != "high" || attention.header.Get("TTL") != "86400" {
		t.Fatalf("attention headers %v", attention.header)
	}
	done := byKind["completed"]
	body := str(done.payload["body"])
	if done.payload["tag"] != "ez-done-p~ses_1" || utf8.RuneCountInString(body) > pushBodyRunes || !strings.HasPrefix(body, "\"긴 세션 제목") ||
		!strings.HasSuffix(body, "세션의 실행이 완료되었습니다.") || done.header.Get("Urgency") != "normal" || done.header.Get("TTL") != "3600" {
		t.Fatalf("completed %v %v", done.payload, done.header)
	}
	if failed := byKind["failed"]; failed.payload["title"] != "ez-code 실행 실패" || failed.payload["body"] != "\"p~ses_3\" 세션의 실행이 실패했습니다." || failed.payload["url"] != "/?session=p~ses_3" {
		t.Fatalf("failed %v", failed.payload)
	}
	for _, push := range h.mock.received("") {
		if push.header.Get("Content-Encoding") != "aes128gcm" || push.header.Get("Content-Type") != "application/octet-stream" || len(push.header.Get("Topic")) != 32 {
			t.Fatalf("headers %v", push.header)
		}
	}
	if byKind["completed"].header.Get("Topic") == byKind["failed"].header.Get("Topic") {
		t.Fatal("different sessions share a topic")
	}
	// The test message goes to the one browser, whatever it chose.
	h.call("POST", "/api/push/devices/"+pushDeviceID(h.mock.server.URL+"/push/none")+"/test", nil, 202, nil)
	pushEventually(t, "the test push", func() bool { return len(h.mock.received("none")) == 1 })
	if got := h.mock.received("none")[0]; got.payload["kind"] != "test" || got.payload["tag"] != "ez-test" || got.payload["url"] != "/" || got.header.Get("TTL") != "60" {
		t.Fatalf("test push %v", got)
	}
	pushEventually(t, "success recorded", func() bool {
		for _, d := range h.view().Devices {
			if d["id"] == all && d["lastSuccess"] != float64(0) {
				return true
			}
		}
		return false
	})
	// The push service has the test message before the Daemon has recorded
	// its answer, so the count is read once nothing is on its way.
	pushEventually(t, "the test push recorded", func() bool { return h.p.status(context.Background())["pending"] == 0 })
	if status := h.p.status(context.Background()); status["sent"] != int64(6) || status["devices"] != 4 || status["failed"] != int64(0) {
		t.Fatalf("status %v", status)
	}
}

func TestPushAnnouncesAnAttentionRequestOnceAcrossRestarts(t *testing.T) {
	h := newPushHarness(t)
	h.call("POST", "/api/push/key", nil, 200, nil)
	// Before any browser wants it, nothing is marked.
	entry := inboxEntry{AttentionRequest: AttentionRequest{ID: "per_1", Kind: "permission"}, Session: "p~ses_1", Provider: "p"}
	h.p.post(attentionPush(entry, ""))
	time.Sleep(50 * time.Millisecond)
	h.register("phone", "attention")
	h.p.post(attentionPush(entry, ""))
	h.p.post(attentionPush(entry, ""))
	pushEventually(t, "one push", func() bool { return len(h.mock.received("phone")) == 1 })
	h.open() // the Daemon starts again and sees the request as new
	h.p.post(attentionPush(entry, ""))
	other := entry
	other.ID = "per_2"
	h.p.post(attentionPush(other, ""))
	pushEventually(t, "the other request", func() bool { return len(h.mock.received("phone")) == 2 })
	time.Sleep(50 * time.Millisecond)
	if got := h.mock.received("phone"); len(got) != 2 || got[1].payload["tag"] != "ez-att-per_2" {
		t.Fatalf("pushes %v", got)
	}
}

func TestPushRetriesBusyServicesWithoutHoldingUpOthers(t *testing.T) {
	defer func(old []time.Duration) { pushDelays = old }(pushDelays)
	pushDelays = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}
	h := newPushHarness(t)
	h.call("POST", "/api/push/key", nil, 200, nil)
	slow := h.register("slow", "completed")
	h.register("fast", "completed")
	h.mock.next("slow", mockAnswer{status: 429, retryAfter: "1"})
	start := time.Now()
	h.p.post(turnEndPush(Session{Key: "p~one"}, false))
	pushEventually(t, "the fast browser", func() bool { return len(h.mock.received("fast")) == 1 })
	if waited := time.Since(start); waited > 700*time.Millisecond {
		t.Fatalf("the fast browser waited %v behind the slow one", waited)
	}
	pushEventually(t, "the retry", func() bool { return len(h.mock.received("slow")) == 2 })
	if gap := h.mock.received("slow")[1].at.Sub(h.mock.received("slow")[0].at); gap < 900*time.Millisecond {
		t.Fatalf("Retry-After not honoured: %v", gap)
	}
	pushEventually(t, "success after the retry", func() bool {
		for _, d := range h.view().Devices {
			if d["id"] == slow {
				return d["lastSuccess"] != float64(0) && d["lastFailure"] == float64(0)
			}
		}
		return false
	})

	// Three failures in a row are recorded with the Daemon's own sentence.
	h.mock.next("slow", mockAnswer{status: 503}, mockAnswer{status: 503}, mockAnswer{status: 502})
	h.p.post(turnEndPush(Session{Key: "p~two"}, false))
	pushEventually(t, "the failure", func() bool {
		for _, d := range h.view().Devices {
			if d["id"] == slow && d["failureStatus"] == float64(502) {
				return d["failure"] == "푸시 서비스가 요청을 처리하지 못했습니다 (HTTP 502)."
			}
		}
		return false
	})
	if n := len(h.mock.received("slow")); n != 5 {
		t.Fatalf("%d requests, want 2 + 3", n)
	}
	// A refusal is not retried, and is an error.
	h.mock.next("slow", mockAnswer{status: 403})
	h.p.post(turnEndPush(Session{Key: "p~three"}, false))
	pushEventually(t, "the refusal", func() bool { return slices.Contains(h.codes(), "error push.send") })
	time.Sleep(60 * time.Millisecond)
	if n := len(h.mock.received("slow")); n != 6 {
		t.Fatalf("a refusal was retried: %d requests", n)
	}
	if !slices.Contains(h.codes(), "warn push.send") {
		t.Fatalf("notes %v", h.codes())
	}
	// A redirect is not followed.
	h.mock.next("slow", mockAnswer{status: 301})
	h.p.post(turnEndPush(Session{Key: "p~four"}, false))
	pushEventually(t, "the redirect refusal", func() bool {
		for _, d := range h.view().Devices {
			if d["id"] == slow && d["failureStatus"] == float64(301) {
				return true
			}
		}
		return false
	})
	status := h.p.status(context.Background())
	if status["failed"] != int64(3) || status["lastError"] == nil {
		t.Fatalf("status %v", status)
	}
	// The next delivery that works clears the failure shown for the browser.
	h.p.post(turnEndPush(Session{Key: "p~five"}, false))
	pushEventually(t, "the failure cleared", func() bool {
		for _, d := range h.view().Devices {
			if d["id"] == slow {
				return d["failure"] == "" && d["failureStatus"] == float64(0) && d["lastFailure"] == float64(0)
			}
		}
		return false
	})
	raw, _ := json.Marshal(status)
	if strings.Contains(string(raw), h.mock.server.URL) || strings.Contains(string(raw), "slow") {
		t.Fatalf("diagnostics name the browser: %s", raw)
	}
}

func TestPushForgetsBrowsersTheirServiceNoLongerKnows(t *testing.T) {
	h := newPushHarness(t)
	h.call("POST", "/api/push/key", nil, 200, nil)
	h.register("gone", "attention")
	h.register("kept", "attention")
	h.mock.next("gone", mockAnswer{status: 410})
	h.p.post(attentionPush(inboxEntry{AttentionRequest: AttentionRequest{ID: "q_1", Kind: "question"}, Session: "p~s", Provider: "p"}, ""))
	pushEventually(t, "the removal", func() bool { return len(h.view().Devices) == 1 })
	if h.view().Devices[0]["label"] != "kept" || !slices.Contains(h.codes(), "info push.gone") {
		t.Fatalf("devices %v notes %v", h.view().Devices, h.codes())
	}
	// The two deliveries run side by side: the other one may still be on its way.
	pushEventually(t, "the other device's delivery", func() bool { return len(h.mock.received("kept")) > 0 })
	if got := h.mock.received("kept"); len(got) != 1 || got[0].payload["body"] != "에이전트 질문이 도착했습니다." {
		t.Fatalf("kept got %v", got)
	}
}

func TestPushQueueIsBoundedAndNeverBlocks(t *testing.T) {
	p := &pushService{inbox: make(chan pushMessage, 2), now: time.Now, note: func(string, string, diagEvent) {}}
	for range 2 {
		if !p.post(pushMessage{Kind: "test"}) {
			t.Fatal("refused while there was room")
		}
	}
	done := make(chan bool)
	go func() { done <- p.post(pushMessage{Kind: "test"}) }()
	select {
	case ok := <-done:
		if ok || p.dropped != 1 {
			t.Fatalf("full queue: %v dropped %d", ok, p.dropped)
		}
	case <-time.After(time.Second):
		t.Fatal("post blocked on a full queue")
	}
	var none *pushService
	if none.post(pushMessage{}) {
		t.Fatal("a missing push service took a message")
	}
}

// The State's side: a request seen for the first time, and the end of a run
// that started on the live stream, are posted; nothing else is.
func TestStatePostsAttentionAndRunEnds(t *testing.T) {
	s, _ := historyTestState(t, "v2", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	inbox := make(chan pushMessage, 16)
	s.push = &pushService{inbox: inbox, now: time.Now}
	posted := func() []pushMessage {
		var out []pushMessage
		for {
			select {
			case msg := <-inbox:
				out = append(out, msg)
			default:
				return out
			}
		}
	}
	p := s.providers["provider"]
	event := func(typ string) {
		s.nativeEvent(context.Background(), p, obj{"type": typ, "data": obj{"sessionID": "ses_one"}})
	}
	row := s.sessions["provider~ses_one"]
	row.Title = "Build the parser"
	s.sessions[row.Key] = row

	event("session.execution.started")
	event("session.status")
	event("session.execution.succeeded")
	if got := posted(); len(got) != 1 || got[0].Kind != "completed" || got[0].Tag != "ez-done-provider~ses_one" || !strings.Contains(got[0].Body, "Build the parser") {
		t.Fatalf("succeeded: %+v", got)
	}
	// A run whose start the Daemon did not see is not announced.
	event("session.execution.succeeded")
	// Failure, reported twice, is one notification.
	event("session.execution.started")
	event("session.execution.failed")
	event("session.execution.failed")
	if got := posted(); len(got) != 1 || got[0].Kind != "failed" {
		t.Fatalf("failed: %+v", got)
	}
	// An interrupted run is the user's doing.
	event("session.execution.started")
	event("session.execution.interrupted")
	event("session.execution.succeeded")
	if got := posted(); len(got) != 0 {
		t.Fatalf("interrupted: %+v", got)
	}
	// A run that started on a Provider process that has since been
	// replaced is not announced by the new process's error.
	event("session.execution.started")
	p.epoch = "provider-epoch-2"
	s.providers["provider"].epoch = "provider-epoch-2"
	event("session.execution.failed")
	if got := posted(); len(got) != 0 {
		t.Fatalf("a run of the earlier process: %+v", got)
	}
	// A sub-agent's run is part of its parent's.
	row = s.sessions["provider~ses_one"]
	row.ParentNative = "ses_parent"
	s.sessions[row.Key] = row
	event("session.execution.started")
	event("session.execution.succeeded")
	if got := posted(); len(got) != 0 {
		t.Fatalf("sub-agent: %+v", got)
	}

	// Attention: posted when first seen and pending, not on a change.
	scope := &Provider{Config: Config{ID: "provider"}, epoch: "provider-epoch", projectID: "one", workspaceID: "ws-one"}
	request := AttentionRequest{ID: "per_9", Native: "ses_one", Kind: "permission", Title: "Read src/main.go"}
	s.mu.Lock()
	_, fresh := s.syncAttentionLocked(scope, []AttentionRequest{request}, true, nil)
	s.mu.Unlock()
	if len(fresh) != 1 || fresh[0].Tag != "ez-att-per_9" || fresh[0].Marker == "" || fresh[0].Session != "provider~ses_one" ||
		fresh[0].Body != "Build the parser · Read src/main.go" {
		t.Fatalf("attention: %+v", fresh)
	}
	request.Title = "Read src/other.go"
	s.mu.Lock()
	_, fresh = s.syncAttentionLocked(scope, []AttentionRequest{request}, true, nil)
	s.mu.Unlock()
	if len(fresh) != 0 {
		t.Fatalf("a changed request was announced again: %+v", fresh)
	}
}

// A form an agent drew needs the user as much as a request does. Its tag is
// the one a hidden browser tab uses, so that a device shows one of the two,
// and an agent's form belongs to the session the user knows.
func TestAFormThatWaitsIsPushed(t *testing.T) {
	f := createScopedFixture(t)
	inbox := make(chan pushMessage, 4)
	f.s.push = &pushService{inbox: inbox, now: time.Now}
	owner, _, unlock, ok := f.b.acquireOwner("provider~ses_owner")
	if !ok {
		t.Fatal("fixture owner missing")
	}
	unlock()
	f.s.mu.Lock()
	row := f.s.sessions[owner.Session]
	row.ParentNative = "ses_top"
	f.s.sessions[row.Key] = row
	top := row
	top.Key, top.Native, top.ParentNative, top.Title = "provider~ses_top", "ses_top", "", "Build the parser"
	f.s.sessions[top.Key] = top
	f.s.mu.Unlock()

	form, pending, err := f.b.admit(t.Context(), f.p, f.p.epoch, owner, surfaceFormRequest("inline"))
	if err != nil || pending == nil {
		t.Fatalf("a form in the conversation: %v", err)
	}
	f.b.clearPending(form.ID, pending) // a session waits for one form at a time
	request := surfaceFormRequest("panel")
	request.Scope, request.Slot = "project", "approve"
	if _, pending, _, err := f.b.admitScoped(t.Context(), f.p, f.p.epoch, owner, request); err != nil || pending == nil {
		t.Fatalf("a form in a panel: %v", err)
	}
	if _, _, err := f.b.admit(t.Context(), f.p, f.p.epoch, owner, surfaceTableRequest("table")); err != nil {
		t.Fatalf("a table: %v", err)
	}
	want := pushMessage{Kind: "attention", Title: "ez-code 응답 필요", Body: "Build the parser · Choose", Tag: "ez-form-provider~ses_top", Session: "provider~ses_top"}
	for range 2 {
		if got := <-inbox; got != want {
			t.Errorf("pushed %+v", got)
		}
	}
	if len(inbox) != 0 {
		t.Errorf("a surface that waits for nobody was pushed: %+v", <-inbox)
	}
}

func TestProviderPushNamesTheProviderAndNothingElse(t *testing.T) {
	msg := providerPush(Config{ID: "my native&x=1", Name: "  "}, providerRestartLimit)
	if msg.Kind != "provider" || msg.Tag != "ez-provider-my native&x=1" || msg.Session != "" || msg.Marker != "" || msg.Device != "" ||
		msg.Body != "my native&x=1 · 10분 안에 자동 재시작을 5회 시도해 더 이상 다시 시작하지 않습니다. 로그를 확인한 뒤 시작하세요." {
		t.Fatalf("unnamed Provider: %+v", msg)
	}
	if ttl, urgency := msg.headers(); ttl != 86400 || urgency != "high" {
		t.Fatalf("headers %d %s", ttl, urgency)
	}
	// It opens that Provider's card.
	if link := msg.payload()["url"]; link != "/?view=providers&provider=my+native%26x%3D1" {
		t.Fatalf("url %v", link)
	}
	if link := (pushMessage{Kind: "test"}).payload()["url"]; link != "/" {
		t.Fatalf("url of a message about nothing %v", link)
	}
	long := providerPush(Config{ID: "x", Name: strings.Repeat("가", 100)}, 5)
	name, _, _ := strings.Cut(long.Body, " · ")
	if utf8.RuneCountInString(name) != 60 || !strings.HasSuffix(name, "…") {
		t.Fatalf("long name %q", name)
	}
}

// A delivery waiting out a Retry-After holds no send slot: with every slot's
// worth of busy browsers waiting, another browser still gets its message at
// once.
func TestPushWaitingRetriesLeaveTheSlotsFree(t *testing.T) {
	// Put back after the harness has stopped its deliveries (cleanups run
	// last-in first-out), since some are still waiting when the test ends.
	old := pushDelays
	t.Cleanup(func() { pushDelays = old })
	pushDelays = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}
	h := newPushHarness(t)
	h.call("POST", "/api/push/key", nil, 200, nil)
	busy := make([]string, pushParallel)
	for i := range busy {
		busy[i] = "busy" + strconv.Itoa(i)
		h.register(busy[i], "completed")
		h.mock.next(busy[i], mockAnswer{status: 429, retryAfter: "2"})
	}
	h.p.post(turnEndPush(Session{Key: "p~first"}, false))
	pushEventually(t, "every busy browser asked once", func() bool {
		for _, name := range busy {
			if len(h.mock.received(name)) != 1 {
				return false
			}
		}
		return true
	})
	// All of them now wait two seconds before their next attempt.
	h.register("free", "completed")
	start := time.Now()
	h.p.post(turnEndPush(Session{Key: "p~second"}, false))
	pushEventually(t, "the free browser", func() bool { return len(h.mock.received("free")) == 1 })
	if waited := time.Since(start); waited > time.Second {
		t.Fatalf("the free browser waited %v behind %d waiting retries", waited, pushParallel)
	}
}

func TestPushRetryAfterIsCappedAndReadAsADate(t *testing.T) {
	now := time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)
	for value, want := range map[string]time.Duration{
		"":                              0,
		"0":                             0,
		"-3":                            0,
		"7":                             7 * time.Second,
		" 7 ":                           7 * time.Second,
		"Fri, 11 Dec 2026 03:00:05 GMT": 5 * time.Second,
		"Fri, 11 Dec 2026 02:59:00 GMT": 0,
		"soon":                          0,
	} {
		if got := parseRetryAfter(value, now); got != want {
			t.Errorf("Retry-After %q: %v, want %v", value, got, want)
		}
	}
	// A long Retry-After is cut to pushMaxWait.
	old := pushMaxWait
	t.Cleanup(func() { pushMaxWait = old })
	pushMaxWait = 300 * time.Millisecond
	h := newPushHarness(t)
	h.call("POST", "/api/push/key", nil, 200, nil)
	h.register("slow", "completed")
	h.mock.next("slow", mockAnswer{status: 503, retryAfter: "3600"})
	h.p.post(turnEndPush(Session{Key: "p~one"}, false))
	pushEventually(t, "the capped retry", func() bool { return len(h.mock.received("slow")) == 2 })
	got := h.mock.received("slow")
	if gap := got[1].at.Sub(got[0].at); gap < 250*time.Millisecond || gap > 3*time.Second {
		t.Fatalf("waited %v, want about %v", gap, pushMaxWait)
	}
}

func TestPushForgetsABrowserOn404Too(t *testing.T) {
	h := newPushHarness(t)
	h.call("POST", "/api/push/key", nil, 200, nil)
	h.register("gone", "completed")
	h.mock.next("gone", mockAnswer{status: 404})
	h.p.post(turnEndPush(Session{Key: "p~one"}, false))
	pushEventually(t, "the removal", func() bool { return len(h.view().Devices) == 0 })
	time.Sleep(50 * time.Millisecond)
	if n := len(h.mock.received("gone")); n != 1 {
		t.Fatalf("a 404 was retried: %d requests", n)
	}
}

func TestPushMarkersAreForgottenAfterThirtyDays(t *testing.T) {
	h := newPushHarness(t)
	h.call("POST", "/api/push/key", nil, 200, nil)
	old := time.Now().Add(-(pushMarkerDays + 1) * 24 * time.Hour).UnixMilli()
	recent := time.Now().Add(-(pushMarkerDays - 1) * 24 * time.Hour).UnixMilli()
	for marker, at := range map[string]int64{"old": old, "recent": recent} {
		if _, err := h.db.Exec("INSERT INTO push_sent(marker, at) VALUES(?, ?)", marker, at); err != nil {
			t.Fatal(err)
		}
	}
	h.open() // the Daemon starts again
	var left []string
	rows, err := h.db.Query("SELECT marker FROM push_sent ORDER BY marker")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var marker string
		rows.Scan(&marker)
		left = append(left, marker)
	}
	if !slices.Equal(left, []string{"recent"}) {
		t.Fatalf("markers after a restart: %v", left)
	}
}
