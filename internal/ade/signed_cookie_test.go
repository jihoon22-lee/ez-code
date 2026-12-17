package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCookieSignerSignVerifyTamperAndRotation(t *testing.T) {
	dir := t.TempDir()
	signer, err := openCookieSigner(dir)
	if err != nil {
		t.Fatalf("openCookieSigner: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, signingKeysFile))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 permissions on signing key file, got %o", info.Mode().Perm())
	}

	now := time.Now()
	val, err := signer.Sign(signedCookieClaims{
		SID: "abcdef0123456789abcdef01",
		IAT: now.Unix(),
		EXP: now.Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if !strings.HasPrefix(val, "v1.") {
		t.Fatalf("expected v1. prefix, got %q", val)
	}
	if len(val) > 256 {
		t.Fatalf("expected signed cookie <= 256 bytes for v0.9.1 rollback compat, got %d", len(val))
	}
	claims, ok := signer.Verify(val, now)
	if !ok || claims.SID != "abcdef0123456789abcdef01" {
		t.Fatalf("Verify failed: ok=%v claims=%+v", ok, claims)
	}

	// Expired cookie rejected.
	if _, ok := signer.Verify(val, now.Add(2*time.Hour)); ok {
		t.Fatalf("expected expired cookie to fail verification")
	}

	// Tampered payload rejected.
	parts := strings.Split(val, ".")
	tampered := parts[0] + "." + parts[1] + "A." + parts[2]
	if _, ok := signer.Verify(tampered, now); ok {
		t.Fatalf("expected tampered cookie to fail verification")
	}

	// Key rotation keeps old cookies valid up to maxRetainedKeys, then evicts oldest.
	for i := 0; i < maxRetainedKeys-1; i++ {
		if _, err := signer.Rotate(); err != nil {
			t.Fatalf("Rotate %d: %v", i, err)
		}
	}
	reloaded, err := openCookieSigner(dir)
	if err != nil {
		t.Fatalf("reload cookieSigner: %v", err)
	}
	if _, ok := reloaded.Verify(val, now); !ok {
		t.Fatalf("expected cookie signed by retained key to remain valid after reload")
	}
	if _, err := reloaded.Rotate(); err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.Verify(val, now); ok {
		t.Fatalf("expected cookie from evicted key to fail verification")
	}
}

func TestParseExternalURLValidation(t *testing.T) {
	u, origin, err := parseExternalURL("https://ez.corp.internal")
	if err != nil || u.Host != "ez.corp.internal" || origin != "https://ez.corp.internal" {
		t.Fatalf("valid externalURL failed: u=%v origin=%q err=%v", u, origin, err)
	}
	for _, bad := range []string{
		"ftp://ez.corp.internal",
		"https://ez.corp.internal/subpath",
		"https://user:pass@ez.corp.internal",
		"https://ez.corp.internal?x=1",
		"not-a-url",
	} {
		if _, _, err := parseExternalURL(bad); err == nil {
			t.Fatalf("expected error for invalid externalURL %q", bad)
		}
	}
}

func TestGatewaySignedCookieReverseProxyRevocationAndLegacyCompat(t *testing.T) {
	dir := t.TempDir()
	browsers, err := openBrowserSessions(dir)
	if err != nil {
		t.Fatalf("openBrowserSessions: %v", err)
	}
	defer browsers.db.Close()
	browsers.configureCookies(true, "lax")

	extURL, extOrigin, err := parseExternalURL("https://ez.corp.internal")
	if err != nil {
		t.Fatal(err)
	}
	g := gate{
		cfg:            Access{Local: 8080, ExternalURL: "https://ez.corp.internal", TrustProxy: true, CookieSameSite: "lax"},
		externalHost:   extURL.Host,
		externalOrigin: extOrigin,
		browsers:       browsers,
	}
	apiReached := make(chan struct{}, 1)
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/stream" {
			apiReached <- struct{}{}
			<-r.Context().Done()
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte("ok"))
	})
	handler := g.handler(inner, false)

	// 1. Disallowed host and mismatched Origin are rejected.
	badHostReq := httptest.NewRequest("GET", "http://evil.example/api/ping", nil)
	badHostReq.Host = "evil.example"
	badHostRec := httptest.NewRecorder()
	handler.ServeHTTP(badHostRec, badHostReq)
	if badHostRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed host, got %d", badHostRec.Code)
	}

	// 2. Pair over corporate reverse proxy issues signed v1 cookie with Secure + SameSite=Lax.
	if err := os.WriteFile(filepath.Join(dir, "pair-code"), []byte("test-pair-code-123\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pairReq := httptest.NewRequest("POST", "http://ez.corp.internal/auth/pair", bytes.NewBufferString(`{"code":"test-pair-code-123","name":"사내 노트북"}`))
	pairReq.Host = "ez.corp.internal"
	pairReq.Header.Set("Origin", "https://ez.corp.internal")
	pairReq.Header.Set("X-Forwarded-Proto", "https")
	pairReq.Header.Set("X-Forwarded-For", "10.10.20.30")
	pairRec := httptest.NewRecorder()
	handler.ServeHTTP(pairRec, pairReq)
	if pairRec.Code != http.StatusNoContent {
		t.Fatalf("POST /auth/pair status = %d: %s", pairRec.Code, pairRec.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, c := range pairRec.Result().Cookies() {
		if c.Name == "ez_session" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatalf("missing ez_session cookie")
	}
	if !strings.HasPrefix(sessionCookie.Value, "v1.") || !sessionCookie.Secure || !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected cookie attributes: %+v", sessionCookie)
	}
	if len(sessionCookie.Value) > 256 {
		t.Fatalf("expected signed cookie <= 256 bytes, got %d", len(sessionCookie.Value))
	}

	// 3. GET /auth/browsers succeeds with signed cookie.
	listReq := httptest.NewRequest("GET", "http://ez.corp.internal/auth/browsers", nil)
	listReq.Host = "ez.corp.internal"
	listReq.AddCookie(sessionCookie)
	listRec := httptest.NewRecorder()
	handler.ServeHTTP(listRec, listReq)
	if listRec.Code != 200 {
		t.Fatalf("GET /auth/browsers status = %d", listRec.Code)
	}
	var browserList struct {
		Current  string           `json:"current"`
		Browsers []browserSession `json:"browsers"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &browserList); err != nil {
		t.Fatal(err)
	}
	if len(browserList.Browsers) != 1 || browserList.Browsers[0].Name != "사내 노트북" {
		t.Fatalf("unexpected browsers payload: %+v", browserList)
	}

	// 4. Tampered v1 cookie is rejected immediately with 401.
	badCookie := *sessionCookie
	badCookie.Value = sessionCookie.Value + "tamper"
	badReq := httptest.NewRequest("GET", "http://ez.corp.internal/api/ping", nil)
	badReq.Host = "ez.corp.internal"
	badReq.AddCookie(&badCookie)
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for tampered cookie, got %d", badRec.Code)
	}

	// 5. Revoking browser immediately cancels active streaming request and rejects subsequent calls.
	streamDone := make(chan struct{})
	go func() {
		sReq := httptest.NewRequest("GET", "http://ez.corp.internal/api/stream", nil)
		sReq.Host = "ez.corp.internal"
		sReq.AddCookie(sessionCookie)
		handler.ServeHTTP(httptest.NewRecorder(), sReq)
		close(streamDone)
	}()
	select {
	case <-apiReached:
	case <-time.After(2 * time.Second):
		t.Fatal("stream handler never started")
	}
	if err := browsers.revoke(context.Background(), browserList.Current); err != nil {
		t.Fatal(err)
	}
	select {
	case <-streamDone:
	case <-time.After(2 * time.Second):
		t.Fatal("revoking signed browser session did not cancel live stream")
	}
	afterRevoke := httptest.NewRequest("GET", "http://ez.corp.internal/api/ping", nil)
	afterRevoke.Host = "ez.corp.internal"
	afterRevoke.AddCookie(sessionCookie)
	afterRec := httptest.NewRecorder()
	handler.ServeHTTP(afterRec, afterRevoke)
	if afterRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revocation, got %d", afterRec.Code)
	}

	// 6. Legacy opaque cookie (v0.9.1 format) remains accepted without forcing re-pair.
	legacySecret := "legacy-opaque-token-from-v091"
	_, err = browsers.db.Exec(`INSERT INTO browser_sessions(id,digest,name,created,expires,legacy) VALUES(?,?,?,?,?,0)`,
		"11223344556677889900aabb", browserDigest(legacySecret), "Old Browser", time.Now().Unix(), time.Now().Add(time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}
	legReq := httptest.NewRequest("GET", "http://ez.corp.internal/api/ping", nil)
	legReq.Host = "ez.corp.internal"
	legReq.AddCookie(&http.Cookie{Name: "ez_session", Value: legacySecret})
	legRec := httptest.NewRecorder()
	handler.ServeHTTP(legRec, legReq)
	if legRec.Code != 200 {
		t.Fatalf("expected legacy opaque cookie to still work, got %d", legRec.Code)
	}
}
