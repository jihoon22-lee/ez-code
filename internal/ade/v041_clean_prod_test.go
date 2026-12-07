package ade

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestV041ProductionModeHasNoFakeDemoProjectOrModel(t *testing.T) {
	// 1. Fresh DB opened with demo="" (production mode) starts with zero fake 'demo' projects.
	root := t.TempDir()
	reg, projects, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	if len(projects) != 0 {
		t.Fatalf("expected 0 projects in production mode, got %+v", projects)
	}

	// 2. Provider V2 configure("") never emits fake 'demo/demo' provider or model.
	p := &Provider{Config: Config{Protocol: "v2"}}
	raw, err := json.Marshal(p.configure(""))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "demo/demo") || strings.Contains(string(raw), "Local Demo") {
		t.Fatalf("production configure() leaked fake demo model: %s", raw)
	}

	// 3. Test/demo mode configure("http://127.0.0.1:9999/v1") still works for isolated tests.
	rawTest, err := json.Marshal(p.configure("http://127.0.0.1:9999/v1"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawTest), "demo/demo") {
		t.Fatalf("test configure() missing demo/demo fixture: %s", rawTest)
	}
}
