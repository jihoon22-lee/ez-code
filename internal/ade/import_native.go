package ade

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const nativeImportPageSize = 50

type importCandidate struct {
	Native      string `json:"native,omitempty"`
	Directory   string `json:"directory"`
	Title       string `json:"title"`
	ProjectName string `json:"projectName,omitempty"`
	Updated     int64  `json:"updated,omitempty"`
	Available   bool   `json:"available"`
	Registered  bool   `json:"registered"`
}

func importDirectory(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/" &&
		len(path) <= 4096 && utf8.ValidString(path) && strings.IndexFunc(path, unicode.IsControl) == -1
}

func importNativeID(id string) bool {
	return len(id) <= 256 && nativeID(id) && id != "." && id != ".." && !strings.ContainsAny(id, "/\\~") &&
		strings.IndexFunc(id, unicode.IsControl) == -1
}

func importTitle(value any) string {
	label := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, str(value))
	runes := []rune(strings.TrimSpace(label))
	if len(runes) > 256 {
		runes = runes[:256]
	}
	return string(runes)
}

func (p *Provider) importPage(ctx context.Context, search, cursor string) ([]importCandidate, string, error) {
	query := url.Values{"limit": {strconv.Itoa(nativeImportPageSize)}}
	if search != "" {
		query.Set("search", search)
	}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	var native []any
	var next string
	if p.v2() {
		value, err := p.call(ctx, "GET", "/api/session?"+query.Encode(), nil)
		if err != nil {
			return nil, "", err
		}
		page, ok := object(value)["data"].([]any)
		meta := object(object(value)["cursor"])
		nativeCursor, hasNext := meta["next"]
		if !ok || !hasNext {
			return nil, "", errors.New("invalid native import session page")
		}
		native, next = page, str(nativeCursor)
		if nativeCursor != nil && next == "" {
			return nil, "", errors.New("invalid native import session cursor")
		}
	} else {
		var err error
		native, next, err = p.v1ImportPage(ctx, query)
		if err != nil {
			return nil, "", err
		}
	}
	if next != "" && next == cursor {
		return nil, "", errors.New("repeated native import session cursor")
	}

	result := make([]importCandidate, 0, len(native))
	seen := map[string]bool{}
	for _, value := range native {
		row := object(value)
		id, dir := str(row["id"]), p.sessionDirectory(row)
		if !importNativeID(id) || !importDirectory(dir) || seen[id] {
			continue
		}
		seen[id] = true
		updated, _ := object(row["time"])["updated"].(float64)
		result = append(result, importCandidate{
			Native: id, Directory: dir, Title: importTitle(row["title"]), Updated: int64(updated),
			ProjectName: importTitle(object(row["project"])["name"]),
		})
	}
	return result, next, nil
}

// The V1 cursor only carries time.updated. Expand the boundary millisecond so
// sessions tied at the cutoff are included before following that cursor.
func (p *Provider) v1ImportPage(ctx context.Context, query url.Values) ([]any, string, error) {
	page, next, err := p.v1ImportList(ctx, query)
	if err != nil || next == "" {
		return page, next, err
	}
	stamp, err := strconv.ParseInt(next, 10, 53)
	if err != nil || stamp <= 0 {
		return nil, "", errors.New("invalid native import session cursor")
	}
	query.Set("start", next)
	query.Set("cursor", strconv.FormatInt(stamp+1, 10))
	query.Set("limit", "512")
	tied, overflow, err := p.v1ImportList(ctx, query)
	if err != nil {
		return nil, "", err
	}
	if overflow != "" {
		return nil, "", errors.New("native import session cursor tie exceeds page limit")
	}
	return append(page, tied...), next, nil
}

func (p *Provider) v1ImportList(ctx context.Context, query url.Values) ([]any, string, error) {
	response, err := p.request(ctx, "GET", "/experimental/session?"+query.Encode(), nil)
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	var page []any
	err = json.NewDecoder(io.LimitReader(response.Body, 32<<20)).Decode(&page)
	if err != nil || page == nil {
		return nil, "", errors.New("invalid native import session page")
	}
	return page, response.Header.Get("x-next-cursor"), nil
}

func (p *Provider) importProjects(ctx context.Context) ([]importCandidate, error) {
	value, err := p.call(ctx, "GET", p.path("/project", "/api/project"), nil)
	if err != nil {
		return nil, err
	}
	projects, ok := value.([]any)
	if !ok {
		return nil, errors.New("invalid native import project list")
	}
	result := make([]importCandidate, 0, len(projects))
	seen := map[string]bool{}
	for _, value := range projects {
		row := object(value)
		root := str(row[p.path("worktree", "canonical")])
		dirs := append([]any{root}, rows(row["sandboxes"])...)
		for _, raw := range dirs {
			dir := str(raw)
			if !importDirectory(dir) || seen[dir] {
				continue
			}
			seen[dir] = true
			title := importTitle(row["name"])
			if title == "" || dir != root {
				title = filepath.Base(dir)
			}
			result = append(result, importCandidate{Directory: dir, Title: title})
		}
	}
	return result, nil
}

func (p *Provider) importSession(ctx context.Context, native, dir string) (obj, error) {
	scope := p.inWorkspace("", Workspace{Directory: dir})
	value, err := scope.call(ctx, http.MethodGet, scope.sessionPath(native), nil)
	if err != nil {
		return nil, err
	}
	row := object(scope.unwrap(value))
	if row["id"] != native || scope.sessionDirectory(row) != dir {
		return nil, errors.New("native import session scope changed")
	}
	return row, nil
}
