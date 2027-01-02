package ade

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"tailscale.com/client/local"
	"tailscale.com/net/tsaddr"
	"time"
)

type Access struct {
	Local      int
	Public     int
	DNS, Owner string
	// Corporate / reverse-proxy / direct TLS access (optional).
	ExternalURL    string `json:"externalURL,omitempty"`
	TrustProxy     bool   `json:"trustProxy,omitempty"`
	Listen         string `json:"listen,omitempty"`
	TLSCertFile    string `json:"tlsCertFile,omitempty"`
	TLSKeyFile     string `json:"tlsKeyFile,omitempty"`
	CookieSameSite string `json:"cookieSameSite,omitempty"`
}
type gate struct {
	cfg            Access
	externalHost   string
	externalOrigin string
	browsers       *browserSessions
	identify       func(context.Context, string) string
	// own holds the addresses the tailnet listeners are bound to: this
	// host's own tailnet addresses (see fromThisHost).
	own map[netip.Addr]bool
}

// fromThisHost reports whether a request on the tailnet listener was made on
// this host. Such a connection arrives from the host's own tailnet address
// (the kernel routes it over loopback with that address as its source), and
// tailscaled names the node's owner for it whichever OS user opened it. The
// loopback listener, which asks for a paired browser, is the way in on this
// host.
func (g *gate) fromThisHost(r *http.Request) bool {
	remote, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	from := remote.Addr().Unmap()
	if g.own[from] {
		return true
	}
	// The listeners are bound to tailnet addresses only, so a tailnet
	// address that is also where the connection was accepted is this host's.
	local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok || !tsaddr.IsTailscaleIP(from) {
		return false
	}
	at, err := netip.ParseAddrPort(local.String())
	return err == nil && at.Addr().Unmap() == from
}

func equal(a, b string) bool { return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// handler is the Gateway's request chain: failFast outermost, so a panic in
// the access checks or the proxy ends the Gateway too (see failFast).
func (g *gate) handler(next http.Handler, tailnet bool) http.Handler {
	return failFast(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; media-src 'self' blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		host := r.Host
		origin := "http://" + host
		if tailnet {
			expectedHost := net.JoinHostPort(g.cfg.DNS, strconv.Itoa(g.cfg.Public))
			if g.cfg.Public == 443 {
				origin = "https://" + g.cfg.DNS
				if host != g.cfg.DNS && host != expectedHost {
					http.Error(w, "접근 권한이 없습니다.", http.StatusForbidden)
					return
				}
			} else {
				origin = "https://" + expectedHost
				if host != expectedHost {
					http.Error(w, "접근 권한이 없습니다.", http.StatusForbidden)
					return
				}
			}
			if g.fromThisHost(r) {
				http.Error(w, fmt.Sprintf("이 호스트에서는 http://localhost:%d 로 접속하세요.", g.cfg.Local), http.StatusForbidden)
				return
			}
			if !equal(g.identify(r.Context(), r.RemoteAddr), g.cfg.Owner) {
				http.Error(w, "접근 권한이 없습니다.", http.StatusForbidden)
				return
			}
		} else if g.externalHost != "" && strings.EqualFold(host, g.externalHost) {
			origin = g.externalOrigin
		} else if host != fmt.Sprintf("127.0.0.1:%d", g.cfg.Local) && host != fmt.Sprintf("localhost:%d", g.cfg.Local) {
			http.Error(w, "허용되지 않은 호스트입니다.", http.StatusForbidden)
			return
		}
		isWS := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
		if a2aPath(r.URL.Path) && !isWS {
			// A2A clients are servers and send no Origin; a page in a browser
			// always does, so another site stays blocked. The bearer token,
			// checked by the Daemon, is the credential: no pairing cookie.
			if sources := r.Header.Values("Origin"); len(sources) > 1 || len(sources) == 1 && sources[0] != origin {
				http.Error(w, "요청 출처를 확인하세요.", http.StatusForbidden)
				return
			}
		} else if strings.HasPrefix(r.URL.Path, benchPrefix) && !isWS && r.Method == "GET" {
			if sources := r.Header.Values("Origin"); len(sources) > 1 || len(sources) == 1 && sources[0] != origin {
				http.Error(w, "요청 출처를 확인하세요.", http.StatusForbidden)
				return
			}
		} else if (r.Method != "GET" && r.Method != "HEAD" || isWS) && r.Header.Get("Origin") != origin {
			http.Error(w, "요청 출처를 확인하세요.", http.StatusForbidden)
			return
		}
		if !tailnet && r.URL.Path == "/auth/pair" && r.Method == "POST" {
			g.browsers.pair(w, r)
			return
		}
		if !tailnet && r.URL.Path == "/auth/open" && r.Method == "GET" {
			g.browsers.redeemOpenToken(w, r)
			return
		}
		var current string
		if !tailnet && (strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/auth/")) {
			id, scoped, done, ok := g.browsers.authorize(w, r)
			if !ok {
				return
			}
			defer done()
			current, r = id, scoped
		}
		if strings.HasPrefix(r.URL.Path, "/auth/") {
			g.browsers.handle(w, r, current, g.cfg)
			return
		}
		next.ServeHTTP(w, r)
	}))
}
func daemonTransport() *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket())
		},
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 64,
		IdleConnTimeout:     90 * time.Second,
	}
}

