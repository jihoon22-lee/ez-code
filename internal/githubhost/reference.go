// Package githubhost converts GitHub addresses to stable repository identities.
// Recognizing an address does not authorize contacting it. The Daemon checks
// the user's host registry before using a repository.
package githubhost

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

const Public = "github.com"

var (
	label         = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	slugPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}$`)
	ErrHost       = errors.New("GitHub 웹 도메인을 입력하세요. 포트, 경로, 계정 정보는 포함할 수 없습니다.")
	ErrRepository = errors.New("선택한 GitHub 서버의 소유자/저장소 또는 HTTPS 주소를 입력하세요.")
)

// Domain accepts a web hostname or the HTTPS root URL pasted by the user.
// Keep API paths, ports, IP literals and credentials out of gh, Git and links.
func Domain(input string) (string, error) {
	host := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(input)), "https://"), "/")
	parts := strings.Split(host, ".")
	if len(host) > 253 || len(parts) < 2 || host == "api.github.com" || host == "www.github.com" || strings.HasSuffix(host, ".localhost") {
		return "", ErrHost
	}
	for _, part := range parts {
		if !label.MatchString(part) {
			return "", ErrHost
		}
	}
	if last := parts[len(parts)-1]; last[0] < 'a' || last[0] > 'z' {
		return "", ErrHost
	}
	return host, nil
}

// Selected interprets an empty host from an older client as github.com.
func Selected(input string) (string, error) {
	if input == "" {
		return Public, nil
	}
	return Domain(input)
}

// Split takes a canonical repository key. Existing public keys, clone paths
// and task links remain owner/name. Enterprise keys include the web host.
func Split(key string) (host, slug string) {
	if strings.Count(key, "/") == 2 {
		host, slug, _ = strings.Cut(key, "/")
		return host, slug
	}
	return Public, key
}

func key(host, slug string) (string, error) {
	if !slugPattern.MatchString(slug) || strings.HasSuffix(slug, "/.") || strings.HasSuffix(slug, "/..") {
		return "", ErrRepository
	}
	if host != Public {
		slug = host + "/" + slug
	}
	return strings.ToLower(slug), nil
}

func Web(key string) string {
	host, slug := Split(key)
	return "https://" + host + "/" + slug
}

func API(host string) string {
	if host == Public || strings.HasSuffix(host, ".ghe.com") {
		return "https://api." + host
	}
	return "https://" + host + "/api/v3"
}

// Clone only accepts a bare slug or an HTTPS URL for the selected host. It
// never silently switches accounts based on a pasted URL.
func Clone(host, input string) (string, error) {
	value := strings.TrimSuffix(strings.TrimSpace(input), "/")
	if strings.Contains(value, "://") {
		u, err := url.Parse(value)
		if err != nil || u.User != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, host) || strings.ContainsAny(value, "?#%") {
			return "", ErrRepository
		}
		value = strings.TrimPrefix(u.Path, "/")
	}
	return key(host, strings.TrimSuffix(value, ".git"))
}

// Origin handles Git's SCP-style shorthand too. Ignore any configured user
// information; the raw remote URL must never appear in a response.
func Origin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	var host, path string
	if scp, ok := strings.CutPrefix(raw, "git@"); ok {
		host, path, _ = strings.Cut(scp, ":")
	} else {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "ssh" && u.Scheme != "git") || u.RawPath != "" || strings.ContainsAny(raw, "?#") {
			return "", ErrRepository
		}
		host, path = u.Host, strings.TrimPrefix(u.Path, "/")
	}
	domain, err := Domain(host)
	if err != nil || !strings.EqualFold(domain, host) {
		return "", ErrHost
	}
	return key(domain, strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git"))
}
