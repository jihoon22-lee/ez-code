package ade

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestMediaContractStatusWhileProviderChanges(t *testing.T) {
	f := newMediaFixture(t)
	f.mux.HandleFunc("GET /ipc/native-contract", f.nativeContractStatus)
	f.provider.requests = &uncontractedRequests{}
	f.provider.requests.note("POST", "/fixture/not-declared")
	f.provider.requests.note("POST", "/fixture/not-declared")
	f.providers["second"] = &Provider{Config: Config{ID: "second", Version: "2.4.3"}, upstream: true}
	status := f.request(t, 200, "GET", "/ipc/native-contract", nil)
	var result struct {
		Providers []struct {
			ID           string
			Uncontracted []string
		}
	}
	if status.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(status.Body.Bytes(), &result) != nil ||
		len(result.Providers) != 2 || result.Providers[0].ID != "oc" || len(result.Providers[0].Uncontracted) != 1 ||
		result.Providers[1].ID != "second" || len(result.Providers[1].Uncontracted) != 0 {
		t.Fatalf("status %s", status.Body)
	}
	f.request(t, 404, "GET", "/ipc/native-contract?schema=gone", nil)
	online := true
	f.provider.client.Transport = mediaTransport(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != nativeSchemaPath {
			t.Fatal(r.URL)
		}
		if !online {
			w.WriteHeader(503)
			return
		}
		writeJSON(w, obj{"openapi": "3.1.0"})
	})
	served := f.request(t, 200, "GET", "/ipc/native-contract?schema=oc", nil)
	if served.Header().Get("Content-Type") != "application/json" || strings.TrimSpace(served.Body.String()) != `{"openapi":"3.1.0"}` {
		t.Fatal("schema altered")
	}
	online = false
	f.request(t, 502, "GET", "/ipc/native-contract?schema=oc", nil)
}

func TestMediaControlsWhileAgentIsOffline(t *testing.T) {
	f := newMediaFixture(t)
	f.providerUXRoutes(f.mux)
	f.provider.Protocol = protocolOMPACP
	// Version strings are comparable only within a protocol.
	f.provider.Version = "2.6.3"
	f.controls["oc"].config = f.provider.Config
	f.health["oc"] = Health{}
	for _, path := range []string{"/quota", "/agent-extensions"} {
		f.request(t, 404, "GET", "/api/providers/absent"+path, nil)
		if got := f.request(t, 200, "GET", mediaRoot+path, nil).Body.String(); !strings.Contains(got, `"online":false`) || !strings.Contains(got, `"supported":true`) {
			t.Fatal(got)
		}
	}
	toggle := mediaRoot + "/agent-extensions/diagnostic"
	f.request(t, 409, "PATCH", toggle, obj{"enabled": true})
	f.health["oc"] = Health{API: true, Process: true, Stream: true}
	f.request(t, 409, "GET", mediaRoot+"/audio/models"+mediaScope, nil)
	f.request(t, 400, "PATCH", mediaRoot+"/agent-extensions/%20", obj{})
	f.request(t, 400, "PATCH", toggle, obj{"unknown": true})
	status := 503
	f.provider.client.Transport = mediaTransport(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/plugin" && r.URL.Query().Get("cwd") != f.root {
			t.Fatal("extension probe lost its workspace")
		}
		if status == 503 {
			w.WriteHeader(status)
			return
		}
		if status == 200 {
			writeJSON(w, obj{"data": obj{}})
			return
		}
		_, _ = w.Write([]byte("{"))
	})
	f.request(t, 502, "GET", mediaRoot+"/agent-extensions"+mediaScope, nil)
	f.request(t, 502, "PATCH", toggle, obj{"enabled": false})
	f.request(t, 200, "GET", mediaRoot+"/quota", nil)
	status = 0
	f.request(t, 502, "GET", mediaRoot+"/agent-extensions"+mediaScope, nil)
	f.request(t, 200, "GET", mediaRoot+"/quota", nil)
	status = 200
	if rr := f.request(t, 200, "GET", mediaRoot+"/quota", nil); !strings.Contains(rr.Body.String(), `"reports":[]`) {
		t.Fatal(rr.Body)
	}
	f.provider.client.Transport = mediaTransport(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, obj{"data": nil})
	})
	if rr := f.request(t, 200, "GET", mediaRoot+"/agent-extensions"+mediaScope, nil); !strings.Contains(rr.Body.String(), `"extensions":[]`) {
		t.Fatal(rr.Body)
	}
}

func TestMediaContentFailureCannotMasqueradeAsDownload(t *testing.T) {
	f := newMediaFixture(t)
	const assets = "/api/sessions/oc~ses_owner/assets"
	const blob = "blob_abcd1234ef56ABCDEFGHIJKLMN"
	const content = assets + "/" + blob + "/content"
	f.request(t, 404, "GET", "/api/sessions/oc~ses_absent/assets", nil)
	f.request(t, 404, "GET", "/api/sessions/oc~ses_absent/assets/"+blob+"/content", nil)
	f.provider.Version = "2.5.1"
	f.request(t, 404, "GET", content, nil)
	f.provider.Version = "2.6.3"
	asset := obj{"id": "1", "sessionID": "ses_owner", "messageID": "msg_1", "key": "key", "blobID": blob, "bytes": 4}
	status := 503
	invalid := true
	f.provider.client.Transport = mediaTransport(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/asset") {
			if invalid {
				writeJSON(w, obj{"data": false})
				return
			}
			writeJSON(w, obj{"data": []obj{asset}})
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", "2")
		w.WriteHeader(status)
		_, _ = w.Write([]byte("xx"))
	})
	f.request(t, 502, "GET", assets, nil)
	invalid = false
	f.request(t, 502, "GET", content, nil)
	status = 200
	f.request(t, 502, "GET", content, nil)
	f.request(t, 400, "GET", assets+"/badnotpath/content", nil)
}
