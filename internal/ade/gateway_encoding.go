package ade

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// The Gateway chooses a format only for content-hashed static assets.
// zstd is opt-in: a wildcard alone keeps the old gzip behavior.
type assetEncodings struct{ zstd, gzip, identity float64 }

var assetQValue = regexp.MustCompile(`^(0(?:\.[0-9]{0,3})?|1(?:\.0{0,3})?)$`)

func assetPreferences(r *http.Request) assetEncodings {
	zstd, gzip, identity, star := 0.0, -1.0, -1.0, 0.0
	rejectIdentity := false
	for _, value := range r.Header.Values("Accept-Encoding") {
		for item := range strings.SplitSeq(value, ",") {
			name, params, weighted := strings.Cut(item, ";")
			q := 1.0
			if weighted {
				field, raw, ok := strings.Cut(params, "=")
				raw = strings.TrimSpace(raw)
				if !ok || !strings.EqualFold(strings.TrimSpace(field), "q") || !assetQValue.MatchString(raw) {
					q = 0
				} else {
					q, _ = strconv.ParseFloat(raw, 64)
				}
			}
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "zstd":
				zstd = q
			case "gzip", "x-gzip":
				gzip = q
			case "identity":
				identity = q
			case "*":
				star = q
				rejectIdentity = q == 0
			}
		}
	}
	if gzip < 0 {
		gzip = star
	}
	if identity < 0 && rejectIdentity {
		identity = 0
	}
	// An implicit identity is a fallback, even for a low non-zero weight.
	if identity > gzip {
		gzip = 0
	}
	if identity > zstd {
		zstd = 0
	}
	return assetEncodings{zstd, gzip, identity}
}

// The build records hashes of both the source and the bytes to send.
// A mixed development rebuild or a missing file falls back to gzip/identity.
type packedAsset struct {
	Source string `json:"source"`
	Zstd   string `json:"zstd"`
	Gzip   string `json:"gzip"`
}

func assetManifest(dist http.Dir) map[string]packedAsset {
	f, err := dist.Open("/.encoded/manifest.json")
	if err != nil {
		return nil
	}
	defer f.Close()
	var table map[string]packedAsset
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil || json.Unmarshal(data, &table) != nil {
		return nil
	}
	return table
}

func (h *staticAssets) prebuilt(file io.Reader, info os.FileInfo, source, hash string) []byte {
	if len(hash) != sha256.Size*2 || len(source) != sha256.Size*2 || info.Size() > maxEncodedAsset {
		return nil
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return nil
	}
	packed, err := h.dist.Open("/.encoded/" + hash)
	if err != nil {
		return nil
	}
	defer packed.Close()
	data, err := io.ReadAll(io.LimitReader(packed, info.Size()))
	if err != nil || len(data) == 0 || int64(len(data)) >= info.Size() {
		return nil
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != hash {
		return nil
	}
	at, ok := file.(io.ReaderAt)
	if !ok {
		return nil
	}
	reader := io.NewSectionReader(at, 0, info.Size()+1)
	digest := sha256.New()
	if n, err := io.Copy(digest, reader); err != nil || n != info.Size() || hex.EncodeToString(digest.Sum(nil)) != source {
		return nil
	}
	return data
}

// A cache entry belongs to one variant and one source revision. No read or
// compression runs under the map lock, and the uncompressed file is not kept.
func (h *staticAssets) cached(name string, info os.FileInfo, load func() []byte) []byte {
	h.mu.Lock()
	entry := h.cache[name]
	if entry == nil || entry.size != info.Size() || !entry.modified.Equal(info.ModTime()) {
		entry = &encodedAsset{size: info.Size(), modified: info.ModTime()}
		h.cache[name] = entry
	}
	h.mu.Unlock()
	entry.once.Do(func() { entry.data = load() })
	return entry.data
}

func (h *staticAssets) representation(name string, info os.FileInfo, file http.File, pref assetEncodings) (string, []byte) {
	meta := h.manifest[name]
	if pref.zstd > 0 && pref.zstd >= pref.gzip && meta.Zstd != "" {
		body := h.cached("zstd:"+name, info, func() []byte { return h.prebuilt(file, info, meta.Source, meta.Zstd) })
		if body != nil {
			return "zstd", body
		}
	}
	if pref.gzip > 0 {
		return "gzip", h.compressed(name, info, file)
	}
	return "", nil
}
