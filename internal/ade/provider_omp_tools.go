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

// ompOwnCall tells whether a call does nothing but call ez-code's tools. OMP
// offers MCP tools as commands of its bash tool, so it asks about each call as
// it does about any command. The tools themselves check what a session may do,
// so there is nothing left for the user to decide.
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
	// What stands between two commands, and where their errors go.
	ompBetween = regexp.MustCompile(`^(?:&&|\|\||[;|\n])`)
	ompErrors  = regexp.MustCompile(`^2>(?:&1|/dev/null)(?:[ \t\n;|]|&&|$)`)
	ompLines   = regexp.MustCompile(`^(?:-(?:n ?)?[0-9]+)?$`)
)

// ompOwnCommand reads a command the way a shell does, and only as much of the
// shell's language as models use around such calls: several of them, a line
// printed in between, and the output cut short. Anything else is for the user
// to see.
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
	commands, ok := shellCommands(command)
	own := false
	for _, words := range commands {
		switch words[0] {
		case "echo":
		case "head", "tail":
			// Without a file they read what is piped to them.
			ok = ok && ompLines.MatchString(strings.Join(words[1:], " "))
		default:
			own = true
			ok = ok && ompOwnTool(words)
		}
	}
	return ok && own
}

func ompOwnTool(words []string) bool {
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

// shellCommands splits a command line into its commands and those into their
// words. It gives up on everything that is more than that: expansions, files
// to read or write, jobs in the background and escapes.
func shellCommands(line string) (commands [][]string, ok bool) {
	var words []string
	word, started := "", false
	end := func() {
		if started {
			words = append(words, word)
		}
		word, started = "", false
	}
	for line != "" {
		if !started && ompErrors.MatchString(line) {
			line = strings.TrimPrefix(strings.TrimPrefix(line, "2>&1"), "2>/dev/null")
			continue
		}
		if between := ompBetween.FindString(line); between != "" {
			end()
			if len(words) == 0 {
				return nil, false
			}
			commands, words, line = append(commands, words), nil, strings.TrimLeft(line[len(between):], " \t\n")
			continue
		}
		switch c := line[0]; c {
		case ' ', '\t':
			end()
			line = line[1:]
		case '\'', '"':
			quoted, rest, closed := strings.Cut(line[1:], string(c))
			if !closed || c == '"' && strings.ContainsAny(quoted, "$`\\!") {
				return nil, false
			}
			word, started, line = word+quoted, true, rest
		default:
			plain := ompPlain.FindString(line)
			if plain == "" {
				return nil, false
			}
			word, started, line = word+plain, true, line[len(plain):]
		}
	}
	end()
	if len(words) > 0 {
		commands = append(commands, words)
	}
	return commands, len(commands) > 0
}
