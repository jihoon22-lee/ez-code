package ade

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var nativeBlobID = regexp.MustCompile(`^blob_[0-9a-f]{12}[0-9A-Za-z]{14}$`)

const maxAssetBytes = 50 << 20

// A key identifies an asset for deduplication. Only a blobID names
// retrievable content. Do not treat a digest, a local path or a URL as one.
func (p *Provider) sessionAssetPage(ctx context.Context, row Session, params url.Values) (obj, error) {
	endpoint := "/api/experimental/session/" + url.PathEscape(row.Native) + "/asset"
	raw, err := p.call(ctx, http.MethodGet, endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	page := object(raw)
	if rows(page["data"]) == nil {
		return nil, errors.New("invalid session asset response")
	}
	for _, v := range rows(page["data"]) {
		a := object(v)
		if a["sessionID"] != row.Native || str(a["id"]) == "" || str(a["key"]) == "" || str(a["messageID"]) == "" {
			return nil, errors.New("session asset identity mismatch")
		}
	}
	return page, nil
}

func sessionAssetView(row Session, a obj) obj {
	entry := obj{"id": str(a["id"]), "key": str(a["key"]), "messageId": str(a["messageID"]), "callId": str(a["callID"])}
	for _, field := range []string{"type", "source", "mime", "name", "path"} {
		entry[field] = str(a[field])
	}
	for _, field := range []string{"width", "height"} {
		if n, ok := object(a["size"])[field].(float64); ok && n > 0 {
			entry[field] = int(n)
		}
	}
	for _, field := range []string{"created", "updated"} {
		if n, ok := object(a["time"])[field].(float64); ok && n > 0 {
			entry[field] = int64(n)
		}
	}
	n, _ := a["bytes"].(float64)
	if n > 0 {
		entry["bytes"] = int64(n)
	}
	id := str(a["blobID"])
	switch {
	case !nativeBlobID.MatchString(id):
		entry["unavailableReason"] = "원본 파일 참조가 없습니다. OpenCode의 media_blob 설정을 확인하세요."
	case n > maxAssetBytes:
		entry["unavailableReason"] = "50MB를 넘는 원본은 열 수 없습니다."
	default:
		q := url.Values{"message": {str(a["messageID"])}, "store": {"v1:" + row.StorageScope}}
		entry["contentUrl"] = "/api/sessions/" + url.PathEscape(row.Key) + "/assets/" + id + "/content?" + q.Encode()
	}
	return entry
}

func (s *State) sessionAssetRoutes(mux *http.ServeMux, lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) {
	mux.HandleFunc("GET /api/sessions/{key}/assets", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		unavailable := func(reason string) { writeJSON(w, obj{"supported": false, "reason": reason, "assets": []obj{}}) }
		if !p.supportsMediaContracts() {
			unavailable("이 Provider에서는 세션 미디어 자산을 지원하지 않습니다.")
			return
		}
		q := url.Values{"counts": {"true"}}
		for _, k := range []string{"type", "cursor"} {
			if v := r.URL.Query().Get(k); v != "" {
				q.Set(k, v)
			}
		}
		page, err := p.sessionAssetPage(r.Context(), row, q)
		if err != nil {
			status, detail := nativeErrorDetail(err)
			switch {
			case status == http.StatusServiceUnavailable && strings.Contains(detail, "session_asset"):
				unavailable("OpenCode의 session_asset 설정이 꺼져 있습니다.")
			case status == http.StatusNotFound:
				unavailable("이 세션의 미디어 자산 목록을 사용할 수 없습니다.")
			default:
				nativeError(w, err)
			}
			return
		}
		list := rows(page["data"])
		assets := make([]obj, 0, len(list))
		for _, raw := range list {
			assets = append(assets, sessionAssetView(row, object(raw)))
		}
		writeJSON(w, obj{"supported": true, "assets": assets, "counts": page["counts"], "next": str(object(page["cursor"])["next"])})
	})

	mux.HandleFunc("GET /api/sessions/{key}/assets/{blob}/content", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		if !p.supportsMediaContracts() {
			http.NotFound(w, r)
			return
		}
		id := r.PathValue("blob")
		if !nativeBlobID.MatchString(id) {
			http.Error(w, "올바른 미디어 식별자가 아닙니다.", http.StatusBadRequest)
			return
		}
		q := r.URL.Query()
		if store := q.Get("store"); store != "" && store != "v1:"+row.StorageScope {
			refuseWithCode(w, codeSessionStoreChanged, "세션 저장소가 변경되었습니다.", http.StatusConflict)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		size, found, err := p.sessionBlob(ctx, row, id, q.Get("message"))
		if err != nil {
			nativeError(w, err)
			return
		}
		if !found {
			http.NotFound(w, r)
			return
		}
		if size > maxAssetBytes {
			http.Error(w, "원본이 50MB를 넘습니다.", http.StatusRequestEntityTooLarge)
			return
		}
		resp, err := p.request(ctx, http.MethodGet, "/api/experimental/blob/"+id+"/content", nil)
		if err != nil {
			nativeError(w, err)
			return
		}
		defer resp.Body.Close()
		if resp.ContentLength > maxAssetBytes || size > 0 && resp.ContentLength >= 0 && size != resp.ContentLength {
			http.Error(w, "원본 파일 크기를 확인할 수 없습니다.", http.StatusBadGateway)
			return
		}
		if resp.ContentLength >= 0 {
			size = resp.ContentLength
		}
		if size <= 0 {
			http.Error(w, "원본 파일 크기를 확인할 수 없습니다.", http.StatusBadGateway)
			return
		}
		ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
		if !allowedAssetContentType(ct) {
			ct = "application/octet-stream"
			w.Header().Set("Content-Disposition", "attachment")
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = io.CopyN(w, resp.Body, size)
	})
}

// The Native blob endpoint is global, so recheck membership when opening
// the link. The message filter only narrows the search, never grants access.
func (p *Provider) sessionBlob(ctx context.Context, row Session, id, message string) (int64, bool, error) {
	params := url.Values{}
	if message != "" {
		params.Set("messageID", message)
	}
	seen := map[string]bool{}
	for {
		page, err := p.sessionAssetPage(ctx, row, params)
		if err != nil {
			return 0, false, err
		}
		for _, v := range rows(page["data"]) {
			a := object(v)
			if a["blobID"] == id && (message == "" || a["messageID"] == message) {
				n, _ := a["bytes"].(float64)
				return int64(n), true, nil
			}
		}
		next := str(object(page["cursor"])["next"])
		if next == "" {
			return 0, false, nil
		}
		if seen[next] {
			return 0, false, errors.New("repeated session asset cursor")
		}
		seen[next] = true
		params.Set("cursor", next)
	}
}

func allowedAssetContentType(ct string) bool {
	base, _, _ := strings.Cut(strings.ToLower(ct), ";")
	switch strings.TrimSpace(base) {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "image/avif",
		"video/mp4", "video/webm", "audio/mpeg", "audio/wav", "audio/ogg", "audio/mp4", "audio/webm", "application/pdf":
		return true
	default:
		return false
	}
}
