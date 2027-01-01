package ade

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// Browser notifications over Web Push, off until a browser registers itself.
// The Daemon keeps the application server's signing key in push.json (not in
// projects.sqlite, so release backups do not copy it), the registered
// browsers in push_devices, and sends a notification when a request needs a
// response or a run ends. Each message is encrypted for one browser (RFC
// 8291); the push service sees only its size, TTL, urgency and topic.

const (
	pushFile        = "push.json"
	pushMaxDevices  = 20
	pushMaxPending  = 256
	pushParallel    = 4
	pushAttempts    = 3
	pushMarkerDays  = 30
	pushTitleRunes  = 80
	pushBodyRunes   = 240
	pushLabelRunes  = 60
	pushContactSize = 200
)

var (
	// The longest Retry-After a delivery honours before its next attempt.
	pushMaxWait = time.Minute
	pushTimeout = 10 * time.Second
	pushDelays  = []time.Duration{time.Second, 4 * time.Second}
	pushEvents  = []string{"attention", "completed", "failed", "provider"}
)

type pushSettings struct {
	VAPID struct {
		Private string `json:"private"`
		Public  string `json:"public"`
	} `json:"vapid"`
	Contact string `json:"contact"`
	Created int64  `json:"created,omitempty"`
}

type pushDevice struct {
	ID, Endpoint, P256dh, Auth, Label string
	Events                            []string
	Created, LastSuccess, LastFailure int64
	FailureStatus                     int
	Failure                           string
}

// pushMessage is what one notification says. Session or Provider is what it
// is about: pressing it opens that. Marker, when set, makes it one-time
// across Daemon restarts; Device limits it to one browser.
type pushMessage struct {
	Kind, Title, Body, Tag string
	Session, Provider      string
	Marker, Device         string
}

type pushService struct {
	root          string
	db            *sql.DB
	note          func(level, code string, e diagEvent)
	client        *http.Client
	allowLoopback bool                                  // isolated test-model instances only
	proxy         func(*http.Request) (*url.URL, error) // the Daemon's proxy environment
	proxied       *http.Client                          // through that proxy
	resolve       func(ctx context.Context, host string) ([]netip.Addr, error)
	roots         *x509.CertPool // nil: the system's; a test's own push service otherwise
	inbox         chan pushMessage
	slots         chan struct{}
	now           func() time.Time

	saving    sync.Mutex // one settings or device change at a time
	mu        sync.Mutex
	settings  pushSettings
	key       *ecdsa.PrivateKey
	pending   int
	sent      int64
	failed    int64
	dropped   int64
	lastErr   string
	errAt     int64
	dropNote  time.Time
	lastPrune time.Time
}

func openPush(root string, db *sql.DB, note func(level, code string, e diagEvent), allowLoopback bool) (*pushService, error) {
	p := &pushService{
		root: root, db: db, note: note, allowLoopback: allowLoopback,
		inbox: make(chan pushMessage, 64), slots: make(chan struct{}, pushParallel), now: time.Now,
	}
	// Two ways out. Direct: the address a push service's name resolves to is
	// checked as the connection is made (pushDialControl). Through the proxy
	// the Daemon's environment selects for the URL (a site whose only way out
	// is an egress proxy): the Daemon resolves the name itself and asks the
	// proxy for the address it checked (proxiedAddress, proxiedTo); the
	// proxy's own address is not judged.
	p.proxy = http.ProxyFromEnvironment
	p.resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}
	dialer := &net.Dialer{Timeout: pushTimeout, Control: p.pushDialControl}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	p.client = &http.Client{
		Timeout:       pushTimeout,
		CheckRedirect: noRedirect,
		Transport:     &http.Transport{Proxy: nil, DialContext: dialer.DialContext, ForceAttemptHTTP2: true, MaxIdleConnsPerHost: 2, IdleConnTimeout: time.Minute},
	}
	p.proxied = &http.Client{
		Timeout:       pushTimeout,
		CheckRedirect: noRedirect,
		Transport: &http.Transport{
			Proxy:             func(r *http.Request) (*url.URL, error) { return p.proxy(r) },
			ForceAttemptHTTP2: true, MaxIdleConnsPerHost: 2, IdleConnTimeout: time.Minute,
		},
	}
	_, _ = db.Exec(`DELETE FROM push_sent WHERE at < ?`, time.Now().Add(-pushMarkerDays*24*time.Hour).UnixMilli())
	raw, err := os.ReadFile(filepath.Join(root, pushFile))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var settings pushSettings
		if json.Unmarshal(raw, &settings) != nil {
			note("warn", "push.settings", diagEvent{Message: "알림 설정을 읽지 못해 알림을 보내지 않습니다."})
			break
		}
		if settings.VAPID.Private != "" {
			key, err := parseVAPIDKey(settings.VAPID.Private)
			if err != nil {
				note("warn", "push.settings", diagEvent{Message: "알림 키를 읽지 못해 알림을 보내지 않습니다."})
				break
			}
			p.key = key
		}
		p.settings = settings
	}
	return p, nil
}

