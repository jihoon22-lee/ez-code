package ade

import (
	"errors"
	"io"
	"os"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Only skip a word whose role the command syntax makes unambiguous.
// In particular file operands, redirections and option values naming files
// still go through the same path resolution as other tools.
func markScopeOperands(call *syntax.CallExpr, nonPaths map[*syntax.Word]bool) {
	cmd := call.Args[0].Lit()
	args := call.Args[1:]
	switch cmd {
	case "git":
		for len(args) > 0 {
			w := args[0]
			args = args[1:]
			switch w.Lit() {
			case "-C", "--git-dir", "--work-tree":
				if len(args) == 0 {
					return
				}
				args = args[1:]
			case "--no-pager", "--paginate", "--no-optional-locks", "--no-replace-objects", "--bare":
			case "grep":
				nonPaths[w] = true
				markSearchPattern(args, nonPaths)
				return
			case "status", "log", "branch", "diff", "show", "add", "commit", "switch", "checkout", "restore",
				"pull", "push", "fetch", "merge", "ls-files", "ls-tree", "rev-parse", "rev-list", "blame",
				"describe", "tag", "clone", "init", "worktree", "remote", "stash", "reset", "rebase", "config":
				nonPaths[w] = true
				return
			default:
				if !strings.HasPrefix(w.Lit(), "-C") {
					return
				}
			}
		}
	case "grep", "egrep", "fgrep", "rg":
		markSearchPattern(args, nonPaths)
	}
}

func markSearchPattern(args []*syntax.Word, nonPaths map[*syntax.Word]bool) {
	options := true
	explicit := false
	for i := 0; i < len(args); i++ {
		word := args[i]
		var b strings.Builder
		if !scopeLiteral(&b, word.Parts, false, false) {
			return
		}
		value := b.String()
		if !options || !strings.HasPrefix(value, "-") {
			if !explicit {
				nonPaths[word] = true
			}
			return
		}
		switch value {
		case "-e", "--regexp":
			i++
			if i < len(args) {
				nonPaths[args[i]] = true
			}
			explicit = true
		case "--":
			options = false
		case "--fixed-strings", "--line-number", "--ignore-case", "--word-regexp", "--invert-match",
			"--recursive", "--extended-regexp", "--quiet", "--with-filename", "--no-filename":
		default:
			// An explicit pattern (-e), a pattern file (-f), or an option
			// taking another argument changes which words name paths.
			if strings.HasPrefix(value, "--") || len(value) < 2 || strings.Trim(value[1:], "EFGinwxcqvrlLHhs") != "" {
				return
			}
		}
	}
}

// "$PWD/path" in a message has a known base. No arithmetic, parameter
// operators, unquoted splitting or nested expansions are accepted.
func scopePrintedPWD(word *syntax.Word) (string, bool) {
	if len(word.Parts) != 1 {
		return "", false
	}
	quote, ok := word.Parts[0].(*syntax.DblQuoted)
	if !ok || quote.Dollar || len(quote.Parts) != 2 {
		return "", false
	}
	param, ok := quote.Parts[0].(*syntax.ParamExp)
	if !ok || param.Param == nil || param.Param.Value != "PWD" || param.Flags != nil || param.Length || param.Width || param.Names != 0 ||
		param.Split != syntax.OptUnset || param.GlobSubst != syntax.OptUnset || param.RcExpand != syntax.OptUnset ||
		param.IsSet || len(param.Subscripts) != 0 || len(param.Modifiers) != 0 ||
		param.NestedParam != nil || param.Index != nil || param.Exp != nil || param.Slice != nil || param.Repl != nil || param.Excl {
		return "", false
	}
	var suffix strings.Builder
	if !scopeLiteral(&suffix, quote.Parts[1:], true, false) || !strings.HasPrefix(suffix.String(), "/") ||
		strings.ContainsAny(suffix.String(), "\r\n") {
		return "", false
	}
	return "." + suffix.String(), true
}

// A single flat ls pattern, such as *.md, cannot expand to a different
// directory by itself. Inspect a bounded list of names, including symlinks,
// and let the regular resolver determine every match's owners. Neither this
// pattern nor its result can be turned into a session or project grant.
func scopeListSuffix(directory, word string, add func(string)) bool {
	suffix, ok := strings.CutPrefix(word, "*.")
	if !ok || suffix == "" || len(suffix) > 32 || strings.Trim(suffix, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") != "" {
		return false
	}
	d, err := os.Open(directory)
	if err != nil {
		return false
	}
	defer d.Close()
	entries, err := d.ReadDir(513)
	if len(entries) > 512 || (err != nil && !errors.Is(err, io.EOF)) {
		return false
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "."+suffix) {
			if strings.HasPrefix(e.Name(), "-") {
				return false
			}
			add(e.Name())
		}
	}
	return true
}
