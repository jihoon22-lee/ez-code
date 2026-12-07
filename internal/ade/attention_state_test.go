package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestAttentionDeliveryOwnershipAndRecovery(t *testing.T) {
	for _, test := range []struct {
		name     string
		response int
		want     int
	}{
		{"accepted", 204, 204}, {"unknown", 503, 409}, {"invalid", 400, 400},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newState()
			reg, projects, err := openProjects(t.TempDir(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer reg.db.Close()
			s.registry = reg
			if err := s.openProviderCache(); err != nil {
				t.Fatal(err)
			}
			project := projects[0]
			ws := project.Workspaces[0]
			s.projects[project.ID] = project
			var writes atomic.Int32
			started, finish := make(chan struct{}), make(chan struct{})
			native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/session/ses_a":
					writeJSON(w, obj{"data": obj{"id": "ses_a", "location": obj{"directory": ws.Directory}}})
				case "/api/permission/request":
					writeJSON(w, obj{"data": []obj{{"id": "per_1", "sessionID": "ses_a", "action": "read", "resources": []string{"/allowed"}}}})
				case "/api/form":
					writeJSON(w, obj{"data": []obj{}})
				case "/api/session/ses_a/permission/per_1/reply":
					if r.Method != http.MethodPost {
						t.Errorf("unexpected method %s", r.Method)
					}
					if writes.Add(1) == 1 {
						close(started)
					}
					<-finish
					w.WriteHeader(test.response)
				default:
					t.Errorf("unexpected Native call %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer native.Close()
			p := &Provider{Config: Config{ID: "p", Protocol: "v2", Profile: t.TempDir()}, epoch: "gen", address: native.URL, client: native.Client()}
			s.providers["p"] = p
			s.controls = map[string]*providerControl{"p": {config: p.Config, lifecycle: "running"}}
			s.health["p"] = Health{Process: true, API: true, Stream: true}
			row := Session{Key: "p~ses_a", Provider: "p", Native: "ses_a", Project: project.ID, Workspace: ws.ID}
			s.sessions[row.Key] = row
			scope := p.inWorkspace(project.ID, ws)
			reqs, err := scope.attentionRequests(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			s.syncAttention(scope, reqs, true, nil)
			key := attentionKey{row.Key, "permission", "per_1"}
			version := s.inbox[key].Version
			mux := http.NewServeMux()
			s.attentionRoutes(mux, context.Background())
			post := func(target, epoch, version string) int {
				body, _ := json.Marshal(obj{"epoch": epoch, "version": version, "action": "once"})
				r := httptest.NewRequest("POST", "/api/sessions/"+target+"/attention/permission/per_1", bytes.NewReader(body))
				result := httptest.NewRecorder()
				mux.ServeHTTP(result, r)
				return result.Code
			}
			if post("p~missing", "gen", version) != 404 || post(row.Key, "stale", version) != 409 || post(row.Key, "gen", "old") != 409 || writes.Load() != 0 {
				t.Fatal("invalid ownership or version reached Native")
			}
			done := make(chan int, 1)
			go func() { done <- post(row.Key, "gen", version) }()
			waitForRefresh(t, started)
			conflict := post(row.Key, "gen", version)
			close(finish)
			result := waitForRefresh(t, done)
			if conflict != 409 || result != test.want || writes.Load() != 1 {
				t.Fatalf("race: first %d second %d native writes %d", result, conflict, writes.Load())
			}
			s.syncAttention(scope, reqs, true, nil)
			if test.name == "accepted" && s.inbox[key] != nil {
				t.Fatal("late Native snapshot revived accepted request")
			}
			if test.name == "invalid" && (s.inbox[key].Status != "pending" || s.deliveries[key] != "") {
				t.Fatal("a definitive validation rejection must allow correction")
			}

			if test.name == "unknown" {
				if s.inbox[key].Status != "uncertain" {
					t.Fatal("unknown delivery was exposed as pending")
				}
				if post(row.Key, "gen", version) != 409 || writes.Load() != 1 {
					t.Fatal("unknown delivery resubmitted")
				}
				// A new daemon must not deliver the same request a second time.
				restored := newState()
				restored.registry = reg
				if _, err := restored.restoreProvider(p, &providerControl{}); err != nil || restored.deliveries[key] != "uncertain" {
					t.Fatalf("missing persisted delivery marker: %v", err)
				}
			}
			s.syncAttention(scope, nil, true, nil)
			var count int
			if err := reg.db.QueryRow("SELECT COUNT(*) FROM attention_delivery").Scan(&count); err != nil || count != 0 {
				t.Fatalf("settled receipt not released: %v %d", err, count)
			}
		})
	}
}
