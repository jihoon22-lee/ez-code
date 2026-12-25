package ade

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	immutableAssetCache = "public, max-age=31536000, immutable"
	staticTestHost      = "ez.example.ts.net"
)

// Names Vite really emits: an 8-character base64url hash that may itself
// contain "-" and "_".
var staticTestFiles = map[string]string{
	"index.html":                                         "<!doctype html><script type=module src=/assets/index-BqX_3kd-.js></script>",
	"favicon.svg":                                        "<svg xmlns='http://www.w3.org/2000/svg'/>",
	"web-third-party-licenses.txt":                       strings.Repeat("MIT License\n", 200),
	"assets/index-BqX_3kd-.js":                           strings.Repeat("export const answer = 42; // ez-code bundle\n", 4000),
	"assets/GitHubPanel--9Lny-EV.js":                     strings.Repeat("export function panel() { return 'github' }\n", 500),
	"assets/index-DWFYRGLp.css":                          strings.Repeat(".pane { display: grid; gap: 4px }\n", 500),
	"assets/PretendardVariable.subset.33--0OT__YQ.woff2": "wOF2" + strings.Repeat("\x00\x01\x02\x03font-bytes", 300),
	"assets/logo.svg":                                    strings.Repeat("<svg xmlns='http://www.w3.org/2000/svg'/>", 100),
	"assets/runtime-config.js":                           strings.Repeat("window.config = {};\n", 200),
	"sw.js":                                              "self.addEventListener('push', () => {})",
	"manifest.webmanifest":                               `{"name":"ez-code","start_url":"/"}`,
	"icon-192.png":                                       "\x89PNG\r\n\x1a\nicon",
}

type staticGateway struct {
	t       *testing.T
	dist    string
	handler http.Handler
	api     http.HandlerFunc
}

// newStaticGateway builds the Gateway's handler chain, access gate included,
// over a temporary dist folder. The tailnet side is used because it needs no
// paired browser for /api/.
func newStaticGateway(t *testing.T) *staticGateway {
	t.Helper()
	dist := t.TempDir()
	for name, content := range staticTestFiles {
		path := filepath.Join(dist, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	browsers, err := openBrowserSessions(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { browsers.db.Close() })
	g := &staticGateway{t: t, dist: dist}
	guard := gate{
		cfg: Access{Local: 15420, Public: 443, DNS: staticTestHost, Owner: "owner@example.com"}, browsers: browsers,
		identify: func(context.Context, string) string { return "owner@example.com" },
	}
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g.api == nil {
			http.NotFound(w, r)
			return
		}
		g.api(w, r)
	})
	g.handler = guard.handler(gatewayMux(api, nil, dist), true)
	return g
}

func (g *staticGateway) request(method, path string, header map[string]string) *http.Request {
	r := httptest.NewRequest(method, "https://"+staticTestHost+path, nil)
	for key, value := range header {
		r.Header.Set(key, value)
	}
	return r
}

func (g *staticGateway) get(path string, header map[string]string) *http.Response {
	g.t.Helper()
	w := httptest.NewRecorder()
	g.handler.ServeHTTP(w, g.request("GET", path, header))
	return w.Result()
}

