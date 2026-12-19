package ade

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidAudioAttachments(t *testing.T) {
	validWav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 16)...)
	validMP3ID3 := []byte("ID3\x03\x00\x00\x00\x00\x00\x00frame")
	validMP3Sync := []byte{0xFF, 0xFB, 0x90, 0x00, 0x11}
	badAudio := []byte("not-audio-bytes-at-all")

	if !validAttachments([]promptAttachment{{Name: "clip.wav", Mime: "audio/wav", Data: base64.StdEncoding.EncodeToString(validWav)}}) {
		t.Fatal("expected valid WAV to pass")
	}
	if !validAttachments([]promptAttachment{{Name: "voice.mp3", Mime: "audio/mpeg", Data: base64.StdEncoding.EncodeToString(validMP3ID3)}}) {
		t.Fatal("expected valid ID3 MP3 to pass")
	}
	if !validAttachments([]promptAttachment{{Name: "voice2.mp3", Mime: "audio/mpeg", Data: base64.StdEncoding.EncodeToString(validMP3Sync)}}) {
		t.Fatal("expected valid MPEG frame-sync MP3 to pass")
	}
	if validAttachments([]promptAttachment{{Name: "fake.wav", Mime: "audio/wav", Data: base64.StdEncoding.EncodeToString(badAudio)}}) {
		t.Fatal("expected fake WAV to be rejected")
	}
	if validAttachments([]promptAttachment{{Name: "fake.mp3", Mime: "audio/mpeg", Data: base64.StdEncoding.EncodeToString(badAudio)}}) {
		t.Fatal("expected fake MP3 to be rejected")
	}
}

