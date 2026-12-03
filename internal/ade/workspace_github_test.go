package ade

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceGitHubPublicListsDetailsAndLoginFailure(t *testing.T) {
	dir := t.TempDir()
	lifecycleGit(t, "-C", dir, "init", "-q")
	lifecycleGit(t, "-C", dir, "remote", "add", "origin", "https://fixture-user@github.com/demo/project.git")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Accept") != "application/vnd.github+json" {
			t.Errorf("unexpected public API request")
		}
		switch r.URL.Path {
		case "/repos/demo/project/issues":
			if r.URL.Query().Get("state") != "closed" || r.URL.Query().Get("page") != "2" {
				t.Errorf("query %s", r.URL.RawQuery)
			}
			writeJSON(w, []obj{{"number": 7, "title": "issue", "body": "detail only", "state": "closed", "user": obj{"login": "reader"}}, {"number": 8, "title": "not an issue", "pull_request": obj{}}})
		case "/repos/demo/project/pulls/8":
			writeJSON(w, obj{"number": 8, "title": "pull", "body": "<test>", "state": "open", "html_url": "https://untrusted.invalid/path"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := newState()
	s.projects["project"] = Project{ID: "project", Directory: dir, Workspaces: []Workspace{{ID: "workspace", Directory: dir}}}
	mux := http.NewServeMux()
	s.githubRoutes(mux, githubViewer{server.URL, server.Client()})
	call := func(scope, kind, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/workspaces/"+scope+"/github/"+kind, strings.NewReader(body)))
		return w
	}
	list := call("workspace", "issues", `{"state":"closed","page":2}`)
	if list.Code != 200 || strings.Contains(list.Body.String(), "not an issue") || strings.Contains(list.Body.String(), "fixture-user") || strings.Contains(list.Body.String(), "detail only") {
		t.Fatal(list.Code, list.Body.String())
	}
	var result struct {
		Repository string
		Items      []struct{ Title, Author string }
	}
	if json.Unmarshal(list.Body.Bytes(), &result) != nil || result.Repository != "demo/project" || len(result.Items) != 1 || result.Items[0].Author != "reader" {
		t.Fatalf("unexpected list %+v", result)
	}
	detail := call("workspace", "pulls", `{"number":8}`)
	var record struct{ Item struct{ Body, URL string } }
	if detail.Code != 200 || json.Unmarshal(detail.Body.Bytes(), &record) != nil || record.Item.Body != "<test>" || record.Item.URL != "https://github.com/demo/project/pull/8" {
		t.Fatal(detail.Code, detail.Body.String())
	}
	if call("wrong", "issues", "{}").Code != 404 || call("workspace", "bad", "{}").Code != 404 || call("workspace", "issues", `{"page":-1}`).Code != 400 {
		t.Fatal("invalid scopes and parameters should be rejected")
	}
	fake := t.TempDir()
	if err := os.WriteFile(filepath.Join(fake, "gh"), []byte("#!/bin/sh\necho fake-secret >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fmt.Sprintf("%s:%s", fake, os.Getenv("PATH")))
	failure := call("workspace", "issues", `{"useGitHubLogin":true}`)
	if failure.Code != 502 || strings.Contains(failure.Body.String(), "fake-secret") {
		t.Fatal(failure.Code, failure.Body.String())
	}
}
