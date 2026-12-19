package ade

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type mediaTransport http.HandlerFunc

func (f mediaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	f(w, r)
	return w.Result(), nil
}

const mediaScope = "?project=repo&workspace=main"
const mediaRoot = "/api/providers/oc"

type mediaFixture struct {
	*State
	provider    *Provider
	mux         *http.ServeMux
	root, other string
}

func newMediaFixture(t *testing.T) *mediaFixture {
	t.Helper()
	s := newState()
	f := &mediaFixture{State: s, mux: http.NewServeMux(), root: t.TempDir(), other: t.TempDir()}
	p := &Provider{Config: Config{ID: "oc", Protocol: "v2", Profile: t.TempDir(), Version: "2.6.3", storageScope: "first"}, upstream: true, address: "http://native.invalid", client: &http.Client{Transport: mediaTransport(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected Native request %s %s", r.Method, r.URL.Path)
	})}}
	f.provider = p
	s.projects["repo"] = Project{ID: "repo", ConfigTrusted: true, Workspaces: []Workspace{{ID: "main", Directory: f.root}, {ID: "worktree", Directory: f.other}}}
	s.providers[p.ID] = p
	s.controls = map[string]*providerControl{p.ID: {config: p.Config, lifecycle: "running"}}
	s.health[p.ID] = Health{API: true, Stream: true, Process: true}
	for _, id := range []string{"ses_owner", "ses_target", "ses_other", "ses_readonly", "ses_old", "ses_archive"} {
		key := p.ID + "~" + id
		owner := Session{Key: key, Provider: p.ID, Project: "repo", Workspace: "main", Native: id, StorageScope: p.storageScope}
		switch id {
		case "ses_other":
			owner.Workspace = "worktree"
		case "ses_readonly":
			owner.ReadOnlyReview = true
		case "ses_old":
			owner.StorageScope = "old"
		case "ses_archive":
			owner.Archived = true
		}
		s.sessions[key] = owner
	}
	s.providerMultimodalRoutes(f.mux)
	s.sessionAssetRoutes(f.mux, s.sessionLookup)
	return f
}
func (f *mediaFixture) request(t *testing.T, code int, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(jsonText(body)))
	rr := httptest.NewRecorder()
	f.mux.ServeHTTP(rr, r)
	if rr.Code != code {
		t.Fatalf("%s %s got %d %s, want %d", method, path, rr.Code, rr.Body, code)
	}
	return rr
}

func TestMediaVerifiedDistributionAndRegisteredWorkspace(t *testing.T) {
	f := newMediaFixture(t)
	if !slices.Contains(ReleaseContract().Provides, "opencode-media-v2") {
		t.Fatal("missing optional IPC feature")
	}
	models := mediaRoot + "/audio/models"
	for _, tc := range []struct {
		scope string
		code  int
	}{
		{"", 400}, {"?project=repo", 404}, {"?project=absent&workspace=main", 404}, {"?project=repo&workspace=other", 404},
	} {
		f.request(t, tc.code, "GET", models+tc.scope, nil)
	}
	r := httptest.NewRequest("GET", models+mediaScope, nil)
	r.Header.Set("X-Ez-Session-Store", "v1:other")
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code != 409 {
		t.Fatal("a stale tab reached the replacement store")
	}
	f.provider.upstream = false
	f.request(t, 409, "GET", models+mediaScope, nil)
	if !strings.Contains(f.request(t, 200, "GET", mediaRoot+"/automations"+mediaScope, nil).Body.String(), `"supported":false`) {
		t.Fatal("unverified build offered automation")
	}
	f.provider.treatedAs = "2.6.3"
	f.provider.client.Transport = mediaTransport(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, obj{"data": []any{}})
	})
	f.request(t, 200, "GET", models+mediaScope, nil)
	f.health["oc"] = Health{}
	f.request(t, 409, "GET", models+mediaScope, nil)
}

