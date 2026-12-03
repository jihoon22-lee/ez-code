package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	reviewPathLimit   = 1024
	reviewQueryLimit  = 160
	reviewOutputLimit = 12 << 10
	reviewFileLimit   = 32 << 10
	reviewReadLimit   = 6 << 10
	reviewScanBytes   = 1 << 20
	reviewScanFiles   = 96
	reviewScanDirs    = 32
	reviewMatches     = 24
)

var (
	errReviewInput   = errors.New("invalid scoped review request")
	errReviewScope   = errors.New("scoped review path is unavailable")
	errReviewProfile = errors.New("Native reviewer profile cannot be verified")
)

type nativeReviewRequest struct {
	Operation string `json:"operation"`
	Path      string `json:"path,omitempty"`
	Query     string `json:"query,omitempty"`
}

type nativeDelegationRequest struct {
	Target  string   `json:"target"`
	Goal    string   `json:"goal"`
	Summary string   `json:"summary,omitempty"`
	Files   []string `json:"files,omitempty"`
}

func validReviewPath(path string) bool {
	return len(path) <= reviewPathLimit && validWorkspacePath(path) &&
		!slices.Contains(strings.Split(path, "/"), ".git")
}

// This checks only wire shape. The caller must resolve Target through an
// approved workflow alias and revalidate each file reference and its owner.
func validateNativeDelegation(in nativeDelegationRequest) error {
	targetOK := len(in.Target) <= 128 && historyMessageID(in.Target)
	if !targetOK || strings.TrimSpace(in.Goal) == "" || len(in.Goal) > 2400 ||
		len(in.Summary) > 8192 || !utf8.ValidString(in.Goal) || !utf8.ValidString(in.Summary) || len(in.Files) > 12 {
		return errReviewInput
	}
	for _, path := range in.Files {
		if !validReviewPath(path) {
			return errReviewInput
		}
	}
	return nil
}

type reviewMatch struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

type reviewWorkspaceResult struct {
	Kind      string           `json:"kind"`
	Path      string           `json:"path,omitempty"`
	Text      *string          `json:"text,omitempty"`
	Entries   []workspaceEntry `json:"entries,omitempty"`
	Matches   []reviewMatch    `json:"matches,omitempty"`
	Truncated bool             `json:"truncated,omitempty"`
}

// The authenticated broker supplies the Workspace resolved from the active
// review task. Model arguments choose only an operation and a relative path.
func runNativeWorkspaceReview(ctx context.Context, workspace Workspace, in nativeReviewRequest) (string, error) {
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		return "", errReviewScope
	}
	defer root.Close()
	return runNativeWorkspaceReviewAt(ctx, root, in)
}