const ipcVersion = 1

// An update replaces the Daemon first, so for a moment the Gateway of the
// release being left talks to this Daemon: every token such a Gateway requires
// stays here although nothing reads it any more (v040-ide-tools and the like).
// Direct updates from v0.7.1 are no longer supported (it goes through v0.9.0);
// the names stay for the Gateways of the releases an update is still supported
// from. "workflows" and "parallel-review" named features that are gone and
// were required only by Gateways up to v0.4.1, so they are no longer announced.
var daemonFeatures = []string{"session", "sse", "a2ui-1.0", "project-workspaces", "provider-lifecycle", "execution-history", "attention-replies", "project-management", "session-navigation", "workspace-tools", "terminals", "conversation-parts-v1", "generated-surfaces", "release-admission", "prompt-receipts", "text-delta-v1", "prompt-queue", "timeline-parts", "surface-panels", "git-index", "session-management", "provider-capabilities-v2", "native-composer-v2", "workspace-search", "collaboration-insight", "v040-ide-tools", "v050-enterprise", "v060-paseo", "read-only-git-review", "prompt-receipt-fence", "sse-heartbeat-event", "extension-management", "usage-ledger", "terminal-cwd", "conversation-export", "health-v1", "provider-autorestart", "diagnostics-v1", "telemetry-otlp-v1", "push-v1", "session-compact-v1", "session-background-v1", "session-activity-v1", "schedule-v1", "telemetry-otlp-v2", "a2a-v1", "session-context-usage-v1", "store-status-v1", "error-codes-v1", "shared-state-v1", "project-trust-v1", "native-event-counts-v1", "liveness-v1", "schedule-attention-v1", "prompt-receipt-unresolved-v1", "terminal-history-v1", "shared-state-v2", "project-trust-carry-v1", "project-scope-v1", "project-scope-v2", "github-hosts-v1", "scoped-surfaces-v1", "usage-performance-v1", "multi-provider-v1", "session-tree-v1", "provider-ux-v101", "provider-multimodal-v101", "provider-paths-v1", "session-storage-v1", "agent-history-v1", "agent-dispatch-v1", "opencode-media-v2", "session-store-requests-v1", "a2ui-rich-v2", "provider-catalog-v1", "usage-provider-model-v1", "session-progress-v1", "prompt-queue-events-v1", "tasks-v1", "flow-v1", "agents-v1", "work-requests-v1", "work-overview-v1", "provider-compatibility-v1", "search-v2", "snippets-v1", "detached-pty-v1", "update-drain-v1", "git-advanced-v1", "git-safety-v1", "transfer-batch-v1", "permission-scopes-v1", "registration-controls-v1", "workspace-editor-v2", "settings-concurrency-v1", "draft-references-v1", "session-creation-v1", "mcp-removal-preview-v1", "ui-guide-state-v1", "reference-preview-v1", "onboarding-v1", "updater-v1", "update-mode-v1", "budget-v1", "budget-details-v1", "i18n-codes-v1", "project-access-v1", "project-auto-v1", "check-failure-v1", "session-worktree-v1", "usage-session-v1", "saved-answers-v1", "registration-trust-v1", "project-removal-v1", "git-hooks-v1", "typed-commands-v1"}

type IPCReleaseContract struct {
	Version  int      `json:"version"`
	Provides []string `json:"provides"`
	Requires []string `json:"requires"`
}

func ReleaseContract() IPCReleaseContract {
	return IPCReleaseContract{ipcVersion, slices.Clone(daemonFeatures), slices.Clone(gatewayFeatures)}
}