func body(t *testing.T, res *http.Response) []byte {
	t.Helper()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func gunzip(t *testing.T, data []byte) string {
	t.Helper()
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(plain)
}

func assertSecurityHeaders(t *testing.T, path string, res *http.Response) {
	t.Helper()
	if res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Referrer-Policy") != "no-referrer" ||
		!strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'self';") ||
		!strings.Contains(res.Header.Get("Content-Security-Policy"), "media-src 'self' blob:;") ||
		strings.Count(res.Header.Get("Content-Security-Policy"), "blob:") != 1 {
		t.Errorf("%s lost a security header: %v", path, res.Header)
	}
}

func TestGatewayServesHashedAssetsImmutableAndCompressed(t *testing.T) {
	g := newStaticGateway(t)
	for path, contentType := range map[string]string{
		"/assets/index-BqX_3kd-.js":       "text/javascript; charset=utf-8",
		"/assets/GitHubPanel--9Lny-EV.js": "text/javascript; charset=utf-8",
		"/assets/index-DWFYRGLp.css":      "text/css; charset=utf-8",
	} {
		original := staticTestFiles[strings.TrimPrefix(path, "/")]
		res := g.get(path, map[string]string{"Accept-Encoding": "gzip, deflate, br"})
		data := body(t, res)
		if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "gzip" {
			t.Fatalf("%s: status %d, Content-Encoding %q", path, res.StatusCode, res.Header.Get("Content-Encoding"))
		}
		if got := res.Header.Get("Cache-Control"); got != immutableAssetCache {
			t.Errorf("%s: Cache-Control %q", path, got)
		}
		if got := res.Header.Get("Vary"); got != "Accept-Encoding" {
			t.Errorf("%s: Vary %q", path, got)
		}
		if got := res.Header.Get("Content-Type"); got != contentType {
			t.Errorf("%s: Content-Type %q, want %q", path, got, contentType)
		}
		if got := res.Header.Get("Content-Length"); got != strconv.Itoa(len(data)) {
			t.Errorf("%s: Content-Length %q for a %d byte body", path, got, len(data))
		}
		if len(data) >= len(original) || gunzip(t, data) != original {
			t.Errorf("%s: the gzip body (%d bytes) does not decode to the file (%d bytes)", path, len(data), len(original))
		}
		assertSecurityHeaders(t, path, res)

		// A client that does not ask for gzip gets the file as it is, still
		// immutable and still marked as varying.
		for _, accept := range []string{"", "identity", "br", "gzip;q=0", "deflate, gzip; q=0.0"} {
			res := g.get(path, map[string]string{"Accept-Encoding": accept})
			data := body(t, res)
			if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "" || string(data) != original {
				t.Errorf("%s with Accept-Encoding %q: status %d, encoding %q, %d bytes", path, accept, res.StatusCode, res.Header.Get("Content-Encoding"), len(data))
			}
			if res.Header.Get("Content-Length") != strconv.Itoa(len(original)) || res.Header.Get("Content-Type") != contentType {
				t.Errorf("%s with Accept-Encoding %q: length %q, type %q", path, accept, res.Header.Get("Content-Length"), res.Header.Get("Content-Type"))
			}
			if res.Header.Get("Cache-Control") != immutableAssetCache || res.Header.Get("Vary") != "Accept-Encoding" {
				t.Errorf("%s with Accept-Encoding %q: Cache-Control %q, Vary %q", path, accept, res.Header.Get("Cache-Control"), res.Header.Get("Vary"))
			}
		}
		for _, accept := range []string{"gzip", "GZIP", "br;q=1.0, gzip;q=0.8", "*"} {
			if res := g.get(path, map[string]string{"Accept-Encoding": accept}); res.Header.Get("Content-Encoding") != "gzip" {
				t.Errorf("%s with Accept-Encoding %q was not compressed", path, accept)
			}
		}
	}
}

func TestGatewayAssetHeadAndRangeRequests(t *testing.T) {
	g := newStaticGateway(t)
	const path = "/assets/index-BqX_3kd-.js"
	original := staticTestFiles[strings.TrimPrefix(path, "/")]
	compressed := body(t, g.get(path, map[string]string{"Accept-Encoding": "gzip"}))

	w := httptest.NewRecorder()
	g.handler.ServeHTTP(w, g.request("HEAD", path, map[string]string{"Accept-Encoding": "gzip"}))
	head := w.Result()
	if head.StatusCode != 200 || w.Body.Len() != 0 || head.Header.Get("Content-Encoding") != "gzip" ||
		head.Header.Get("Content-Length") != strconv.Itoa(len(compressed)) || head.Header.Get("Cache-Control") != immutableAssetCache {
		t.Fatalf("HEAD: status %d, %d body bytes, headers %v", head.StatusCode, w.Body.Len(), head.Header)
	}

	// A byte range addresses the file itself, so it is never served from the
	// compressed copy.
	res := g.get(path, map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=10-29"})
	data := body(t, res)
	if res.StatusCode != http.StatusPartialContent || res.Header.Get("Content-Encoding") != "" || string(data) != original[10:30] {
		t.Fatalf("Range: status %d, encoding %q, body %q", res.StatusCode, res.Header.Get("Content-Encoding"), data)
	}
	if got := res.Header.Get("Content-Range"); got != "bytes 10-29/"+strconv.Itoa(len(original)) {
		t.Fatalf("Range: Content-Range %q", got)
	}
	if res.Header.Get("Content-Length") != "20" || res.Header.Get("Cache-Control") != immutableAssetCache || res.Header.Get("Vary") != "Accept-Encoding" {
		t.Fatalf("Range: headers %v", res.Header)
	}
}

func TestGatewayDoesNotCompressFontsButCachesThem(t *testing.T) {
	g := newStaticGateway(t)
	const path = "/assets/PretendardVariable.subset.33--0OT__YQ.woff2"
	original := staticTestFiles[strings.TrimPrefix(path, "/")]
	res := g.get(path, map[string]string{"Accept-Encoding": "gzip"})
	data := body(t, res)
	if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "" || string(data) != original {
		t.Fatalf("font: status %d, encoding %q, %d bytes", res.StatusCode, res.Header.Get("Content-Encoding"), len(data))
	}
	if res.Header.Get("Cache-Control") != immutableAssetCache || res.Header.Get("Content-Length") != strconv.Itoa(len(original)) ||
		res.Header.Get("Content-Type") != "font/woff2" {
		t.Fatalf("font: headers %v", res.Header)
	}
}

func TestGatewayKeepsEverythingElseUncached(t *testing.T) {
	g := newStaticGateway(t)
	g.api = func(w http.ResponseWriter, r *http.Request) { writeJSON(w, obj{"ok": true}) }
	for path, status := range map[string]int{
		"/":                             200,
		"/index.html":                   301, // the file server redirects it to "/"
		"/favicon.svg":                  200,
		"/web-third-party-licenses.txt": 200,
		// Not content-hashed, although it sits in /assets/.
		"/assets/logo.svg":          200,
		"/assets/runtime-config.js": 200,
		"/assets/":                  200,
		// A hashed name that is gone, for example after an update.
		"/assets/index-AAAAAAAA.js":     404,
		"/assets/index-BqX_3kd-.js/":    0,
		"/assets/sub/index-BqX_3kd-.js": 404,
		"/missing":                      404,
		"/api/state":                    200,
		"/api/assets/index-BqX_3kd-.js": 200,
		"/auth/session":                 0,
	} {
		res := g.get(path, map[string]string{"Accept-Encoding": "gzip"})
		if status != 0 && res.StatusCode != status {
			t.Errorf("%s: status %d, want %d", path, res.StatusCode, status)
		}
		if got := res.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s (%d): Cache-Control %q, want no-store", path, res.StatusCode, got)
		}
		if got := res.Header.Get("Content-Encoding"); got != "" {
			t.Errorf("%s: Content-Encoding %q", path, got)
		}
		assertSecurityHeaders(t, path, res)
	}
	// The page itself must name its bundle afresh on every visit.
	if page := body(t, g.get("/", nil)); string(page) != staticTestFiles["index.html"] {
		t.Fatalf("index page: %q", page)
	}
}

func TestGatewayCompressesEachAssetOnce(t *testing.T) {
	dist := t.TempDir()
	name := filepath.Join(dist, "assets", "index-BqX_3kd-.js")
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	first := strings.Repeat("export const version = 1;\n", 2000)
	if err := os.WriteFile(name, []byte(first), 0o644); err != nil {
		t.Fatal(err)
	}
	assets := newStaticAssets(dist)
	// fetch reports problems as a value: it also runs off the test goroutine.
	fetch := func() string {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/assets/index-BqX_3kd-.js", nil)
		r.Header.Set("Accept-Encoding", "gzip")
		assets.ServeHTTP(w, r)
		if w.Code != 200 || w.Header().Get("Content-Encoding") != "gzip" {
			return "status " + strconv.Itoa(w.Code) + ", encoding " + w.Header().Get("Content-Encoding")
		}
		reader, err := gzip.NewReader(w.Body)
		if err != nil {
			return err.Error()
		}
		plain, err := io.ReadAll(reader)
		if err != nil {
			return err.Error()
		}
		return string(plain)
	}
	done := make(chan string, 16)
	for range cap(done) {
		go func() { done <- fetch() }()
	}
	for range cap(done) {
		if got := <-done; got != first {
			t.Fatalf("a concurrent request received %.60q", got)
		}
	}
	if got := assets.compressions.Load(); got != 1 {
		t.Fatalf("the asset was compressed %d times", got)
	}
	// A rebuilt file under the same name is never served from the old copy.
	second := strings.Repeat("export const version = 2; // rebuilt\n", 2000)
	if err := os.WriteFile(name, []byte(second), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(name, later, later); err != nil {
		t.Fatal(err)
	}
	if got := fetch(); got != second {
		t.Fatal("a rebuilt asset was served from the stale compressed copy")
	}
	if got := assets.compressions.Load(); got != 2 {
		t.Fatalf("after a rebuild the asset was compressed %d times in total", got)
	}
}

func TestGatewayCompressesIndependentChunksWithReusedWriters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chunk")
	data := bytes.Repeat([]byte("component-A\n"), 12000)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	assets := newStaticAssets(dir)
	// Never publish a compressed prefix if a file changes while it is
	// being read. Neither early return may strand a writer.
	for i, src := range [][]byte{data[:len(data)-1], append(bytes.Clone(data), '!')} {
		if encoded := assets.compressed("partial"+strconv.Itoa(i), info, bytes.NewReader(src)); encoded != nil {
			t.Fatal("cached partial content")
		}
	}
	const chunks = 24
	complete := make(chan bool, chunks)
	for i := range chunks {
		go func() {
			raw := bytes.Clone(data)
			raw[len(raw)-1] = byte(i)
			name := "file" + strconv.Itoa(i)
			encoded := assets.compressed(name, info, bytes.NewReader(raw))
			zr, err := gzip.NewReader(bytes.NewReader(encoded))
			if err != nil {
				complete <- false
				return
			}
			body, err := io.ReadAll(zr)
			complete <- err == nil && zr.Close() == nil && bytes.Equal(body, raw)
		}()
	}
	for range chunks {
		if !<-complete {
			t.Error("compressed data mixed across files")
		}
	}
	if len(assets.writers) != 2 || assets.compressions.Load() != chunks+2 {
		t.Fatal("unexpected compressor lifetime")
	}
	for i := range chunks {
		data[len(data)-1] = byte(i)
		encoded := assets.compressed("file"+strconv.Itoa(i), info, strings.NewReader(""))
		if got := gunzip(t, encoded); got != string(data) {
			t.Fatal("compressed cache changed during reuse")
		}
	}
}

func TestGatewayStreamsEventsAndUpgradesWithoutAWrapper(t *testing.T) {
	g := newStaticGateway(t)
	release := make(chan struct{})
	defer close(release)
	g.api = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "event: ready\ndata: 1\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		// A WebSocket handler takes the connection over.
		conn, buffer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		buffer.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\nraw-frame")
		buffer.Flush()
	}

	// The response writer the API handler receives is the server's own.
	var reached http.ResponseWriter
	inner := g.api
	g.api = func(w http.ResponseWriter, r *http.Request) { reached = w }
	recorder := httptest.NewRecorder()
	g.handler.ServeHTTP(recorder, g.request("GET", "/api/events", map[string]string{"Accept-Encoding": "gzip, zstd"}))
	if reached != http.ResponseWriter(recorder) {
		t.Fatalf("the API handler received a wrapped response writer %T", reached)
	}
	g.api = inner

	server := httptest.NewServer(g.handler)
	defer server.Close()
	call := func(path string, header map[string]string) *http.Response {
		t.Helper()
		request, err := http.NewRequest("GET", server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = staticTestHost
		for key, value := range header {
			request.Header.Set(key, value)
		}
		transport := &http.Transport{DisableCompression: true}
		t.Cleanup(transport.CloseIdleConnections)
		response, err := (&http.Client{Transport: transport, Timeout: 10 * time.Second}).Do(request)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}

	events := call("/api/events", map[string]string{"Accept-Encoding": "gzip, zstd", "Accept": "text/event-stream"})
	defer events.Body.Close()
	if events.Header.Get("Content-Encoding") != "" || events.Header.Get("Cache-Control") != "no-store" || events.Header.Get("Content-Length") != "" {
		t.Fatalf("event stream headers: %v", events.Header)
	}
	// The first event arrives while the handler is still running.
	line, err := bufio.NewReader(events.Body).ReadString('\n')
	if err != nil || line != "event: ready\n" {
		t.Fatalf("first event line %q, %v", line, err)
	}

	upgrade := call("/api/workspaces/w/terminals/t/ws", map[string]string{
		"Connection": "Upgrade", "Upgrade": "websocket", "Origin": "https://" + staticTestHost, "Accept-Encoding": "gzip, zstd",
	})
	defer upgrade.Body.Close()
	if upgrade.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade status %d", upgrade.StatusCode)
	}
}

