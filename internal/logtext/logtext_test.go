package logtext

import (
	"strings"
	"testing"

	"ez-code/internal/redact"
)

func TestPlain(t *testing.T) {
	for _, c := range []struct{ name, raw, want string }{
		{"text", "한글 ok\n\ttab\n", "한글 ok\n\ttab\n"},
		{"colours", "\x1b[32m✓\x1b[0m passed \x1b[1;31m1 failed\x1b[m\n", "✓ passed 1 failed\n"},
		{"a link", "\x1b]8;;https://example.com\x1b\\name\x1b]8;;\x07 end", "name end"},
		{"a title", "\x1b]0;window\x07text", "text"},
		{"other sequences", "\x1b(Bone\x1b7two\x1b=three\x1bM", "onetwothree"},
		{"cut off", "text\x1b[38;5", "text"},
		{"a lone escape", "text\x1b", "text"},
		{"no sequence", "a\x1b[한글", "a한글"},
		{"an unfinished string ends with its line", "\x1b]0;title\nnext", "\nnext"},
		{"a progress bar", "get 10%\rget 50%\rget 100%\ndone\n", "get 100%\ndone\n"},
		{"after other lines", "one\n\ntwo\rthree\n", "one\n\nthree\n"},
		{"Windows line ends", "one\r\ntwo\r\n", "one\ntwo\n"},
		{"a return at the end", "one\r", "one"},
		{"nobody sees them", "a\u200bb\u202ec\u2066d\ufeffe\u00adf\u2028g", "abcdefg"},
		{"control characters", "a\x00b\x07c\bd\x7fe\u0085f", "abcdef"},
		{"no UTF-8", "a\xff\xfeb\xc3", "ab"},
		{"a replacement character stays", "a\uFFFDb", "a\uFFFDb"},
	} {
		if got := Plain(c.raw); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestTailKeepsTheEnd(t *testing.T) {
	tail := NewTail(100)
	if text, cut := tail.Text(50); text != "" || cut {
		t.Fatalf("empty: %q %v", text, cut)
	}
	for i := range 1000 {
		line := strings.Repeat(string(rune('a'+i%26)), 9) + "\n"
		if n, err := tail.Write([]byte(line)); n != 10 || err != nil {
			t.Fatal(n, err)
		}
	}
	text, cut := tail.Text(35)
	if !cut || text != "jjjjjjjjj\nkkkkkkkkk\nlllllllll\n" {
		t.Fatalf("%q %v", text, cut)
	}
	if text, _ = tail.Text(1000); len(text) != 90 || !strings.HasPrefix(text, "ddddddddd\n") {
		t.Fatalf("the whole tail: %q", text)
	}
	if len(tail.kept) > 200 {
		t.Fatalf("%d bytes are kept", len(tail.kept))
	}
	short := NewTail(100)
	_, _ = short.Write([]byte("one\ntwo\n"))
	if text, cut = short.Text(100); text != "one\ntwo\n" || cut {
		t.Fatalf("short: %q %v", text, cut)
	}
}

func TestALineLongerThanTheLimit(t *testing.T) {
	tail := NewTail(100)
	_, _ = tail.Write([]byte("first\n" + strings.Repeat("가", 300)))
	text, cut := tail.Text(40)
	if !cut || strings.Trim(text, "가") != "" || len(text) != 39 {
		t.Fatalf("%q %v", text, cut)
	}
}

// Colours can split a secret, a cut can take the sign it is known by.
func TestSecretsAreLeftOut(t *testing.T) {
	secret := "sk-" + strings.Repeat("Zz09", 8)
	tail := NewTail(4096)
	_, _ = tail.Write([]byte("API_KEY=" + secret[:10] + "\x1b[0m" + secret[10:] + "\nusing " + secret[:6] + "\u200b" + secret[6:] + "\n"))
	text, _ := tail.Text(4096)
	if strings.Contains(text, "Zz09") || strings.Count(text, redact.Mark) != 2 {
		t.Fatalf("%q", text)
	}
	key := "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("QUJD\n", 50) + "-----END PRIVATE KEY-----\nafter\n"
	cut := NewTail(120)
	_, _ = cut.Write([]byte(key))
	_, _ = cut.Write([]byte(strings.Repeat("y\n", 5)))
	if text, _ = cut.Text(4096); strings.Contains(text, "QUJD") || !strings.Contains(text, "after\ny\n") {
		t.Fatalf("a key without its first line: %q", text)
	}
	whole := NewTail(4096)
	_, _ = whole.Write([]byte("before\n" + key))
	if text, _ = whole.Text(4096); text != "before\n"+redact.Mark+"\nafter\n" {
		t.Fatalf("a whole key: %q", text)
	}
	// Masked first and cut then: a cut that falls into a secret shows none of it.
	long := NewTail(4096)
	_, _ = long.Write([]byte("token " + secret + strings.Repeat(".", 20)))
	if text, _ = long.Text(30); strings.Contains(text, "Zz09") {
		t.Fatalf("cut within a secret: %q", text)
	}
}

func BenchmarkPlainProgress(b *testing.B) {
	raw := strings.Repeat("\x1b[2Kdownloading 1234 of 5678\r", 9000)
	b.SetBytes(int64(len(raw)))
	for b.Loop() {
		Plain(raw)
	}
}
