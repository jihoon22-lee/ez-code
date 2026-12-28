package ade

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepositorySearchUsesHostLoginOnlyWhenSelected(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("HOME", bin)
	t.Setenv("GH_TOKEN", "unused-fixture-secret")
	cmd := filepath.Join(bin, "gh")
	source := `#!/bin/sh
[ -z "$GH_TOKEN" ] && [ "$GH_HOST" = "github.com" ] || exit 1
echo ran > "$HOME/called"
if [ "$1" = repo ]; then
 echo '[{"nameWithOwner":"test/example","description":"Local fixture","isPrivate":true}]'
elif [ "$1" = search ] && [ "$8" = "sample" ]; then
 echo '[{"fullName":"test/sample","isPrivate":false},{"fullName":"../outside"}]'
else
 exit 1
fi
`
	if err := os.WriteFile(cmd, []byte(source), 0700); err != nil {
		t.Fatal(err)
	}
	call := func(body string) *httptest.ResponseRecorder {
		out := httptest.NewRecorder()
		newState().searchRepositories(out, httptest.NewRequest("POST", "/api/github/repositories", strings.NewReader(body)))
		return out
	}
	if out := call(`{"query":"sample"}`); out.Code != 403 {
		t.Fatalf("missing explicit login: %d", out.Code)
	}
	if _, err := os.Stat(filepath.Join(bin, "called")); !os.IsNotExist(err) {
		t.Fatal("called gh without host login selection")
	}
	for _, tc := range []struct{ query, name string }{{"", "test/example"}, {"sample", "test/sample"}} {
		out := call(`{"useGitHubLogin":true,"query":"` + tc.query + `"}`)
		if out.Code != 200 || !strings.Contains(out.Body.String(), tc.name) || strings.Contains(out.Body.String(), "outside") {
			t.Fatalf("unexpected repo list: %d %s", out.Code, out.Body.String())
		}
	}
}
