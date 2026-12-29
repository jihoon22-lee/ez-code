package ade

import (
	"encoding/base64"
	"strings"
	"testing"
)

func validAttachments(files []promptAttachment) bool {
	return promptProblem("", 0, files) == ""
}

func TestPromptWireLimits(t *testing.T) {
	// Count the UTF-8 bytes actually received, including multi-byte runes.
	text := strings.Repeat("한A🚀", 32768)
	if len(text) != 262144 || promptProblem(text, 8, nil) != "" {
		t.Fatal("legal message or references refused")
	}
	if got := promptProblem(text+"!", 8, nil); !strings.Contains(got, "1바이트") {
		t.Fatalf("overflow notice %q", got)
	}
	if got := promptProblem("review", 9, nil); !strings.Contains(got, "참조") {
		t.Fatalf("ninth reference: %q", got)
	}
	file := func(size int) promptAttachment {
		return promptAttachment{Name: "note.txt", Mime: "text/plain", Data: base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", size)))}
	}
	first := file((10 << 20) - 2)
	for _, size := range []int{1, 2, 3} {
		got := promptProblem("", 0, []promptAttachment{first, file(size)})
		if size <= 2 && got != "" || size > 2 && !strings.Contains(got, "합계") {
			t.Fatalf("attachment sum %d: %q", (10<<20)-2+size, got)
		}
	}
	files := make([]promptAttachment, 9)
	for i := range files {
		files[i] = file(1)
	}
	if !validAttachments(files[:8]) || !strings.Contains(promptProblem("", 0, files), "8개") {
		t.Fatal("attachment count")
	}
}
