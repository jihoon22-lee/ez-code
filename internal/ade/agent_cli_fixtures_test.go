package ade

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The recordings come from logged-in CLIs, so a careless refresh could publish an account name or a home directory.
func TestAgentCLIFixturesHoldNoPersonalData(t *testing.T) {
	files, err := filepath.Glob("testdata/agent-cli/*.jsonl")
	if err != nil || len(files) < 3 {
		t.Fatalf("fixtures = %v, %v", files, err)
	}
	private := regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+\.[a-z]{2,}|/home/[^u/"]|/home/u[^s]|/Users/|/var/tmp|"(?:email|organization|planType|subscriptionType|credits|installationId|signature)"`)
	pieces := regexp.MustCompile(`"(?:partial_json|text|delta)":"((?:[^"\\]|\\.)*)"`)
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		lines := bufio.NewScanner(f)
		lines.Buffer(nil, 1<<20)
		n, streamed := 0, ""
		for lines.Scan() {
			n++
			var row struct {
				Dir string         `json:"dir"`
				M   map[string]any `json:"m"`
			}
			if err := json.Unmarshal(lines.Bytes(), &row); err != nil || (row.Dir != "in" && row.Dir != "out") || len(row.M) == 0 {
				t.Errorf("%s:%d is not a recorded message: %v", name, n, err)
			}
			if found := private.Find(lines.Bytes()); found != nil {
				t.Errorf("%s:%d holds %q", name, n, found)
			}
			for _, piece := range pieces.FindAllSubmatch(lines.Bytes(), -1) {
				streamed += string(piece[1])
			}
		}
		if found := private.FindString(streamed); found != "" {
			t.Errorf("%s holds %q split over several messages", name, found)
		}
		if err := lines.Err(); err != nil || n == 0 {
			t.Errorf("%s: %d lines, %v", name, n, err)
		}
		_ = f.Close()
	}
}