// The service worker must be served as JavaScript from the root (its scope)
// and never cached, the manifest with its own type whatever the host's MIME
// table says, and a missing worker as a plain 404, which is what a browser
// sees after a rollback to a release without one.
func TestGatewayServesTheServiceWorkerAndManifestAtTheRoot(t *testing.T) {
	g := newStaticGateway(t)
	for path, want := range map[string]string{
		"/sw.js":                "text/javascript; charset=utf-8",
		"/manifest.webmanifest": "application/manifest+json",
		"/icon-192.png":         "image/png",
	} {
		res := g.get(path, map[string]string{"Accept-Encoding": "gzip"})
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != want {
			t.Errorf("%s: %d %q, want %q", path, res.StatusCode, res.Header.Get("Content-Type"), want)
		}
		if res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Content-Encoding") != "" {
			t.Errorf("%s: cached or compressed: %v", path, res.Header)
		}
		if got := string(body(t, res)); got != staticTestFiles[path[1:]] {
			t.Errorf("%s: body %q", path, got)
		}
		assertSecurityHeaders(t, path, res)
	}
	os.Remove(filepath.Join(g.dist, "sw.js"))
	res := g.get("/sw.js", nil)
	if res.StatusCode != 404 || strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") {
		t.Fatalf("missing worker: %d %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
}
