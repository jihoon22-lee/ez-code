package ade

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

type promptAttachment struct {
	Name string `json:"name"`
	Mime string `json:"mime"`
	Data string `json:"data"`
}

// A PNG signature alone also matches a truncated or corrupted file.
// Verify chunk boundaries and CRCs without allocating a decoded bitmap.
func intactPNG(data []byte) bool {
	if len(data) < 8 {
		return false
	}
	hasData := false
	for pos := 8; pos <= len(data)-12; {
		length := binary.BigEndian.Uint32(data[pos:])
		if uint64(length) > uint64(len(data)-pos-12) {
			return false
		}
		end := pos + 8 + int(length)
		if crc32.ChecksumIEEE(data[pos+4:end]) != binary.BigEndian.Uint32(data[end:]) {
			return false
		}
		chunk := string(data[pos+4 : pos+8])
		if pos == 8 && (chunk != "IHDR" || length != 13) {
			return false
		}
		if chunk == "IDAT" && length > 0 {
			hasData = true
		}
		if chunk == "IEND" {
			return hasData && length == 0 && end+4 == len(data)
		}
		pos = end + 4
	}
	return false
}

const (
	promptByteLimit     = 256 << 10
	attachmentByteLimit = 10 << 20
	attachmentLimit     = 8
	referenceLimit      = 8
)

func promptProblem(text string, references int, files []promptAttachment) string {
	switch {
	case len(text) > promptByteLimit:
		return fmt.Sprintf("메시지 UTF-8 한도 256 KiB를 %d바이트 초과합니다.", len(text)-promptByteLimit)
	case references > referenceLimit:
		return "참조는 명령을 포함해 최대 8개까지 보낼 수 있습니다."
	case len(files) > attachmentLimit:
		return "첨부 파일은 최대 8개까지 보낼 수 있습니다."
	}
	const invalidAttachment = "첨부 파일의 이름과 형식을 확인하세요."
	size := 0
	for _, file := range files {
		if !surfaceLabel(file.Name) || filepath.Base(file.Name) != file.Name {
			return invalidAttachment
		}
		data, e := base64.StdEncoding.Strict().DecodeString(file.Data)
		size += len(data)
		if e != nil {
			return invalidAttachment
		}
		if size > attachmentByteLimit {
			return "첨부 파일의 합계가 10 MiB를 초과합니다. 첨부를 줄이세요."
		}
		switch file.Mime {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
			if http.DetectContentType(data) != file.Mime || (file.Mime == "image/png" && !intactPNG(data)) {
				return invalidAttachment
			}
		case "application/pdf":
			if !strings.HasPrefix(http.DetectContentType(data), "application/pdf") {
				return invalidAttachment
			}
		case "text/plain", "text/markdown", "application/json":
			if !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
				return invalidAttachment
			}
		case "audio/wav", "audio/x-wav":
			if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
				return invalidAttachment
			}
		case "audio/mpeg", "audio/mp3":
			if len(data) < 3 {
				return invalidAttachment
			}
			isID3 := string(data[:3]) == "ID3"
			isFrameSync := data[0] == 0xFF && (data[1]&0xE0) == 0xE0
			if !isID3 && !isFrameSync {
				return invalidAttachment
			}
		default:
			return invalidAttachment
		}
	}
	return ""
}

// modelRef names a model the way Native does.
func modelRef(model, variant string) obj {
	provider, id, _ := strings.Cut(model, "/")
	ref := obj{"providerID": provider, "id": id}
	if variant != "" {
		ref["variant"] = variant
	}
	return ref
}

func (s *State) composerRoutes(mux *http.ServeMux, lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) {
	mux.HandleFunc("PATCH /api/sessions/{key}/composer", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Project, Workspace, Epoch, Generation, Field, Value, Variant string }
		if !input(w, r, &in) {
			return
		}
		lock := s.projectLock(in.Project)
		if lock == nil {
			http.NotFound(w, r)
			return
		}
		lock.Lock()
		defer lock.Unlock()
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		if row.ReadOnlyReview && in.Field == "agent" {
			http.Error(w, "리뷰 Agent는 변경할 수 없습니다.", http.StatusConflict)
			return
		}
		if row.Project != in.Project || row.Workspace != in.Workspace || p.epoch != in.Epoch || s.generation != in.Generation {
			http.Error(w, "세션 실행 범위가 변경되었습니다.", http.StatusConflict)
			return
		}
		current, release := s.admit(w, p.ID)
		if current == nil {
			return
		}
		defer release()
		s.mu.Lock()
		busy := s.submitting[row.Key] || executing(s.sessions[row.Key].Status)
		s.mu.Unlock()
		if busy || p.epoch != current.epoch {
			http.Error(w, "현재 세션의 실행 설정을 변경할 수 없습니다.", http.StatusConflict)
			return
		}
		options := p.choices()
		body := obj{}
		switch in.Field {
		case "agent":
			if !slices.Contains(options.agents, in.Value) {
				http.Error(w, "지원하지 않는 Agent", 400)
				return
			}
			body["agent"] = in.Value
		case "model":
			if !slices.Contains(options.models, in.Value) || (in.Variant != "" && !slices.Contains(options.variants[in.Value], in.Variant)) {
				http.Error(w, "지원하지 않는 모델 또는 Variant", 400)
				return
			}
			body["model"] = modelRef(in.Value, in.Variant)
		default:
			http.Error(w, "실행 설정을 확인하세요.", 400)
			return
		}
		before, readErr := p.call(r.Context(), http.MethodGet, p.sessionPath(row.Native), nil)
		native := object(p.unwrap(before))
		if readErr != nil || native["id"] != row.Native || p.sessionDirectory(native) != p.workspace {
			http.Error(w, "Native 세션 소유 범위를 확인할 수 없습니다.", http.StatusConflict)
			return
		}
		if _, err := p.call(r.Context(), "POST", "/api/session/"+url.PathEscape(row.Native)+"/"+in.Field, body); err != nil {
			nativeError(w, err)
			return
		}
		raw, err := p.call(r.Context(), "GET", p.sessionPath(row.Native), nil)
		if err != nil {
			nativeError(w, err)
			return
		}
		m := object(p.unwrap(raw))
		if m["id"] != row.Native || p.sessionDirectory(m) != p.workspace {
			nativeError(w, errors.New("Native 세션 소유 범위가 변경되었습니다."))
			return
		}
		s.save(p, m, "", nil)
		w.WriteHeader(204)
	})
}
