package ade

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func agentTestFile(name, mime, text string) promptAttachment {
	return promptAttachment{Name: name, Mime: mime, Data: base64.StdEncoding.EncodeToString([]byte(text))}
}

func agentTestDocuments() []promptAttachment {
	return []promptAttachment{
		agentTestFile("문서.txt", "text/plain", "한글 probe-text"),
		agentTestFile("review.md", "text/markdown", "# probe-md"),
		agentTestFile("input.json", "application/json", `{"marker":"probe-json"}`),
	}
}

func checkAgentInputs(t *testing.T, ctx context.Context, p *Provider, dir, sid string, received *sync.Map) {
	t.Helper()
	for _, marker := range []string{"probe-text", "probe-md", "probe-json"} {
		if model, ok := received.Load(marker); !ok || model != "mock-llm" {
			t.Fatalf("%s missing or sent to model %v", marker, model)
		}
	}
	choices, err := p.discoverChoices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p.catalog.Store(choices)
	if slices.Contains(choices.models, "mock/old") || !slices.Contains(choices.models, "mock/second") {
		t.Fatalf("unverified model catalog: %q", choices.models)
	}
	scoped := p.inWorkspace("p1", Workspace{ID: "w1", Directory: dir})
	agent, review := "build", "review"
	if p.Protocol == protocolOMPACP {
		agent, review = "default", "plan"
	}
	if _, err := scoped.create(ctx, "unavailable", agent, "mock/old"); err == nil {
		t.Fatal("stale model accepted")
	}
	// An explicit change must reach Native and be read back as the new selection.
	path := scoped.sessionPath(sid)
	if _, err := scoped.call(ctx, "POST", path+"/model", obj{"model": obj{"providerID": "mock", "id": "second"}}); err != nil {
		t.Fatal(err)
	}
	res, err := scoped.call(ctx, "GET", path, nil)
	if err != nil || nativeModel(object(scoped.unwrap(res))) != "mock/second" {
		t.Fatalf("model change not confirmed: %v %v", res, err)
	}
	if _, err := scoped.sendPrompt(ctx, sid, "stale selection", agent, "mock/mock-llm", "msg_stale"); nativeStatus(err) != 422 {
		t.Fatalf("old model should be rejected: %v", err)
	}
	fixtureGit(t, dir, "init", "-q")
	makeGitFile(t, dir, "sample.txt", "probe-diff\n")
	fixtureGit(t, dir, "add", "sample.txt")
	const reviewID = "ses_review_fixture"
	created, err := scoped.createSession(ctx, "review", agent, "mock/second", reviewID, nil)
	if err != nil || created["id"] != reviewID || created["agent"] != review {
		t.Fatalf("review scope: %v %v", created, err)
	}
	evidence, err := scoped.reviewEvidence(ctx, reviewID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scoped.sendPrompt(ctx, reviewID, "Read this diff", review, "mock/second", "msg_missing"); nativeStatus(err) != 400 {
		t.Fatalf("missing evidence accepted: %v", err)
	}
	if _, err := scoped.sendPrompt(ctx, reviewID, "Read this diff", review, "mock/second", "msg_diff", evidence); err != nil {
		t.Fatal(err)
	}
	for {
		msgs, err := scoped.messages(ctx, reviewID)
		if err == nil && len(msgs) >= 2 && msgs[0].ID == "msg_diff" && msgs[0].Text == "Read this diff" {
			// OMP can continue a plan in another assistant step. Wait for
			// completion, then check every step belongs to this one request.
			active, e := scoped.call(ctx, "GET", "/api/session/active", nil)
			if e != nil {
				t.Fatal(e)
			}
			if len(object(scoped.unwrap(active))) == 0 {
				all, e := scoped.messages(ctx, reviewID)
				if e != nil {
					t.Fatal(e)
				}
				seen := map[string]bool{}
				for _, m := range all[1:] {
					if m.Role != "assistant" || m.ID == "" || seen[m.ID] || m.Text != "Hello from mock LLM!" {
						t.Fatalf("unexpected assistant step: %v", m)
					}
					seen[m.ID] = true
				}
				break
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("review history: %v %v", msgs, err)
		case <-time.After(40 * time.Millisecond):
		}
	}
	if _, wrong := received.Load("mismatch"); wrong {
		t.Fatal("at least one call went to the wrong model")
	}
	if model, ok := received.Load("probe-diff"); !ok || model != "second" {
		t.Fatalf("diff did not reach the selected model: %v", model)
	}
	list, err := scoped.list(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("review should appear once, rows=%d: %v", len(list), err)
	}
}

func TestAgentDocumentProjectionAndReviewGuards(t *testing.T) {
	body := obj{"text": "질문입니다", "id": "msg_1", "files": promptFiles(nil, agentTestDocuments())}
	text, media, err := agentPrompt(body, false, agentMedia{}, false)
	if err != nil || len(media) != 0 || strings.Count(text, "--- BEGIN FILE ") != 3 || strings.Count(text, "--- END FILE ") != 3 {
		t.Fatalf("invalid document boundaries: %v", err)
	}
	if !strings.Contains(text, "한글 probe-text") || !strings.Contains(text, "# probe-md") || !strings.Contains(text, "probe-json") {
		t.Fatal("missing text")
	}
	meta := attachmentSummary(body)
	if strings.Contains(meta, "probe-") {
		t.Fatal("stored document contents with ID")
	}
	user := obj{"text": text, "type": "user"}
	visible := projectAgentAttachments(user, meta)
	if visible["text"] != body["text"] || len(rows(visible["content"])) != 3 || user["text"] != text {
		t.Fatal("visible message differs from original request or Native was mutated")
	}
	for _, s := range []string{"not json", `{"TextBytes":99999,"Parts":[{}]}`, `{"TextBytes":2,"Parts":[{}]}`} {
		if projectAgentAttachments(user, s)["text"] != text {
			t.Fatal("ambiguous metadata hid text")
		}
	}
	for _, f := range []promptAttachment{agentTestFile("x.pdf", "application/pdf", "%PDF-"), agentTestFile("x.txt", "text/plain", "\xff"), agentTestFile("x.txt", "text/plain", "\x00"), agentTestFile("x.wav", "audio/wav", "RIFF"), agentTestFile("x.png", "image/png", "PNG"), {Name: "bad.txt", Mime: "text/plain", Data: "%%"}} {
		if _, _, err := (agentMedia{}).prepare("hello", promptFiles(nil, []promptAttachment{f}), false); !errors.Is(err, errAgentFile) {
			t.Fatalf("silently dropped %q: %v", f.Name, err)
		}
	}
	for _, f := range [][]promptAttachment{nil, agentTestDocuments(), {agentTestFile("workspace-review.diff", "text/plain", reviewHeading)}, {agentTestFile("other.txt", "text/plain", reviewHeading+"sample")}} {
		if _, _, err := (agentMedia{}).prepare("review", promptFiles(nil, f), true); !errors.Is(err, errReadOnlyReview) {
			t.Fatalf("missing evidence: %v", err)
		}
	}
	files := promptFiles(nil, []promptAttachment{agentTestFile("image.png", "image/png", "image"), agentTestFile("clip.mp3", "audio/mp3", "audio")})
	cmd, blocks, err := agentPrompt(obj{"name": "/test", "text": "body", "files": files}, true, agentMedia{Image: true, Audio: true}, false)
	if err != nil || cmd != "/test body" || len(blocks) != 2 || blocks[0]["type"] != "image" || blocks[1]["type"] != "audio" {
		t.Fatalf("media blocks: %v %v", blocks, err)
	}
}

func TestAgentRejectsCorruptPNGWithoutLosingValidImages(t *testing.T) {
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatal(err)
	}
	data := raw.Bytes()
	accept := func(b []byte) bool {
		return validAttachments([]promptAttachment{agentTestFile("pixel.png", "image/png", string(b))})
	}
	if !accept(data) {
		t.Fatal("valid PNG refused")
	}
	changed := bytes.Clone(data)
	changed[bytes.Index(data, []byte("IDAT"))+4] ^= 1
	if accept(changed) || accept(data[:len(data)-1]) || accept(data[:16]) || intactPNG(nil) {
		t.Fatal("corrupt or partial PNG accepted")
	}
	if validAttachments([]promptAttachment{agentTestFile("foo.txt", "text/plain", "\xff")}) {
		t.Fatal("invalid UTF-8 text accepted")
	}
}
