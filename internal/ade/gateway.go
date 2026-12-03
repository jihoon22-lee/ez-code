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
	"sync"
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
	mu       sync.Mutex
	cookie   string
	identify func(context.Context, string) string
}

func equal(a, b string) bool { return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
func (g *gate) handler(next http.Handler, tailnet bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		host := r.Host
		origin := "http://" + host
		if tailnet {
			origin = "https://" + net.JoinHostPort(g.cfg.DNS, strconv.Itoa(g.cfg.Public))
			if origin != "https://"+host || !equal(g.identify(r.Context(), r.RemoteAddr), g.cfg.Owner) {
				http.Error(w, "접근 권한이 없습니다.", 403)
				return
			}
		} else if host != fmt.Sprintf("127.0.0.1:%d", g.cfg.Local) && host != fmt.Sprintf("localhost:%d", g.cfg.Local) {
			http.Error(w, "허용되지 않은 호스트입니다.", 403)
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("Origin") != origin {
			http.Error(w, "요청 출처를 확인하세요.", 403)
			return
		}
		if !tailnet && r.URL.Path == "/auth/pair" && r.Method == "POST" {
			var in struct{ Code string }
			if !input(w, r, &in) {
				return
			}
			g.mu.Lock()
			defer g.mu.Unlock()
			path := filepath.Join(Root(), "pair-code")
			b, err := os.ReadFile(path)
			if err != nil || !equal(strings.TrimSpace(in.Code), strings.TrimSpace(string(b))) {
				http.Error(w, "코드를 확인하세요.", 401)
				return
			}
			if os.Remove(path) != nil {
				http.Error(w, "다시 시도하세요.", 409)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "ez_session", Value: g.cookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 30 * 86400})
			w.WriteHeader(204)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && !tailnet {
			cookie, err := r.Cookie("ez_session")
			if err != nil || !equal(cookie.Value, g.cookie) {
				http.Error(w, "로그인이 필요합니다.", 401)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
func daemonTransport() *http.Transport {
	return &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket())
	}}
}

const ipcVersion = 1

var daemonFeatures = []string{"session", "sse", "a2ui-1.0", "project-workspaces", "provider-lifecycle", "execution-history", "attention-replies", "project-management", "session-navigation", "workspace-tools", "terminals", "generated-surfaces", "workflows", "parallel-review", "release-admission", "prompt-receipts", "text-delta-v1"}

type IPCReleaseContract struct {
	Version  int      `json:"version"`
	Provides []string `json:"provides"`
	Requires []string `json:"requires"`
}

func ReleaseContract() IPCReleaseContract {
	return IPCReleaseContract{ipcVersion, slices.Clone(daemonFeatures), slices.Clone(gatewayFeatures)}
}

var gatewayFeatures = []string{"sse", "a2ui-1.0", "project-workspaces", "provider-lifecycle", "execution-history", "attention-replies", "project-management", "session-navigation", "workspace-tools", "terminals", "generated-surfaces", "workflows", "parallel-review", "prompt-receipts"}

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
	tr := daemonTransport()
	defer tr.CloseIdleConnections()
	return checkIPC(ctx, tr)
}
func Gateway(ctx context.Context, dist string) error {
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
	sessionFile := filepath.Join(Root(), "gateway-cookie")
	cookie, err := os.ReadFile(sessionFile)
	if os.IsNotExist(err) {
		cookie = []byte(token())
		err = os.WriteFile(sessionFile, cookie, 0600)
	}
	if err != nil {
		return err
	}
	ts := new(local.Client)
	g := gate{cfg: cfg, cookie: string(cookie), identify: peerLogin(ts)}
	target, _ := url.Parse("http://daemon")
	proxy := &httputil.ReverseProxy{Transport: tr, FlushInterval: -1, Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(target)
		p.Out.Header.Del("Authorization")
		p.Out.Header.Del("Cookie")
		p.Out.Header.Del("Tailscale-User-Login")
	}}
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
	a := http.Server{Handler: g.handler(mux, false), ReadHeaderTimeout: 5 * time.Second}
	z := http.Server{Handler: g.handler(mux, true), ReadHeaderTimeout: 5 * time.Second}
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
