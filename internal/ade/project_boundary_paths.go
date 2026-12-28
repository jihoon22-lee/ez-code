package ade

import (
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// scopePaths holds filesystem facts, collected before taking State.mu. The
// permission hook and the approval card must identify exactly the same owners.
// No shell expansion, command execution or reading file contents here.
type scopePaths struct {
	paths     []string
	uncertain bool
}

func resolveScopePaths(directory, action string, resources []string) scopePaths {
	var out scopePaths
	if !filepath.IsAbs(directory) || len(resources) == 0 {
		return scopePaths{uncertain: true}
	}
	add := func(path string) {
		if path == "" || strings.IndexByte(path, 0) >= 0 || len(path) > 4096 || len(out.paths) >= 256 {
			out.uncertain = true
			return
		}
		if !filepath.IsAbs(path) {
			// Keep ".." after a symlink until pathEnds has checked both spellings.
			path = directory + "/" + path
		}
		ends := pathEnds(path)
		if len(ends) == 0 {
			out.uncertain = true
		}
		for _, end := range ends {
			if !slices.Contains(out.paths, end) {
				out.paths = append(out.paths, end)
			}
		}
	}
	for _, resource := range resources {
		switch action {
		case "external_directory":
			path, ok := strings.CutSuffix(resource, "/*")
			if !ok || !literalScopeDirectory(path) {
				out.uncertain = true
				continue
			}
			add(path)
		case "read", "edit":
			if !strings.HasPrefix(resource, "skill://") {
				add(resource)
			}
		case "shell":
			if !scopeShellPaths(resource, add) {
				out.uncertain = true
			}
		default:
			out.uncertain = true
		}
		if out.uncertain {
			break
		}
	}
	return out
}

// Read syntax, never evaluate it. Native sends separate shell resources for
// subcommands. Dynamic words, unbounded globs and invalid syntax have no
// definite owner and cannot give rise to a durable grant.
func scopeShellPaths(command string, add func(string)) bool {
	if len(command) > 64<<10 {
		return false
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil || len(file.Stmts) == 0 {
		return false
	}
	ok := true
	executables := make(map[*syntax.Word]bool)
	syntax.Walk(file, func(node syntax.Node) bool {
		if !ok {
			return false
		}
		if call, isCall := node.(*syntax.CallExpr); isCall && len(call.Args) > 0 {
			executables[call.Args[0]] = true
		}
		word, isWord := node.(*syntax.Word)
		if !isWord {
			return true
		}
		var buf strings.Builder
		if !scopeLiteral(&buf, word.Parts, false) {
			ok = false
			return false
		}
		value := buf.String()
		if value == "" || executables[word] && !strings.Contains(value, "/") {
			// A bare program name is looked up on PATH. A nested workspace
			// named "git" is not an argument of every git invocation.
			return false
		}
		// Paths in assignments, option values and attached option arguments.
		if strings.HasPrefix(value, "-") {
			if _, v, found := strings.Cut(value, "="); found {
				value = v
			} else if strings.Contains(value, "/") {
				if len(value) < 3 || value[1] == '-' {
					ok = false
					return false
				}
				value = value[2:] // -C../sibling, -I/absolute/include
			} else {
				return false
			}
		}
		if strings.HasPrefix(value, "~") || strings.ContainsAny(value, "\n\r") {
			ok = false
			return false
		}
		if strings.Contains(value, "://") {
			return false
		}
		if strings.ContainsAny(value, " \t=:,") && strings.Contains(value, "/") {
			// A quoted path can contain spaces. A string containing another
			// absolute path (e.g. a nested command) isn't one such path.
			if strings.Contains(value, " /") || strings.Contains(value, "\t/") || strings.Contains(value, ":/") || strings.Contains(value, ",/") ||
				strings.Contains(value, " ../") || strings.Contains(value, " ./") {
				ok = false
				return false
			}
			if before, after, found := strings.Cut(value, "="); found && !strings.Contains(before, "/") {
				value = after
			}
		}
		if value != "" {
			add(value)
		}
		return false
	})
	return ok
}

func scopeLiteral(out *strings.Builder, parts []syntax.WordPart, quoted bool) bool {
	for _, part := range parts {
		switch part := part.(type) {
		case *syntax.SglQuoted:
			if part.Dollar {
				return false
			}
			out.WriteString(part.Value)
		case *syntax.DblQuoted:
			if part.Dollar || !scopeLiteral(out, part.Parts, true) {
				return false
			}
		case *syntax.Lit:
			s := part.Value
			for i := 0; i < len(s); i++ {
				if s[i] == '\\' && i+1 < len(s) && (!quoted || strings.ContainsRune("$`\"\\\n", rune(s[i+1]))) {
					i++
				} else if !quoted && strings.ContainsRune("*?[{", rune(s[i])) {
					return false
				}
				out.WriteByte(s[i])
			}
		default:
			return false
		}
	}
	return true
}

// Only the deepest registered workspace containing each resolved path owns
// it. This also keeps a nested third project outside a grant of its parent.
func (st *projectScopeState) scopeTargets(project string, paths scopePaths) []scopeOwner {
	st.mu.Lock()
	defer st.mu.Unlock()
	var owners []scopeOwner
	for _, path := range paths.paths {
		if owner, found := st.ownerOfLocked(path); found && owner.id != project && !slices.Contains(owners, owner) {
			owners = append(owners, owner)
		}
	}
	return owners
}