var gatewayFeatures = []string{"sse", "project-workspaces", "provider-lifecycle", "execution-history", "attention-replies", "project-management", "session-navigation", "workspace-tools", "terminals", "conversation-parts-v1", "generated-surfaces", "prompt-receipts", "text-delta-v1", "prompt-queue", "timeline-parts", "surface-panels", "git-index", "session-management", "provider-capabilities-v2", "native-composer-v2", "workspace-search", "v040-ide-tools", "v050-enterprise", "v060-paseo", "read-only-git-review", "extension-management", "terminal-cwd", "conversation-export", "diagnostics-v1", "telemetry-otlp-v1", "telemetry-otlp-v2", "push-v1", "session-compact-v1", "session-background-v1", "schedule-v1", "session-progress-v1", "prompt-queue-events-v1", "tasks-v1", "flow-v1", "agents-v1", "work-requests-v1", "work-overview-v1", "provider-compatibility-v1", "search-v2", "snippets-v1", "git-advanced-v1", "git-safety-v1", "transfer-batch-v1", "permission-scopes-v1", "registration-controls-v1", "workspace-editor-v2", "settings-concurrency-v1", "draft-references-v1", "session-creation-v1", "mcp-removal-preview-v1", "ui-guide-state-v1", "reference-preview-v1", "onboarding-v1", "updater-v1", "update-mode-v1", "budget-v1", "budget-details-v1", "project-access-v1", "project-auto-v1", "check-failure-v1", "session-worktree-v1", "usage-session-v1", "saved-answers-v1", "registration-trust-v1", "project-removal-v1", "git-hooks-v1", "typed-commands-v1"}

// hashedAsset matches the files Vite emits into /assets/: a name, a dash, an
// 8-character base64url content hash (which may itself hold "-" and "_") and
// an extension. A new build gives changed content a new name, so such a file
// can be cached for good; nothing else can.
var hashedAsset = regexp.MustCompile(`^/assets/[^/]+-[A-Za-z0-9_-]{8}\.[A-Za-z0-9]+$`)

// assetTypes fixes the Content-Type of built assets by extension, so it does
// not depend on the host's MIME table and is known before a compressed body,
// which cannot be sniffed, is written.
var assetTypes = map[string]string{
	".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8", ".svg": "image/svg+xml", ".json": "application/json",
	".map": "application/json", ".wasm": "application/wasm", ".txt": "text/plain; charset=utf-8",
	".woff2": "font/woff2", ".woff": "font/woff", ".ttf": "font/ttf",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif",
	".webmanifest": "application/manifest+json",
}

// Fonts and raster images are already compressed.
var compressibleAssetTypes = map[string]bool{".js": true, ".mjs": true, ".css": true, ".svg": true, ".json": true, ".map": true, ".wasm": true, ".txt": true}

const (
	immutableAsset  = "public, max-age=31536000, immutable"
	maxEncodedAsset = 16 << 20
)

type encodedAsset struct {
	once     sync.Once
	size     int64
	modified time.Time
	data     []byte // nil when the file could not be read or does not shrink
}

// staticAssets serves the built web client. Content-hashed files under
// /assets/ are immutable and can have zstd and gzip representations; every
// other path, the index page included, keeps the Gateway's no-store.
//
// It is mounted only for static paths. /api/ goes straight to the reverse
// proxy, so event streams and WebSocket upgrades never meet a wrapper.
type staticAssets struct {
	dist         http.Dir
	files        http.Handler
	mu           sync.Mutex
	manifest     map[string]packedAsset
	cache        map[string]*encodedAsset
	writers      chan *gzip.Writer
	compressions atomic.Int64
}

func newStaticAssets(dist string) *staticAssets {
	// A cold browser requests many distinct chunks at once. Share a
	// bounded number of compressors across files, independent of the
	// per-asset once and without blocking cache hits or the API proxy.
	root := http.Dir(dist)
	h := &staticAssets{
		dist: root, files: http.FileServer(root), manifest: assetManifest(root),
		cache: map[string]*encodedAsset{}, writers: make(chan *gzip.Writer, 2),
	}
	for range cap(h.writers) {
		writer, err := gzip.NewWriterLevel(io.Discard, gzip.BestCompression)
		if err != nil {
			panic(err)
		} // constant compression level
		h.writers <- writer
	}
	return h
}

// noStoreErrors keeps Cache-Control on the file server's error responses,
// which net/http strips together with the validators.
type noStoreErrors struct{ http.ResponseWriter }

