package ade

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

// RFC 8291 Appendix A.
const (
	rfcPlaintext  = "V2hlbiBJIGdyb3cgdXAsIEkgd2FudCB0byBiZSBhIHdhdGVybWVsb24"
	rfcASPublic   = "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
	rfcASPrivate  = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
	rfcUAPublic   = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	rfcUAPrivate  = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
	rfcSalt       = "DGv6ra1nlYgDCS1FRnbzlw"
	rfcAuth       = "BTBZMqHH6r4Tts7J_aSIgg"
	rfcECDH       = "kyrL1jIIOHEzg3sM2ZWRHDRB62YACZhhSlknJ672kSs"
	rfcPRKKey     = "Snr3JMxaHVDXHWJn5wdC52WjpCtd2EIEGBykDcZW32k"
	rfcIKM        = "S4lYMb_L0FxCeq0WhDx813KgSYqU26kOyzWUdsXYyrg"
	rfcPRK        = "09_eUZGrsvxChDCGRCdkLiDXrReGOEVeSCdCcPBSJSc"
	rfcCEKInfo    = "Q29udGVudC1FbmNvZGluZzogYWVzMTI4Z2NtAA"
	rfcCEK        = "oIhVW04MRdy2XN9CiKLxTg"
	rfcNonceInfo  = "Q29udGVudC1FbmNvZGluZzogbm9uY2UA"
	rfcNonce      = "4h_95klXJ5E_qnoN"
	rfcHeader     = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
	rfcPadded     = "V2hlbiBJIGdyb3cgdXAsIEkgd2FudCB0byBiZSBhIHdhdGVybWVsb24C"
	rfcCiphertext = "8pfeW0KbunFT06SuDKoJH9Ql87S1QUrdirN6GcG7sFz1y1sqLgVi1VhjVkHsUoEsbI_0LpXMuGvnzQ"
)

func unb64(t *testing.T, s string) []byte {
	t.Helper()
	out, err := b64.DecodeString(s)
	if err != nil {
		t.Fatalf("%q: %v", s, err)
	}
	return out
}

func TestWebPushRFC8291Vectors(t *testing.T) {
	sender, err := ecdh.P256().NewPrivateKey(unb64(t, rfcASPrivate))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sender.PublicKey().Bytes(), unb64(t, rfcASPublic)) {
		t.Fatal("as_public does not match as_private")
	}
	ua, err := ecdh.P256().NewPrivateKey(unb64(t, rfcUAPrivate))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ua.PublicKey().Bytes(), unb64(t, rfcUAPublic)) {
		t.Fatal("ua_public does not match ua_private")
	}
	uaPublic, auth, salt := unb64(t, rfcUAPublic), unb64(t, rfcAuth), unb64(t, rfcSalt)

	// Each intermediate, so that a mismatch points at its step.
	shared, err := sender.ECDH(ua.PublicKey())
	if err != nil || !bytes.Equal(shared, unb64(t, rfcECDH)) {
		t.Fatalf("ecdh_secret %x (%v)", shared, err)
	}
	prkKey, _ := hkdf.Extract(sha256.New, shared, auth)
	if !bytes.Equal(prkKey, unb64(t, rfcPRKKey)) {
		t.Fatalf("PRK_key %x", prkKey)
	}
	info := append(append([]byte("WebPush: info\x00"), uaPublic...), sender.PublicKey().Bytes()...)
	ikm, _ := hkdf.Expand(sha256.New, prkKey, string(info), 32)
	if !bytes.Equal(ikm, unb64(t, rfcIKM)) {
		t.Fatalf("IKM %x", ikm)
	}
	prk, _ := hkdf.Extract(sha256.New, ikm, salt)
	if !bytes.Equal(prk, unb64(t, rfcPRK)) {
		t.Fatalf("PRK %x", prk)
	}
	if string(unb64(t, rfcCEKInfo)) != "Content-Encoding: aes128gcm\x00" || string(unb64(t, rfcNonceInfo)) != "Content-Encoding: nonce\x00" {
		t.Fatal("info strings differ from the RFC")
	}
	cek, nonce, err := webPushKeys(uaPublic, auth, sender, salt)
	if err != nil || !bytes.Equal(cek, unb64(t, rfcCEK)) || !bytes.Equal(nonce, unb64(t, rfcNonce)) {
		t.Fatalf("CEK %x NONCE %x (%v)", cek, nonce, err)
	}

	sealed, err := webPushSeal(unb64(t, rfcPlaintext), uaPublic, auth, sender, salt)
	if err != nil {
		t.Fatal(err)
	}
	want := append(unb64(t, rfcHeader), unb64(t, rfcCiphertext)...)
	if len(unb64(t, rfcHeader)) != webPushHeaderSize {
		t.Fatalf("RFC header is %d octets", len(unb64(t, rfcHeader)))
	}
	if !bytes.Equal(sealed, want) {
		t.Fatalf("message\n got %s\nwant %s", b64.EncodeToString(sealed), b64.EncodeToString(want))
	}
	// And the receiver's side opens it to the padded plaintext.
	plain, err := openWebPush(sealed, ua, auth)
	if err != nil || !bytes.Equal(plain, unb64(t, rfcPadded)) {
		t.Fatalf("opened %q (%v)", plain, err)
	}
}

