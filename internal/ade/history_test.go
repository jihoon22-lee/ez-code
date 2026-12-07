package ade

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func historyTestState(t *testing.T, protocol string, handler http.HandlerFunc) (*State, *http.ServeMux) {
	t.Helper()
	native := httptest.NewServer(handler)
	t.Cleanup(native.Close)
	s := newState()
	p := &Provider{Config: Config{ID: "provider", Protocol: protocol}, epoch: "provider-epoch",
		address: native.URL, client: native.Client()}
	s.providers[p.ID] = p
	s.health[p.ID] = Health{API: true}
	for _, id := range []string{"one", "other"} {
		key := p.ID + "~ses_" + id
		ws := Workspace{ID: "ws-" + id, Directory: "/tmp/" + id}
		s.projects[id] = Project{ID: id, Directory: ws.Directory, Workspaces: []Workspace{ws}}
		s.sessions[key] = Session{Key: key, Provider: p.ID, Native: "ses_" + id, Project: id, Workspace: ws.ID}
	}
	block, err := aes.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s.imports.cursor, err = cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	s.revision = 32
	mux := http.NewServeMux()
	s.historyRoutes(mux)
	return s, mux
}

func historyTestGET(mux *http.ServeMux, key, suffix string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/sessions/"+key+"/messages"+suffix, nil))
	return response
}

type historyTestPage struct {
	Messages []Message
	Older    string
	Epoch    string
	Revision uint64
	Offline  bool
}

func historyTestRead(t *testing.T, response *httptest.ResponseRecorder) historyTestPage {
	t.Helper()
	var page historyTestPage
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &page) != nil {
		t.Fatalf("history response %d: %s", response.Code, response.Body)
	}
	return page
}

func TestHistoryV2HiddenPageAndStaleAnchor(t *testing.T) {
	var deleted atomic.Bool
	_, mux := historyTestState(t, "v2", func(w http.ResponseWriter, r *http.Request) {
		path, query := r.URL.Path, r.URL.Query()
		switch path {
		case "/api/session/ses_one/message":
			cursor := query.Get("cursor")
			switch cursor {
			case "":
				if query.Get("order") != "desc" {
					t.Errorf("V2 first page did not request desc")
				}
				fmt.Fprint(w, `{"data":[{"id":"msg_four","type":"idle"},{"id":"msg_three","type":"system"}],"cursor":{"next":"older-one"}}`)
			case "older-one":
				if query.Has("order") {
					t.Errorf("order sent together with V2 cursor")
				}
				fmt.Fprint(w, `{"data":[
				  {"id":"msg_two","type":"assistant","content":[{"type":"text","text":"Second"}]},
				  {"id":"msg_one","type":"user","text":"First"}
				],"cursor":{"next":"older-two"}}`)
			case "older-two":
				fmt.Fprint(w, `{"data":[],"cursor":{}}`)
			default:
				t.Errorf("unexpected Native cursor %s", cursor)
			}
		case "/api/session/ses_one/message/msg_one":
			if deleted.Load() {
				http.NotFound(w, r)
			} else {
				fmt.Fprint(w, `{"data":{"id":"msg_one","type":"user","text":"Edited first"}}`)
			}
		default:
			http.NotFound(w, r)
		}
	})
	first := historyTestRead(t, historyTestGET(mux, "provider~ses_one", "?limit=2"))
	if first.Messages == nil || len(first.Messages) != 0 || first.Older == "" {
		t.Fatalf("invisible native rows hid continuation: %+v", first)
	}
	next := func(cursor string) *httptest.ResponseRecorder {
		return historyTestGET(mux, "provider~ses_one", "?limit=2&cursor="+url.QueryEscape(cursor))
	}
	second := historyTestRead(t, next(first.Older))
	if len(second.Messages) != 2 || second.Messages[0].ID != "msg_one" || second.Messages[1].ID != "msg_two" || second.Older == "" {
		t.Fatalf("incorrect V2 ordering: %+v", second)
	}
	third := historyTestRead(t, next(second.Older))
	if len(third.Messages) != 0 || third.Older != "" {
		t.Fatalf("wrong exact-multiple EOF: %+v", third)
	}
	one := historyTestGET(mux, "provider~ses_one", "/msg_one")
	if one.Code != http.StatusOK || !strings.Contains(one.Body.String(), "Edited first") {
		t.Fatalf("single read = %d: %s", one.Code, one.Body)
	}
	deleted.Store(true)
	if response := next(second.Older); response.Code != http.StatusConflict {
		t.Fatalf("deleted V2 anchor returned %d", response.Code)
	}
	if got := historyTestGET(mux, "provider~ses_one", "/msg_one"); got.Code != http.StatusNotFound {
		t.Fatalf("deleted message returned %d", got.Code)
	}
}

func TestHistoryRejectsResultAfterWorkspaceRemoved(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	s, mux := historyTestState(t, "v1", func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		fmt.Fprint(w, `[{"info":{"id":"msg_hidden","sessionID":"ses_one","role":"user"},"parts":[{"type":"text","text":"private"}]}]`)
	})
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		result <- historyTestGET(mux, "provider~ses_one", "")
	}()
	<-started
	s.mu.Lock()
	delete(s.projects, "one")
	s.mu.Unlock()
	close(release)
	if response := <-result; response.Code != http.StatusConflict || strings.Contains(response.Body.String(), "private") {
		t.Fatalf("stale scoped response: %d %s", response.Code, response.Body)
	}
}

func TestHistoryOfflineAndMalformedInputs(t *testing.T) {
	s, mux := historyTestState(t, "v1", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("offline history contacted Native")
		http.Error(w, "unexpected", http.StatusBadGateway)
	})
	s.health["provider"] = Health{}
	offline := historyTestRead(t, historyTestGET(mux, "provider~ses_one", ""))
	if !offline.Offline || offline.Messages == nil || offline.Revision != 32 {
		t.Fatalf("incorrect offline result %+v", offline)
	}
	if response := historyTestGET(mux, "provider~ses_one", "/msg_one"); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline single = %d", response.Code)
	}
	for _, query := range []string{"?limit=101", "?limit=0", "?limit=1&limit=1", "?cursor=a&cursor=b", "?directory=elsewhere", "?limit=%zz"} {
		if response := historyTestGET(mux, "provider~ses_one", query); response.Code != http.StatusBadRequest {
			t.Fatalf("bad history query accepted (%s): %d", query, response.Code)
		}
	}
}
