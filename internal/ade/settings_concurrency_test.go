package ade

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func testConfigVersion(t *testing.T, handler http.Handler, path string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	var data struct{ Version string }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &data) != nil || data.Version == "" {
		t.Fatalf("no editable version from %s (%d)", path, rec.Code)
	}
	return data.Version
}

func configWriteBody(t *testing.T, handler http.Handler, path, file, content string) *bytes.Reader {
	t.Helper()
	version := testConfigVersion(t, handler, path+"?file="+file)
	b, err := json.Marshal(obj{"file": file, "content": content, "version": version})
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(b)
}

func TestConfigVersionsPreserveJSONCAndDetectChanges(t *testing.T) {
	f := newNativeConfigFixture(t, Config{NativeConfig: "team.jsonc"})
	const route = "/api/providers/p1/config"
	const original = "{\r\n// team\r\n\"z\": \"https://example.test/a//b\", /* keep */ \"a\": 12345678901234567890,\r\n}\r\n"
	path := f.file("team.jsonc", original)
	read := f.call("GET", route, nil)
	if !strings.Contains(read.Body.String(), `"name":"team.jsonc"`) || !strings.Contains(read.Body.String(), `"format":"jsonc"`) {
		t.Fatal("missing config format and name")
	}
	version := testConfigVersion(t, f.mux, route)
	check := func(v, body string, status int) {
		t.Helper()
		got := f.call("PUT", route, obj{"content": body, "version": v})
		if got.Code != status {
			t.Fatalf("write status %d, want %d: %s", got.Code, status, got.Body)
		}
	}
	check("", original, http.StatusPreconditionRequired)
	check(version, "{} trailing", 400)
	check(version, "/* unfinished {}", 400)
	check(version, "[1,2]", 400)
	next := strings.Replace(original, "/a//b", "/second//b", 1)
	check(version, next, 200)
	check(version, "{}", 409)
	if raw, err := os.ReadFile(path); err != nil || string(raw) != next {
		t.Fatalf("comment, URL, number, line endings or key order changed: %q", raw)
	}
	version = testConfigVersion(t, f.mux, route)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check(version, original, 409)
	missing := testConfigVersion(t, f.mux, route)
	f.file("team.jsonc", "{}\n")
	check(missing, original, 409)
	version = testConfigVersion(t, f.mux, route)
	f.file("other.jsonc", "{}\n")
	if w := f.call("PATCH", "/api/providers/p1", obj{"nativeConfig": "other.jsonc"}); w.Code != 200 {
		t.Fatalf("repoint config: %d %s", w.Code, w.Body)
	}
	check(version, original, 409)
}

func TestConfigVersionsSerializeSameSource(t *testing.T) {
	f := newNativeConfigFixture(t, Config{NativeConfig: "test.json"})
	f.file("test.json", "{}")
	const route = "/api/providers/p1/config"
	version := testConfigVersion(t, f.mux, route)
	for _, value := range []string{"{} {}", "{} syntax", "[]", "null", "{/*comment*/}"} {
		if w := f.call("PUT", route, obj{"content": value, "version": version}); w.Code != 400 {
			t.Fatalf("invalid JSON %q accepted", value)
		}
	}
	replies := make(chan int, 2)
	for _, value := range []string{`{"x":1}`, `{"x":2}`} {
		payload, _ := json.Marshal(obj{"content": value, "version": version})
		go func() {
			rec := httptest.NewRecorder()
			f.mux.ServeHTTP(rec, httptest.NewRequest("PUT", route, bytes.NewReader(payload)))
			replies <- rec.Code
		}()
	}
	a, b := <-replies, <-replies
	if !(a == 200 && b == 409 || b == 200 && a == 409) {
		t.Fatalf("concurrent responses %d, %d", a, b)
	}
}