func (w noStoreErrors) WriteHeader(status int) {
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w noStoreErrors) ReadFrom(r io.Reader) (int64, error) { return io.Copy(w.ResponseWriter, r) }

func (w noStoreErrors) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// compressed returns the gzip form of a file, compressing it at most once for
// a given size and modification time.
func (h *staticAssets) compressed(name string, info os.FileInfo, file io.Reader) []byte {
	if info.Size() > maxEncodedAsset {
		return nil
	}
	return h.cached("gzip:"+name, info, func() []byte {
		meta := h.manifest[name]
		if meta.Gzip != "" {
			if data := h.prebuilt(file, info, meta.Source, meta.Gzip); data != nil {
				return data
			}
		}
		h.compressions.Add(1)
		writer := <-h.writers
		defer func() {
			writer.Reset(io.Discard)
			h.writers <- writer
		}()
		var packed bytes.Buffer
		writer.Reset(&packed)
		// Do not retain the uncompressed bundle in memory. A short read
		// or a file that grew after Stat must not populate the cache.
		n, err := io.Copy(writer, io.LimitReader(file, info.Size()+1))
		if closeErr := writer.Close(); err == nil && closeErr == nil && n == info.Size() && int64(packed.Len()) < n {
			return packed.Bytes()
		}
		return nil
	})
}

func (h *staticAssets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Compression metadata and variants are internal to content negotiation.
	if clean := path.Clean("/" + r.URL.Path); clean == "/.encoded" || strings.HasPrefix(clean, "/.encoded/") {
		http.NotFound(w, r)
		return
	}
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) || !hashedAsset.MatchString(r.URL.Path) {
		// The service worker, the manifest and the icons sit at the root
		// unhashed; their types must not depend on the host's MIME table.
		if contentType := assetTypes[strings.ToLower(path.Ext(r.URL.Path))]; contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		h.files.ServeHTTP(noStoreErrors{w}, r)
		return
	}
	file, err := h.dist.Open(r.URL.Path)
	if err != nil {
		// A hashed name that is gone must not be remembered as missing.
		h.files.ServeHTTP(noStoreErrors{w}, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		h.files.ServeHTTP(noStoreErrors{w}, r)
		return
	}
	extension := strings.ToLower(path.Ext(r.URL.Path))
	header := w.Header()
	header.Set("Cache-Control", immutableAsset)
	header.Add("Vary", "Accept-Encoding")
	if contentType := assetTypes[extension]; contentType != "" {
		header.Set("Content-Type", contentType)
	}
	// A byte range addresses the file itself, so it is served uncompressed.
	pref := assetPreferences(r)
	if compressibleAssetTypes[extension] && r.Header.Get("Range") == "" {
		if encoding, data := h.representation(r.URL.Path, info, file, pref); data != nil {
			header.Set("Content-Encoding", encoding)
			header.Set("Content-Length", strconv.Itoa(len(data)))
			header.Set("Last-Modified", info.ModTime().UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(data)
			}
			return
		}
	}
	if pref.identity == 0 {
		header.Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotAcceptable)
		return
	}
	// ServeContent seeks before it reads, so a file the compressor consumed
	// is served from its start, and it answers Range requests itself.
	http.ServeContent(noStoreErrors{w}, r, info.Name(), info.ModTime(), file)
}

// a2aPath reports whether a path is a clean path under /a2a/, the way the
// mux would route it unchanged. Anything else (a dot segment, a double
// slash) goes through the ordinary checks and is redirected by the mux.
func a2aPath(p string) bool {
	if !strings.HasPrefix(p, "/a2a/") {
		return false
	}
	clean := path.Clean(p)
	if strings.HasSuffix(p, "/") && clean != "/" {
		clean += "/"
	}
	return clean == p
}

// gatewayMux routes the Gateway: /api/ and /a2a/ to the Daemon, everything
// else to the built web client.
func gatewayMux(api, agents http.Handler, dist string) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/api/", api)
	if agents != nil {
		mux.Handle("/a2a/", agents)
	}
	mux.Handle("/", newStaticAssets(dist))
	return mux
}

