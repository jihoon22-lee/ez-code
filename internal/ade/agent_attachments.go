package ade

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"unicode/utf8"
)

// Media blocks require an advertised capability. Text files can always be
// represented by the text field, including on Pi RPC which takes only
// text and images. Do not let a successful prompt hide a missing file.
type agentMedia struct {
	Image bool `json:"image"`
	Audio bool `json:"audio"`
}

var errAgentFile = errors.New("이 모델에서 지원하지 않는 첨부 파일입니다. UTF-8 텍스트, Markdown 또는 JSON 파일을 사용하세요.")

func promptFiles(existing []any, files []promptAttachment) []any {
	out := existing
	for _, f := range files {
		out = append(out, obj{"name": f.Name, "uri": "data:" + f.Mime + ";base64," + f.Data})
	}
	return out
}

func (m agentMedia) prepare(text string, files []any, review bool) (string, []obj, error) {
	if review && len(files) != 1 {
		return "", nil, errReadOnlyReview
	}
	var docs strings.Builder
	var media []obj
	for _, item := range files {
		file := object(item)
		name := str(file["name"])
		mime, encoded, ok := parseDataURI(str(file["uri"]))
		if !ok || name == "" {
			return "", nil, errAgentFile
		}
		if review && (name != "workspace-review.diff" || mime != "text/plain") {
			return "", nil, errReadOnlyReview
		}
		switch mime {
		case "text/plain", "text/markdown", "application/json":
			data, err := base64.StdEncoding.Strict().DecodeString(encoded)
			if err != nil || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
				return "", nil, errAgentFile
			}
			if review && (!strings.HasPrefix(string(data), reviewHeading) || len(strings.TrimSpace(string(data[len(reviewHeading):]))) == 0) {
				return "", nil, errReadOnlyReview
			}
			// A content-derived marker distinguishes embedded fences, file
			// names and Git diff lines from the outer boundaries.
			tag := handoffDigest(encoded)[:16]
			fmt.Fprintf(&docs, "\n\n--- BEGIN FILE %s name=%q type=%s bytes=%d ---\n", tag, name, mime, len(data))
			docs.Write(data)
			fmt.Fprintf(&docs, "\n--- END FILE %s ---", tag)
		case "image/jpeg", "image/png", "image/webp", "image/gif":
			if !m.Image || encoded == "" {
				return "", nil, errAgentFile
			}
			media = append(media, obj{"type": "image", "mimeType": mime, "data": encoded})
		case "audio/mpeg", "audio/mp3", "audio/wav", "audio/x-wav":
			if !m.Audio || encoded == "" {
				return "", nil, errAgentFile
			}
			media = append(media, obj{"type": "audio", "mimeType": mime, "data": encoded})
		default:
			return "", nil, errAgentFile
		}
	}
	return text + docs.String(), media, nil
}

func agentPrompt(body obj, command bool, media agentMedia, review bool) (string, []obj, error) {
	text := str(body["text"])
	if command {
		if name := strings.TrimPrefix(str(body["name"]), "/"); name != "" {
			text = strings.TrimSpace("/" + name + " " + text)
		}
	}
	text, blocks, err := media.prepare(text, rows(body["files"]), review)
	if err == nil && strings.TrimSpace(text) == "" && len(blocks) == 0 {
		err = errNativeInput
	}
	return text, blocks, err
}

// The Native file contains the bounded document. Keep only display metadata
// beside the request ID. Never infer a file from markers in arbitrary text.
type agentAttachmentSummary struct {
	TextBytes int
	Parts     []obj
}

func attachmentSummary(input obj) string {
	files := rows(input["files"])
	if len(files) == 0 {
		return ""
	}
	s := agentAttachmentSummary{TextBytes: len(strings.TrimSpace(str(input["text"])))}
	for i, v := range files {
		f := object(v)
		mime, _, _ := parseDataURI(str(f["uri"]))
		typ := "file"
		if strings.HasPrefix(mime, "image/") {
			typ = "image"
		}
		s.Parts = append(s.Parts, obj{"type": typ, "name": str(f["name"]), "id": fmt.Sprintf("%s-file-%d", str(input["id"]), i), "mime": mime})
	}
	b, _ := json.Marshal(s)
	return string(b)
}

// Call only after verifying the digest of the complete delivered text.
func projectAgentAttachments(msg obj, meta string) obj {
	var s agentAttachmentSummary
	text := strings.TrimSpace(projectMessageText(msg))
	if json.Unmarshal([]byte(meta), &s) != nil || s.TextBytes < 0 || s.TextBytes > len(text) || len(s.Parts) == 0 {
		return msg
	}
	if s.TextBytes < len(text) && !strings.HasPrefix(strings.TrimSpace(text[s.TextBytes:]), "--- BEGIN FILE ") {
		return msg
	}
	out := maps.Clone(msg)
	out["text"] = text[:s.TextBytes]
	parts := make([]any, len(s.Parts))
	for i, p := range s.Parts {
		parts[i] = p
	}
	out["content"] = parts
	return out
}