func TestNativeMultimodalSpeechAndAutomations(t *testing.T) {
	dir := t.TempDir()
	wsDir := filepath.Join(dir, "ws")
	if err := os.MkdirAll(wsDir, 0700); err != nil {
		t.Fatal(err)
	}
	fakeAudio := []byte("ID3\x03\x00\x00\x00\x00\x00\x00fake-tts-mp3")
	var lastPatched obj
	fakeNative := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/model":
			writeJSON(w, obj{"data": []obj{{"type": "speech", "id": "say", "providerID": "demo", "enabled": true}, {"type": "transcription", "id": "stt", "providerID": "demo", "enabled": true}}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/experimental/generate/transcription":
			writeJSON(w, obj{"data": obj{"text": "안녕하세요 테스트입니다"}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/experimental/generate/speech":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(fakeAudio)
		case r.Method == http.MethodGet && r.URL.Path == "/api/experimental/automation":
			writeJSON(w, obj{"data": []obj{{"id": "aut_demo123", "directory": wsDir, "sessionID": "ses_owner", "name": "Nightly Lint", "status": "active", "timeout": "5 minutes", "action": obj{"type": "shell", "command": "npm run lint"}}}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/session/ses_owner":
			writeJSON(w, obj{"data": obj{"id": "ses_owner", "location": obj{"directory": wsDir}}})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/experimental/automation/aut_demo123":
			_ = json.NewDecoder(r.Body).Decode(&lastPatched)
			writeJSON(w, obj{"data": obj{"id": "aut_demo123", "directory": wsDir, "sessionID": "ses_owner", "name": str(lastPatched["name"]), "timeout": str(lastPatched["timeout"]), "status": "active"}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/experimental/automation/aut_demo123/pause":
			writeJSON(w, obj{"data": obj{"id": "aut_demo123", "directory": wsDir, "sessionID": "ses_owner", "status": "paused"}})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/experimental/automation/aut_demo123":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakeNative.Close()

	s := newState()
	proj := Project{ID: "proj-1", Name: "Demo", ConfigTrusted: true, Workspaces: []Workspace{{ID: "ws-1", Directory: wsDir}}}
	p263 := &Provider{Config: Config{ID: "oc263", Protocol: "v2", Version: "2.6.3"}, upstream: true, address: fakeNative.URL, client: fakeNative.Client()}
	p251 := &Provider{Config: Config{ID: "oc251", Protocol: "v2", Version: "2.5.1"}, upstream: true, address: fakeNative.URL, client: fakeNative.Client()}
	s.projects[proj.ID] = proj
	s.providers["oc263"] = p263
	s.sessions["oc263~ses_owner"] = Session{Key: "oc263~ses_owner", Native: "ses_owner", Provider: "oc263", Project: proj.ID, Workspace: "ws-1"}
	s.providers["oc251"] = p251
	s.controls = map[string]*providerControl{
		"oc263": {config: p263.Config, lifecycle: "running"},
		"oc251": {config: p251.Config, lifecycle: "running"},
	}
	s.health["oc263"] = Health{Process: true, API: true, Stream: true}
	s.health["oc251"] = Health{Process: true, API: true, Stream: true}

	mux := http.NewServeMux()
	s.providerMultimodalRoutes(mux)

	// 1. STT on 2.6.3
	sttBody := jsonText(obj{
		"project":   proj.ID,
		"workspace": "ws-1",
		"audio":     base64.StdEncoding.EncodeToString([]byte("RIFF\x24\x00\x00\x00WAVEfmt ")),
		"mime":      "audio/wav",
	})
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/providers/oc263/audio/transcription", strings.NewReader(sttBody)))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "안녕하세요 테스트입니다") {
		t.Fatalf("STT failed (%d): %s", rr.Code, rr.Body.String())
	}

	// 2. TTS on 2.6.3
	ttsBody := jsonText(obj{"project": proj.ID, "workspace": "ws-1", "text": "Hello voice"})
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/providers/oc263/audio/speech", strings.NewReader(ttsBody)))
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "audio/mpeg" || rr.Header().Get("X-Content-Type-Options") != "nosniff" || !bytes.Equal(rr.Body.Bytes(), fakeAudio) {
		t.Fatalf("TTS failed (%d): ct=%s", rr.Code, rr.Header().Get("Content-Type"))
	}

	// 3. TTS rejected on 2.5.1 (not 2.6.3+)
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/providers/oc251/audio/speech", strings.NewReader(ttsBody)))
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 on 2.5.1 TTS, got %d", rr.Code)
	}

	// 4. List, inline PATCH, pause, and DELETE automations on 2.6.3
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/providers/oc263/automations?project=proj-1&workspace=ws-1", nil))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "aut_demo123") {
		t.Fatalf("list automations failed (%d): %s", rr.Code, rr.Body.String())
	}

	patchBody := jsonText(obj{"project": proj.ID, "workspace": "ws-1", "name": "Updated Lint", "timeout": "10 minutes"})
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPatch, "/api/providers/oc263/automations/aut_demo123", strings.NewReader(patchBody)))
	if rr.Code != 200 || str(lastPatched["name"]) != "Updated Lint" || str(lastPatched["timeout"]) != "10 minutes" {
		t.Fatalf("PATCH automation failed (%d): patched=%+v body=%s", rr.Code, lastPatched, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/providers/oc263/automations/aut_demo123/pause?project=proj-1&workspace=ws-1", nil))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"paused"`) {
		t.Fatalf("pause automation failed (%d): %s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/api/providers/oc263/automations/aut_demo123?project=proj-1&workspace=ws-1", nil))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("delete automation failed (%d)", rr.Code)
	}
}

func TestOMPACPAudioAttachmentAndSpeedTier(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "omp-profile")
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(filepath.Join(profile, "agent"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	mockScript := filepath.Join(dir, "mock-omp-speed.py")
	scriptBody := `#!/usr/bin/env python3
import json, sys

if "--version" in sys.argv:
    print("omp/19.8.0")
    sys.exit(0)

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method", "")
    params = msg.get("params") or {}
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentInfo": {"name": "omp", "version": "19.8.0"}, "agentCapabilities":{"promptCapabilities":{"audio":True}}}})
    elif method == "session/new":
        send({"jsonrpc": "2.0", "id": mid, "result": {
            "sessionId": "acp-spd-1",
            "configOptions": [
                {"id": "model", "currentValue": "mock/m1", "options": [{"value": "mock/m1", "name": "Mock 1"}]},
                {"id": "mode", "currentValue": "default", "options": [{"value": "default", "name": "Default"}]},
            ],
        }})
    elif method == "session/prompt":
        blocks = params.get("prompt") or []
        texts = [b.get("text", "") for b in blocks if b.get("type") == "text"]
        audios = [b for b in blocks if b.get("type") == "audio"]
        if texts and texts[0] == "/fast":
            send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn", "mode": "fast"}})
        elif texts and texts[0] == "/ultrafast":
            send({"jsonrpc": "2.0", "id": mid, "error": {"code": -32000, "message": "ultrafast unavailable; fell back to fast"}})
        elif audios:
            assert audios[0].get("mimeType") == "audio/wav" and audios[0].get("data"), audios
            send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": params["sessionId"], "update": {"sessionUpdate": "agent_message_chunk", "messageId": "m-aud-1", "content": {"type": "text", "text": "Heard audio!"}}}})
            send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
        else:
            send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
    else:
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
`
	if err := os.WriteFile(mockScript, []byte(scriptBody), 0700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	p, err := startOMPACPProvider(ctx, Config{
		ID: "omp-spd", Name: "OMP Speed", Protocol: protocolOMPACP,
		Executable: mockScript, Profile: profile, Management: "managed",
	}, work, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); <-p.exited }()
	choices, err := p.discoverChoices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p.catalog.Store(choices)

	scoped := p.inWorkspace("p1", Workspace{ID: "w1", Directory: work})
	created, err := scoped.create(ctx, "Speed & Audio", "default", "mock/m1")
	if err != nil {
		t.Fatal(err)
	}
	sid := str(created["id"])

	s := newState()
	s.projects["p1"] = Project{ID: "p1", Name: "P1", ConfigTrusted: true, Workspaces: []Workspace{{ID: "w1", Directory: work}}}
	s.providers["omp-spd"] = p
	s.sessions["omp-spd~"+sid] = Session{Key: "omp-spd~" + sid, Native: sid, Provider: "omp-spd", Project: "p1", Workspace: "w1"}
	mux := http.NewServeMux()
	s.sessionSpeedRoutes(mux, s.sessionLookup)

	// 1. /fast succeeds
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/sessions/omp-spd~"+sid+"/speed", strings.NewReader(`{"tier":"fast"}`)))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"tier":"fast"`) {
		t.Fatalf("speed fast failed (%d): %s", rr.Code, rr.Body.String())
	}

	// 2. /ultrafast error propagates cleanly with 409
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/sessions/omp-spd~"+sid+"/speed", strings.NewReader(`{"tier":"ultrafast"}`)))
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "fell back to fast") {
		t.Fatalf("expected 409 fallback message, got (%d): %s", rr.Code, rr.Body.String())
	}

	// 3. Audio WAV attachment reaches ACP prompt as audio content block
	heardCh := make(chan string, 1)
	connected := make(chan struct{})
	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	go func() {
		_ = p.subscribe(subCtx, func() { close(connected) }, func(e obj) {
			if str(e["type"]) == "session.text.delta" {
				select {
				case heardCh <- str(object(e["data"])["delta"]):
				default:
				}
			}
		}, nil)
	}()
	<-connected

	wav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 8)...)
	if _, err := scoped.sendPrompt(ctx, sid, "Transcribe", "default", "mock/m1", "", promptAttachment{
		Name: "clip.wav", Mime: "audio/wav", Data: base64.StdEncoding.EncodeToString(wav),
	}); err != nil {
		t.Fatalf("sendPrompt audio: %v", err)
	}
	select {
	case txt := <-heardCh:
		if txt != "Heard audio!" {
			t.Fatalf("unexpected audio response: %q", txt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ACP audio prompt response")
	}
}