// daemonProxies forwards the browser API and the A2A endpoint to the Daemon.
// The browser API never carries the Gateway's credentials or the Tailscale
// identity on; the A2A route keeps Authorization, its bearer token, and only
// it, and tells the Daemon the scheme and the Host the client used (already
// checked by the gate) so the Agent Card can name its own address.
func daemonProxies(tr http.RoundTripper, target *url.URL) (api, agents *httputil.ReverseProxy) {
	failed := func(w http.ResponseWriter, r *http.Request, err error) {
		if r.Context().Err() != nil {
			return
		}
		noteDaemonUnreachable(r)
		if strings.HasPrefix(r.URL.Path, "/a2a/") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, `{"error":"daemon unreachable"}`+"\n")
			return
		}
		http.Error(w, "Daemon에 연결할 수 없습니다. 잠시 후 다시 시도하세요.", http.StatusBadGateway)
	}
	api = &httputil.ReverseProxy{
		Transport:     tr,
		FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			p.Out.Header.Del("Authorization")
			p.Out.Header.Del("Cookie")
			p.Out.Header.Del("Tailscale-User-Login")
		},
		ErrorHandler: failed,
	}
	agents = &httputil.ReverseProxy{
		Transport: tr,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			p.Out.Header.Del("Cookie")
			p.Out.Header.Del("Tailscale-User-Login")
			// Rewrite has removed what the client sent under these names.
			p.SetXForwarded()
		},
		ErrorHandler: failed,
	}
	return api, agents
}

func checkIPC(ctx context.Context, tr *http.Transport) error {
	client := http.Client{Transport: tr, Timeout: 8 * time.Second}
	request, err := http.NewRequestWithContext(ctx, "GET", "http://daemon/ipc", nil)
	if err != nil {
		return err
	}
	res, err := client.Do(request)
	if err != nil {
		return err
	}
	var hello struct {
		Version  int
		Features []string
	}
	err = json.NewDecoder(res.Body).Decode(&hello)
	res.Body.Close()
	if err == nil && res.StatusCode == http.StatusOK && hello.Version == ipcVersion {
		for _, feature := range gatewayFeatures {
			if !slices.Contains(hello.Features, feature) {
				return fmt.Errorf("Daemon에 %s 기능이 없습니다. 실행 중인 세션이 끝난 뒤 업데이트하세요.", feature)
			}
		}
		return nil
	}
	return errors.New("호환되지 않는 Daemon입니다. 실행 중인 세션이 끝난 뒤 Daemon을 업데이트하세요.")
}
func CheckIPC(ctx context.Context) error {
	if _, err := instanceRoot(); err != nil {
		return err
	}
	tr := daemonTransport()
	defer tr.CloseIdleConnections()
	return checkIPC(ctx, tr)
}

// daemonUnreachable limits the Gateway's "Daemon unreachable" events to one
// every 10 s: while the Daemon restarts, every open screen retries at once.
// The time is compared on the monotonic clock, which a clock change does
// not move.
var daemonUnreachable struct {
	sync.Mutex
	last time.Time
}

// gatewayMethods are the methods named in the event; another method a page
// sent is written as OTHER, since its name is the page's text.
var gatewayMethods = map[string]bool{"GET": true, "HEAD": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "OPTIONS": true}

func noteDaemonUnreachable(r *http.Request) {
	now := time.Now()
	daemonUnreachable.Lock()
	if !daemonUnreachable.last.IsZero() && now.Sub(daemonUnreachable.last) < 10*time.Second {
		daemonUnreachable.Unlock()
		return
	}
	daemonUnreachable.last = now
	daemonUnreachable.Unlock()
	// The first segment after /api only: later ones are IDs. Under /a2a
	// every segment is a Project ID or the card's fixed name.
	area := "/api"
	if strings.HasPrefix(r.URL.Path, "/a2a/") {
		area = "/a2a"
	} else if rest, ok := strings.CutPrefix(r.URL.Path, "/api/"); ok {
		if word, _, _ := strings.Cut(rest, "/"); nativeRouteWords[word] || gatewayAreas[word] {
			area += "/" + word
		}
	}
	method := r.Method
	if !gatewayMethods[method] {
		method = "OTHER"
	}
	logEvent(diagEvent{At: now.UnixMilli(), Level: "warn", Code: "gateway.daemon", Status: http.StatusBadGateway,
		Message: "Daemon에 연결하지 못했습니다 (" + method + " " + area + ")."})
}

// gatewayAreas are the first words of the Daemon's browser API.
var gatewayAreas = map[string]bool{"state": true, "events": true, "projects": true, "workspaces": true, "sessions": true,
	"providers": true, "attention": true, "usage": true, "search": true, "diagnostics": true, "telemetry": true, "terminals": true,
	"schedules": true, "shared": true, "surfaces": true, "boundary": true, "work": true, "onboarding": true, "system": true}

