package ade

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const browserLifetime = 30 * 24 * time.Hour
const pairLifetime = 10 * time.Minute
const openTokenLifetime = 60 * time.Second

// Every local client reaches the Gateway as 127.0.0.1, so the per-source limit
// cannot tell another OS user from the owner. A wrong guess is answered after
// the code is checked, so the limit alone would not stop guessing; burning the
// issued code after this many wrong guesses is what keeps brute force out.
const pairFailureCap = 20

// A slow request body must not hold the pairing handler. Tests shorten it.
var pairReadTimeout = 10 * time.Second

type browserSession struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Created int64  `json:"created"`
	Expires int64  `json:"expires"`
	Legacy  bool   `json:"legacy"`
}

// Only token hashes go into the Gateway's private database. The independent
// daemon can keep working while the Gateway closes every stream of a revoked
// browser. In-flight API requests share the same revocation signal.
type cachedBrowserSession struct {
	id      string
	expires int64
}

type browserSessions struct {
	db             *sql.DB
	root           string
	signer         *cookieSigner
	trustProxy     bool
	cookieSameSite http.SameSite
	mu             sync.Mutex
	live           map[string]map[*http.Request]context.CancelFunc
	cache          map[string]cachedBrowserSession
	revokeGen      uint64
	pairAttempt    map[string][]time.Time
	// Wrong guesses against the issued code, identified by its digest and
	// modification time so that a newly issued code starts from zero.
	pairCode     string
	pairFailures int
}

// Only failed attempts are recorded, so the holder of the right code is never
// answered 429 because of someone else's wrong guesses.
func (b *browserSessions) pairLimited(remoteAddr string, now time.Time) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil || host == "" {
		host = remoteAddr
	}
	cutoff := now.Add(-time.Minute)
	b.mu.Lock()
	defer b.mu.Unlock()
	recent := 0
	for _, ts := range b.pairAttempt[host] {
		if ts.After(cutoff) {
			recent++
		}
	}
	return recent >= 10
}

func (b *browserSessions) recordPairFailure(remoteAddr string, now time.Time) {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil || host == "" {
		host = remoteAddr
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pairAttempt == nil {
		b.pairAttempt = map[string][]time.Time{}
	}
	cutoff := now.Add(-time.Minute)
	prev := b.pairAttempt[host]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	// Ten recent failures are all the limit looks at, so a flood of wrong
	// guesses does not grow the record.
	if len(kept) < 10 {
		kept = append(kept, now)
	}
	b.pairAttempt[host] = kept
	if len(b.pairAttempt) > 256 {
		for k, times := range b.pairAttempt {
			if len(times) == 0 || !times[len(times)-1].After(cutoff) {
				delete(b.pairAttempt, k)
			}
		}
	}
}

// countPairFailure records a wrong guess against the issued code and reports
// whether the code has now reached the cap and must be burned.
func (b *browserSessions) countPairFailure(code string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pairCode != code {
		b.pairCode, b.pairFailures = code, 0
	}
	b.pairFailures++
	return b.pairFailures >= pairFailureCap
}

func browserDigest(secret string) string {
	d := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(d[:])
}

func openBrowserSessions(root string) (*browserSessions, error) {
	path := filepath.Join(root, "gateway-sessions.sqlite")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = file.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", sqliteDSN(path))
	if err != nil {
		return nil, err
	}
	if err = configureSQLite(db, 8); err != nil {
		db.Close()
		return nil, err
	}
	signer, err := openCookieSigner(root)
	if err != nil {
		db.Close()
		return nil, err
	}
	b := &browserSessions{
		db:             db,
		root:           root,
		signer:         signer,
		cookieSameSite: http.SameSiteStrictMode,
		live:           make(map[string]map[*http.Request]context.CancelFunc),
		cache:          make(map[string]cachedBrowserSession),
	}
	err = applyGatewaySchema(db)
	if err == nil {
		err = b.importSharedCookie()
	}
	if err == nil {
		_, err = db.Exec("DELETE FROM browser_sessions WHERE expires<=?", time.Now().Unix())
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return b, nil
}

func (b *browserSessions) configureCookies(trustProxy bool, sameSite string) {
	b.trustProxy = trustProxy
	if strings.EqualFold(strings.TrimSpace(sameSite), "lax") {
		b.cookieSameSite = http.SameSiteLaxMode
	} else {
		b.cookieSameSite = http.SameSiteStrictMode
	}
}

func (b *browserSessions) isSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if b.trustProxy && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		return true
	}
	return false
}