func TestMediaTypedCatalogAndAudioBodies(t *testing.T) {
	f := newMediaFixture(t)
	const base = mediaRoot + "/audio/"
	say := obj{"providerID": "fixture", "id": "voice/normal", "type": "speech", "enabled": true, "settings": obj{"token": "internal"}}
	catalog := []obj{say, say, {"providerID": "fixture", "id": "asr", "type": "transcription", "enabled": true},
		{"providerID": "fixture", "id": "disabled", "type": "speech", "enabled": false},
		{"providerID": "fixture", "id": "chat", "type": "chat", "enabled": true},
		{"providerID": "fixture", "id": "unverified", "type": "speech"}}
	var sent []obj
	f.provider.client.Transport = mediaTransport(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/model" {
			q := r.URL.Query()
			if !slices.Equal(q["types"], []string{"speech", "transcription"}) || q.Get("location[directory]") != filepath.Join(f.provider.Profile, "config", "opencode") {
				t.Fatalf("wrong catalog scope: %v", q)
			}
			writeJSON(w, obj{"data": catalog})
			return
		}
		var body obj
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		sent = append(sent, body)
		switch r.URL.Path {
		case "/api/experimental/generate/speech":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("ID3"))
		case "/api/experimental/generate/transcription":
			writeJSON(w, obj{"data": obj{"text": "들린 문장", "native": obj{"private": true}}})
		default:
			t.Fatal(r.URL.Path)
		}
	})
	view := f.request(t, 200, "GET", base+"models"+mediaScope, nil)
	var choices map[string][]string
	if json.Unmarshal(view.Body.Bytes(), &choices) != nil || !reflect.DeepEqual(choices, map[string][]string{"speech": {"fixture/voice/normal"}, "transcription": {"fixture/asr"}}) {
		t.Fatalf("audio choices %s", view.Body)
	}
	speech := obj{"text": " 읽기 ", "voice": "local", "format": "mp3", "project": "repo", "workspace": "main"}
	audio := obj{"audio": "UklGRg==", "mime": "audio/wav; codecs=1", "language": "ko", "model": "fixture/asr", "project": "repo", "workspace": "main"}
	if got := f.request(t, 200, "POST", base+"speech", speech); got.Body.String() != "ID3" {
		t.Fatal("speech bytes changed")
	}
	if got := f.request(t, 200, "POST", base+"transcription", audio); strings.TrimSpace(got.Body.String()) != `{"text":"들린 문장"}` {
		t.Fatal(got.Body)
	}
	expected := []obj{
		{"model": obj{"providerID": "fixture", "id": "voice/normal"}, "text": "읽기", "voice": "local", "format": "mp3"},
		{"model": obj{"providerID": "fixture", "id": "asr"}, "language": "ko", "audio": obj{"data": "UklGRg==", "mime": "audio/wav"}},
	}
	if !reflect.DeepEqual(sent, expected) {
		t.Fatalf("unexpected voice bodies %v", sent)
	}
	catalog = append(catalog, obj{"providerID": "fixture", "id": "another", "type": "speech", "enabled": true})
	for _, choice := range []string{"", "fixture/disabled", "fixture/asr", "fixture/chat", "unknown"} {
		speech["model"] = choice
		f.request(t, 409, "POST", base+"speech", speech)
	}
	speech["model"] = "fixture/voice/normal"
	catalog = catalog[2:]
	f.request(t, 409, "POST", base+"speech", speech)
	for _, v := range []string{"", "not base64"} {
		audio["audio"] = v
		f.request(t, 400, "POST", base+"transcription", audio)
	}
	audio["audio"] = "UklGRg=="
	audio["mime"] = "text/plain"
	f.request(t, 400, "POST", base+"transcription", audio)
	for _, v := range []string{"  ", strings.Repeat("한", 2731)} {
		speech["text"] = v
		f.request(t, 400, "POST", base+"speech", speech)
	}
	if len(sent) != 2 {
		t.Fatal("invalid selection or input reached the model")
	}
}

func TestMediaBadResponsesAreNotSpeech(t *testing.T) {
	f := newMediaFixture(t)
	for _, test := range []struct {
		kind           string
		native, status int
		mime, payload  string
	}{
		{"speech", 200, 502, "application/json", `{"audio":"x"}`},
		{"speech", 200, 502, "audio/wav", ""},
		{"transcription", 200, 502, "application/json", `{"text":"wrong envelope"}`},
		{"transcription", 200, 502, "application/json", `{"data":{"text":24}}`},
		{"transcription", 400, 400, "application/json", `{"message":"unsupported audio format"}`},
	} {
		f.provider.client.Transport = mediaTransport(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/model" {
				writeJSON(w, obj{"data": []obj{{"id": "v", "providerID": "local", "type": test.kind, "enabled": true}}})
				return
			}
			w.Header().Set("Content-Type", test.mime)
			w.WriteHeader(test.native)
			_, _ = w.Write([]byte(test.payload))
		})
		f.request(t, test.status, "POST", mediaRoot+"/audio/"+test.kind, obj{"project": "repo", "workspace": "main", "text": "demo", "audio": "YQ=="})
	}
	f.provider.client.Transport = mediaTransport(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, obj{"data": false}) })
	f.request(t, 502, "GET", mediaRoot+"/audio/models"+mediaScope, nil)
}

