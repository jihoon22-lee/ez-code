package redact

import (
	"strings"
	"testing"
)

// The values are made up. Those that look like tokens are put together here,
// so that no scanner takes this file for a leak.
var (
	gitHub = "ghp_" + strings.Repeat("a1B2", 9)
	openAI = "sk-" + strings.Repeat("Zz09", 8)
	amazon = "AKIA" + strings.Repeat("Q7", 8)
	jwt    = "eyJ" + strings.Repeat("hb", 8) + ".eyJ" + strings.Repeat("Gc", 8) + "." + strings.Repeat("Oi", 8)
)

func TestSecretsAreLeftOut(t *testing.T) {
	const secret = "hunter2!"
	for name, text := range map[string]string{
		"bearer":            `curl -H "Authorization: Bearer ` + gitHub + `" https://example.com`,
		"other scheme":      `curl -H 'Authorization: token ` + secret + `' https://example.com`,
		"known token":       "git clone https://example.com " + gitHub,
		"openai":            "OPENAI=" + openAI + " run",
		"amazon":            "using " + amazon + " for s3",
		"jwt":               "token is " + jwt,
		"header":            "curl -H 'X-Api-Key: " + secret + "' https://example.com",
		"flag":              "tool login --password " + secret,
		"flag with equals":  "tool login --token=" + secret,
		"quoted flag":       "tool login --client-secret 'hunter2! and more'",
		"assignment":        "DB_PASSWORD=" + secret + " ./migrate",
		"quoted":            `export API_TOKEN="hunter2! and more"`,
		"unclosed quote":    `export API_TOKEN='hunter2! and more`,
		"short value":       "PGPASSWORD=hunter2 psql",
		"url":               "git clone https://bot:" + secret + "@example.com/a.git",
		"url token":         "git push https://" + gitHub + "@github.com/a/b",
		"curl user":         "curl -u admin:" + secret + " https://example.com",
		"sshpass":           "sshpass -p " + secret + " ssh host",
		"mysql":             "mysql -uroot -p" + secret + " app",
		"mysql, quoted":     "mysql -p'hunter2! and more' app",
		"value with marks":  "error: password=a&hunter2;b|hunter2'c}hunter2,hunter2 is wrong",
		"longer name":       "SECRET_KEY_BASE=" + secret + " rails s",
		"url with an at":    "git clone https://bot:p@hunter2@example.com/a.git",
		"url as git":        "git clone https://git@hunter2@example.com/a.git",
		"token and more":    "password=" + gitHub + "!hunter2 login",
		"url with a hash":   "git clone https://bot:p#hunter2?x@example.com/a.git",
		"closed later":      "PASSWORD='hunter2\nhunter2' make",
		"escaped quote":     `{"password": "ab\"hunter2", "a": 1}`,
		"attached":          `PASSWORD="ab"hunter2 make`,
		"json in json":      `{"body": "{\"api_key\":\"hunter2\"}"}`,
		"json token":        `{"token": "hunter2hunter2"}`,
		"session token":     "aws_session_token = " + secret,
		"cookie":            "curl -H 'Cookie: sid=hunter2; theme=hunter2' https://example.com",
		"arguments":         `["tool", "--password", "hunter2"]`,
		"two in a row":      `password="a"api_key="hunter2" make`,
		"open and next":     "password=\"a\napi_key=\"hunter2\"",
		"quoted in cookie":  `Cookie: a="hunter2"; b=hunter2`,
		"header list":       `{"Cookie": ["sid=hunter2"]}`,
		"yaml token":        "GITHUB_TOKEN: hunter2",
		"short json token":  `{"token":"hunter2"}`,
		"json github":       `{"github_token":"hunter2"}`,
		"camel case":        `{"npmToken":"hunter2"}`,
		"escaped list":      `{"cmd": "[\"tool\",\"--password\",\"hunter2\"]"}`,
		"escaped quote 2":   `{"body": "{\"password\":\"a\\\"hunter2\"}"}`,
		"yaml block":        "password: |\n  hunter2\nuser: me",
		"next line":         "tool --password \\\n  hunter2",
		"quoted flag 2":     "tool '--password=hunter2 hunter2'",
		"lower case":        "token=hunter2hunter2",
		"assigned":          `password := "hunter2"`,
		"cookie secret":     "COOKIE_SECRET=hunter2 tool --cookie-secret hunter2",
		"authz token":       "AUTHORIZATION_TOKEN=hunter2",
		"short value 2":     "token=hunter2",
		"yaml, short":       "token: hunter2",
		"number":            "token=hunter2 access_token=1234567890",
		"short query":       "GET https://example.com/?a=1&token=hunter2",
		"token list":        "access_tokens: hunter2",
		"escaped newline":   `{"cmd": "a\n--password hunter2"}`,
		"escaped newline 2": `{"cmd": "a\n-pass hunter2"}`,
		"upper case":        "DB_PW=hunter2 MY_KEY=hunter2 run",
		"korean":            "비밀번호: hunter2",
		"variables":         "SSHPASS=hunter2 DBPASS=hunter2 TS_AUTHKEY=hunter2 docker run -eDB_PASS=hunter2 x",
		"key with a colon":  `API_KEY: hunter2 {"OPENAI_API_KEY":"hunter2"} DB_PASS: hunter2 APIKEY: hunter2`,
		"header key":        "X-AUTH-KEY: hunter2",
		"long options":      "tool --db-pass hunter2 --admin-pass=hunter2",
		"invalid token":     "invalid token: hunter2",
		"admin token":       "admin token: hunter2, admin_token=1234567890",
		"json":              `{"api_key": "` + secret + `"}`,
		"query":             "GET https://example.com/a?access_token=" + secret + "&page=2",
		"slack hook":        "curl https://hooks.slack.com/services/T0AAAAAA/B0BBBBBB/hunter2hunter2hunter2",
		"telegram":          "curl https://api.telegram.org/bot123456789:" + strings.Repeat("hunter2", 5) + "/sendMessage",
		"private key":       "-----BEGIN OPENSSH PRIVATE KEY-----\nhunter2\n-----END OPENSSH PRIVATE KEY-----",
		"cut private key":   "-----BEGIN PRIVATE KEY-----\nhunter2",
	} {
		got := Secrets(text)
		for _, part := range []string{"hunter2", gitHub, openAI, amazon, jwt} {
			if strings.Contains(got, part) {
				t.Errorf("%s: %q still holds a secret", name, got)
			}
		}
		if strings.Contains(got, "1234567890") {
			t.Errorf("%s: %q still holds a secret", name, got)
		}
		if !strings.Contains(got, Mark) {
			t.Errorf("%s: %q does not say that something was left out", name, got)
		}
	}
}