func (p *pushService) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/push", func(w http.ResponseWriter, r *http.Request) { p.writeView(w, r.Context()) })
	mux.HandleFunc("POST /api/push/key", p.createKey)
	mux.HandleFunc("PUT /api/push/settings", p.updateContact)
	mux.HandleFunc("PUT /api/push/devices", p.putDevice)
	mux.HandleFunc("PATCH /api/push/devices/{id}", p.patchDevice)
	mux.HandleFunc("DELETE /api/push/devices/{id}", p.deleteDevice)
	mux.HandleFunc("POST /api/push/devices/{id}/test", p.testDevice)
}

// ---- settings and devices ----

func (p *pushService) publicKey() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.key == nil {
		return ""
	}
	return p.settings.VAPID.Public
}

func (p *pushService) writeView(w http.ResponseWriter, ctx context.Context) {
	devices, err := p.devices(ctx, "")
	if err != nil {
		http.Error(w, "알림 기기를 읽지 못했습니다.", 500)
		return
	}
	p.mu.Lock()
	contact := p.settings.Contact
	p.mu.Unlock()
	views := []obj{}
	for _, d := range devices {
		views = append(views, d.view())
	}
	writeJSON(w, obj{"publicKey": p.publicKey(), "contact": contact, "devices": views})
}

// view leaves out the endpoint path and the keys: the path is a capability
// to send to the browser, the keys decrypt for it.
func (d pushDevice) view() obj {
	return obj{
		"id": d.ID, "label": d.Label, "events": d.Events, "origin": endpointOrigin(d.Endpoint), "created": d.Created,
		"lastSuccess": d.LastSuccess, "lastFailure": d.LastFailure, "failureStatus": d.FailureStatus, "failure": d.Failure,
	}
}

func endpointOrigin(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (p *pushService) save(next pushSettings) error {
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	return writeDurable(filepath.Join(p.root, pushFile), raw)
}

func (p *pushService) createKey(w http.ResponseWriter, r *http.Request) {
	p.saving.Lock()
	defer p.saving.Unlock()
	if public := p.publicKey(); public != "" {
		writeJSON(w, obj{"publicKey": public})
		return
	}
	key, err := newVAPIDKey()
	if err != nil {
		http.Error(w, "알림 키를 만들지 못했습니다.", 500)
		return
	}
	private, err := key.Bytes()
	public, err2 := key.PublicKey.Bytes()
	if err != nil || err2 != nil {
		http.Error(w, "알림 키를 만들지 못했습니다.", 500)
		return
	}
	p.mu.Lock()
	next := p.settings
	p.mu.Unlock()
	next.VAPID.Private, next.VAPID.Public, next.Created = b64.EncodeToString(private), b64.EncodeToString(public), p.now().UnixMilli()
	if err := p.save(next); err != nil {
		http.Error(w, "알림 키를 저장하지 못했습니다.", 500)
		return
	}
	p.mu.Lock()
	p.settings, p.key = next, key
	p.mu.Unlock()
	writeJSON(w, obj{"publicKey": next.VAPID.Public})
}

func (p *pushService) updateContact(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Contact string `json:"contact"`
	}
	if !input(w, r, &in) {
		return
	}
	contact := strings.TrimSpace(in.Contact)
	if !validPushContact(contact) {
		http.Error(w, "연락처는 mailto: 주소나 https: 주소로 입력하세요.", 400)
		return
	}
	p.saving.Lock()
	defer p.saving.Unlock()
	p.mu.Lock()
	next := p.settings
	p.mu.Unlock()
	next.Contact = contact
	if err := p.save(next); err != nil {
		http.Error(w, "연락처를 저장하지 못했습니다.", 500)
		return
	}
	p.mu.Lock()
	p.settings.Contact = contact
	p.mu.Unlock()
	writeJSON(w, obj{"contact": contact})
}

// validPushContact allows no contact, or a mailto: or https: URI (RFC 8292
// 2.1); Safari's push service refuses other forms.
func validPushContact(contact string) bool {
	if contact == "" {
		return true
	}
	if len(contact) > pushContactSize || strings.ContainsFunc(contact, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return false
	}
	u, err := url.Parse(contact)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "mailto":
		return strings.Contains(u.Opaque, "@")
	case "https":
		return u.Host != "" && u.User == nil
	}
	return false
}

func pushDeviceID(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return b64.EncodeToString(sum[:16])
}

