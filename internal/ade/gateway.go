package ade

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"tailscale.com/client/local"
	"time"
)

type Access struct {
	Local      int
	Public     int
	DNS, Owner string
}
type gate struct {
	cfg      Access
	browsers *browserSessions
	identify func(context.Context, string) string
}

func equal(a, b string) bool { return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
func (g *gate) handler(next http.Handler, tailnet bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		host := r.Host
		origin := "http://" + host
		if tailnet {
			expectedHost := net.JoinHostPort(g.cfg.DNS, strconv.Itoa(g.cfg.Public))
			if g.cfg.Public == 443 {
				origin = "https://" + g.cfg.DNS
				if host != g.cfg.DNS && host != expectedHost {
					http.Error(w, "접근 권한이 없습니다.", 403)
					return
				}
			} else {
				origin = "https://" + expectedHost
				if host != expectedHost {
					http.Error(w, "접근 권한이 없습니다.", 403)
					return
				}
			}
			if !equal(g.identify(r.Context(), r.RemoteAddr), g.cfg.Owner) {
				http.Error(w, "접근 권한이 없습니다.", 403)
				return
			}
		} else if host != fmt.Sprintf("127.0.0.1:%d", g.cfg.Local) && host != fmt.Sprintf("localhost:%d", g.cfg.Local) {
			http.Error(w, "허용되지 않은 호스트입니다.", 403)
			return
		}
		isWS := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
		if (r.Method != "GET" && r.Method != "HEAD" || isWS) && r.Header.Get("Origin") != origin {
			http.Error(w, "요청 출처를 확인하세요.", 403)
			return
		}
		if !tailnet && r.URL.Path == "/auth/pair" && r.Method == "POST" {
			g.browsers.pair(w, r)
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
			g.browsers.handle(w, r, current)
			return
		}
		next.ServeHTTP(w, r)
	})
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

// Keep legacy compatibility capability tokens in daemonFeatures so rolling upgrades
// from v0.4.x / v0.5.x gateways succeed before gateway v0.6.0 activates.
var daemonFeatures = []string{"session", "sse", "a2ui-1.0", "project-workspaces", "provider-lifecycle", "execution-history", "attention-replies", "project-management", "session-navigation", "workspace-tools", "terminals", "conversation-parts-v1", "generated-surfaces", "workflows", "parallel-review", "release-admission", "prompt-receipts", "text-delta-v1", "prompt-queue", "timeline-parts", "surface-panels", "git-index", "session-management", "provider-capabilities-v2", "native-composer-v2", "workspace-search", "collaboration-insight", "v040-ide-tools", "v050-enterprise", "v060-paseo", "read-only-git-review", "prompt-receipt-fence", "sse-heartbeat-event", "extension-management", "usage-ledger", "terminal-cwd", "conversation-export"}

type IPCReleaseContract struct {
	Version  int      `json:"version"`
	Provides []string `json:"provides"`
	Requires []string `json:"requires"`
}

func ReleaseContract() IPCReleaseContract {
	return IPCReleaseContract{ipcVersion, slices.Clone(daemonFeatures), slices.Clone(gatewayFeatures)}
}

var gatewayFeatures = []string{"sse", "project-workspaces", "provider-lifecycle", "execution-history", "attention-replies", "project-management", "session-navigation", "workspace-tools", "terminals", "conversation-parts-v1", "generated-surfaces", "prompt-receipts", "text-delta-v1", "prompt-queue", "timeline-parts", "surface-panels", "git-index", "session-management", "provider-capabilities-v2", "native-composer-v2", "workspace-search", "v040-ide-tools", "v050-enterprise", "v060-paseo", "read-only-git-review", "extension-management"}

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
				return fmt.Errorf("Daemon에 %s 기능이 없습니다. 활성 작업 종료 후 업데이트하세요.", feature)
			}
		}
		return nil
	}
	return errors.New("호환되지 않는 Daemon입니다. 활성 작업 종료 후 Daemon을 업데이트하세요.")
}
func CheckIPC(ctx context.Context) error {
	if _, err := instanceRoot(); err != nil {
		return err
	}
	tr := daemonTransport()
	defer tr.CloseIdleConnections()
	return checkIPC(ctx, tr)
}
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
	proxy := &httputil.ReverseProxy{
		Transport:     tr,
		FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			p.Out.Header.Del("Authorization")
			p.Out.Header.Del("Cookie")
			p.Out.Header.Del("Tailscale-User-Login")
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return
			}
			http.Error(w, "Daemon에 연결할 수 없습니다. 잠시 후 다시 시도하세요.", http.StatusBadGateway)
		},
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", proxy)
	mux.Handle("/", http.FileServer(http.Dir(dist)))
	loopback, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", cfg.Local))
	if err != nil {
		return err
	}
	defer loopback.Close()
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
	ts := new(local.Client)
	g := gate{cfg: cfg, browsers: browsers, identify: peerLogin(ts)}
	a := http.Server{Handler: g.handler(mux, false), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 120 * time.Second}
	z := http.Server{Handler: g.handler(mux, true), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 120 * time.Second}
	defer a.Close()
	defer z.Close()
	fail := make(chan error, 1+len(listeners))
	go func() { fail <- a.Serve(loopback) }()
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