// openWebPush is the user agent's side, for tests: it returns the record's
// plaintext with its delimiter.
func openWebPush(message []byte, ua *ecdh.PrivateKey, auth []byte) ([]byte, error) {
	salt, rs, idlen := message[:16], binary.BigEndian.Uint32(message[16:20]), int(message[20])
	senderPublic := message[21 : 21+idlen]
	sender, err := ecdh.P256().NewPublicKey(senderPublic)
	if err != nil {
		return nil, err
	}
	shared, err := ua.ECDH(sender)
	if err != nil {
		return nil, err
	}
	prkKey, _ := hkdf.Extract(sha256.New, shared, auth)
	info := append(append([]byte("WebPush: info\x00"), ua.PublicKey().Bytes()...), senderPublic...)
	ikm, _ := hkdf.Expand(sha256.New, prkKey, string(info), 32)
	prk, _ := hkdf.Extract(sha256.New, ikm, salt)
	cek, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	record := message[21+idlen:]
	if uint32(len(record)) > rs {
		return nil, errNoRecord
	}
	return gcm.Open(nil, nonce, record, nil)
}

var errNoRecord = errors.New("record larger than rs")

func TestWebPushEncryptRoundTripAndLimits(t *testing.T) {
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	rand.Read(auth)
	message := []byte(`{"title":"` + strings.Repeat("가", 1000) + `"}`)
	first, err := webPushEncrypt(message, ua.PublicKey().Bytes(), auth)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := webPushEncrypt(message, ua.PublicKey().Bytes(), auth)
	if bytes.Equal(first[:16], second[:16]) || bytes.Equal(first[21:86], second[21:86]) {
		t.Fatal("salt or sender key reused between messages")
	}
	plain, err := openWebPush(first, ua, auth)
	if err != nil || !bytes.Equal(plain, append(message, 0x02)) {
		t.Fatalf("round trip: %v", err)
	}
	if binary.BigEndian.Uint32(first[16:20]) != 4096 || first[20] != 65 {
		t.Fatal("header fields")
	}
	if _, err := webPushEncrypt(make([]byte, webPushMaxPlaintext), ua.PublicKey().Bytes(), auth); err != nil {
		t.Fatal("largest message refused:", err)
	}
	if full, _ := webPushEncrypt(make([]byte, webPushMaxPlaintext), ua.PublicKey().Bytes(), auth); len(full) != 4096 {
		t.Fatalf("largest message is %d octets", len(full))
	}
	if _, err := webPushEncrypt(make([]byte, webPushMaxPlaintext+1), ua.PublicKey().Bytes(), auth); err == nil {
		t.Fatal("oversized message accepted")
	}
	if _, err := webPushEncrypt(message, ua.PublicKey().Bytes()[:64], auth); err == nil {
		t.Fatal("bad subscription key accepted")
	}
	if _, err := webPushEncrypt(message, ua.PublicKey().Bytes(), auth[:15]); err == nil {
		t.Fatal("short auth secret accepted")
	}
}

func TestVAPIDAuthorization(t *testing.T) {
	key, err := newVAPIDKey()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	for _, contact := range []string{"", "mailto:ops@example.com"} {
		header, err := vapidAuthorization(key, "https://push.example.net:8443/push/abc?x=1", contact, now)
		if err != nil {
			t.Fatal(err)
		}
		token, public, ok := strings.Cut(strings.TrimPrefix(header, "vapid t="), ", k=")
		if !strings.HasPrefix(header, "vapid t=") || !ok {
			t.Fatalf("header %q", header)
		}
		raw, _ := key.PublicKey.Bytes()
		if public != b64.EncodeToString(raw) || len(raw) != 65 {
			t.Fatal("k is not the uncompressed public key")
		}
		parts := strings.Split(token, ".")
		if len(parts) != 3 {
			t.Fatalf("token %q", token)
		}
		if string(unb64(t, parts[0])) != `{"typ":"JWT","alg":"ES256"}` {
			t.Fatalf("JWT header %s", unb64(t, parts[0]))
		}
		var claims map[string]any
		if err := json.Unmarshal(unb64(t, parts[1]), &claims); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"aud": "https://push.example.net:8443", "exp": float64(now.Add(12 * time.Hour).Unix())}
		if contact != "" {
			want["sub"] = contact
		}
		if len(claims) != len(want) {
			t.Fatalf("claims %v", claims)
		}
		for k, v := range want {
			if claims[k] != v {
				t.Fatalf("claim %s = %v, want %v", k, claims[k], v)
			}
		}
		signature := unb64(t, parts[2])
		digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		pub, err := ecdsa.ParseUncompressedPublicKey(key.Curve, raw)
		if err != nil {
			t.Fatal(err)
		}
		r, s := new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])
		if len(signature) != 64 || !ecdsa.Verify(pub, digest[:], r, s) {
			t.Fatal("signature does not verify")
		}
	}
	stored, _ := key.Bytes()
	parsed, err := parseVAPIDKey(b64.EncodeToString(stored))
	if err != nil || !parsed.Equal(key) {
		t.Fatalf("stored key does not parse back: %v", err)
	}
	if _, err := vapidAuthorization(key, "/relative", "", now); err == nil {
		t.Fatal("an endpoint without an origin was signed")
	}
}
