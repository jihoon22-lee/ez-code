package shellpaths

import (
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// view is a state in which every name and the current folder have one
// value. It is the environment that words are expanded in.
type view struct {
	r    *reader
	st   *state
	dir  string // "" when nobody knows
	pick map[string]expand.Variable
	io   stdio
}

// argument is one argument of a program and the word it comes from.
type argument struct {
	text string
	word *syntax.Word
}

func fieldTexts(fields []argument) []string {
	texts := make([]string, len(fields))
	for i, field := range fields {
		texts[i] = field.text
	}
	return texts
}

func joinedFields(fields []argument) string { return strings.Join(fieldTexts(fields), " ") }

func markedField(fields []argument) argument {
	for _, field := range fields {
		if marked(field.text) {
			return field
		}
	}
	return argument{}
}

func nodesOf(words []*syntax.Word) []syntax.Node {
	nodes := make([]syntax.Node, len(words))
	for i, word := range words {
		nodes[i] = word
	}
	return nodes
}

// views calls look for each combination of values that the names in nodes can
// have in st.
func (r *reader) views(st *state, nodes []syntax.Node, look func(*view)) {
	dirs := st.dirs
	if len(dirs) == 0 || len(dirs) > maxChoices/4 {
		dirs = []string{""}
	}
	var open []string
	for _, node := range nodes {
		syntax.Walk(node, func(node syntax.Node) bool {
			if param, ok := node.(*syntax.ParamExp); ok && param.Param != nil {
				if name := parameter(param.Param.Value); len(st.vars[name]) > 1 && !slices.Contains(open, name) {
					open = append(open, name)
				}
			}
			return true
		})
	}
	// With too many combinations, the names with the most values count as
	// ones that can have any.
	slices.SortStableFunc(open, func(a, b string) int { return len(st.vars[a]) - len(st.vars[b]) })
	total, picks := len(dirs), []map[string]expand.Variable{{}}
	for _, name := range open {
		values := st.vars[name]
		if total *= len(values); total > maxChoices*2 {
			total /= len(values)
			values = []expand.Variable{stringValue(anyText)}
		}
		var next []map[string]expand.Variable
		for _, pick := range picks {
			for _, value := range values {
				with := maps.Clone(pick)
				with[name] = value
				next = append(next, with)
			}
		}
		picks = next
	}
	for _, dir := range dirs {
		for _, pick := range picks {
			look(&view{r: r, st: st, dir: dir, pick: pick})
		}
	}
}

// fixed is the state a nested command starts in: this view and no other.
func (v *view) fixed() *state {
	st := v.st.clone()
	for name, value := range v.pick {
		st.vars[name] = []expand.Variable{value}
	}
	st.dirs = []string{v.dir}
	return st
}

func (v *view) in(dir string) *view {
	next := *v
	next.dir = dir
	return &next
}

// parameter is the name that holds a parameter: "$1" and "$#" are parts
// of "$@".
func parameter(name string) string {
	if name == "*" || name == "#" || name != "0" && name != "" && strings.Trim(name, "0123456789") == "" {
		return "@"
	}
	return name
}

func (v *view) Each(func(string, expand.Variable) bool) {}

func (v *view) Get(name string) expand.Variable {
	if name == "PWD" && v.st.vars[name] == nil {
		if v.dir == "" {
			return stringValue(anyText)
		}
		return stringValue(v.dir)
	}
	kept := parameter(name)
	value, found := v.pick[kept]
	if !found {
		switch values := v.st.vars[kept]; len(values) {
		case 0:
			value = v.r.outside(kept)
		case 1:
			value = values[0]
		default:
			value = stringValue(anyText)
		}
	}
	if kept == name || value.Kind != expand.Indexed {
		return value
	}
	switch name {
	case "*":
		return value
	case "#":
		return stringValue(strconv.Itoa(len(value.List)))
	}
	n, err := strconv.Atoi(name)
	if err != nil || n < 1 || n > len(value.List) {
		return expand.Variable{}
	}
	return stringValue(value.List[n-1])
}

// outside is the value a name has when the command does not set it. The Daemon
// does not know the environment of the tool: only what every shell sets, and
// the home folder.
func (r *reader) outside(name string) expand.Variable {
	switch name {
	case "HOME":
		if r.place.Home != "" {
			return stringValue(r.place.Home)
		}
	case "TMPDIR":
		return stringValue("/tmp")
	case "IFS":
		return expand.Variable{}
	case "@":
		return listValue(nil)
	case "0", "BASH_SOURCE":
		return stringValue("sh")
	case "SHELL":
		return stringValue("/bin/sh")
	case "PATH", "MANPATH", "LD_LIBRARY_PATH":
		// Lists of folders that programs are looked up in.
		return stringValue("")
	case "?", "!", "$", "PPID", "BASHPID", "RANDOM", "SRANDOM", "SECONDS", "EPOCHSECONDS", "EPOCHREALTIME", "LINENO",
		"UID", "EUID", "COLUMNS", "LINES", "SHLVL", "OPTIND", "PIPESTATUS":
		return stringValue("0")
	case "-", "USER", "LOGNAME", "HOSTNAME", "OSTYPE", "HOSTTYPE", "MACHTYPE", "LANG", "TERM", "BASH_VERSION":
		return stringValue(someName)
	}
	return stringValue(anyText)
}

func (v *view) config() *expand.Config {
	return &expand.Config{
		Env: v,
		CmdSubst: func(w io.Writer, cs *syntax.CmdSubst) error {
			_, err := io.WriteString(w, v.output(cs.Stmts))
			return err
		},
		ProcSubst: func(ps *syntax.ProcSubst) (string, error) {
			v.output(ps.Stmts)
			return "/dev/fd/63", nil
		},
		ReadDir2: v.readDir,
		ExtGlob:  true,
	}
}

// output is what nested statements print.
func (v *view) output(stmts []*syntax.Stmt) string {
	if !v.r.enter() {
		return anyText
	}
	defer func() { v.r.depth-- }()
	var out output
	v.r.apart(func() { v.r.block(v.fixed(), stmts, stdio{out: &out}) })
	return out.value()
}

// printedInto is the text of a "<(command)" that a statement reads.
func (v *view) printedInto(word *syntax.Word) (string, bool) {
	if word == nil {
		return "", false
	}
	if len(word.Parts) != 1 {
		return "", false
	}
	nested, ok := word.Parts[0].(*syntax.ProcSubst)
	if !ok {
		return "", false
	}
	return v.output(nested.Stmts), true
}

// nested goes through the commands inside of a word whose value does not
// matter, or cannot be told.
func (v *view) nested(node syntax.Node) {
	syntax.Walk(node, func(node syntax.Node) bool {
		switch node := node.(type) {
		case *syntax.CmdSubst:
			v.output(node.Stmts)
			return false
		case *syntax.ProcSubst:
			v.output(node.Stmts)
			return false
		}
		return true
	})
}

// opaque is true for a word that changes a value nobody knows, or picks a part
// of a list: what is left after that says nothing about the rest.
func (v *view) opaque(word *syntax.Word) (opaque bool) {
	syntax.Walk(word, func(node syntax.Node) bool {
		switch node := node.(type) {
		case *syntax.CmdSubst, *syntax.ProcSubst, *syntax.ArithmExp:
			return false
		case *syntax.ParamExp:
			if node.Param == nil {
				opaque = true
				return false
			}
			if node.Index != nil {
				word, ok := node.Index.(*syntax.Word)
				if !ok || word.Lit() == "" || strings.Trim(word.Lit(), "@*0123456789") != "" {
					opaque = true
				}
			}
			if node.Excl || node.Slice != nil && !literalSlice(node.Slice) {
				opaque = true
			}
			if !node.Length && (node.Exp != nil || node.Slice != nil || node.Repl != nil || node.Index != nil) {
				value := v.Get(node.Param.Value)
				opaque = opaque || marked(value.Str) || slices.ContainsFunc(value.List, marked)
			}
		}
		return !opaque
	})
	return opaque
}

func literalSlice(slice *syntax.Slice) bool {
	for _, part := range []syntax.ArithmExpr{slice.Offset, slice.Length} {
		if word, ok := part.(*syntax.Word); part != nil && (!ok || word.Lit() == "" || strings.Trim(word.Lit(), "0123456789") != "") {
			return false
		}
	}
	return true
}

// expanded runs one of the ways to expand a word, marking the result if the
// word cannot be told.
func (v *view) expanded(word *syntax.Word, how func(*expand.Config, *syntax.Word) (string, error)) string {
	if word == nil {
		return ""
	}
	if !v.opaque(word) {
		if text, err := how(v.config(), v.numbered(word)); err == nil {
			return text
		}
	}
	v.nested(word)
	return anyText
}

// numbered is a word with a number for each "$((…))" in it. The names in there
// can be unknown, but what comes out is never a path.
func (v *view) numbered(word *syntax.Word) *syntax.Word {
	parts, changed := v.numbers(word.Parts)
	if !changed {
		return word
	}
	return &syntax.Word{Parts: parts}
}

func (v *view) numbers(parts []syntax.WordPart) (all []syntax.WordPart, changed bool) {
	for i, part := range parts {
		var other syntax.WordPart
		switch part := part.(type) {
		case *syntax.ArithmExp:
			v.nested(part)
			other = &syntax.Lit{Value: "0"}
		case *syntax.DblQuoted:
			if inside, found := v.numbers(part.Parts); found {
				other = &syntax.DblQuoted{Dollar: part.Dollar, Parts: inside}
			}
		}
		if other != nil {
			if !changed {
				all, changed = slices.Clone(parts), true
			}
			all[i] = other
		}
	}
	return all, changed
}

func (v *view) word(word *syntax.Word) string { return v.expanded(word, expand.Literal) }

func (v *view) document(word *syntax.Word) string { return v.expanded(word, expand.Document) }

func (v *view) args(words []*syntax.Word) (args []argument) {
	for _, word := range words {
		args = append(args, v.fields(word)...)
	}
	return args
}

// fields are the arguments that a word becomes.
func (v *view) fields(word *syntax.Word) []argument {
	if v.opaque(word) {
		v.nested(word)
		return []argument{{anyText, word}}
	}
	r := v.r
	globbed, crowded := r.globbed, r.crowded
	r.globbed, r.crowded = false, false
	var texts []string
	var failed error
	for text, err := range expand.FieldsSeq(v.config(), v.numbered(word)) {
		if failed = err; err != nil {
			break
		}
		if texts = append(texts, text); len(texts) > maxFields {
			failed = fs.ErrInvalid
			break
		}
	}
	if failed != nil || r.crowded {
		v.nested(word)
		texts = []string{anyText}
	} else if r.globbed {
		texts = v.thinned(texts)
	}
	r.globbed, r.crowded = globbed, crowded
	fields := make([]argument, len(texts))
	for i, text := range texts {
		fields[i] = argument{text, word}
	}
	return fields
}

// thinned leaves one of the plain files that a pattern matched in a folder:
// they all belong to the same Project. Each folder and link can lead to
// another one. Showing the names in a folder is using it, whatever the
// program does with them.
func (v *view) thinned(texts []string) []string {
	seen := map[string]bool{}
	return slices.DeleteFunc(texts, func(text string) bool {
		path := text
		if !filepath.IsAbs(path) {
			path = v.dir + "/" + path
		}
		dir, name := filepath.Split(strings.TrimRight(path, "/"))
		dir = filepath.Clean(dir)
		mode, found := v.r.listed[dir][name]
		if !found {
			return false
		}
		if mode.IsRegular() {
			if seen[dir] {
				return true
			}
			seen[dir] = true
		}
		v.path(text)
		v.r.out.Pattern = true
		return false
	})
}

const (
	maxFields  = 4096     // arguments that one word can become
	maxFolder  = 4096     // names that are looked at in one folder
	maxFolders = 32 << 10 // and in all of them
)

// readDir is given to patterns. It reads names only.
func (v *view) readDir(dir string) ([]fs.DirEntry, error) {
	entries, err := v.r.readDir(dir)
	if err != nil && !v.r.crowded && strings.HasPrefix(v.dir+"/", filepath.Clean(dir)+"/") {
		// The command can be about to make the folder it goes to. Whatever a
		// pattern matches there then, it is in that folder.
		return nil, nil
	}
	return entries, err
}

func (r *reader) readDir(dir string) ([]fs.DirEntry, error) {
	r.globbed = true
	if r.crowded || r.entries > maxFolders || time.Now().After(r.until) {
		r.crowded = true
		return nil, fs.ErrPermission
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(maxFolder + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	r.entries += len(entries)
	if len(entries) > maxFolder {
		r.crowded = true
		return nil, fs.ErrPermission
	}
	names := make(map[string]os.FileMode, len(entries))
	for _, entry := range entries {
		names[entry.Name()] = entry.Type()
	}
	r.listed[filepath.Clean(dir)] = names
	return entries, nil
}

// assigned is the value that an assignment gives.
func (v *view) assigned(assign *syntax.Assign) expand.Variable {
	before := expand.Variable{}
	if assign.Append || assign.Index != nil {
		before = v.Get(assign.Name.Value)
	}
	switch {
	case assign.Index != nil:
		// Which element it is does not matter: "opaque" lets only the ones
		// that can be told through.
		v.nested(assign)
		return listValue([]string{anyText})
	case assign.Array != nil:
		var list []string
		if assign.Append {
			if list = slices.Clone(before.List); before.Kind != expand.Indexed && before.Str != "" {
				list = []string{before.Str}
			}
		}
		for _, elem := range assign.Array.Elems {
			if elem.Index != nil {
				v.nested(assign)
				return listValue([]string{anyText})
			}
			for _, field := range v.fields(elem.Value) {
				list = append(list, field.text)
			}
		}
		if len(list) > maxValues {
			list = []string{anyText}
		}
		return listValue(list)
	}
	text := v.expanded(assign.Value, expand.AssignValue)
	if assign.Append {
		text = before.String() + text
	}
	if len(text) > maxText {
		text = anyText
	}
	return stringValue(text)
}

// given looks at a value that programs get from their environment. Most of it
// they would have had anyway. What tells Git where to work is asked about.
func (v *view) given(assign *syntax.Assign, value expand.Variable) {
	text := value.String()
	if marked(text) {
		if name := assign.Name.Value; assign.Value != nil && (strings.HasPrefix(name, "GIT_") || name == "HOME" || name == "CDPATH") {
			v.operand(argument{text, assign.Value})
		}
		return
	}
	for part := range strings.SplitSeq(text, ":") {
		if strings.Contains(part, "/") && !isAddress(text) {
			v.path(part)
		}
	}
}

// path notes a folder or file that the command uses.
func (v *view) path(path string) {
	if path == "" || isDevice(path) {
		return
	}
	if !filepath.IsAbs(path) {
		if v.dir == "" {
			v.r.unknown(path)
			return
		}
		// Keep ".." after a link until both readings of it were looked up.
		path = v.dir + "/" + path
	}
	v.r.use(path)
}

// absolute is where a path leads from here, "" when nobody can tell.
func (v *view) absolute(path string) string {
	switch {
	case path == "" || marked(path) || isDevice(path):
		return ""
	case filepath.IsAbs(path):
		return filepath.Clean(path)
	case v.dir == "":
		return ""
	}
	return filepath.Join(v.dir, path)
}

// follow goes through a script that the command makes itself, and gives the
// states after it. inside is the state a shell would read it in, nil for
// another interpreter. Files that were there before are not read, so what this
// one leaves open is not asked about either.
func (v *view) follow(file argument, inside *state) (ok, failed *state) {
	text := v.r.written[v.absolute(file.text)]
	if file.word != nil {
		if printed, nested := v.printedInto(file.word); nested {
			text = printed // "<(command)"
		}
	}
	if text == "" {
		return nil, nil
	}
	first, _, _ := strings.Cut(text, "\n")
	if inside == nil || marked(text) || strings.HasPrefix(first, "#!") && !strings.Contains(first, "sh") {
		if v.program(text); inside == nil {
			return nil, nil
		}
		somewhere := inside.clone()
		somewhere.dirs = []string{""}
		return somewhere, somewhere
	}
	out := v.r.out
	unknown, expression := out.Unknown, out.Expression
	ok, failed = v.r.script(inside, text, stdio{})
	out.Unknown, out.Expression = unknown || v.r.spent, expression
	return ok, failed
}

// isDevice is true for what looks like a file and is none.
func isDevice(path string) bool {
	if name, ok := strings.CutPrefix(path, "/dev/"); ok {
		name, _, _ = strings.Cut(name, "/")
		switch name {
		case "null", "zero", "full", "random", "urandom", "stdin", "stdout", "stderr", "tty", "fd", "tcp", "udp":
			return !strings.Contains(path, "..")
		}
	}
	return false
}

// operand looks at an argument that can name a file or a folder.
func (v *view) operand(field argument) {
	text := field.text
	if paths := fileAddress(text); len(paths) > 0 && !marked(text) {
		for _, path := range paths {
			v.literal(path)
		}
		return
	} else if len(paths) > 0 {
		text = paths[0]
	} else if isAddress(text) {
		return
	}
	if !marked(text) {
		v.literal(text)
		return
	}
	v.r.unknown(v.part(field.word))
	v.mention(source(field.word))
	known, _, _ := strings.Cut(text, anyText)
	if i := strings.LastIndexByte(known, '/'); i >= 0 && v.dir != "" {
		v.path(known[:i+1])
	}
}

// fileAddress are the paths that "file:/path" and "file://host/path" can mean.
// Git takes the host for a part of it, and curl leaves out what is behind a "?".
func fileAddress(text string) (paths []string) {
	const scheme = "file:"
	if len(text) < len(scheme) || !strings.EqualFold(text[:len(scheme)], scheme) {
		return nil
	}
	forms := []string{text[len(scheme):]}
	if rest, found := strings.CutPrefix(forms[0], "//"); found {
		if i := strings.IndexByte(rest, '/'); i > 0 && !marked(rest[:i]) {
			forms = append(forms, rest[i:])
		}
	}
	for _, form := range forms {
		short, _, _ := strings.Cut(form, "?")
		short, _, _ = strings.Cut(short, "#")
		for _, path := range []string{form, short, filepath.Clean(short)} {
			if path = unescaped(path); path != "" && path != "." && !slices.Contains(paths, path) {
				paths = append(paths, path)
			}
		}
	}
	return paths
}

// unescaped takes "%64" for "d", and leaves alone what only looks like it.
func unescaped(text string) string {
	var plain strings.Builder
	for i := 0; i < len(text); i++ {
		if i+2 < len(text) && text[i] == '%' {
			if n, err := strconv.ParseUint(text[i+1:i+3], 16, 8); err == nil {
				plain.WriteByte(byte(n))
				i += 2
				continue
			}
		}
		plain.WriteByte(text[i])
	}
	return plain.String()
}

func isAddress(text string) bool {
	scheme, _, found := strings.Cut(text, "://")
	return found && scheme != "" && strings.Trim(scheme, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789+.-") == ""
}

// literal looks at an argument that is known: a path, one behind a name as in
// "of=file", or several as in "from:to".
func (v *view) literal(text string) {
	if text == "" {
		return
	}
	if strings.ContainsAny(text, " \t\n") {
		v.program(text)
		if strings.Contains(text, "\n") {
			return
		}
	}
	if name, value, found := strings.Cut(text, "="); found && !strings.Contains(name, "/") {
		text = value
	}
	if strings.ContainsAny(text, ":,=@") {
		for _, part := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(":,=@", r) }) {
			if home, ok := strings.CutPrefix(part, "~/"); ok && v.r.place.Home != "" {
				v.path(v.r.place.Home + "/" + home)
			} else if strings.HasPrefix(part, "/") || strings.HasPrefix(part, "./") || strings.HasPrefix(part, "../") {
				v.path(part)
			}
		}
	}
	if home, ok := strings.CutPrefix(text, "~/"); ok && v.r.place.Home != "" {
		v.path(v.r.place.Home + "/" + home) // the program does what the shell did not
	}
	v.path(text)
}

// program looks at a text that is no path but can have some in it: a script in
// another language, or a sentence.
func (v *view) program(text string) {
	if marked(text) {
		text = strings.ReplaceAll(text, anyText, " ")
	}
	v.mention(text)
	if v.dir == "" {
		return
	}
	for _, token := range Tokens(text, len(text)) {
		if home, ok := strings.CutPrefix(token, "~/"); ok {
			if v.r.place.Home != "" {
				v.path(v.r.place.Home + "/" + home)
			}
		} else if token == ".." || strings.HasPrefix(token, "../") || strings.Contains(token, "/../") {
			v.path(token)
		}
	}
}

// mention keeps a text in which registered folders are looked for by name, and
// the folder that it is used in.
func (v *view) mention(text string) {
	if text == "" {
		return
	}
	out := v.r.out
	if v.dir != "" && !slices.Contains(out.Folders, v.dir) {
		out.Folders = append(out.Folders, v.dir)
	}
	if slices.Contains(out.Texts, text) {
		return
	}
	if len(out.Texts) >= 256 {
		v.r.giveUp()
		return
	}
	out.Texts = append(out.Texts, text)
}

// Tokens are the pieces of a text between spaces, quotes and brackets.
func Tokens(text string, limit int) []string {
	tokens := strings.FieldsFunc(text, func(r rune) bool { return r <= ' ' || strings.ContainsRune("'\"`;|&<>(){}[],=:", r) })
	return tokens[:min(limit, len(tokens))]
}

// part is the first part of a word that nobody can tell the value of.
func (v *view) part(word *syntax.Word) (part string) {
	if word == nil {
		return ""
	}
	syntax.Walk(word, func(node syntax.Node) bool {
		if part != "" {
			return false
		}
		switch node := node.(type) {
		case *syntax.ParamExp:
			value := expand.Variable{}
			if node.Param != nil {
				value = v.Get(node.Param.Value)
			}
			if node.Param == nil || marked(value.Str) || slices.ContainsFunc(value.List, marked) || v.opaque(&syntax.Word{Parts: []syntax.WordPart{node}}) {
				part = source(node)
			}
		case *syntax.CmdSubst:
			if marked(v.output(node.Stmts)) {
				part = source(node)
			}
			return false
		}
		return true
	})
	if part == "" {
		part = source(word)
	}
	return part
}

// source is a part of a command as it was written.
func source(node syntax.Node) string {
	var out strings.Builder
	if word, ok := node.(*syntax.Word); ok && word == nil {
		return ""
	}
	_ = syntax.NewPrinter(syntax.SingleLine(true)).Print(&out, node)
	return out.String()
}

// condition looks at the files that "[[ … ]]" asks about.
func (v *view) condition(test syntax.TestExpr) {
	switch test := test.(type) {
	case *syntax.ParenTest:
		v.condition(test.X)
	case *syntax.UnaryTest:
		switch test.Op {
		case syntax.TsNot:
			v.condition(test.X)
		case syntax.TsExists, syntax.TsRegFile, syntax.TsDirect, syntax.TsCharSp, syntax.TsBlckSp, syntax.TsNmPipe, syntax.TsSocket,
			syntax.TsSmbLink, syntax.TsSticky, syntax.TsGIDSet, syntax.TsUIDSet, syntax.TsGrpOwn, syntax.TsUsrOwn, syntax.TsModif,
			syntax.TsRead, syntax.TsWrite, syntax.TsExec, syntax.TsNoEmpty:
			v.tested(test.X)
		default:
			v.nested(test.X)
		}
	case *syntax.BinaryTest:
		switch test.Op {
		case syntax.AndTest, syntax.OrTest:
			v.condition(test.X)
			v.condition(test.Y)
		case syntax.TsNewer, syntax.TsOlder, syntax.TsDevIno:
			v.tested(test.X)
			v.tested(test.Y)
		default:
			v.nested(test)
		}
	case nil:
	default:
		v.nested(test)
	}
}

func (v *view) tested(test syntax.TestExpr) {
	if word, ok := test.(*syntax.Word); ok {
		v.operand(argument{v.word(word), word})
		return
	}
	v.nested(test)
}

// chdir follows "cd". Without the folder the shell stays where it was.
func (v *view) chdir(name string, args []argument) (ok, failed *state) {
	st, to := v.st.clone(), argument{text: v.Get("HOME").Str}
	physical, turned, options := false, name == "pushd" && len(args) == 0, true
	var folders []argument
	for _, arg := range args {
		switch {
		case !options || arg.text == "-" || arg.text == "" || !strings.ContainsAny(arg.text[:1], "-+"):
			folders = append(folders, arg)
		case arg.text == "--":
			options = false
		case arg.text == "-P":
			physical = true
		case name == "pushd" && strings.Trim(arg.text[1:], "0123456789") == "":
			turned = true // "+1" is a folder it was in before
		}
	}
	if len(folders) > 0 {
		to = folders[0]
	}
	st.been = withText(st.been, v.dir)
	if to.text == "-" || turned {
		if st.dirs = v.st.been; len(st.dirs) == 0 {
			st.dirs = []string{""}
		}
		return st, v.fixed()
	}
	if marked(to.text) || v.st.vars["CDPATH"] != nil && !strings.HasPrefix(to.text, "/") && !strings.HasPrefix(to.text, ".") {
		if to.word == nil {
			v.r.unknown("cd")
		} else {
			v.operand(to)
			v.r.unknown(source(to.word))
		}
		st.dirs = []string{""}
		return st, v.fixed()
	}
	if to.text == "" {
		return v.st, v.st
	}
	v.path(to.text)
	dir := to.text
	if !filepath.IsAbs(dir) {
		if v.dir == "" {
			return v.st, v.st
		}
		dir = v.dir + "/" + dir
	}
	if physical {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
	}
	dir = filepath.Clean(dir)
	st.dirs = []string{dir}
	if info, err := os.Stat(dir); err == nil && info.IsDir() && len(folders) < 2 {
		return st, nil
	}
	return st, v.fixed()
}

// builtin follows the builtins that set names.
func (v *view) builtin(name string, args []argument) *state {
	st := v.st.clone()
	mark := stringValue(anyText)
	switch name {
	case "unset":
		for _, arg := range args {
			if delete(st.funcs, arg.text); syntax.ValidName(arg.text) {
				st.set(arg.text, expand.Variable{})
			}
		}
	case "set":
		for i, arg := range args {
			if arg.text == "--" || arg.text != "-" && !strings.HasPrefix(arg.text, "-") && !strings.HasPrefix(arg.text, "+") {
				if i > 0 && (strings.HasSuffix(args[i-1].text, "o")) && arg.text != "--" {
					continue // the name of an option, as in "set -o pipefail"
				}
				if arg.text == "--" {
					i++
				}
				st.set("@", listValue(fieldTexts(args[i:])))
				break
			}
		}
	case "shift":
		n, err := 1, error(nil)
		if len(args) > 0 {
			n, err = strconv.Atoi(args[0].text)
		}
		var after []expand.Variable
		for _, list := range v.st.vars["@"] {
			if err != nil || list.Kind != expand.Indexed || slices.ContainsFunc(list.List, marked) {
				list = listValue([]string{anyText})
			} else {
				list = listValue(list.List[min(max(n, 0), len(list.List)):])
			}
			after = withValue(after, list)
		}
		if after != nil {
			st.set("@", after...)
		}
	case "getopts":
		if len(args) > 1 && syntax.ValidName(args[1].text) {
			st.set(args[1].text, stringValue(someName))
		}
		st.set("OPTARG", mark)
	case "mapfile", "readarray":
		if n := len(args); n > 0 && syntax.ValidName(args[n-1].text) {
			lines := []string{anyText}
			if v.io.in != nil {
				lines = strings.Split(strings.TrimRight(*v.io.in, "\n"), "\n")
			}
			st.set(args[n-1].text, listValue(lines))
		}
	case "read":
		v.read(st, args)
	}
	return st
}

// read sets names to what a line can have in it.
func (v *view) read(st *state, args []argument) {
	var names []string
	for i := 0; i < len(args); i++ {
		switch text := args[i].text; {
		case text == "-a":
			if i++; i < len(args) {
				st.set(args[i].text, listValue([]string{anyText}))
			}
			return
		case strings.HasPrefix(text, "-"):
			if strings.ContainsAny(text[len(text)-1:], "dnNptui") {
				i++
			}
		case syntax.ValidName(text):
			names = append(names, text)
		}
	}
	if len(names) == 0 {
		names = []string{"REPLY"}
	}
	values := make([][]expand.Variable, len(names))
	if v.io.in == nil {
		for i := range names {
			values[i] = []expand.Variable{stringValue(anyText)}
		}
	} else {
		for line := range strings.Lines(*v.io.in) {
			parts := expand.ReadFields(&expand.Config{Env: v}, strings.TrimRight(line, "\n"), len(names), true)
			for i := range names {
				part := ""
				if i < len(parts) {
					part = parts[i]
				}
				values[i] = withValue(values[i], stringValue(part))
			}
		}
	}
	for i, name := range names {
		if len(values[i]) == 0 {
			values[i] = []expand.Variable{stringValue("")}
		}
		st.set(name, values[i]...)
	}
}
