package redact

import (
	"encoding/base64"
	"slices"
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
		results := []string{Secrets(text), Prose(text)}
		if slices.Contains(sentences, name) {
			results = results[:1]
		}
		for _, got := range results {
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
}

// sentences are the secrets above that Prose leaves, because a sentence or a
// piece of code can look the same.
var sentences = []string{"yaml, short", "yaml token", "yaml block", "key with a colon", "header key", "token list", "korean", "invalid token",
	"admin token", "session token", "quoted in cookie", "header list", "arguments", "next line", "closed later", "quoted flag 2", "cut private key"}

func TestProse(t *testing.T) {
	login := base64.StdEncoding.EncodeToString([]byte("admin:hunter2"))
	pem := "-----BEGIN OPENSSH PRIVATE KEY-----\n" + strings.Repeat(strings.Repeat("b3Blbn", 11)+"\n", 3)
	for _, test := range []struct{ text, want string }{
		// Credentials in an address and in its query.
		{"DB는 postgres://app:hunter2@db:5432/app 이다", "DB는 postgres://<REDACTED>@db:5432/app 이다"},
		{"<https://h/a?key=hunter2&sig=%2Bhunter2&page=2>", "<https://h/a?key=<REDACTED>&sig=<REDACTED>&page=2>"},
		{"https://h/a?token=hunter2를 붙인다", "https://h/a?token=<REDACTED>를 붙인다"},
		// What follows Bearer and Basic.
		{"Authorization: Bearer hunter2hunter2 를 쓴다", "Authorization: Bearer <REDACTED> 를 쓴다"},
		{"bearer abcdefghijklmnopq", "bearer <REDACTED>"},
		{"Basic dXNlcjpwYXNz", "Basic <REDACTED>"},
		{"`basic " + login + "`", "`basic <REDACTED>`"},
		{"Basic " + strings.TrimRight(login, "="), "Basic <REDACTED>"},
		{"Basic " + login + "/ 와 basic " + login + "...", "Basic <REDACTED> 와 basic <REDACTED>"},
		// Behind the header whatever is there.
		{"Authorization: Basic not.base64-but-8+", "Authorization: Basic <REDACTED>"},
		{"authorization: basic admin:hunter2, Authorization: Bearer 1|hunter", "authorization: basic <REDACTED>, Authorization: Bearer <REDACTED>"},
		{`{"Authorization": "Basic admin:hunter2"}`, `{"Authorization": "Basic <REDACTED>"}`},
		{"**Authorization:** `Basic admin:hunter2`, `Authorization`: Basic `admin:hunter2`", "**Authorization:** `Basic <REDACTED>`, `Authorization`: Basic `<REDACTED>`"},
		{`Authorization: Bearer "hunter2hunter2", 'Authorization: Bearer hunter2hunter2'`, `Authorization: Bearer "<REDACTED>", 'Authorization: Bearer <REDACTED>'`},
		{`curl -H "Authorization: Basic $(echo -n 'admin:hunter2' | base64)" https://h`, `curl -H "Authorization: Basic <REDACTED>" https://h`},
		{`Authorization: Bearer $(cat t)hunter2hunter2 Authorization: Bearer $(cat t)"hunter2hunter2" x`, `Authorization: Bearer <REDACTED> Authorization: Bearer <REDACTED>" x`},
		{`Authorization: Bearer $(tool "a)hunter2" ')hunter2') x`, "Authorization: Bearer <REDACTED> x"},
		{"Authorization: Bearer $(a $(b) hunter2) x", "Authorization: Bearer <REDACTED>"},
		// NAME=value in all its forms.
		{"`DB_PASSWORD=hunter2`로 접속한다", "`DB_PASSWORD=<REDACTED>`로 접속한다"},
		{`export API_KEY="hunter2 and more" && make`, "export API_KEY=<REDACTED> && make"},
		{`PASSWORD="ab\"hunter2" PW='hunter2'x PASS=hunter2`, "PASSWORD=<REDACTED> PW=<REDACTED> PASS=<REDACTED>"},
		{"SECRET=$x9!hunter2 SECRET=<hunter2> SECRET=hunter2=... SECRET=hunter2:$X", "SECRET=<REDACTED> SECRET=<REDACTED> SECRET=<REDACTED> SECRET=<REDACTED>"},
		{"비밀번호=hunter2 이다", "비밀번호=<REDACTED> 이다"},
		// A command says where a value comes from, if it is a simple one, prints
		// nothing it is given, holds no secret and is all of the value.
		{`TOKEN=$(echo hunter2) TOKEN="$(printf %s hunter2)" make`, "TOKEN=<REDACTED> TOKEN=<REDACTED> make"},
		{"TOKEN=$(base64 hunter2) TOKEN=$(cat <<<hunter2) make", "TOKEN=<REDACTED> TOKEN=<REDACTED> make"},
		{"TOKEN=$(xxd -r -p <hunter2) TOKEN=$(openssl enc -k hunter2) make", "TOKEN=<REDACTED> TOKEN=<REDACTED> make"},
		{`TOKEN=$(cat t)hunter2 TOKEN=$(cat t)"hunter2 x" TOKEN="$(cat t)-hunter2 and more" make`, "TOKEN=<REDACTED> TOKEN=<REDACTED> TOKEN=<REDACTED> make"},
		{`TOKEN=$(tool "a)hunter2" ')hunter2') TOKEN="$(tool "a hunter2")" make`, "TOKEN=<REDACTED> TOKEN=<REDACTED> make"},
		{"TOKEN=$(a $(b) hunter2) make", "TOKEN=<REDACTED>"}, // brackets in the brackets
		{"TOKEN=$(a $(b) hunter2)", "TOKEN=<REDACTED>"},
		{"TOKEN=$(cat t hunter2", "TOKEN=<REDACTED>"},
		{"https://h/a?key=$(echo hunter2)&sig=$(cat t)hunter2&x=2", "https://h/a?key=<REDACTED>&sig=<REDACTED>&x=2"},
		{`tool --password $(echo hunter2)x --token "$(echo "a hunter2")"x -v`, "tool --password <REDACTED> --token <REDACTED> -v"},
		{`curl https://h -H "X-Api-Key: $(echo "hunter2")"`, `curl https://h -H "X-Api-Key: <REDACTED>`},
		{"mysql -p$(echo hunter2) db", "mysql -p<REDACTED> db"},
		{"RESULT=$(PGPASSWORD=hunter2 psql) make", "RESULT=$(PGPASSWORD=<REDACTED> make"},
		{`OUT="$(tool --password hunter2 -v)" make`, `OUT="$(tool --password <REDACTED> make`},
		{"RESULT=$(TOKEN=$(echo hunter2) tool) make", "RESULT=$(TOKEN=<REDACTED>"},
		{`password = "a1\"hunter2", token: 'hunter2'`, "password = <REDACTED>, token: <REDACTED>"},
		{`{"api_key": "hunter2", "page": 1}`, `{"api_key": <REDACTED>, "page": 1}`},
		{"tool --token=hunter2 --password hunter2 --client-secret 'hunter2 and more' -v", "tool --token=<REDACTED> --password <REDACTED> --client-secret <REDACTED> -v"},
		{`curl -H 'X-Api-Key: hunter2' -H "Cookie: sid=hunter2; a=b" -u admin:hunter2 https://h`, `curl -H 'X-Api-Key: <REDACTED>' -H "Cookie: <REDACTED>" -u admin:<REDACTED> https://h`},
		// Keys by their form, whatever is around them.
		{"키는 " + openAI + "이고 " + gitHub + ".", "키는 <REDACTED>이고 <REDACTED>."},
		{"열쇠:\n" + pem + "-----END OPENSSH PRIVATE KEY-----\n끝", "열쇠:\n<REDACTED>\n끝"},
		{"잘린 열쇠:\n" + pem + "끝", "잘린 열쇠:\n<REDACTED>\n끝"},
	} {
		if got := Prose(test.text); got != test.want {
			t.Errorf("%q\nbecomes %q\nwant    %q", test.text, got, test.want)
		}
		if got := Prose(test.want); got != test.want {
			t.Errorf("%q becomes %q", test.want, got)
		}
	}
	// As a key without a password, in latin-1 and as echo ends it.
	for _, login := range []string{"hunter2hunter:", "user:p\xe9ss", "user:p\x85ss", "admin:hunter2\n", "admin:hunter2\r\n"} {
		text := "Basic " + base64.StdEncoding.EncodeToString([]byte(login))
		if got := Prose(text + " 이다"); got != "Basic <REDACTED> 이다" {
			t.Errorf("%q in base64 becomes %q", login, got)
		}
	}
	for _, other := range []string{"admin,hunter2", "admin:\x00hunter2", "admin:\x7fhunter2"} {
		text := "Basic " + base64.StdEncoding.EncodeToString([]byte(other))
		if got := Prose(text); got != text {
			t.Errorf("%q in base64 is taken for a login", other)
		}
	}
}

// Text about secrets is no secret.
func TestProseStays(t *testing.T) {
	for _, text := range []string{
		"token: see the wiki. The password is asked for by basic authentication, the secret stays in the vault.",
		"Basic authentication, Basic Overview, a basic 3-column layout, basic PostgreSQL and Basic OpenCode support",
		"Authorization: Basic <token>, (Authorization: Basic authentication), `Authorization: Basic base64(user:pass)`, Authorization: Basic BASE64_CREDENTIALS, Authorization: Basic 3종",
		"Bearer authentication/authorization, bearer token-based, Bearer YOUR_TOKEN_HERE, Authorization: Bearer <token>",
		"`API_KEY=...` 를 .env 에서 읽는다. Authorization: Bearer 헤더를 쓴다. `SECRET_KEY=`를 채운다. 비밀번호: 8자 이상",
		"환경 변수는 `KEY=value` 형식이다. PASS=12 FAIL=0, max_tokens=4096, token=null 이면 401, password=<password>",
		`curl -H "X-Token: $TOKEN" -H "Authorization: Bearer $TOKEN" http://127.0.0.1:4096/session/ses_01hzy3kq9v8w7x6y5z4a3b2c1d`,
		"GH_TOKEN=$(gh auth token) make release; TOKEN=$TOKEN2, SECRET=${SECRET}; GITHUB_TOKEN=${{ secrets.GITHUB_TOKEN }}",
		`TOKEN=$(cat token.txt) GH_TOKEN="$(gh auth token)" KEY=$(op read op://vault/item/key), TOKEN='$(curl -s http://127.0.0.1:4096/token)'; make`,
		`curl -H "Authorization: Bearer $(cat token.txt)" -H "X-Token: $(cat token1.txt)" https://h/a?key=$(cat key1.txt)&x=2 --token $(cat token1.txt)`,
		"headers: { Authorization: `Bearer ${getToken()}` }, {Authorization: Bearer <token>}, **Authorization: Bearer <token>**",
		`tool --token "$TOKEN" --max-tokens 4096 'Authorization: token $TOKEN2'`,
		"const token = await getToken(); if token == nil; users.map(token => token.id2); <Foo token={props.token}/>; {credentials: \"include\"}",
		"-----BEGIN PRIVATE KEY----- 로 시작하는 파일은 올리지 않는다.",
		"mysql 을 쓴다.\n\ngo test -parallel 2",
		"커밋 210e6e7a3b1c9d8e7f6a5b4c3d2e1f0a9b8c7d6e, 이미지 sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
	} {
		if got := Prose(text); got != text {
			t.Errorf("%q\nbecomes %q", text, got)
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
		for _, got := range []string{Secrets(text), Prose(text)} {
			if got != text {
				t.Errorf("%q became %q", text, got)
			}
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

func BenchmarkProse(b *testing.B) {
	text := strings.Repeat("`make release` 전에 GH_TOKEN=$TOKEN 을 둔다. 실패하면 internal/release/release.go 를 본다.\n", 600)
	b.SetBytes(int64(len(text)))
	for b.Loop() {
		Prose(text)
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
		for _, result := range []string{Secrets(text), Prose(text)} {
			rest := text
			for i, part := range strings.Split(result, Mark) {
				at := strings.Index(rest, part)
				if at < 0 && !strings.Contains(text, Mark) {
					t.Fatalf("part %d %q of the result is not in %q", i, part, text)
				}
				rest = rest[max(0, at+len(part)):]
			}
		}
	})
}
