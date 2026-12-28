package ade

import (
	"testing"
	"unicode/utf8"
)

func FuzzParseJSONLIndexLine(f *testing.F) {
	f.Add([]byte(`{"type":"session","id":"s1","cwd":"/tmp/app"}`))
	f.Add([]byte(`{"type":"message","id":"m1","parentId":"","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"hello"}}`))
	f.Add([]byte(`{"type":"message","id":"m2","parentId":"m1","message":{"role":"toolResult","toolCallId":"tc1"}}`))
	f.Add([]byte(`{"type":"custom","id":"c1","parentId":"m2"}`))
	f.Add([]byte(``))
	f.Add([]byte(`{broken`))
	f.Add([]byte{0x00, 0xff, 0xfe, '{', '"', 't', '"'})

	f.Fuzz(func(t *testing.T, line []byte) {
		_, _ = parseJSONLIndexLine(line)
	})
}

func FuzzGitParsers(f *testing.F) {
	f.Add("ahead 3, behind 1", "src/main.go", "0123456789abcdef0123456789abcdef01234567")
	f.Add("ahead 0", ".git/config", "HEAD")
	f.Add("behind 999999", "../escape", "zzzz")
	f.Add("gone", "a/b/c.ts", "")
	f.Add("", "", "deadbeef")

	f.Fuzz(func(t *testing.T, track, path, oid string) {
		ahead, behind := parseAheadBehindTrack(track)
		if ahead < 0 || behind < 0 {
			// Negative values in raw input are allowed only if explicitly negative;
			// just ensure parsing never panics.
			_ = ahead
			_ = behind
		}
		_ = validGitPath(path)
		_ = validGitOID(oid)
	})
}

func FuzzSplitMessageForIndex(f *testing.F) {
	f.Add("short message")
	f.Add("한글과 emoji 🚀 혼합 텍스트 " + string(make([]byte, 5000)))
	f.Add("")
	f.Add("   \n\t   ")

	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 512<<10 {
			return
		}
		head, overflow := splitMessageForIndex(text)
		if utf8.ValidString(text) {
			if !utf8.ValidString(head) {
				t.Fatalf("head produced invalid UTF-8 from valid input")
			}
			for i, chunk := range overflow {
				if !utf8.ValidString(chunk) {
					t.Fatalf("overflow[%d] produced invalid UTF-8 from valid input", i)
				}
			}
		}
		if len([]rune(head)) > searchMessageLimit {
			t.Fatalf("head rune count %d exceeds limit %d", len([]rune(head)), searchMessageLimit)
		}
		if len(overflow) > searchMaxOverflowChunks {
			t.Fatalf("overflow chunk count %d exceeds cap %d", len(overflow), searchMaxOverflowChunks)
		}
		for i, chunk := range overflow {
			if len([]rune(chunk)) > searchMessageLimit {
				t.Fatalf("overflow[%d] rune count %d exceeds limit %d", i, len([]rune(chunk)), searchMessageLimit)
			}
		}
	})
}

func FuzzSemverAndPricingMatch(f *testing.F) {
	f.Add("v0.14.0", "v0.13.0", "anthropic/claude-sonnet-4-5", int64(10000), int64(2500))
	f.Add("development", "0.13.0", "openai/gpt-5", int64(0), int64(0))
	f.Add("v1.2.3-rc.1", "v1.2.3", "custom-model", int64(1_000_000), int64(500_000))
	f.Add("", "not-a-ver", "", int64(-1), int64(100))

	f.Fuzz(func(t *testing.T, a, b, model string, inTok, outTok int64) {
		_, _ = parseSemverTuple(a)
		_ = isNewerSemver(a, b)
		if inTok < 0 {
			inTok = 0
		}
		if outTok < 0 {
			outTok = 0
		}
		est, ok := estimateRowCost(ledgerRow{
			Model:  model,
			Input:  inTok,
			Output: outTok,
		}, builtinModelPrices)
		if ok && est < 0 {
			t.Fatalf("negative estimated cost %f for %q", est, model)
		}
	})
}
