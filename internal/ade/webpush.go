package ade

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/url"
	"time"
)

// Web Push message encryption (RFC 8291, aes128gcm of RFC 8188) and the
// application server's identification (VAPID, RFC 8292), standard library only.

const (
	webPushRecordSize = 4096
	// salt (16) | record size (4) | key id length (1) | sender public key (65)
	webPushHeaderSize = 16 + 4 + 1 + 65
	// One record carries the message: its plaintext, the 0x02 delimiter and
	// the 16-byte tag. Push services accept at most 4096 octets of body.
	webPushMaxPlaintext = webPushRecordSize - webPushHeaderSize - 1 - 16
	// RFC 8292 allows at most 24 hours; a shorter lifetime limits a token
	// that leaks from a push service log.
	vapidLifetime = 12 * time.Hour
)

var b64 = base64.RawURLEncoding

// webPushEncrypt seals plaintext for the subscription keys (uaPublic, the
// 65-byte uncompressed P-256 point, and the 16-byte auth secret) with a fresh
// sender key and salt.
func webPushEncrypt(plaintext, uaPublic, authSecret []byte) ([]byte, error) {
	sender, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return webPushSeal(plaintext, uaPublic, authSecret, sender, salt)
}

// webPushSeal is the deterministic part, given the sender key and the salt
// (the RFC 8291 test vectors fix both).
func webPushSeal(plaintext, uaPublic, authSecret []byte, sender *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(plaintext) > webPushMaxPlaintext {
		return nil, errors.New("push message too large")
	}
	cek, nonce, err := webPushKeys(uaPublic, authSecret, sender, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	senderPublic := sender.PublicKey().Bytes()
	out := make([]byte, 0, webPushHeaderSize+len(plaintext)+1+gcm.Overhead())
	out = append(out, salt...)
	out = binary.BigEndian.AppendUint32(out, webPushRecordSize)
	out = append(out, byte(len(senderPublic)))
	out = append(out, senderPublic...)
	// The last (and only) record ends with the delimiter 0x02 and no padding.
	return gcm.Seal(out, nonce, append(append([]byte{}, plaintext...), 0x02), nil), nil
}

// webPushKeys derives the content encryption key and nonce (RFC 8291 3.4, RFC 8188 2.2-2.3).
func webPushKeys(uaPublic, authSecret []byte, sender *ecdh.PrivateKey, salt []byte) (cek, nonce []byte, err error) {
	if len(authSecret) != 16 || len(salt) != 16 {
		return nil, nil, errors.New("auth secret and salt must be 16 bytes")
	}
	ua, err := ecdh.P256().NewPublicKey(uaPublic)
	if err != nil {
		return nil, nil, err
	}
	shared, err := sender.ECDH(ua)
	if err != nil {
		return nil, nil, err
	}
	// PRK_key = HMAC-SHA-256(auth_secret, ecdh_secret)
	prkKey, err := hkdf.Extract(sha256.New, shared, authSecret)
	if err != nil {
		return nil, nil, err
	}
	// IKM = HMAC-SHA-256(PRK_key, "WebPush: info" || 0x00 || ua_public || as_public || 0x01)
	info := append(append([]byte("WebPush: info\x00"), uaPublic...), sender.PublicKey().Bytes()...)
	ikm, err := hkdf.Expand(sha256.New, prkKey, string(info), 32)
	if err != nil {
		return nil, nil, err
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, nil, err
	}
	if cek, err = hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16); err != nil {
		return nil, nil, err
	}
	nonce, err = hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	return cek, nonce, err
}

// vapidAuthorization is the Authorization header for one request to
// endpoint: "vapid t=<JWT>, k=<public key>". The JWT names the push
// service's origin, expires in vapidLifetime and carries the contact only
// when one is set.
func vapidAuthorization(key *ecdsa.PrivateKey, endpoint, contact string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", errors.New("push endpoint has no origin")
	}
	claims := struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub,omitempty"`
	}{u.Scheme + "://" + u.Host, now.Add(vapidLifetime).Unix(), contact}
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(body)
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	// JWS ES256: the two 32-byte big-endian integers, not ASN.1.
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	public, err := key.PublicKey.Bytes()
	if err != nil {
		return "", err
	}
	return "vapid t=" + input + "." + b64.EncodeToString(signature) + ", k=" + b64.EncodeToString(public), nil
}

// newVAPIDKey makes the application server's signing key. It is used only
// for signing; each message gets its own ECDH key (RFC 8292 3.2).
func newVAPIDKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

func parseVAPIDKey(raw string) (*ecdsa.PrivateKey, error) {
	scalar, err := b64.DecodeString(raw)
	if err != nil {
		return nil, err
	}
	return ecdsa.ParseRawPrivateKey(elliptic.P256(), scalar)
}