// The broker can pass a root already pinned and verified against the task
// binding, keeping scope verification and file access on the same directory.
func runNativeWorkspaceReviewAt(ctx context.Context, root *os.File, in nativeReviewRequest) (string, error) {
	if in.Path != "" && !validReviewPath(in.Path) {
		return "", errReviewInput
	}
	if in.Operation != "list" && in.Operation != "read" && in.Operation != "search" ||
		in.Operation == "read" && in.Path == "" ||
		in.Operation != "search" && in.Query != "" ||
		in.Operation == "search" && (strings.TrimSpace(in.Query) == "" || len(in.Query) > reviewQueryLimit ||
			!utf8.ValidString(in.Query) || strings.IndexFunc(in.Query, unicode.IsControl) >= 0) {
		return "", errReviewInput
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	result := reviewWorkspaceResult{Kind: in.Operation, Path: in.Path}
	var err error
	switch in.Operation {
	case "read":
		err = reviewWorkspaceRead(root, &result)
	case "list":
		result.Entries, result.Truncated, err = reviewWorkspaceList(root, in.Path)
	case "search":
		result.Matches, result.Truncated, err = reviewWorkspaceSearch(ctx, root, in.Path, in.Query)
	}
	if err != nil {
		return "", err
	}
	return encodeReviewResult(result)
}

func reviewWorkspaceRead(root *os.File, result *reviewWorkspaceResult) error {
	data, _, err := readWorkspaceBytes(root, result.Path, reviewFileLimit)
	if errors.Is(err, errWorkspaceLarge) {
		result.Kind, result.Truncated = "large", true
		return nil
	}
	if err != nil {
		return errReviewScope
	}
	if !reviewText(data) {
		result.Kind = "binary"
		return nil
	}
	text := string(data)
	if len(text) > reviewReadLimit {
		text = reviewPrefix(text, reviewReadLimit)
		result.Truncated = true
	}
	result.Text = &text
	return nil
}

func reviewText(data []byte) bool {
	return utf8.Valid(data) && bytes.IndexFunc(data, func(r rune) bool {
		return unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r'
	}) == -1
}

func reviewPrefix(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

func reviewWorkspaceList(root *os.File, path string) ([]workspaceEntry, bool, error) {
	entries, cursor, err := workspaceTree(root, path, nil)
	if err != nil {
		return nil, false, errReviewScope
	}
	entries = slices.DeleteFunc(entries, func(item workspaceEntry) bool {
		return !validReviewPath(item.Path) || item.Kind != "file" && item.Kind != "directory"
	})
	slices.SortFunc(entries, func(a, b workspaceEntry) int { return strings.Compare(a.Path, b.Path) })
	return entries, cursor != nil, nil
}

func reviewWorkspaceSearch(ctx context.Context, root *os.File, path, query string) ([]reviewMatch, bool, error) {
	match := strings.ToLower(query)
	dirs := []string{path}
	bytesLeft, filesLeft, dirsLeft := reviewScanBytes, reviewScanFiles, reviewScanDirs
	found := []reviewMatch{}
	truncated := false
	for len(dirs) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if dirsLeft == 0 || filesLeft == 0 || bytesLeft == 0 {
			return found, true, nil
		}
		dir := dirs[0]
		dirs = dirs[1:]
		dirsLeft--
		entries, partial, err := reviewWorkspaceList(root, dir)
		if err != nil && dir == path {
			return nil, false, err
		}
		truncated = truncated || partial || err != nil
		for _, item := range entries {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			if item.Kind == "directory" {
				dirs = append(dirs, item.Path)
				continue
			}
			if filesLeft == 0 || bytesLeft == 0 {
				return found, true, nil
			}
			filesLeft--
			data, _, err := readWorkspaceBytes(root, item.Path, int64(min(bytesLeft, reviewFileLimit)))
			if err != nil {
				truncated = true
				continue
			}
			bytesLeft -= len(data)
			if !reviewText(data) {
				continue
			}
			for number, line := range strings.Split(string(data), "\n") {
				if strings.Contains(strings.ToLower(line), match) {
					if len(found) == reviewMatches {
						return found, true, nil
					}
					found = append(found, reviewMatch{item.Path, number + 1, reviewPrefix(strings.TrimSpace(line), 240)})
				}
			}
		}
	}
	return found, truncated, nil
}

func encodeReviewResult(result reviewWorkspaceResult) (string, error) {
	for {
		raw, err := json.Marshal(result)
		if err != nil {
			return "", err
		}
		// Also bound the escaped result as a string inside the broker reply.
		outer, err := json.Marshal(string(raw))
		if err != nil {
			return "", err
		}
		if len(outer) < reviewOutputLimit {
			return string(raw), nil
		}
		result.Truncated = true
		switch {
		case len(result.Entries) > 0:
			result.Entries = result.Entries[:len(result.Entries)-1]
		case len(result.Matches) > 0:
			result.Matches = result.Matches[:len(result.Matches)-1]
		case result.Text != nil && len(*result.Text) > 0:
			text := reviewPrefix(*result.Text, len(*result.Text)/2)
			result.Text = &text
		default:
			return "", errReviewScope
		}
	}
}