func (b *browserSessions) clientAddr(r *http.Request) string {
	if b.trustProxy {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			if first, _, ok := strings.Cut(xff, ","); ok {
				if trimmed := strings.TrimSpace(first); trimmed != "" {
					return trimmed
				}
			} else {
				return xff
			}
		}
	}
	return r.RemoteAddr
}

func (b *browserSessions) importSharedCookie() error {
	path := filepath.Join(b.root, "gateway-cookie")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return errors.New("기존 Gateway 자격 정보를 확인하세요.")
	}
	now := time.Now()
	// A legacy group has no per-browser identity. Importing the same value
	// after a crash must never extend its expiry or create a second group.
	_, err = b.db.Exec(`INSERT INTO browser_sessions(id,digest,name,created,expires,legacy)
		VALUES(?,?,?,?,?,1) ON CONFLICT(digest) DO NOTHING`, token()[:24], browserDigest(string(raw)), "이전 버전의 공유 연결", now.Unix(), now.Add(browserLifetime).Unix())
	if err != nil {
		return err
	}
	// The legacy binary will issue another secret if deliberately restored.
	// It must never resurrect an already revoked shared credential.
	return os.Remove(path)
}

func browserName(name, ua string) string {
	if name != "" {
		return name
	}
	browser := "브라우저"
	for _, item := range [][2]string{{"Edg/", "Edge"}, {"Firefox/", "Firefox"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"}} {
		if strings.Contains(ua, item[0]) {
			browser = item[1]
			break
		}
	}
	for _, item := range [][2]string{{"Android", "Android"}, {"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Windows", "Windows"}, {"Macintosh", "macOS"}, {"Linux", "Linux"}} {
		if strings.Contains(ua, item[0]) {
			return browser + " · " + item[1]
		}
	}
	return browser
}

func (b *browserSessions) pair(w http.ResponseWriter, r *http.Request) {
	control := http.NewResponseController(w)
	_ = control.SetReadDeadline(time.Now().Add(pairReadTimeout))
	var in struct{ Code, Name string }
	if !input(w, r, &in) {
		return
	}
	// The deadline bounds the body alone, not the lock and database work.
	_ = control.SetReadDeadline(time.Time{})
	in.Name = strings.TrimSpace(in.Name)
	if utf8.RuneCountInString(in.Name) > 64 || strings.IndexFunc(in.Name, unicode.IsControl) >= 0 {
		http.Error(w, "브라우저 이름을 확인하세요.", 400)
		return
	}
	// scripts/dev pair uses the same lock while replacing an unused code.
	lock, err := os.OpenFile(filepath.Join(b.root, "pair.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		http.Error(w, "페어링을 열 수 없습니다.", http.StatusServiceUnavailable)
		return
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		http.Error(w, "페어링을 열 수 없습니다.", http.StatusServiceUnavailable)
		return
	}
	path := filepath.Join(b.root, "pair-code")
	code, err := os.ReadFile(path)
	info, statErr := os.Stat(path)
	now := time.Now()
	usable := err == nil && statErr == nil
	if usable && (now.Before(info.ModTime()) || !now.Before(info.ModTime().Add(pairLifetime))) {
		_ = os.Remove(path)
		usable = false
	}
	// The code is compared before anything is refused for the number of
	// attempts, so only a request that was wrong anyway is answered 429.
	if !usable || !equal(strings.TrimSpace(in.Code), strings.TrimSpace(string(code))) {
		client := b.clientAddr(r)
		limited := b.pairLimited(client, now)
		b.recordPairFailure(client, now)
		switch {
		case !usable:
			// Waiting does not help here; only a new code does.
			refuseWithCode(w, codeInvalidPairCode, "유효한 코드가 없습니다. 새 코드를 발급하세요.", http.StatusUnauthorized)
		case b.countPairFailure(browserDigest(string(code)) + info.ModTime().String()):
			_ = os.Remove(path)
			refuseWithCode(w, codeInvalidPairCode, "실패한 시도가 많아 코드를 폐기했습니다. 새 코드를 발급하세요.", http.StatusUnauthorized)
		case limited:
			http.Error(w, "페어링 시도가 너무 많습니다. 잠시 후 다시 시도하세요.", http.StatusTooManyRequests)
		default:
			refuseWithCode(w, codeInvalidPairCode, "10분 안에 발급한 일회용 코드를 확인하세요.", http.StatusUnauthorized)
		}
		return
	}
	if err = os.Remove(path); err != nil {
		http.Error(w, "새 코드를 발급해 다시 시도하세요.", http.StatusConflict)
		return
	}
	id := token()[:24]
	expiresAt := now.Add(browserLifetime)
	cookieValue, err := b.signer.Sign(signedCookieClaims{
		SID: id,
		IAT: now.Unix(),
		EXP: expiresAt.Unix(),
	})
	if err != nil {
		http.Error(w, "페어링을 저장할 수 없습니다. 새 코드를 발급하세요.", http.StatusServiceUnavailable)
		return
	}
	_, err = b.db.ExecContext(r.Context(), "DELETE FROM browser_sessions WHERE expires<=?", now.Unix())
	if err == nil {
		_, err = b.db.ExecContext(r.Context(), `INSERT INTO browser_sessions(id,digest,name,created,expires,legacy) VALUES(?,?,?,?,?,0)`,
			id, browserDigest(cookieValue), browserName(in.Name, r.UserAgent()), now.Unix(), expiresAt.Unix())
	}
	if err != nil {
		http.Error(w, "페어링을 저장할 수 없습니다. 새 코드를 발급하세요.", http.StatusServiceUnavailable)
		return
	}
	b.setCookie(w, r, cookieValue, int(browserLifetime.Seconds()))
	w.WriteHeader(204)
}

func (b *browserSessions) setCookie(w http.ResponseWriter, r *http.Request, value string, age int) {
	sameSite := b.cookieSameSite
	if sameSite == 0 {
		sameSite = http.SameSiteStrictMode
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "ez_session",
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   b.isSecureRequest(r),
		SameSite: sameSite,
		MaxAge:   age,
	})
}

func (b *browserSessions) authorize(w http.ResponseWriter, r *http.Request) (string, *http.Request, func(), bool) {
	cookie, err := r.Cookie("ez_session")
	if err != nil || len(cookie.Value) > 512 {
		http.Error(w, "로그인이 필요합니다.", http.StatusUnauthorized)
		return "", nil, nil, false
	}
	nowTime := time.Now()
	now := nowTime.Unix()
	var signedSID string
	if isSignedCookieFormat(cookie.Value) {
		claims, ok := b.signer.Verify(cookie.Value, nowTime)
		if !ok {
			http.Error(w, "로그인이 필요합니다.", http.StatusUnauthorized)
			return "", nil, nil, false
		}
		signedSID = claims.SID
	} else if len(cookie.Value) > 256 {
		http.Error(w, "로그인이 필요합니다.", http.StatusUnauthorized)
		return "", nil, nil, false
	}
	digest := browserDigest(cookie.Value)
	var id string
	var expires int64
	b.mu.Lock()
	cached, hit := b.cache[digest]
	gen := b.revokeGen
	if hit && cached.expires > now && (signedSID == "" || cached.id == signedSID) {
		id, expires = cached.id, cached.expires
	} else {
		if hit {
			delete(b.cache, digest)
		}
		hit = false
	}
	b.mu.Unlock()

	if !hit {
		// Perform SQLite lookup outside b.mu so concurrent requests aren't serialized behind DB I/O.
		if signedSID != "" {
			err = b.db.QueryRowContext(r.Context(), "SELECT id,expires FROM browser_sessions WHERE id=? AND digest=? AND expires>?", signedSID, digest, now).Scan(&id, &expires)
		} else {
			err = b.db.QueryRowContext(r.Context(), "SELECT id,expires FROM browser_sessions WHERE digest=? AND expires>?", digest, now).Scan(&id, &expires)
		}
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "로그인이 필요합니다.", http.StatusUnauthorized)
			return "", nil, nil, false
		}
		if err != nil {
			http.Error(w, "브라우저 권한을 확인할 수 없습니다.", http.StatusServiceUnavailable)
			return "", nil, nil, false
		}
	}

	b.mu.Lock()
	if !hit {
		if b.revokeGen != gen {
			// A revocation raced with our DB read; re-check without holding b.mu.
			b.mu.Unlock()
			var checkID string
			var checkExp int64
			if signedSID != "" {
				err = b.db.QueryRowContext(r.Context(), "SELECT id,expires FROM browser_sessions WHERE id=? AND digest=? AND expires>?", signedSID, digest, now).Scan(&checkID, &checkExp)
			} else {
				err = b.db.QueryRowContext(r.Context(), "SELECT id,expires FROM browser_sessions WHERE digest=? AND expires>?", digest, now).Scan(&checkID, &checkExp)
			}
			if errors.Is(err, sql.ErrNoRows) {
				http.Error(w, "로그인이 필요합니다.", http.StatusUnauthorized)
				return "", nil, nil, false
			}
			if err != nil {
				http.Error(w, "브라우저 권한을 확인할 수 없습니다.", http.StatusServiceUnavailable)
				return "", nil, nil, false
			}
			id, expires = checkID, checkExp
			b.mu.Lock()
		} else {
			b.cache[digest] = cachedBrowserSession{id: id, expires: expires}
		}
	}
	ctx, cancel := context.WithDeadline(r.Context(), time.Unix(expires, 0))
	if b.live[id] == nil {
		b.live[id] = make(map[*http.Request]context.CancelFunc)
	}
	b.live[id][r] = cancel
	b.mu.Unlock()
	done := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		cancel()
		delete(b.live[id], r)
		if len(b.live[id]) == 0 {
			delete(b.live, id)
		}
	}
	return id, r.WithContext(ctx), done, true
}

