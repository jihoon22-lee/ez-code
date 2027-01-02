package ade

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ez-code/internal/tasks"
)

// routesBesideTheSweep are the routes of the Daemon that the sweep below
// does not send, each with the reason.
var routesBesideTheSweep = map[string]string{
	// Registered inline in Serve, where a test cannot reach them; the
	// real-binary sweep of scripts/config-trust-test.py sends them.
	"GET /api/sessions/{key}":                               "inline in Serve",
	"GET /api/sessions/{key}/prompt-receipts/{id}":          "inline in Serve",
	"GET /api/sessions/{key}/native-choices":                "inline in Serve",
	"POST /api/sessions/{key}/prompt-receipts/{id}/abandon": "inline in Serve",
	"GET /api/state":                                        "inline in Serve",
	"GET /api/events":                                       "inline in Serve",
	"PUT /api/events/subscription":                          "inline in Serve",
	"GET /api/search":                                       "inline in Serve",
	"POST /api/github/repositories":                         "inline in Serve",
	"POST /api/providers/{id}/{action}":                     "starts and stops the Provider the sweep sends through",
	"DELETE /api/providers/{id}":                            "removes the Provider the sweep sends through",
	"DELETE /api/projects/{project}":                        "leaves the Project the sweep is about; see TestNativeIsToldToDropAFolderTheDaemonWouldNotAskAbout",
	"DELETE /api/projects/{project}/workspaces/{workspace}": "leaves the workspace the sweep is about",
	"POST /api/projects/{project}/removal":                  "leaves the Project or the workspace the sweep is about",
}