func TestMediaAssetSourceAndFetchScope(t *testing.T) {
	f := newMediaFixture(t)
	const path = "/api/sessions/oc~ses_owner/assets"
	const blob = "blob_0123456789abABCDEFGHIJKLMN"
	const other = "blob_0123456789abBBBBBBBBBBBBBB"
	png := []byte("image contents")
	a := obj{"sessionID": "ses_owner", "id": "msg_1:file:1", "messageID": "msg_1", "key": "sha256:one", "type": "image", "mime": "image/png",
		"size": obj{"width": 101, "height": 98}, "bytes": len(png), "time": obj{"created": 123, "updated": 134}}
	var reads int
	var status int
	repeated := false
	mime := "image/png"
	f.provider.client.Transport = mediaTransport(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/experimental/session/ses_owner/asset":
			if status != 0 {
				w.WriteHeader(status)
				writeJSON(w, obj{"_tag": "ServiceUnavailableError", "message": "Session assets are off. Turn on the session_asset flag.", "service": "session_asset"})
				return
			}
			q := r.URL.Query()
			if q.Get("cursor") == "" || repeated {
				writeJSON(w, obj{"data": []any{}, "cursor": obj{"next": "next"}})
				return
			}
			if q.Get("cursor") != "next" {
				t.Fatal("unexpected asset cursor")
			}
			writeJSON(w, obj{"data": []obj{a}, "cursor": obj{}})
		case "/api/experimental/blob/" + blob + "/content":
			reads++
			w.Header().Set("Content-Type", mime)
			_, _ = w.Write(png)
		default:
			t.Fatal("unexpected resource " + r.URL.Path)
		}
	})
	for _, code := range []int{404, 503} {
		status = code
		if body := f.request(t, 200, "GET", path, nil).Body.String(); !strings.Contains(body, `"supported":false`) || !strings.Contains(body, `"reason"`) {
			t.Fatal(body)
		}
	}
	status = 0
	if body := f.request(t, 200, "GET", path+"?type=image", nil).Body.String(); !strings.Contains(body, `"next":"next"`) {
		t.Fatal(body)
	}
	load := func() obj {
		var view struct{ Assets []obj }
		if err := json.Unmarshal(f.request(t, 200, "GET", path+"?cursor=next", nil).Body.Bytes(), &view); err != nil || len(view.Assets) != 1 {
			t.Fatalf("asset %+v %v", view, err)
		}
		return view.Assets[0]
	}
	if item := load(); item["contentUrl"] != nil || item["unavailableReason"] == nil || item["width"] != float64(101) {
		t.Fatal(item)
	}
	a["blobID"] = blob
	link := str(load()["contentUrl"])
	if !strings.Contains(link, "?message=msg_1&store=v1%3Afirst") {
		t.Fatal("unscoped URL", link)
	}
	bad := strings.Replace(link, blob, other, 1)
	f.request(t, 404, "GET", bad, nil)
	f.request(t, 409, "GET", strings.Replace(link, "first", "old", 1), nil)
	f.request(t, 404, "GET", strings.Replace(link, "msg_1", "msg_2", 1), nil)
	repeated = true
	f.request(t, 502, "GET", link, nil)
	repeated = false
	a["sessionID"] = "ses_other"
	f.request(t, 502, "GET", link, nil)
	a["sessionID"] = "ses_owner"
	a["bytes"] = maxAssetBytes + 1
	if item := load(); item["contentUrl"] != nil || item["unavailableReason"] == nil {
		t.Fatal("oversize file offered")
	}
	f.request(t, 413, "GET", link, nil)
	if reads != 0 {
		t.Fatalf("%d unauthorized reads", reads)
	}
	a["bytes"] = len(png)
	got := f.request(t, 200, "GET", link, nil)
	if reads != 1 || !bytes.Equal(got.Body.Bytes(), png) || got.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("asset bytes or lifetime")
	}
	mime = "image/png-invalid"
	got = f.request(t, 200, "GET", link, nil)
	if got.Header().Get("Content-Disposition") != "attachment" || got.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatal(got.Header())
	}
}