func (b *browserSessions) revoke(ctx context.Context, id string) error {
	if _, err := b.db.ExecContext(ctx, "DELETE FROM browser_sessions WHERE id=?", id); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.revokeGen++
	for digest, cached := range b.cache {
		if cached.id == id {
			delete(b.cache, digest)
		}
	}
	for _, cancel := range b.live[id] {
		cancel()
	}
	delete(b.live, id)
	return nil
}

func (b *browserSessions) handle(w http.ResponseWriter, r *http.Request, current string, cfg Access) {
	const browsers = "/auth/browsers"
	switch {
	case r.Method == http.MethodGet && r.URL.Path == browsers:
		list, err := b.list(r.Context())
		if err != nil {
			http.Error(w, "브라우저 목록을 읽을 수 없습니다.", http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, obj{"current": current, "browsers": list})
	case r.Method == http.MethodPost && r.URL.Path == "/auth/pair-code":
		b.issuePairCode(w, r, cfg)
	case r.Method == http.MethodGet && r.URL.Path == "/auth/session":
		writeJSON(w, obj{"current": current})
	case r.Method == http.MethodPost && r.URL.Path == "/auth/logout" && current != "":
		if err := b.revoke(r.Context(), current); err != nil {
			http.Error(w, "로그아웃을 저장할 수 없습니다.", http.StatusServiceUnavailable)
			return
		}
		b.setCookie(w, r, "", -1)
		w.WriteHeader(204)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, browsers+"/"):
		id := strings.TrimPrefix(r.URL.Path, browsers+"/")
		if len(id) != 24 {
			http.Error(w, "브라우저 ID를 확인하세요.", 400)
			return
		}
		if _, err := hex.DecodeString(id); err != nil {
			http.Error(w, "브라우저 ID를 확인하세요.", 400)
			return
		}
		if err := b.revoke(r.Context(), id); err != nil {
			http.Error(w, "연결을 해제할 수 없습니다.", http.StatusServiceUnavailable)
			return
		}
		if id == current {
			b.setCookie(w, r, "", -1)
		}
		w.WriteHeader(204)
	default:
		http.NotFound(w, r)
	}
}