// What a reader needs stays readable.
func TestOrdinaryTextStays(t *testing.T) {
	for _, text := range []string{
		"",
		"go test ./internal/ade -run TestTokenLimit",
		"mkdir -p web/src && cp -r a b",
		"docker run -u 1000:1000 -p 8080:80 image",
		"git clone ssh://git@github.com/a/b.git",
		"curl https://example.com/docs/password-reset",
		"error: maximum context length is 128000 tokens (max_tokens=4096)",
		"src/auth/password.go:12: undefined: secret",
		"grep -rn 'password' src",
		"psql -p 5432 -h localhost",
		"세션 토큰 수: 12,000",
		"PWD=/home/a make",
		"SyntaxError: unexpected token: EOF",
		"total token: 128000",
		"max_tokens: 4096, tokens=12 tokenizer: gpt2",
		`{"total_tokens": 812, "input_token_count": 12}`,
		"tool --max-tokens 4096",
		"pass: 12, fail: 0, key: value, bypass=true",
		"PASS: TestLogin",
		"KEY: value",
		"input tokens: 12,345 / 200k",
		`{"cookie-parser": "1.4.6"}`,
		"the authorization failed",
		"--password",
		"password:",
		"npm i http://localhost:4873/@scope/pkg a@1.2.3",
	} {
		if got := Secrets(text); got != text {
			t.Errorf("%q became %q", text, got)
		}
	}
}

// A quote that is never closed takes the rest of its line, not of the log.
func TestLinesStayApart(t *testing.T) {
	got := Secrets("password='open\nserver listens on 8080\n")
	if want := "password=" + Mark + "\nserver listens on 8080\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func BenchmarkSecrets(b *testing.B) {
	line := "cd /work/app && go test ./internal/... -run 'TestLogin|TestLogout' -count=1 2>&1 | tail -40"
	for b.Loop() {
		Secrets(line)
	}
}

func BenchmarkSecretsLog(b *testing.B) {
	log := strings.Repeat("2026-12-23T10:00:00Z INFO service=session loading 12 messages for ses_0123456789 took 31ms\n", 700)
	b.SetBytes(int64(len(log)))
	for b.Loop() {
		Secrets(log)
	}
}

// Whatever the text, nothing panics, and what is no secret is not lost: the
// result is made of parts of the text and marks.
func FuzzSecrets(f *testing.F) {
	for _, seed := range []string{`{"a\"token\":\"x\"}`, "password='", "--password", "cookie:", `"Cookie: a="b`, "a@b://c@d", "token=\xff\xfe", "key=\\\\\\\"", "KEY=[\"a\", 'b"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		rest := text
		for i, part := range strings.Split(Secrets(text), Mark) {
			at := strings.Index(rest, part)
			if at < 0 && !strings.Contains(text, Mark) {
				t.Fatalf("part %d %q of the result is not in %q", i, part, text)
			}
			rest = rest[max(0, at+len(part)):]
		}
	})
}