// daemonRoutes lists the route patterns the Daemon's source registers.
func daemonRoutes(t *testing.T) []string {
	t.Helper()
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	pattern := regexp.MustCompile(`HandleFunc\("((?:GET|POST|PUT|PATCH|DELETE) /api/[^"]*)"`)
	var routes []string
	for _, source := range sources {
		if strings.HasSuffix(source, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range pattern.FindAllStringSubmatch(string(raw), -1) {
			routes = append(routes, match[1])
		}
	}
	slices.Sort(routes)
	routes = slices.Compact(routes)
	if len(routes) < 100 {
		t.Fatalf("only %d routes were found in the source", len(routes))
	}
	return routes
}

// A request reaches Native only through Provider.request, where the gate
// is: the Native double hears of no request the gate did not see. Every
// route of the Daemon is sent, with each method, for a session and a
// workspace of a Project without the answer, and none of them reaches
// a config-reading Provider about that Project. The same routes with
// the answer do reach it, so the sweep is not empty.
func TestEveryRouteReachesNativeOnlyThroughTheGate(t *testing.T) {
	f := newTrustFixture(t)
	// Readiness checks all running Providers. Give the one started
	// without project config a separate recorder, so its status probes
	// cannot be mistaken for requests to the config-reading Provider.
	plain := &trustNative{}
	server := httptest.NewServer(plain)
	t.Cleanup(server.Close)
	f.plain.address, f.plain.client = server.URL, server.Client()
	root := t.TempDir()
	held := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "held"))}))
	mine := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "mine")), "trust": true}))
	f.s.save(f.reads.inWorkspace(held.ID, held.Workspaces[0]), obj{"id": "ses_held", "title": "held"}, "", nil)
	f.s.save(f.reads.inWorkspace(mine.ID, mine.Workspaces[0]), obj{"id": "ses_mine", "title": "mine"}, "", nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mux := http.NewServeMux()
	s := f.s
	lookup := s.sessionLookup
	var err error
	if s.push, err = openPush(root, s.registry.db, s.note, false); err != nil {
		t.Fatal(err)
	}
	if s.telemetry, err = openTelemetry(root, "test", s.registry.db, s.note); err != nil {
		t.Fatal(err)
	}
	s.schedules = newScheduler(s, s.registry.db, nil)
	s.tasks = newTaskService(s, s.registry.db, nil)
	s.commands = newCommandService(s, s.registry.db, nil)
	s.pulls = newPullService(s, nil)
	s.providerCRUDRoutes(mux, ctx, "", "")
	s.contextInspectorRoutes(mux)
	s.projectRoutes(mux, ctx)
	s.removalRoutes(mux)
	s.importRoutes(mux)
	s.executionRoutes(mux)
	s.progressRoutes(mux)
	s.historyRoutes(mux)
	s.exportRoutes(mux)
	s.managedTrees.routes(mux)
	s.surfaces.routes(mux)
	s.insightRoutes(mux)
	s.usageRoutes(mux)
	s.pricingBudgetRoutes(mux)
	s.onboardingRoutes(mux)
	s.updaterRoutes(mux)
	s.diagnosticsRoutes(mux)
	s.storeRoutes(mux)
	s.sharedRoutes(mux)
	s.telemetry.routes(mux)
	s.push.routes(mux)
	s.schedules.routes(mux)
	s.tasks.routes(mux)
	s.commands.routes(mux)
	s.flowRoutes(mux)
	s.pulls.routes(mux)
	s.presetRoutes(mux)
	s.snippetRoutes(mux)
	s.a2aRoutes(mux)
	s.terminalRoutes(mux)
	s.fileRoutes(mux)
	s.gitRoutes(mux)
	s.checkpointRoutes(mux)
	s.githubRoutes(mux, publicGitHub())
	s.attentionRoutes(mux, ctx)
	s.boundaryRoutes(mux)
	s.transferRoutes(mux)
	s.savedGrantRoutes(mux)
	mux.HandleFunc("POST /api/sessions", s.createSessionRoute(ctx))
	s.queueRoutes(mux, lookup)
	s.composerRoutes(mux, lookup)
	s.managementRoutes(mux, lookup)
	s.sessionControlRoutes(ctx, mux, lookup)
	mux.HandleFunc("POST /api/sessions/{key}/prompt", s.promptRoute(ctx, lookup))
	s.stopRoutes(ctx, mux, lookup)

	// Only count requests using this fixture's clients. Wait for the
	// async idle checks before comparing what each route sent.
	s.lifetime = ctx
	s.receiptIdle = time.Millisecond
	var passed atomic.Int64
	for _, p := range []*Provider{f.reads, f.plain} {
		observedNativeClients.Store(p.client, &passed)
		t.Cleanup(func() { observedNativeClients.Delete(p.client) })
	}

	// The banner and opening Settings are local reads. Only the
	// explicit readiness check in the sweep should contact Native.
	for _, path := range []string{"/api/system/updates/state", "/api/system/updates?summary=1"} {
		f.native.forget()
		plain.forget()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || passed.Load() != 0 || len(f.native.sent(""))+len(plain.sent("")) != 0 {
			t.Errorf("%s: status %d, Native requests %d", path, rec.Code, passed.Load())
		}
	}

	type target struct {
		project Project
		key     string
	}
	fill := func(route string, to target) (string, string) {
		method, pattern, _ := strings.Cut(route, " ")
		values := map[string]string{"key": to.key, "workspace": to.project.Workspaces[0].ID, "project": to.project.ID}
		path := regexp.MustCompile(`\{(\w+)\}`).ReplaceAllStringFunc(pattern, func(name string) string {
			name = strings.Trim(name, "{}")
			if value, ok := values[name]; ok {
				return url.PathEscape(value)
			}
			if name == "id" && strings.HasPrefix(pattern, "/api/providers/") {
				return "reads"
			}
			switch name {
			case "kind":
				return "usage"
			case "task": // of its own: the sweep deletes tasks too
				task, err := s.tasks.store.Create(ctx, to.project.Directory, to.project.Name, byUser, tasks.Draft{Title: "sweep"})
				if err != nil {
					t.Fatal(err)
				}
				return task.ID
			}
			return "none"
		})
		return method, path
	}
	// The routes decode their bodies strictly, so each shape a route takes
	// is sent on its own.
	bodies := func(to target) []string {
		native := strings.TrimPrefix(to.key, "reads~")
		ws := to.project.Workspaces[0].ID
		return []string{"{}",
			jsonText(obj{"text": "hello", "requestID": "0123456789abcdef0123456789abcdef"}),
			jsonText(obj{"provider": "reads", "project": to.project.ID, "workspace": ws, "model": "demo/demo", "agent": "build", "title": "sweep"}),
			jsonText(obj{"provider": "reads", "epoch": "gen", "items": []obj{{"directory": to.project.Directory, "native": native}}}),
			jsonText(obj{"directory": to.project.Directory}),
			jsonText(obj{"action": "fork"}),
			jsonText(obj{"requestId": "0123456789abcdef0123456789abcdef", "provider": "reads", "workspace": ws, "model": "demo/demo", "agent": "build"}),
		}
	}
	queries := func(to target) []string {
		ws := url.QueryEscape(to.project.Workspaces[0].ID)
		return []string{"", "?workspace=" + ws + "&provider=reads&project=" + url.QueryEscape(to.project.ID)}
	}
	// heard and gated count what reached the double and what passed the
	// gate, over every request sent.
	var heard, gated int
	send := func(route string, to target) (reached bool) {
		method, path := fill(route, to)
		for _, query := range queries(to) {
			for _, body := range append([]string{""}, bodies(to)...) {
				if (method == http.MethodGet) != (body == "") {
					continue
				}
				f.native.forget()
				plain.forget()
				before := passed.Load()
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(method, path+query, strings.NewReader(body)).WithContext(ctx)
				req.Header.Set("Content-Type", "application/json")
				mux.ServeHTTP(rec, req)
				eventually(t, "route's Native follow-up to end", func() bool {
					s.mu.Lock()
					defer s.mu.Unlock()
					return len(s.submitting) == 0
				})
				// Check every variant before clearing either recorder, including
				// reads of global state made while a trusted project is selected.
				if about := append(f.native.about(held.Directory), f.native.about("ses_held")...); len(about) != 0 {
					t.Errorf("%s reached the config reader without trust:\n%s", route, strings.Join(about, "\n"))
				}
				if route == "GET /api/system/updates" {
					probes := plain.about(held.Directory)
					if len(probes) == 0 {
						t.Error("readiness did not check pending requests of the config-free Provider")
					}
					for _, probe := range probes {
						if !strings.HasPrefix(probe, "GET /api/permission/request?") && !strings.HasPrefix(probe, "GET /api/form?") {
							t.Errorf("unexpected readiness request: %s", probe)
						}
					}
				}
				read := len(f.native.sent(""))
				got := read + len(plain.sent(""))
				count := int(passed.Load() - before)
				if got != count {
					t.Errorf("%s: Native heard %d requests and the gate saw %d", route, got, count)
				}
				gated += count
				heard += got
				reached = reached || read > 0
			}
		}
		return reached
	}

	routes := daemonRoutes(t)
	var swept, reachedForMine []string
	for _, route := range routes {
		method, pattern, _ := strings.Cut(route, " ")
		if _, beside := routesBesideTheSweep[route]; beside {
			continue
		}
		_, registered := mux.Handler(httptest.NewRequest(method, regexp.MustCompile(`\{\w+\}`).ReplaceAllString(pattern, "x"), nil))
		if registered != route {
			t.Errorf("%s is neither in the sweep nor beside it (matched %q)", route, registered)
			continue
		}
		swept = append(swept, route)
		if send(route, target{mine, "reads~ses_mine"}) {
			reachedForMine = append(reachedForMine, route)
		}
		send(route, target{held, "reads~ses_held"})
	}
	// Each request the two doubles heard passed the gate.
	if heard == 0 || heard != gated {
		t.Errorf("Native heard %d requests and the gate saw %d", heard, gated)
	}
	t.Logf("swept %d routes; %d of them reached Native for a Project with the answer, %d requests in all", len(swept), len(reachedForMine), heard)
	for _, route := range []string{
		"GET /api/sessions/{key}/messages", "GET /api/sessions/{key}/extensions", "GET /api/sessions/{key}/context-usage",
		"GET /api/sessions/{key}/export", "POST /api/sessions/{key}/prompt", "POST /api/sessions/{key}/interrupt",
		"POST /api/sessions", "POST /api/import", "POST /api/projects/{project}/tasks/{task}/assign", "GET /api/workspaces/{workspace}/extensions", "GET /api/providers/{id}/skills/{name}",
		"GET /api/projects/{project}/removal",
	} {
		if !slices.Contains(reachedForMine, route) {
			t.Errorf("%s did not reach Native for a Project with the answer, so the sweep says nothing of it", route)
		}
	}
}