func (b *browserSessions) list(ctx context.Context) ([]browserSession, error) {
	rows, err := b.db.QueryContext(ctx, "SELECT id,name,created,expires,legacy FROM browser_sessions WHERE expires>? ORDER BY created DESC,id", time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []browserSession{}
	for rows.Next() {
		var item browserSession
		if err = rows.Scan(&item.ID, &item.Name, &item.Created, &item.Expires, &item.Legacy); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// issuePairCode generates a fresh 10-minute one-time pairing code (matching
// `scripts/dev pair`) for an already-authenticated browser so mobile or
// secondary browsers can scan a local QR code.
func (b *browserSessions) issuePairCode(w http.ResponseWriter, _ *http.Request, cfg Access) {
	lock, err := os.OpenFile(filepath.Join(b.root, "pair.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		http.Error(w, "페어링 코드를 발급할 수 없습니다.", http.StatusServiceUnavailable)
		return
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		http.Error(w, "페어링 코드를 발급할 수 없습니다.", http.StatusServiceUnavailable)
		return
	}
	code := token()[:24]
	path := filepath.Join(b.root, "pair-code")
	if err = writePrivateFile(path, []byte(code)); err != nil {
		http.Error(w, "페어링 코드를 저장하지 못했습니다.", http.StatusInternalServerError)
		return
	}
	now := time.Now()
	out := obj{
		"code":      code,
		"expiresAt": now.Add(pairLifetime).UnixMilli(),
	}
	if cfg.Local > 0 {
		out["localUrl"] = "http://localhost:" + strconv.Itoa(cfg.Local)
	}
	if cfg.DNS != "" && cfg.Public > 0 {
		if cfg.Public == 443 {
			out["tailnetUrl"] = "https://" + cfg.DNS
		} else {
			out["tailnetUrl"] = "https://" + net.JoinHostPort(cfg.DNS, strconv.Itoa(cfg.Public))
		}
	}
	if ext := strings.TrimRight(strings.TrimSpace(cfg.ExternalURL), "/"); ext != "" {
		out["externalUrl"] = ext
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

// redeemOpenToken consumes a 60-second single-use token written by `scripts/dev open`,
// mints a regular signed browser session cookie, and redirects to `/`.
func (b *browserSessions) redeemOpenToken(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	if len(tok) < 16 || len(tok) > 128 {
		refuseWithCode(w, codeInvalidOpenToken, "유효한 일회용 열기 토큰이 없습니다.", http.StatusUnauthorized)
		return
	}
	lock, err := os.OpenFile(filepath.Join(b.root, "pair.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		http.Error(w, "토큰을 확인할 수 없습니다.", http.StatusServiceUnavailable)
		return
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		http.Error(w, "토큰을 확인할 수 없습니다.", http.StatusServiceUnavailable)
		return
	}
	path := filepath.Join(b.root, "open-token")
	raw, err := os.ReadFile(path)
	info, statErr := os.Stat(path)
	now := time.Now()
	usable := err == nil && statErr == nil
	if usable && (now.Before(info.ModTime()) || !now.Before(info.ModTime().Add(openTokenLifetime))) {
		_ = os.Remove(path)
		usable = false
	}
	if !usable || !equal(tok, strings.TrimSpace(string(raw))) {
		refuseWithCode(w, codeInvalidOpenToken, "일회용 열기 토큰이 만료되었거나 일치하지 않습니다. ./scripts/dev open을 다시 실행하세요.", http.StatusUnauthorized)
		return
	}
	if err = os.Remove(path); err != nil {
		http.Error(w, "일회용 열기 토큰이 이미 사용되었습니다.", http.StatusConflict)
		return
	}
	id := token()[:24]
	expiresAt := now.Add(browserLifetime)
	cookieValue, err := b.signer.Sign(signedCookieClaims{
		SID: id,
		IAT: now.Unix(),
		EXP: expiresAt.Unix(),
	})
	if err != nil {
		http.Error(w, "브라우저 세션을 발급하지 못했습니다.", http.StatusServiceUnavailable)
		return
	}
	_, err = b.db.ExecContext(r.Context(), "DELETE FROM browser_sessions WHERE expires<=?", now.Unix())
	if err == nil {
		_, err = b.db.ExecContext(r.Context(), `INSERT INTO browser_sessions(id,digest,name,created,expires,legacy) VALUES(?,?,?,?,?,0)`,
			id, browserDigest(cookieValue), browserName("", r.UserAgent()), now.Unix(), expiresAt.Unix())
	}
	if err != nil {
		http.Error(w, "브라우저 세션을 저장하지 못했습니다.", http.StatusServiceUnavailable)
		return
	}
	b.setCookie(w, r, cookieValue, int(browserLifetime.Seconds()))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
