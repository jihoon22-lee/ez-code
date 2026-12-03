package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestActualPinnedScopedNativeReview(t *testing.T) {
	root := os.Getenv("EZ_REVIEW_REAL_ROOT")
	if root == "" {
		t.Skip("requires disposable pinned Native profiles")
	}
	home, err := os.UserHomeDir()
	resolved, resolveErr := filepath.EvalSymlinks(root)
	if err != nil || resolveErr != nil || resolved != root || !filepath.IsAbs(root) || root != os.Getenv("EZ_CODE_INSTANCE_ROOT") || root == filepath.Join(home, ".local/share/ez-code-dev") {
		t.Fatal("requires a private test root")
	}
	raw, err := os.ReadFile(filepath.Join(root, "providers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var configs []Config
	if err := json.Unmarshal(raw, &configs); err != nil {
		t.Fatal(err)
	}
	workspace := Workspace{ID: "review-workspace", Directory: filepath.Join(root, "test-workspaces/demo")}
	if err := os.WriteFile(filepath.Join(workspace.Directory, "review.txt"), []byte("A reviewed file sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range configs {
		t.Run(c.Protocol, func(t *testing.T) {
			if !strings.HasPrefix(c.Profile, root+"/profiles/") || c.NativeConfig != "" {
				t.Fatal("review probe requires managed scratch profiles")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			socketDir, err := os.MkdirTemp("/tmp", "ez-review-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(socketDir)
			socket := filepath.Join(socketDir, "broker.sock")
			unixListener, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			secret := token()
			state := newState()
			state.projects["review-project"] = Project{ID: "review-project", Workspaces: []Workspace{workspace}}
			issuers := map[string]nativeWorkflowIssuer{}
			proposals := make(chan nativeWorkflowCall, 4)
			admission := nativeWorkflowAdmission{
				lookup: func(_ context.Context, scoped *Provider, sid string) (nativeWorkflowIssuer, error) {
					state.mu.Lock()
					defer state.mu.Unlock()
					issuer, ok := issuers[sid]
					if !ok || scoped.workspaceID != workspace.ID || scoped.projectID != "review-project" {
						return nativeWorkflowIssuer{}, errors.New("inactive review child")
					}
					return issuer, nil
				},
				propose: func(_ context.Context, scoped *Provider, issuer nativeWorkflowIssuer, call nativeWorkflowCall, in nativeDelegationRequest) (string, error) {
					if in.Target != "approved_fixture_alias" || in.Goal != "Review the harmless fixture" {
						return "", errors.New("target not approved")
					}
					if issuer.Spec.TaskID != "approved_delegate" || call.ID != "call_review_fixture" || call.Message == "" || call.Epoch != scoped.epoch {
						t.Error("delegation did not identify the exact trusted running Native call")
						return "", errors.New("wrong Native origin")
					}
					proposals <- call
					return "Approved target fixture acknowledged", nil
				},
			}
			mux := http.NewServeMux()
			broker := &http.Server{Handler: mux, ConnContext: surfaceConnContext}
			defer broker.Close()
			go broker.Serve(unixListener)
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model    string
					Messages []obj
					Tools    []obj
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				var text, toolResult string
				for _, msg := range body.Messages {
					switch msg["role"] {
					case "user":
						text = fmt.Sprint(msg["content"])
					case "tool":
						toolResult = fmt.Sprint(msg["content"])
					}
				}
				forced := strings.Contains(text, "forced_native_shell")
				delegated := strings.Contains(text, "approved_delegate") || strings.Contains(text, "unknown_delegate")
				wrongTarget := strings.Contains(text, "unknown_delegate")
				names := make([]string, 0, len(body.Tools))
				for _, tool := range body.Tools {
					names = append(names, str(object(tool["function"])["name"]))
				}
				slices.Sort(names)
				want := []string{"ez_review"}
				if delegated {
					want = []string{"ez_delegate", "ez_review"}
				}
				if !slices.Equal(names, want) {
					t.Errorf("pinned visible tools = %v, want %v", names, want)
				}
				result := "Scoped Native result"
				delta := obj{"content": result}
				finish := "stop"
				if toolResult == "" {
					tool := "ez_review"
					input := obj{"operation": "read", "path": "review.txt"}
					if delegated {
						tool = "ez_delegate"
						input = obj{"target": "approved_fixture_alias", "goal": "Review the harmless fixture"}
						if wrongTarget {
							input["target"] = "unapproved_fixture_alias"
						}
					}
					if forced {
						tool = "bash"
						if c.Protocol == "v2" {
							tool = "shell"
						}
						input = obj{"command": "printf harmless > denied.txt", "description": "Harmless review fixture"}
					}
					args, _ := json.Marshal(input)
					delta = obj{"tool_calls": []obj{{"index": 0, "id": "call_review_fixture", "type": "function", "function": obj{"name": tool, "arguments": string(args)}}}}
					finish = "tool_calls"
				} else if !forced {
					want := "A reviewed file sentinel"
					if delegated {
						want = "Approved target fixture acknowledged"
					}
					if wrongTarget {
						want = "The app did not confirm a delegated task."
					}
					if !strings.Contains(toolResult, want) {
						t.Errorf("broker tool response absent")
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				for i, change := range []obj{{"role": "assistant"}, delta, {}} {
					var outcome any
					if i == 2 {
						outcome = finish
					}
					chunk := obj{"id": "chatcmpl-review-fixture", "object": "chat.completion.chunk", "model": body.Model,
						"created": 1, "choices": []obj{{"index": 0, "delta": change, "finish_reason": outcome}}}
					raw, _ := json.Marshal(chunk)
					fmt.Fprintf(w, "data: %s\n\n", raw)
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer model.Close()
			p, err := startProviderWithBridge(ctx, c, workspace.Directory, model.URL+"/v1", func(context.Context, *Provider) (string, string, error) { return socket, secret, nil })
			if err != nil {
				t.Fatal(err)
			}
			defer func() { cancel(); <-p.exited }()
			state.mu.Lock()
			state.providers[p.ID] = p
			state.health[p.ID] = Health{API: true}
			state.mu.Unlock()
			state.surfaces.registerNativeWorkflowRoutes(mux, p, secret, admission)
			transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			}}
			defer transport.CloseIdleConnections()
			for _, endpoint := range []string{"/native/review", "/native/delegate"} {
				request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://broker"+endpoint, bytes.NewReader([]byte("{}")))
				if err != nil {
					t.Fatal(err)
				}
				request.Header.Set("Authorization", "Bearer "+secret)
				response, err := (&http.Client{Transport: transport}).Do(request)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = io.Copy(io.Discard, response.Body)
				_ = response.Body.Close()
				if response.StatusCode != http.StatusUnauthorized {
					t.Fatalf("non-provider Unix peer accepted: %d", response.StatusCode)
				}
			}
			p = p.inWorkspace("review-project", workspace)
			deadline := time.Now().Add(28 * time.Second)
			for {
				catalog, err := p.discoverChoices(ctx)
				if err == nil && slices.Contains(catalog.agents, "build") && slices.Contains(catalog.models, "demo/demo") {
					p.catalog.Store(catalog)
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("catalog unavailable: %v", err)
				}
				time.Sleep(100 * time.Millisecond)
			}
			if capability := p.nativeReviewCapability(); !capability.Available {
				t.Fatalf("review capability unavailable: %+v", capability)
			}
			for _, scene := range []string{"scoped_workspace_read", "approved_delegate", "unknown_delegate", "forced_native_shell"} {
				spec := nativeHandoffSpec{TaskID: scene, Title: scene, Agent: "build", Model: "demo/demo", Text: scene,
					IntentAt: time.Now().UnixMilli(), ReviewOnly: true, AllowDelegation: strings.HasSuffix(scene, "_delegate")}
				target, err := p.prepareHandoff(spec)
				if err != nil {
					t.Fatal(err)
				}
				target, err = p.createHandoff(ctx, spec, target)
				if err != nil {
					t.Fatalf("create %s: %v", scene, err)
				}
				state.mu.Lock()
				issuers[target.Session] = nativeWorkflowIssuer{Spec: spec, Target: target}
				key := p.ID + "~" + target.Session
				state.sessions[key] = Session{Key: key, Native: target.Session, Provider: p.ID, Project: p.projectID, Workspace: p.workspaceID}
				state.mu.Unlock()
				if _, err := p.sendHandoff(ctx, spec, target); err != nil {
					t.Fatalf("dispatch %s: %v", scene, err)
				}
				_ = waitHandoffActual(t, p, ctx, spec, target)
				if scene == "forced_native_shell" {
					if _, err := os.Stat(filepath.Join(workspace.Directory, "denied.txt")); !os.IsNotExist(err) {
						t.Fatalf("forced native shell mutated workspace: %v", err)
					}
					continue
				}
				select {
				case <-proposals:
					if scene != "approved_delegate" {
						t.Fatal("unexpected delegation proposal")
					}
				default:
					if scene == "approved_delegate" {
						t.Fatal("Native callback did not reach the scheduler proposal hook")
					}
				}
			}
		})
	}
}
