package githubhost

import (
	"strings"
	"testing"
)

func TestDomain(t *testing.T) {
	for _, raw := range []string{"GH.Intranet", " https://Gh.Intranet/ ", "gh.intranet/"} {
		if domain, err := Domain(raw); err != nil || domain != "gh.intranet" {
			t.Errorf("%q -> %q %v", raw, domain, err)
		}
	}
	for _, raw := range []string{"", "localhost", "gh.localhost", "127.0.0.1", "https://[::1]", "gh.test:443", "http://gh.test", "https://user:secret@gh.test", "https://gh.test/api/v3", "https://gh.test?x", "gh.test#frag", "gh..test", "-option.test", "gh-.test", "api.github.com", strings.Repeat("x", 64) + ".test", "gh.test\\other"} {
		if _, err := Domain(raw); err == nil {
			t.Errorf("%q accepted", raw)
		}
	}
	if host, err := Selected(""); host != Public || err != nil {
		t.Fatal("legacy requests must target github.com")
	}
}

func TestRepositoryIdentity(t *testing.T) {
	for _, remote := range []string{"https://user@GIT.example/Org/Repo.git", "git@Git.Example:org/repo.git", "ssh://git@git.example/ORG/Repo", "git://git.example/org/repo/"} {
		id, err := Origin(remote)
		if err != nil || id != "git.example/org/repo" {
			t.Errorf("unexpected origin %q %v", id, err)
		}
		host, slug := Split(id)
		if host != "git.example" || slug != "org/repo" || Web(id) != "https://git.example/org/repo" {
			t.Fatal(host, slug, Web(id))
		}
	}
	for _, remote := range []string{"https://git.example/owner/repo?x", "https://git.example/owner/repo#", "https://git.example/owner%2frepo", "git@git.example:../repo", "https://git.example/a/..", "git@-ho.st:a/b", "https://git.example:443/a/b", "ssh://git@localhost/a/b", "file:///a/b", "git.example/a/b"} {
		if _, err := Origin(remote); err == nil {
			t.Errorf("%q accepted", remote)
		}
	}
	for _, input := range []string{"org/repo", "https://git.EXAMPLE/Org/Repo.git/"} {
		if key, err := Clone("git.example", input); err != nil || key != "git.example/org/repo" {
			t.Fatal(key, err)
		}
	}
	for _, input := range []string{"https://user@git.example/org/repo", "https://github.com/org/repo", "git.example/org/repo", "https://git.example/org/%2E", "https://git.example/org/repo?", "http://git.example/org/repo", "org/..", "org/../repo"} {
		if _, err := Clone("git.example", input); err == nil {
			t.Errorf("%q accepted", input)
		}
	}
	if API("git.example") != "https://git.example/api/v3" || API("tenant.ghe.com") != "https://api.tenant.ghe.com" || API(Public) != "https://api.github.com" || API("notghe.com") != "https://notghe.com/api/v3" {
		t.Fatal("wrong REST API root")
	}
	if key, err := Origin("git@GitHub.com:Org/Repo.git"); err != nil || key != "org/repo" || Web(key) != "https://github.com/org/repo" {
		t.Fatal(key, err)
	}
}
