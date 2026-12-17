package ade

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	signedCookieVersion = "v1"
	signingKeysFile     = "gateway-signing-keys.json"
	maxRetainedKeys     = 4
)

type signingKey struct {
	ID      string `json:"id"`
	Secret  string `json:"secret"` // hex-encoded 32-byte key
	Created int64  `json:"created"`
}

type signingKeyRingFile struct {
	Current string       `json:"current"`
	Keys    []signingKey `json:"keys"`
}

// cookieSigner signs and verifies Gateway session cookies using HMAC-SHA256
// with key rotation persisted in Root()/gateway-signing-keys.json (mode 0600).
type cookieSigner struct {
	path    string
	mu      sync.RWMutex
	current string
	keys    map[string][]byte
	order   []signingKey
}

// signedCookieClaims is the compact signed payload inside an ez_session v1 cookie.
// Total encoded cookie stays under 200 bytes (below the v0.9.1 256-byte limit) so
// sessions issued here also survive a rollback cleanly.
type signedCookieClaims struct {
	SID string `json:"sid"`
	IAT int64  `json:"iat"`
	EXP int64  `json:"exp"`
	KID string `json:"kid"`
}

func openCookieSigner(root string) (*cookieSigner, error) {
	path := filepath.Join(root, signingKeysFile)
	s := &cookieSigner{path: path, keys: map[string][]byte{}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := s.rotateLocked(time.Now()); err != nil {
			return nil, err
		}
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var stored signingKeyRingFile
	if err := json.Unmarshal(raw, &stored); err != nil || stored.Current == "" || len(stored.Keys) == 0 {
		return nil, errors.New("Gateway 서명 키 파일을 읽을 수 없습니다.")
	}
	for _, k := range stored.Keys {
		secret, err := hex.DecodeString(k.Secret)
		if err != nil || len(secret) < 32 || k.ID == "" {
			return nil, errors.New("Gateway 서명 키 형식이 올바르지 않습니다.")
		}
		s.keys[k.ID] = secret
		s.order = append(s.order, k)
	}
	if _, ok := s.keys[stored.Current]; !ok {
		return nil, errors.New("현재 활성 서명 키가 키 목록에 없습니다.")
	}
	s.current = stored.Current
	return s, nil
}

func newSigningKey(now time.Time) (signingKey, []byte, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return signingKey{}, nil, err
	}
	var idBytes [8]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return signingKey{}, nil, err
	}
	key := signingKey{
		ID:      hex.EncodeToString(idBytes[:]),
		Secret:  hex.EncodeToString(raw[:]),
		Created: now.Unix(),
	}
	return key, raw[:], nil
}

func (s *cookieSigner) rotateLocked(now time.Time) error {
	key, raw, err := newSigningKey(now)
	if err != nil {
		return err
	}
	nextOrder := append([]signingKey{key}, s.order...)
	if len(nextOrder) > maxRetainedKeys {
		nextOrder = nextOrder[:maxRetainedKeys]
	}
	file := signingKeyRingFile{Current: key.ID, Keys: nextOrder}
	encoded, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	if err := writeDurable(s.path, encoded); err != nil {
		return err
	}
	nextMap := make(map[string][]byte, len(nextOrder))
	for _, item := range nextOrder {
		if item.ID == key.ID {
			nextMap[item.ID] = raw
		} else if existing := s.keys[item.ID]; existing != nil {
			nextMap[item.ID] = existing
		}
	}
	s.current = key.ID
	s.keys = nextMap
	s.order = nextOrder
	return nil
}

// Rotate creates a new active HMAC key while retaining previous verification
// keys up to maxRetainedKeys so active browser sessions remain valid.
func (s *cookieSigner) Rotate() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.rotateLocked(time.Now()); err != nil {
		return "", err
	}
	return s.current, nil
}

// Sign encodes and signs claims into "v1.<payload>.<signature>".
func (s *cookieSigner) Sign(claims signedCookieClaims) (string, error) {
	s.mu.RLock()
	kid := s.current
	secret := s.keys[kid]
	s.mu.RUnlock()
	if kid == "" || len(secret) < 32 {
		return "", errors.New("서명 키를 사용할 수 없습니다.")
	}
	claims.KID = kid
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	signingInput := signedCookieVersion + "." + payload
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(signingInput))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sig, nil
}

// Verify checks the HMAC signature and expiration without hitting SQLite.
// Returns (claims, true) only for a well-formed, untampered, unexpired v1 cookie.
func (s *cookieSigner) Verify(cookieValue string, now time.Time) (signedCookieClaims, bool) {
	if s == nil || !strings.HasPrefix(cookieValue, signedCookieVersion+".") || len(cookieValue) > 512 {
		return signedCookieClaims{}, false
	}
	parts := strings.Split(cookieValue, ".")
	if len(parts) != 3 || parts[0] != signedCookieVersion || parts[1] == "" || parts[2] == "" {
		return signedCookieClaims{}, false
	}
	rawPayload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(rawPayload) > 256 {
		return signedCookieClaims{}, false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != sha256.Size {
		return signedCookieClaims{}, false
	}
	var claims signedCookieClaims
	if err := json.Unmarshal(rawPayload, &claims); err != nil {
		return signedCookieClaims{}, false
	}
	if claims.SID == "" || claims.KID == "" || claims.EXP <= now.Unix() {
		return signedCookieClaims{}, false
	}
	s.mu.RLock()
	secret := s.keys[claims.KID]
	s.mu.RUnlock()
	if len(secret) < 32 {
		return signedCookieClaims{}, false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	expected := mac.Sum(nil)
	if !hmac.Equal(sig, expected) {
		return signedCookieClaims{}, false
	}
	return claims, true
}

func isSignedCookieFormat(value string) bool {
	return strings.HasPrefix(value, signedCookieVersion+".")
}

func parseExternalURL(raw string) (*url.URL, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, "", errors.New("externalURL은 http:// 또는 https:// 호스트 주소여야 합니다.")
	}
	if u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
		return nil, "", errors.New("externalURL에는 경로나 쿼리를 넣을 수 없습니다.")
	}
	origin := u.Scheme + "://" + u.Host
	return u, origin, nil
}