// validPushEndpoint accepts the push resource a browser's push service gave
// it: an https URL on a public-looking DNS name. Test-model instances also
// accept a loopback http service, which is how the mock push server is
// reached. A name is checked as written here; the address it resolves to is
// checked when a push is sent (pushDialControl).
func (p *pushService) validPushEndpoint(raw string) bool {
	if raw == "" || len(raw) > 1024 || strings.ContainsAny(raw, "# \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme == "http" && p.allowLoopback && host == "127.0.0.1" && u.Port() != "" {
		return true
	}
	if u.Scheme != "https" || net.ParseIP(host) != nil || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if label == "" {
			// An empty label, a trailing dot included ("localhost.").
			return false
		}
	}
	// The last label is a real top-level domain: letters, or an IDN in
	// punycode. That refuses numeric spellings of addresses (0177.0.0.1,
	// 0x7f.1) and single names.
	return len(labels) > 1 && pushTLD.MatchString(labels[len(labels)-1])
}

var pushTLD = regexp.MustCompile(`^([a-z]{2,63}|xn--[a-z0-9-]{1,59})$`)

func decodeKey(raw string) ([]byte, error) {
	return b64.DecodeString(strings.TrimRight(raw, "="))
}

func cleanPushLabel(label string) (string, bool) {
	label = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, label))
	return label, utf8.RuneCountInString(label) <= pushLabelRunes
}

func cleanPushEvents(events []string) ([]string, bool) {
	out := []string{}
	for _, event := range pushEvents {
		if slices.Contains(events, event) {
			out = append(out, event)
		}
	}
	for _, event := range events {
		if !slices.Contains(pushEvents, event) {
			return nil, false
		}
	}
	return out, true
}

func (p *pushService) putDevice(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Endpoint       string `json:"endpoint"`
		ExpirationTime *int64 `json:"expirationTime"` // PushSubscription.toJSON(); not used
		Keys           struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
		Label  string   `json:"label"`
		Events []string `json:"events"`
		// The endpoint of the subscription this one replaced
		// (pushsubscriptionchange): its row's name and alerts carry over,
		// and that row goes.
		Replaces string `json:"replaces"`
	}
	if !input(w, r, &in) {
		return
	}
	if !p.validPushEndpoint(in.Endpoint) {
		http.Error(w, "푸시 서비스 주소가 아닙니다.", 400)
		return
	}
	public, err := decodeKey(in.Keys.P256dh)
	if err == nil {
		_, err = ecdh.P256().NewPublicKey(public)
	}
	auth, err2 := decodeKey(in.Keys.Auth)
	if err != nil || err2 != nil || len(auth) != 16 {
		http.Error(w, "구독 키가 올바르지 않습니다.", 400)
		return
	}
	label, ok := cleanPushLabel(in.Label)
	if !ok {
		http.Error(w, fmt.Sprintf("기기 이름은 %d자까지 쓸 수 있습니다.", pushLabelRunes), 400)
		return
	}
	events, ok := cleanPushEvents(in.Events)
	if !ok {
		http.Error(w, "알림 종류가 올바르지 않습니다.", 400)
		return
	}
	if p.publicKey() == "" {
		http.Error(w, "먼저 알림 키를 만드세요.", http.StatusConflict)
		return
	}
	p.saving.Lock()
	defer p.saving.Unlock()
	id := pushDeviceID(in.Endpoint)
	saved := strings.Join(events, ",")
	tx, err := p.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "알림 기기를 저장하지 못했습니다.", 500)
		return
	}
	defer tx.Rollback()
	replaced := ""
	if in.Replaces != "" {
		replaced = pushDeviceID(in.Replaces)
		err := tx.QueryRowContext(r.Context(), `SELECT label, events FROM push_devices WHERE id=? AND endpoint=?`, replaced, in.Replaces).Scan(&label, &saved)
		if errors.Is(err, sql.ErrNoRows) {
			// Turned off here or removed elsewhere: never registered again by itself.
			http.Error(w, "바뀐 구독이 이어받을 알림 기기가 없습니다.", 404)
			return
		}
		if err != nil {
			http.Error(w, "알림 기기를 저장하지 못했습니다.", 500)
			return
		}
	}
	var count int
	var exists bool
	if err := tx.QueryRowContext(r.Context(), `SELECT count(*), coalesce(sum(id = ?), 0) > 0 FROM push_devices`, id).Scan(&count, &exists); err != nil {
		http.Error(w, "알림 기기를 저장하지 못했습니다.", 500)
		return
	}
	if !exists && replaced == "" && count >= pushMaxDevices {
		http.Error(w, fmt.Sprintf("알림 기기는 %d개까지 등록할 수 있습니다.", pushMaxDevices), http.StatusConflict)
		return
	}
	_, err = tx.ExecContext(r.Context(), `INSERT INTO push_devices(id, endpoint, p256dh, auth, label, events, created)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET p256dh=excluded.p256dh, auth=excluded.auth,
		label=excluded.label, events=excluded.events, last_failure=0, failure_status=0, failure=''`,
		id, in.Endpoint, b64.EncodeToString(public), b64.EncodeToString(auth), label, saved, p.now().UnixMilli())
	if err == nil && replaced != "" && replaced != id {
		_, err = tx.ExecContext(r.Context(), `DELETE FROM push_devices WHERE id=?`, replaced)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		http.Error(w, "알림 기기를 저장하지 못했습니다.", 500)
		return
	}
	p.writeDevice(w, r.Context(), id)
}