func Gateway(ctx context.Context, dist string) error {
	if err := prepareInstanceRoot(); err != nil {
		return err
	}
	var cfg Access
	b, err := os.ReadFile(filepath.Join(Root(), "access.json"))
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, &cfg); err != nil {
		return err
	}
	tr := daemonTransport()
	defer tr.CloseIdleConnections()
	if err := checkIPC(ctx, tr); err != nil {
		return err
	}
	target, _ := url.Parse("http://daemon")
	proxy, agents := daemonProxies(tr, target)
	mux := gatewayMux(proxy, agents, dist)
	mux.Handle(benchPrefix, newBenchGateway(readBenchConfig(Root()), tr))
	loopback, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", cfg.Local))
	if err != nil {
		return err
	}
	defer loopback.Close()
	// After the root was checked and the Gateway owns its port, as the
	// Daemon does after taking its lock.
	go KeepRoleLogSmall(ctx, "gateway")
	if startCrashRecord() {
		logEvent(diagEvent{At: time.Now().UnixMilli(), Level: "error", Code: "gateway.crashed", Message: "이전 Gateway가 비정상 종료됐습니다. 기록: gateway-crash.log.1"})
	}
	var listeners []net.Listener
	if cfg.Public != 0 {
		listeners, err = tailnetListeners(cfg.Public)
	}
	if err != nil {
		return err
	}
	for _, l := range listeners {
		defer l.Close()
	}
	browsers, err := openBrowserSessions(Root())
	if err != nil {
		return err
	}
	defer browsers.db.Close()
	browsers.configureCookies(cfg.TrustProxy, cfg.CookieSameSite)
	extURL, extOrigin, err := parseExternalURL(cfg.ExternalURL)
	if err != nil {
		return err
	}
	var corpListener net.Listener
	if listenAddr := strings.TrimSpace(cfg.Listen); listenAddr != "" {
		hasTLS := strings.TrimSpace(cfg.TLSCertFile) != "" && strings.TrimSpace(cfg.TLSKeyFile) != ""
		if !hasTLS && !(cfg.TrustProxy && extURL != nil && extURL.Scheme == "https") {
			return errors.New("사내 리스너(listen)를 열려면 tlsCertFile/tlsKeyFile 또는 HTTPS trustProxy 설정이 필요합니다.")
		}
		corpListener, err = net.Listen("tcp", listenAddr)
		if err != nil {
			return err
		}
		defer corpListener.Close()
	}
	ts := new(local.Client)
	g := gate{cfg: cfg, browsers: browsers, identify: peerLogin(ts), own: map[netip.Addr]bool{}}
	if extURL != nil {
		g.externalHost = extURL.Host
		g.externalOrigin = extOrigin
	}
	for _, l := range listeners {
		if at, err := netip.ParseAddrPort(l.Addr().String()); err == nil {
			g.own[at.Addr().Unmap()] = true
		}
	}
	a := http.Server{Handler: g.handler(mux, false), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 120 * time.Second}
	z := http.Server{Handler: g.handler(mux, true), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 120 * time.Second}
	defer a.Close()
	defer z.Close()
	fail := make(chan error, 2+len(listeners))
	go func() { fail <- a.Serve(loopback) }()
	if corpListener != nil {
		if strings.TrimSpace(cfg.TLSCertFile) != "" && strings.TrimSpace(cfg.TLSKeyFile) != "" {
			cert, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
			if err != nil {
				return err
			}
			corpTLS := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
			go func() { fail <- a.Serve(tls.NewListener(corpListener, corpTLS)) }()
		} else {
			go func() { fail <- a.Serve(corpListener) }()
		}
	}
	started := fmt.Sprintf("Gateway가 시작됐습니다 (localhost:%d)", cfg.Local)
	if cfg.Public != 0 {
		started = fmt.Sprintf("Gateway가 시작됐습니다 (localhost:%d, tailnet:%d)", cfg.Local, cfg.Public)
	}
	if cfg.Listen != "" {
		started += fmt.Sprintf(" [listen:%s]", cfg.Listen)
	}
	logEvent(diagEvent{At: time.Now().UnixMilli(), Level: "info", Code: "gateway.started", Message: started})
	config := tailnetTLS(ts, cfg.DNS)
	for _, l := range listeners {
		go func() { fail <- z.Serve(tls.NewListener(l, config)) }()
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-fail:
		return err
	}
}
