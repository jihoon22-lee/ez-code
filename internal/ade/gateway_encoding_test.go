package ade

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

const packedPath = "/assets/index-01234_aZ.js"

func variantFixture(t *testing.T) (dir string, raw, zstd, gz []byte, entry packedAsset) {
	t.Helper()
	dir = t.TempDir()
	for _, sub := range []string{"assets", ".encoded"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save := func(data []byte) string {
		t.Helper()
		sum := sha256.Sum256(data)
		id := hex.EncodeToString(sum[:])
		write(".encoded/"+id, data)
		return id
	}
	raw = bytes.Repeat([]byte("export const n = 1;\n"), 128)
	write(packedPath, raw)
	// The zstd frame of raw, from Node's zlib.zstdCompressSync. The web
	// build test decompresses every generated variant independently.
	zstd, err := hex.DecodeString("28b52ffd600009e50000a06578706f727420636f6e7374206e203d20313b0a0100d273fe6402")
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err = w.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	gz = b.Bytes()
	sum := sha256.Sum256(raw)
	entry = packedAsset{Source: hex.EncodeToString(sum[:]), Zstd: save(zstd), Gzip: save(gz)}
	manifest, err := json.Marshal(map[string]packedAsset{packedPath: entry})
	if err != nil {
		t.Fatal(err)
	}
	write(".encoded/manifest.json", manifest)
	return dir, raw, zstd, gz, entry
}

func fetchVariant(h *staticAssets, method, path, accept, span string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("Accept-Encoding", accept)
	if span != "" {
		r.Header.Set("Range", span)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestGatewayChoosesVerifiedStaticVariants(t *testing.T) {
	dir, raw, zstd, gz, entry := variantFixture(t)
	h := newStaticAssets(dir)
	for _, tt := range []struct {
		accept, encoding string
		body             []byte
	}{
		{"gzip, deflate, br, zstd", "zstd", zstd},
		{"zstd", "zstd", zstd},
		{"GZip ; Q=0.8, ZSTD; q=0.8", "zstd", zstd},
		{"gzip;q=0, *;q=1, zstd;q=0.2", "zstd", zstd},
		{"*", "gzip", gz},
		{"zstd;q=0.1,gzip", "gzip", gz},
		{"x-gzip,zstd;q=0", "gzip", gz},
		{"zstd;q=0.01,identity;q=1", "", raw},
		{"gzip;q=0, *", "", raw},
		{"*;q=0, identity;q=1", "", raw},
		{"zstd;q=NaN", "", raw},
		{"zstd;q=1.1", "", raw},
		{"zstd;q=0.9;q=1", "", raw},
		{"gzip;invalid", "", raw},
		{"", "", raw},
	} {
		t.Run(tt.accept, func(t *testing.T) {
			for _, method := range []string{"GET", "HEAD"} {
				w := fetchVariant(h, method, packedPath, tt.accept, "")
				header := w.Header()
				want := tt.body
				if method == "HEAD" {
					want = nil
				}
				if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), want) || header.Get("Content-Encoding") != tt.encoding || header.Get("Content-Length") != strconv.Itoa(len(tt.body)) {
					t.Fatalf("%s: %d %v, body %d", method, w.Code, header, w.Body.Len())
				}
				if header.Get("Vary") != "Accept-Encoding" || header.Get("Cache-Control") != immutableAssetCache || header.Get("Content-Type") != assetTypes[".js"] || header.Get("Last-Modified") == "" {
					t.Error(header)
				}
			}
		})
	}
	w := fetchVariant(h, "GET", packedPath, "gzip, zstd", "bytes=4-25")
	if w.Code != 206 || w.Header().Get("Content-Encoding") != "" || !bytes.Equal(w.Body.Bytes(), raw[4:26]) {
		t.Errorf("range %d %v", w.Code, w.Header())
	}
	for _, accept := range []string{"identity;q=0, br", "*;q=0", "*;q=0, gzip;q=0, zstd;q=0"} {
		w := fetchVariant(h, "GET", packedPath, accept, "")
		if w.Code != 406 || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("forbidden encoding %s: %d", accept, w.Code)
		}
	}
	for _, path := range []string{"/.encoded", "/.encoded/", "/.encoded/manifest.json", "/.encoded/" + entry.Zstd, "/.encoded/" + entry.Gzip, "/%2eencoded/manifest.json"} {
		if code := fetchVariant(h, "GET", path, "zstd", "").Code; code != 404 {
			t.Errorf("%s: %d", path, code)
		}
	}
	if h.compressions.Load() != 0 {
		t.Fatal("prebuilt asset was recompressed")
	}
}

func TestGatewayFallsBackFromStaleOrMissingVariants(t *testing.T) {
	dir, raw, _, gz, entry := variantFixture(t)
	truncate := func(path string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	truncate(".encoded/"+entry.Zstd, []byte("incomplete"))
	h := newStaticAssets(dir)
	w := fetchVariant(h, "GET", packedPath, "gzip, zstd", "")
	if !bytes.Equal(w.Body.Bytes(), gz) || w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal("did not fall back to verified gzip")
	}
	w = fetchVariant(h, "GET", packedPath, "zstd", "")
	if !bytes.Equal(w.Body.Bytes(), raw) || w.Header().Get("Content-Encoding") != "" {
		t.Fatal("unrequested gzip")
	}
	other := bytes.ReplaceAll(raw, []byte("1"), []byte("2"))
	truncate(packedPath, other)
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(dir, packedPath), later, later); err != nil {
		t.Fatal(err)
	}
	w = fetchVariant(h, "GET", packedPath, "gzip, zstd", "")
	if h.compressions.Load() != 1 || gunzip(t, w.Body.Bytes()) != string(other) {
		t.Fatal("stale variant after a rebuild")
	}
	truncate(".encoded/manifest.json", []byte("bad"))
	w = fetchVariant(newStaticAssets(dir), "GET", packedPath, "gzip, zstd", "")
	if w.Header().Get("Content-Encoding") != "gzip" || gunzip(t, w.Body.Bytes()) != string(other) {
		t.Fatal("invalid manifest")
	}
}

func TestGatewayConcurrentVariants(t *testing.T) {
	dir, _, zstd, gz, _ := variantFixture(t)
	h := newStaticAssets(dir)
	results := make(chan bool, 100)
	for i := range cap(results) {
		go func() {
			accept, want := "zstd", zstd
			if i%2 == 1 {
				accept, want = "gzip", gz
			}
			w := fetchVariant(h, "GET", packedPath, accept, "")
			results <- w.Header().Get("Content-Encoding") == accept && bytes.Equal(w.Body.Bytes(), want)
		}()
	}
	for range cap(results) {
		if !<-results {
			t.Error("wrong variant")
		}
	}
	if len(h.cache) != 2 || h.compressions.Load() != 0 {
		t.Errorf("cache %d, compressed %d", len(h.cache), h.compressions.Load())
	}
}
