package ade

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"ez-code/internal/acp"
	"ez-code/internal/tasks"
)

// ompToolPrefix is in front of the name of an ez-code tool where OMP offers it
// as a command.
const ompToolPrefix = "mcp__ez_code_surface_"

// ompOwnCall tells whether a call does nothing but call one of ez-code's tools.
// OMP offers MCP tools as commands of its bash tool, so it asks about each call
// as it does about any command. The tools themselves check what a session may
// do, so there is nothing left for the user to decide.
func ompOwnCall(call *acp.Update) bool {
	input, _ := call.RawInput.(map[string]any)
	for key := range input {
		// An environment, a folder or a terminal of its own is more than the
		// call of a tool.
		if key != "command" && key != "timeout" {
			return false
		}
	}
	command, _ := input["command"].(string)
	return ompOwnCommand(command)
}

var (
	ompHeredoc = regexp.MustCompile(`^(.*?)[ \t]*<<[ \t]*'([A-Za-z_]+)'[ \t]*$`)
	// What a shell takes as it stands outside of quotes.
	ompPlain = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+`)
)

// ompOwnCommand reads a command the way a shell does, and only as much of the
// shell's language as such a call needs: anything else is for the user to see.
func ompOwnCommand(command string) bool {
	if strings.ContainsFunc(command, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
		return false
	}
	command = strings.Trim(command, " \t\n")
	if first, input, found := strings.Cut(command, "\n"); found {
		if m := ompHeredoc.FindStringSubmatch(first); m != nil {
			lines := strings.Split(input, "\n")
			// The first line that is the word ends the input. What follows it
			// would be another command.
			if slices.Index(lines, m[2]) != len(lines)-1 {
				return false
			}
			command = m[1]
		}
	}
	words, ok := shellWords(command)
	if !ok || len(words) == 0 {
		return false
	}
	tool, ok := strings.CutPrefix(words[0], ompToolPrefix)
	if !ok || tool != "ez_surface" && tool != "ez_surface_remove" && !slices.ContainsFunc(tasks.Tools(), func(t tasks.Tool) bool { return t.Name == tool }) {
		return false
	}
	return !slices.ContainsFunc(words[1:], func(word string) bool {
		// OMP reads the named file for @file, also as the value of a flag.
		if flag, value, _ := strings.Cut(word, "="); strings.HasPrefix(flag, "-") {
			word = value
		}
		return strings.HasPrefix(word, "@")
	})
}

// shellWords splits a command into its words. It gives up on everything that is
// more than words: expansions, operators, further lines and escapes.
func shellWords(command string) (words []string, ok bool) {
	word, started := "", false
	for command != "" {
		switch c := command[0]; c {
		case ' ', '\t':
			if started {
				words = append(words, word)
			}
			word, started = "", false
			command = command[1:]
		case '\'', '"':
			quoted, rest, closed := strings.Cut(command[1:], string(c))
			if !closed || c == '"' && strings.ContainsAny(quoted, "$`\\!") {
				return nil, false
			}
			word, started, command = word+quoted, true, rest
		default:
			plain := ompPlain.FindString(command)
			if plain == "" {
				return nil, false
			}
			word, started, command = word+plain, true, command[len(plain):]
		}
	}
	if started {
		words = append(words, word)
	}
	return words, true
}