func (p *pushService) patchDevice(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Label  *string  `json:"label"`
		Events []string `json:"events"`
	}
	if !input(w, r, &in) {
		return
	}
	p.saving.Lock()
	defer p.saving.Unlock()
	id := r.PathValue("id")
	if in.Label != nil {
		label, ok := cleanPushLabel(*in.Label)
		if !ok {
			http.Error(w, fmt.Sprintf("기기 이름은 %d자까지 쓸 수 있습니다.", pushLabelRunes), 400)
			return
		}
		if !p.update(w, r.Context(), `UPDATE push_devices SET label=? WHERE id=?`, label, id) {
			return
		}
	}
	if in.Events != nil {
		events, ok := cleanPushEvents(in.Events)
		if !ok {
			http.Error(w, "알림 종류가 올바르지 않습니다.", 400)
			return
		}
		if !p.update(w, r.Context(), `UPDATE push_devices SET events=? WHERE id=?`, strings.Join(events, ","), id) {
			return
		}
	}
	p.writeDevice(w, r.Context(), id)
}

func (p *pushService) update(w http.ResponseWriter, ctx context.Context, query string, args ...any) bool {
	if _, err := p.db.ExecContext(ctx, query, args...); err != nil {
		http.Error(w, "알림 기기를 저장하지 못했습니다.", 500)
		return false
	}
	return true
}

func (p *pushService) writeDevice(w http.ResponseWriter, ctx context.Context, id string) {
	devices, err := p.devices(ctx, id)
	switch {
	case err != nil:
		http.Error(w, "알림 기기를 읽지 못했습니다.", 500)
	case len(devices) == 0:
		http.Error(w, "등록된 알림 기기가 아닙니다.", 404)
	default:
		writeJSON(w, devices[0].view())
	}
}

