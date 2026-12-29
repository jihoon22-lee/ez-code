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
	paths      []string
	uncertain  bool
	expression string
	pattern    bool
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
			if !out.shellPaths(directory, resource, add) {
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
func (paths *scopePaths) shellPaths(directory, command string, add func(string)) bool {
	if len(command) > 64<<10 {
		return false
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil || len(file.Stmts) == 0 {
		return false
	}
	ok := true
	var commandName *syntax.Word
	printed := make(map[*syntax.Word]bool)
	nonPaths := make(map[*syntax.Word]bool)
	var simple *syntax.CallExpr
	if len(file.Stmts) == 1 {
		if call, yes := file.Stmts[0].Cmd.(*syntax.CallExpr); yes && len(call.Assigns) == 0 {
			simple = call
		}
	}
	syntax.Walk(file, func(node syntax.Node) bool {
		if !ok {
			return false
		}
		if call, isCall := node.(*syntax.CallExpr); isCall && len(call.Args) > 0 {
			commandName = call.Args[0]
			markScopeOperands(call, nonPaths)
			switch commandName.Lit() {
			case "echo", "printf":
				for _, arg := range call.Args[1:] {
					printed[arg] = true
				}
			}
		}
		word, isWord := node.(*syntax.Word)
		if !isWord {
			return true
		}
		// "[" is the test command in "[ -f file ]", not a filename
		// pattern. Its operands still go through the normal path checks.
		if commandName == word && word.Lit() == "[" {
			return false
		}
		var buf strings.Builder
		if !scopeLiteral(&buf, word.Parts, false, false) {
			// Only a direct, unmodified invocation has the workspace as a
			// known current directory. Never run a substitution to find out.
			start, end := word.Pos().Offset(), word.End().Offset()
			if start > end || int(end) > len(command) {
				ok = false
				return false
			}
			literal := command[start:end]
			if simple != nil && printed[word] {
				if literal == "$(pwd)" || literal == `"$(pwd)"` {
					return false
				}
				if path, yes := scopePrintedPWD(word); yes {
					add(path)
					return false
				}
			}
			if simple != nil && len(simple.Args) == 2 && simple.Args[0].Lit() == "ls" && simple.Args[1] == word &&
				scopeListSuffix(directory, literal, add) {
				paths.pattern = true
				return false
			}
			// Limit interpolation to plain messages. A command may pipe a
			// printed path into another program, so keep checking paths.
			buf.Reset()
			if printed[word] && scopeLiteral(&buf, word.Parts, false, true) && !strings.Contains(buf.String(), "/") {
				return false
			}
			paths.expression = clippedText(literal, 64)
			ok = false
			return false
		}
		if nonPaths[word] {
			return false
		}
		value := buf.String()
		if value == "" || (commandName == word || printed[word]) && !strings.Contains(value, "/") {
			// A bare program name is looked up on PATH. A nested workspace
			// named "git" is not an argument of every git invocation.
			return false
		}
		// Paths in assignments, option values and attached option arguments.
		if strings.HasPrefix(value, "-") {
			if commandName != nil && commandName.Lit() == "git" && strings.HasPrefix(value, "-C") && len(value) > 2 {
				value = value[2:]
			} else if _, v, found := strings.Cut(value, "="); found {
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

func scopeLiteral(out *strings.Builder, parts []syntax.WordPart, quoted, output bool) bool {
	for _, part := range parts {
		switch part := part.(type) {
		case *syntax.SglQuoted:
			if part.Dollar {
				return false
			}
			out.WriteString(part.Value)
		case *syntax.DblQuoted:
			if part.Dollar || !scopeLiteral(out, part.Parts, true, output) {
				return false
			}
		case *syntax.ParamExp:
			// A progress message like "echo step-$i" prints a value. Never
			// extend that exception to redirections, command substitutions,
			// or an expression such as ${name:-$(...)}.
			if !output || part.Param == nil || part.NestedParam != nil || part.Index != nil ||
				part.Exp != nil || part.Slice != nil || part.Repl != nil || part.Excl {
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