func (p *pushService) deleteDevice(w http.ResponseWriter, r *http.Request) {
	p.saving.Lock()
	defer p.saving.Unlock()
	if _, err := p.db.ExecContext(r.Context(), `DELETE FROM push_devices WHERE id=?`, r.PathValue("id")); err != nil {
		http.Error(w, "알림 기기를 지우지 못했습니다.", 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *pushService) testDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	devices, err := p.devices(r.Context(), id)
	if err != nil || len(devices) == 0 {
		http.Error(w, "등록된 알림 기기가 아닙니다.", 404)
		return
	}
	if !p.post(pushMessage{Kind: "test", Title: "ez-code 알림 시험", Body: "이 기기로 알림이 도착했습니다.", Tag: "ez-test", Device: id}) {
		http.Error(w, "보낼 알림이 밀려 있습니다. 잠시 뒤 다시 시도하세요.", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// devices lists the registered browsers, or the one with id.
func (p *pushService) devices(ctx context.Context, id string) ([]pushDevice, error) {
	query := `SELECT id, endpoint, p256dh, auth, label, events, created, last_success, last_failure, failure_status, failure FROM push_devices`
	args := []any{}
	if id != "" {
		query += ` WHERE id=?`
		args = append(args, id)
	}
	rows, err := p.db.QueryContext(ctx, query+` ORDER BY created, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []pushDevice{}
	for rows.Next() {
		var d pushDevice
		var events string
		if err := rows.Scan(&d.ID, &d.Endpoint, &d.P256dh, &d.Auth, &d.Label, &events, &d.Created, &d.LastSuccess, &d.LastFailure, &d.FailureStatus, &d.Failure); err != nil {
			return nil, err
		}
		d.Events = []string{}
		if events != "" {
			d.Events = strings.Split(events, ",")
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ---- sending ----

// post queues a notification without waiting; the State calls it while it
// holds its lock. A full queue drops the message and says so once a minute.
func (p *pushService) post(msg pushMessage) bool {
	if p == nil {
		return false
	}
	select {
	case p.inbox <- msg:
		return true
	default:
		p.drop()
		return false
	}
}

func (p *pushService) drop() {
	p.mu.Lock()
	p.dropped++
	report := p.now().Sub(p.dropNote) > time.Minute
	if report {
		p.dropNote = p.now()
	}
	p.mu.Unlock()
	if report {
		p.note("warn", "push.dropped", diagEvent{Message: "보낼 알림이 너무 많이 밀려 일부를 보내지 않았습니다."})
	}
}

func (p *pushService) run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-p.inbox:
			p.dispatch(ctx, &wg, msg)
		}
	}
}

func (p *pushService) dispatch(ctx context.Context, wg *sync.WaitGroup, msg pushMessage) {
	p.mu.Lock()
	key, contact := p.key, p.settings.Contact
	p.mu.Unlock()
	if key == nil {
		return
	}
	devices, err := p.devices(ctx, msg.Device)
	if err != nil {
		return
	}
	targets := devices[:0]
	for _, d := range devices {
		if msg.Device != "" || slices.Contains(d.Events, msg.Kind) {
			targets = append(targets, d)
		}
	}
	if len(targets) == 0 {
		return
	}
	if msg.Marker != "" {
		now := p.now()
		result, err := p.db.ExecContext(ctx, `INSERT OR IGNORE INTO push_sent(marker, at) VALUES(?, ?)`, msg.Marker, now.UnixMilli())
		if err != nil {
			return
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return // sent before this Daemon started
		}
		// Periodically prune expired markers on long-running Daemons (at most once per 24h).
		p.mu.Lock()
		shouldPrune := p.lastPrune.IsZero() || now.Sub(p.lastPrune) >= 24*time.Hour
		if shouldPrune {
			p.lastPrune = now
		}
		p.mu.Unlock()
		if shouldPrune {
			_, _ = p.db.ExecContext(ctx, `DELETE FROM push_sent WHERE at < ?`, now.Add(-pushMarkerDays*24*time.Hour).UnixMilli())
		}
	}
	body, err := json.Marshal(msg.payload())
	if err != nil {
		return
	}
	for _, d := range targets {
		p.mu.Lock()
		full := p.pending >= pushMaxPending
		if !full {
			p.pending++
		}
		p.mu.Unlock()
		if full {
			p.drop()
			continue
		}
		wg.Add(1)
		go func(d pushDevice) {
			defer wg.Done()
			defer func() {
				p.mu.Lock()
				p.pending--
				p.mu.Unlock()
			}()
			p.deliver(ctx, key, contact, msg, d, body)
		}(d)
	}
}

func (m pushMessage) payload() obj {
	link := "/"
	if m.Session != "" {
		link = "/?session=" + url.QueryEscape(m.Session)
	} else if m.Provider != "" {
		link = "/?view=providers&provider=" + url.QueryEscape(m.Provider)
	}
	return obj{"v": 1, "kind": m.Kind, "title": clip(m.Title, pushTitleRunes), "body": clip(m.Body, pushBodyRunes), "tag": m.Tag, "session": m.Session, "url": link}
}

// clip shortens s to n runes without splitting one.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	return string(runes[:n-1]) + "…"
}

func (m pushMessage) headers() (ttl int, urgency string) {
	switch m.Kind {
	case "attention", "provider":
		return 86400, "high"
	case "test":
		return 60, "normal"
	}
	return 3600, "normal"
}

// pushOutcome is what one attempt came to.
type pushOutcome struct {
	status     int
	retry      bool
	gone       bool
	retryAfter time.Duration
	problem    string
	refused    bool // the address was not public: nothing was sent, and trying again would not help
}

// deliver sends one message to one browser, retrying a busy or unreachable
// push service twice. Waiting holds no sending slot, so one slow service
// does not hold up the others.
func (p *pushService) deliver(ctx context.Context, key *ecdsa.PrivateKey, contact string, msg pushMessage, d pushDevice, body []byte) {
	public, err1 := decodeKey(d.P256dh)
	auth, err2 := decodeKey(d.Auth)
	if err1 != nil || err2 != nil {
		return
	}
	var outcome pushOutcome
	for attempt := 0; attempt < pushAttempts; attempt++ {
		if attempt > 0 {
			wait := pushDelays[min(attempt-1, len(pushDelays)-1)]
			if outcome.retryAfter > wait {
				wait = min(outcome.retryAfter, pushMaxWait)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		select {
		case <-ctx.Done():
			return
		case p.slots <- struct{}{}:
		}
		outcome = p.attempt(ctx, key, contact, msg, d, public, auth, body)
		<-p.slots
		if ctx.Err() != nil {
			return
		}
		if !outcome.retry {
			break
		}
	}
	p.settle(context.WithoutCancel(ctx), d, outcome)
}

func (p *pushService) attempt(ctx context.Context, key *ecdsa.PrivateKey, contact string, msg pushMessage, d pushDevice, public, auth, body []byte) pushOutcome {
	sealed, err := webPushEncrypt(body, public, auth)
	if err != nil {
		return pushOutcome{problem: "알림을 암호화하지 못했습니다."}
	}
	authorization, err := vapidAuthorization(key, d.Endpoint, contact, p.now())
	if err != nil {
		return pushOutcome{problem: "알림 서명을 만들지 못했습니다."}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.Endpoint, bytes.NewReader(sealed))
	if err != nil {
		return pushOutcome{problem: "푸시 서비스 주소가 올바르지 않습니다."}
	}
	ttl, urgency := msg.headers()
	topic := sha256.Sum256([]byte(msg.Tag))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("TTL", strconv.Itoa(ttl))
	req.Header.Set("Urgency", urgency)
	// A newer message with the same topic replaces an undelivered one.
	req.Header.Set("Topic", b64.EncodeToString(topic[:24]))
	req.Header.Set("Authorization", authorization)
	client := p.client
	if through, err := p.proxy(req); err == nil && through != nil {
		host := req.URL.Hostname()
		client = p.proxied
		if loopback := p.allowLoopback && host == "127.0.0.1"; !loopback {
			if onlyLocalPushHost(host) {
				return pushOutcome{refused: true, problem: "푸시 서비스 주소가 공개 주소가 아니어서 보내지 않았습니다."}
			}
			addr, verdict := p.proxiedAddress(ctx, host)
			switch verdict {
			case pushAddressPrivate:
				return pushOutcome{refused: true, problem: "푸시 서비스 주소가 공개 주소가 아니어서 보내지 않았습니다."}
			case pushAddressUnknown:
				return pushOutcome{retry: true, problem: "푸시 서비스 주소를 확인하지 못했습니다."}
			case pushAddressPublic:
				// The proxy is asked for the address that was checked, so
				// a second answer for the name cannot send it elsewhere.
				// The name still goes in Host and, over TLS, in SNI and
				// the certificate check.
				var done func()
				client, done = p.proxiedTo(req, host, addr)
				defer done()
			}
		}
	}
	resp, err := client.Do(req)
	if errors.Is(err, errPushAddress) {
		return pushOutcome{refused: true, problem: "푸시 서비스 주소가 공개 주소가 아니어서 보내지 않았습니다."}
	}
	if err != nil {
		var timeout interface{ Timeout() bool }
		if errors.As(err, &timeout) && timeout.Timeout() {
			return pushOutcome{retry: true, problem: "푸시 서비스가 제때 답하지 않았습니다."}
		}
		return pushOutcome{retry: true, problem: "푸시 서비스에 연결하지 못했습니다."}
	}
	resp.Body.Close()
	out := pushOutcome{status: resp.StatusCode}
	switch code := resp.StatusCode; {
	case code >= 200 && code < 300:
	case code == 404 || code == 410:
		out.gone = true
	case code == 429:
		out.retry, out.problem = true, "푸시 서비스가 요청이 너무 많다고 거절했습니다."
		out.retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), p.now())
	case code >= 500:
		out.retry, out.problem = true, fmt.Sprintf("푸시 서비스가 요청을 처리하지 못했습니다 (HTTP %d).", code)
		out.retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), p.now())
	case code == 413:
		out.problem = "알림이 너무 커서 보내지 못했습니다."
	case code == 400 || code == 401 || code == 403:
		out.problem = fmt.Sprintf("푸시 서비스가 요청을 거절했습니다 (HTTP %d). 알림을 다시 켜거나 연락처를 확인하세요.", code)
	default:
		out.problem = fmt.Sprintf("푸시 서비스가 요청을 거절했습니다 (HTTP %d).", code)
	}
	return out
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
}

// settle records the delivery on the device row and in the diagnostics.
func (p *pushService) settle(ctx context.Context, d pushDevice, outcome pushOutcome) {
	now := p.now().UnixMilli()
	switch {
	case outcome.gone:
		_, _ = p.db.ExecContext(ctx, `DELETE FROM push_devices WHERE id=? AND endpoint=?`, d.ID, d.Endpoint)
		p.note("info", "push.gone", diagEvent{Status: outcome.status, Message: "구독이 끝난 기기를 알림 대상에서 지웠습니다."})
	case outcome.problem == "":
		// A delivery that works again clears the last failure.
		_, _ = p.db.ExecContext(ctx, `UPDATE push_devices SET last_success=?, last_failure=0, failure_status=0, failure='' WHERE id=?`, now, d.ID)
		p.mu.Lock()
		p.sent++
		p.mu.Unlock()
	default:
		_, _ = p.db.ExecContext(ctx, `UPDATE push_devices SET last_failure=?, failure_status=?, failure=? WHERE id=?`, now, outcome.status, outcome.problem, d.ID)
		p.mu.Lock()
		p.failed++
		p.lastErr, p.errAt = outcome.problem, now
		p.mu.Unlock()
		level := "warn"
		if !outcome.retry && (outcome.status != 0 || outcome.refused) {
			level = "error"
		}
		p.note(level, "push.send", diagEvent{Status: outcome.status, Message: "알림을 보내지 못했습니다: " + outcome.problem})
	}
}

// status is the diagnostics view: counts and the last failure, nothing that
// names a browser or its push service.
func (p *pushService) status(ctx context.Context) obj {
	var devices int
	_ = p.db.QueryRowContext(ctx, `SELECT count(*) FROM push_devices`).Scan(&devices)
	p.mu.Lock()
	defer p.mu.Unlock()
	view := obj{"configured": p.key != nil, "devices": devices, "sent": p.sent, "failed": p.failed, "dropped": p.dropped, "pending": p.pending}
	if p.lastErr != "" {
		view["lastError"], view["lastErrorAt"] = p.lastErr, p.errAt
	}
	return view
}

// ---- what the State tells it ----

// pushMarker names one attention request for good, so that a request still
// pending after a restart is not announced again.
func pushMarker(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func attentionPush(entry inboxEntry, sessionTitle string) pushMessage {
	body := strings.TrimSpace(entry.Title)
	if body == "" {
		body = "에이전트 질문이 도착했습니다."
		if entry.Kind == "permission" {
			body = "권한 승인 요청이 도착했습니다."
		}
	}
	if title := strings.TrimSpace(sessionTitle); title != "" {
		body = clip(title, 60) + " · " + body
	}
	return pushMessage{
		Kind: "attention", Title: "ez-code 응답 필요", Body: body, Tag: "ez-att-" + entry.ID, Session: entry.Session,
		Marker: pushMarker("att", entry.Provider, entry.Session, entry.Kind, entry.ID),
	}
}

// formPush tells of a form an agent drew. A hidden browser tab announces the
// form too, and knows it by its session only, so that is the tag
// (web/src/components/TabNotifications.tsx).
func formPush(row Session, title string) pushMessage {
	body := title
	if name := strings.TrimSpace(row.Title); name != "" {
		body = clip(name, 60) + " · " + body
	}
	return pushMessage{Kind: "attention", Title: "ez-code 응답 필요", Body: body, Tag: "ez-form-" + row.Key, Session: row.Key}
}

// providerPush tells that a Provider ended and its automatic restarts gave
// up: nothing runs on it until someone starts it again. It names the
// Provider and the limit only, never the cause.
func providerPush(cfg Config, restarts int) pushMessage {
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = cfg.ID
	}
	body := fmt.Sprintf("%s · %d분 안에 자동 재시작을 %d회 시도해 더 이상 다시 시작하지 않습니다. 로그를 확인한 뒤 시작하세요.", clip(name, 60), int(providerRestartWindow.Minutes()), restarts)
	return pushMessage{Kind: "provider", Title: "ez-code Provider 중단", Body: body, Tag: "ez-provider-" + cfg.ID, Provider: cfg.ID}
}

func turnEndPush(row Session, failed bool) pushMessage {
	if failed {
		return failedPush(row, "ez-code 실행 실패", "세션의 실행이 실패했습니다.")
	}
	return pushMessage{Kind: "completed", Title: "ez-code 실행 완료", Body: pushName(row) + " 세션의 실행이 완료되었습니다.", Tag: "ez-done-" + row.Key, Session: row.Key}
}

// prepareFailedPush is for a session whose prompt waits for a Worktree that
// could not be prepared: nothing goes on there until the user decides.
func prepareFailedPush(row Session) pushMessage {
	return failedPush(row, "ez-code 준비 명령 실패", "세션을 시작하지 못했습니다.")
}

func failedPush(row Session, title, what string) pushMessage {
	return pushMessage{Kind: "failed", Title: title, Body: pushName(row) + " " + what, Tag: "ez-done-" + row.Key, Session: row.Key}
}

func pushName(row Session) string {
	name := strings.TrimSpace(row.Title)
	if name == "" {
		name = row.Key
	}
	return "\"" + clip(name, 80) + "\""
}

// errPushAddress is a connection the push client refused to make: the push
// service's name resolved to an address that is not on the public internet.
var errPushAddress = errors.New("push service address is not public")

// pushDialControl runs after the name was resolved and before the connection
// is made, on the address itself: a name that resolves (or later rebinds) to
// this host or a private network is refused there. An isolated test-model
// instance also reaches the mock push service on 127.0.0.1.
func (p *pushService) pushDialControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", errPushAddress, address)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("%w: %s", errPushAddress, host)
	}
	ip = ip.Unmap()
	if p.allowLoopback && ip == netip.AddrFrom4([4]byte{127, 0, 0, 1}) {
		return nil
	}
	if !publicPushAddress(ip) {
		return fmt.Errorf("%w: %s", errPushAddress, ip)
	}
	return nil
}

// Ranges the netip predicates do not name: IANA special-purpose blocks that
// are not reachable on the public internet.
var nonPublicPushPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),   // shared address space (carrier-grade NAT)
	netip.MustParsePrefix("192.0.0.0/24"),    // protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, and the broadcast address
	netip.MustParsePrefix("::/96"),           // IPv4-compatible (deprecated)
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local-use NAT64
	netip.MustParsePrefix("100::/64"),        // discard
	netip.MustParsePrefix("2001::/23"),       // IETF protocol assignments, Teredo among them
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("2002::/16"),       // 6to4: relays reach whatever IPv4 address it carries
}

var nat64Prefix = netip.MustParsePrefix("64:ff9b::/96")

// publicPushAddress reports whether a connection to ip reaches the public
// internet: not this host, a private or link-local network, multicast, or a
// special-purpose block. A NAT64 address is judged by the IPv4 address it
// carries, so an IPv6-only network with DNS64 still reaches push services.
func publicPushAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if nat64Prefix.Contains(ip) {
		raw := ip.As16()
		return publicPushAddress(netip.AddrFrom4([4]byte(raw[12:16])))
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() {
		return false
	}
	for _, prefix := range nonPublicPushPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// onlyLocalPushHost reports whether a push service host, as written, can only
// be this host or a local network: a literal address that is not public, or a
// name that cannot be on the public internet. It is the check left when a
// proxy resolves the name and the Daemon never sees the address.
func onlyLocalPushHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		return !publicPushAddress(ip)
	}
	return host == "" || !strings.Contains(host, ".") || host == "localhost" ||
		strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal")
}

// pushResolveTimeout bounds the Daemon's own lookup of a name a proxy would
// otherwise resolve.
const pushResolveTimeout = 2 * time.Second

// What the Daemon's own lookup says about a name a proxied push goes to.
const (
	pushAddressPublic  = iota // every answer is public: the push goes to the returned one
	pushAddressPrivate        // an answer is not public: refused
	pushAddressAbsent         // the resolver says the name does not exist here: left to the proxy
	pushAddressUnknown        // no answer (timeout, server failure): not sent now, tried again
)

// proxiedAddress is the address check on the proxied path. The Daemon
// resolves the name itself: any answer that is not public refuses the push,
// and a public answer is the address the proxy is asked for. Only a
// definite "no such name" (a network where the proxy alone resolves outside
// names) leaves the name to the proxy; a lookup that fails any other way
// sends nothing.
func (p *pushService) proxiedAddress(ctx context.Context, host string) (netip.Addr, int) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr, pushAddressPublic // a literal address was judged by onlyLocalPushHost
	}
	ctx, cancel := context.WithTimeout(ctx, pushResolveTimeout)
	defer cancel()
	addrs, err := p.resolve(ctx, host)
	if err != nil {
		var dns *net.DNSError
		if errors.As(err, &dns) && dns.IsNotFound && !dns.IsTimeout && !dns.IsTemporary {
			return netip.Addr{}, pushAddressAbsent
		}
		return netip.Addr{}, pushAddressUnknown
	}
	if len(addrs) == 0 {
		return netip.Addr{}, pushAddressUnknown
	}
	for _, addr := range addrs {
		if !publicPushAddress(addr) {
			return netip.Addr{}, pushAddressPrivate
		}
	}
	return addrs[0].Unmap(), pushAddressPublic
}

// proxiedTo points req at addr, the checked address of host, and returns
// the client that sends it through the proxy: the proxy is asked to connect
// to addr (CONNECT), while Host, SNI and the certificate check keep the
// name. A push service address is https; for any other scheme the address
// also stands in Host, since a proxy reads a plain request's target from
// there. done closes the client's connections; a push is rare enough that
// none is kept.
func (p *pushService) proxiedTo(req *http.Request, host string, addr netip.Addr) (*http.Client, func()) {
	if _, err := netip.ParseAddr(host); err == nil {
		return p.proxied, func() {}
	}
	if req.URL.Scheme == "https" {
		req.Host = req.URL.Host
	}
	target := addr.String()
	if port := req.URL.Port(); port != "" {
		target = net.JoinHostPort(target, port)
	} else if addr.Is6() {
		target = "[" + target + "]"
	}
	req.URL.Host = target
	transport := &http.Transport{
		Proxy:             func(r *http.Request) (*url.URL, error) { return p.proxy(r) },
		TLSClientConfig:   &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: p.roots},
		ForceAttemptHTTP2: true, DisableKeepAlives: true,
	}
	return &http.Client{Timeout: pushTimeout, CheckRedirect: p.proxied.CheckRedirect, Transport: transport}, transport.CloseIdleConnections
}
