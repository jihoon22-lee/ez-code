// Package shellpaths tells which folders a shell command works in, without
// running it.
//
// It is there so that an agent does not get into another Project by mistake,
// and so that the user is only asked when it is about to. It does not hold back
// a command that is written to get past it: a program can do anything once it
// runs, and a script that an earlier command wrote is not looked at when it is
// started. The limits of the system, the modes of the CLI and the user's own
// rules for commands are for that. What it cannot tell it says so, in place of
// a guess, but for what other programs print and for arguments that are names
// more often than paths.
package shellpaths

import (
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// Place is where a command runs.
type Place struct {
	Dir  string // the folder of the Session
	Home string // the home folder of its tools, "" when it is not known
	// Command is the whole command, when it is known, and Workdir the folder it
	// starts in, "" for Dir. OpenCode asks about the parts of a command, without
	// the "cd" and the assignments between them.
	Command, Workdir string
}

// Result is what the text of a command tells.
type Result struct {
	// Paths are the files and folders it uses. They are absolute, and written
	// as the program gets them: neither links nor ".." are followed.
	Paths []string
	// Texts are programs in other languages and sentences. They can name a
	// folder without it being an argument. Folders are those that they are used
	// in, as far as that is known.
	Texts, Folders []string
	// Unknown is set when only running the command would tell all of them.
	// Expression is the first part that makes it so, "" when there is none
	// to show.
	Unknown    bool
	Expression string
	// Pattern is set when some of the paths are what a pattern matched now.
	Pattern bool
}

// Read tells which folders a command works in, given the parts of it that are
// asked about.
func Read(place Place, parts []string) Result {
	select {
	case reading <- struct{}{}:
	default:
		return Result{Unknown: true}
	}
	answer := make(chan Result, 1)
	go func() {
		var out Result
		defer func() {
			// The text comes from an agent. Whatever it does to the parser, the
			// command is asked about and the Daemon goes on.
			if failure := recover(); failure != nil {
				log.Printf("a command could not be read: %v", failure)
				out.Unknown = true
			}
			<-reading
			answer <- out
		}()
		out.read(place, parts)
	}()
	select {
	case out := <-answer:
		return out
	case <-time.After(2 * maxTime):
		// It has its own limits, but a folder can be on a disk that does not
		// answer.
		return Result{Unknown: true}
	}
}

// reading holds those that go on, so that such a disk stops no more than these.
var reading = make(chan struct{}, 64)

func (out *Result) read(place Place, parts []string) {
	r := reader{out: out, place: place, until: time.Now().Add(maxTime), listed: map[string]map[string]os.FileMode{}, known: map[string]bool{}, written: map[string]string{}}
	r.request(parts)
}

// reader follows a command the way Bash would, to learn which folders it
// works in. It runs nothing and reads no file, only names in folders. What the
// text settles by itself is known: assignments, written lists, "cd", "$HOME",
// a quoted script. Every other value is marked, and where a marked one can be
// a path the command is uncertain. Reading goes on after that, so that the
// folders the command does name are still found.
type reader struct {
	out   *Result
	place Place
	// steps, depth and until keep a command from being made to take long. spent
	// is set once a limit was reached: what comes after it was not read.
	steps, depth int
	until        time.Time
	spent        bool
	flow
	// written is what the command puts into files. It can run them after that.
	written map[string]string
	// listed are the names in the folders that patterns were matched in,
	// entries how many they are. globbed and crowded are about the word that
	// is being read: whether it has a pattern, and one in too large a folder.
	listed           map[string]map[string]os.FileMode
	entries          int
	globbed, crowded bool
	// known are the paths that were already looked up.
	known map[string]bool
}

// flow is about the shell that is being followed.
type flow struct {
	// left are the states in which the function that is being read returned,
	// broke those in which the body of a loop stopped early, and far the ones
	// that end more than one loop.
	left, broke, far []*state
	// calls and loops are how many functions and loops are around what is being
	// read. Outside of them "return" and "break" are errors that stop nothing.
	calls, loops int
	// execfail is set where the shell can go on after an "exec" that failed.
	execfail bool
}

const (
	maxSteps   = 4_000
	maxDepth   = 24
	maxText    = 64 << 10
	maxChoices = 64  // combinations of values that are gone through
	maxValues  = 128 // values one name can have
	maxPaths   = 1024

	// maxTime is for folders that take long to look through. The agent waits.
	maxTime = time.Second

	// anyText stands for any text at all, someName for one that is not a
	// path: a number, a date, a hash, the name of a file without its folder.
	anyText  = "\uE000"
	someName = "x"
)

func marked(text string) bool { return strings.Contains(text, anyText) }

// state is what is settled at one point of a command. It is never changed
// once it is shared: whatever changes it does so in a copy.
type state struct {
	// vars has every value a name can have here. One that is missing comes
	// from outside of the command.
	vars  map[string][]expand.Variable
	funcs map[string][]*syntax.Stmt
	// dirs are the folders the shell can be in, been those it was in before.
	// "" is one that nobody knows.
	dirs, been []string
}

func (st *state) clone() *state {
	next := &state{maps.Clone(st.vars), maps.Clone(st.funcs), slices.Clone(st.dirs), slices.Clone(st.been)}
	if next.vars == nil {
		next.vars = map[string][]expand.Variable{}
	}
	if next.funcs == nil {
		next.funcs = map[string][]*syntax.Stmt{}
	}
	return next
}

func (st *state) size() int {
	n := len(st.dirs) + len(st.been)
	for _, values := range st.vars {
		n += len(values)
	}
	for _, bodies := range st.funcs {
		n += len(bodies)
	}
	return n
}

func (st *state) set(name string, values ...expand.Variable) {
	if old := st.vars[name]; slices.ContainsFunc(old, func(v expand.Variable) bool { return v.ReadOnly }) {
		values = append(slices.Clip(old), values...) // it can have kept its value
	}
	if len(values) > maxValues {
		values = []expand.Variable{stringValue(anyText)}
	}
	st.vars[name] = values
}

// stdio is what a statement reads and where its output goes. in is nil when
// nobody can tell, out is nil when no other part of the command uses it.
type stdio struct {
	in  *string
	out *output
}

// output collects what statements print, as far as it can be told.
type output struct {
	text string
	// either is set once the lines are not all printed, only some of them.
	either bool
}

func (o *output) print(text string) {
	if o == nil || text == "" {
		return
	}
	if len(o.text)+len(text) > maxText {
		o.text = anyText
		return
	}
	o.text += text + "\n"
}

// value is the output as the one text that a substitution becomes.
func (o *output) value() string {
	text := strings.TrimRight(o.text, "\n")
	if !o.either || !strings.Contains(text, "\n") {
		return text
	}
	if plain(text) {
		return someName
	}
	return anyText
}

// plain is true for a text that leads to no other folder.
func plain(text string) bool {
	return !marked(text) && !strings.Contains(text, "/") && !strings.Contains(text, "..") && !strings.HasPrefix(text, "~")
}

func stringValue(text string) expand.Variable {
	return expand.Variable{Set: true, Kind: expand.String, Str: text}
}

func listValue(texts []string) expand.Variable {
	return expand.Variable{Set: true, Kind: expand.Indexed, List: texts}
}

func sameValue(a, b expand.Variable) bool {
	return a.Set == b.Set && a.Kind == b.Kind && a.Str == b.Str && slices.Equal(a.List, b.List) && maps.Equal(a.Map, b.Map)
}

func withValue(values []expand.Variable, value expand.Variable) []expand.Variable {
	if slices.ContainsFunc(values, func(v expand.Variable) bool { return sameValue(v, value) }) {
		return values
	}
	return append(values, value)
}

func withText(texts []string, more ...string) []string {
	for _, text := range more {
		if !slices.Contains(texts, text) {
			texts = append(slices.Clip(texts), text)
		}
	}
	return texts
}

// request follows a command that OpenCode asks about in parts. The whole one is
// better: it has the "cd" and the assignments in front of a part as well. But
// another plugin can have changed it after it was seen.
func (r *reader) request(parts []string) {
	whole, dir := r.place.Command, r.start()
	if whole != "" && !slices.ContainsFunc(parts, func(part string) bool { return !strings.Contains(whole, part) }) {
		parts = []string{whole}
	}
	for _, part := range parts {
		if marked(part) {
			r.out.Unknown = true
			continue
		}
		r.script(&state{dirs: []string{dir}}, part, stdio{})
	}
}

// start is the folder that a command starts in, "" when it is not one here.
func (r *reader) start() string {
	dir := r.place.Workdir
	if machine, path, found := strings.Cut(dir, ":"); found && !strings.Contains(machine, "/") {
		// OpenCode can run a command on another machine, which it names so.
		if machine != "local" {
			r.unknown(dir)
			return ""
		}
		dir = path
	}
	if rest, ok := strings.CutPrefix(dir, "~"); ok && (rest == "" || rest[0] == '/') {
		if r.place.Home == "" {
			r.unknown(dir)
			return ""
		}
		dir = r.place.Home + rest
	}
	if dir == "" {
		return r.place.Dir
	}
	if !filepath.IsAbs(dir) {
		dir = r.place.Dir + "/" + dir
	}
	r.use(dir)
	return filepath.Clean(dir)
}

// unknown notes that nobody can tell which folder is used. The first part that
// makes it so is shown to the user.
func (r *reader) unknown(part string) {
	r.out.Unknown = true
	if r.out.Expression == "" {
		r.out.Expression = clipped(strings.TrimSpace(part), 64)
	}
}

// clipped cuts a text that is only shown.
func clipped(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit] + "…"
}

// giveUp notes that not all of the command was read.
func (r *reader) giveUp() { r.out.Unknown, r.spent = true, true }

// use notes a path.
func (r *reader) use(path string) {
	if r.known[path] {
		return
	}
	if strings.IndexByte(path, 0) >= 0 || len(path) > 4096 || len(r.out.Paths) >= maxPaths {
		r.giveUp()
		return
	}
	r.known[path] = true
	r.out.Paths = append(r.out.Paths, path)
}

func (r *reader) step() bool {
	if r.steps++; r.steps <= maxSteps && time.Now().Before(r.until) {
		return true
	}
	r.giveUp()
	return false
}

func (r *reader) enter() bool {
	if r.depth >= maxDepth {
		r.giveUp()
		return false
	}
	r.depth++
	return true
}

// script follows a text that a shell reads.
func (r *reader) script(st *state, text string, io stdio) (ok, failed *state) {
	if len(text) > maxText || !r.enter() {
		r.giveUp()
		return st, st
	}
	defer func() { r.depth-- }()
	file, err := syntax.NewParser().Parse(strings.NewReader(text), "")
	if err != nil {
		// Other shells have a syntax of their own, and Bash runs the lines in
		// front of one that it cannot read. The folders that are written in it
		// are all that can be found.
		r.giveUp()
		r.views(st, nil, func(v *view) { v.program(text) })
		somewhere := st.clone()
		somewhere.dirs = []string{""}
		return somewhere, somewhere
	}
	return r.block(st, file.Stmts, io)
}

func (r *reader) block(st *state, stmts []*syntax.Stmt, io stdio) (ok, failed *state) {
	ok = st
	for _, stmt := range stmts {
		at := r.join(ok, failed)
		if at == nil {
			return nil, nil
		}
		ok, failed = r.stmt(at, stmt, io)
	}
	return ok, failed
}

// join is the state after any of several. Those that cannot happen are nil,
// and so is the result when none can.
func (r *reader) join(states ...*state) *state {
	var all *state
	for _, st := range states {
		switch {
		case st == nil || st == all:
			continue
		case all == nil:
			all = st
			continue
		}
		next := all.clone()
		for name := range st.vars {
			if _, found := next.vars[name]; !found {
				next.vars[name] = []expand.Variable{r.outside(name)}
			}
		}
		for name, values := range next.vars {
			more, found := st.vars[name]
			if !found {
				more = []expand.Variable{r.outside(name)}
			}
			values = slices.Clip(values) // the state it comes from keeps its own
			for _, value := range more {
				values = withValue(values, value)
			}
			next.set(name, values...)
		}
		for name, bodies := range st.funcs {
			for _, body := range bodies {
				if !slices.Contains(next.funcs[name], body) {
					next.funcs[name] = append(slices.Clip(next.funcs[name]), body)
				}
			}
		}
		next.dirs, next.been = withText(next.dirs, st.dirs...), withText(next.been, st.been...)
		all = next
	}
	return all
}

// stmt follows one statement. It gives the states after it succeeded and
// after it failed, nil for what cannot happen.
func (r *reader) stmt(st *state, stmt *syntax.Stmt, io stdio) (ok, failed *state) {
	if !r.step() {
		return st, st
	}
	io, files := r.redirect(st, stmt, io)
	if len(files) > 0 {
		io.out = &output{}
	}
	ok, failed = r.command(st, stmt.Cmd, io)
	for _, file := range files {
		r.writes(file, io.out.text)
	}
	if slices.ContainsFunc(stmt.Redirs, opens) {
		failed = r.join(failed, st) // where it cannot open the file, nothing runs
	}
	if stmt.Negated {
		ok, failed = failed, ok
	}
	if stmt.Background || stmt.Coprocess || stmt.Disown {
		return st, nil
	}
	return ok, failed
}

// opens is true for a redirection that can fail.
func opens(redirect *syntax.Redirect) bool {
	switch redirect.Op {
	case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
		return false
	case syntax.DplIn, syntax.DplOut:
		return strings.Trim(redirect.Word.Lit(), "0123456789-") != "" || redirect.Word.Lit() == ""
	}
	return !isDevice(redirect.Word.Lit())
}

// writes keeps what a command puts into a file.
func (r *reader) writes(file, text string) {
	switch file = filepath.Clean(file); {
	case text == "":
	case len(r.written[file])+len(text) > maxText:
		r.giveUp()
	default:
		r.written[file] += text + "\n"
	}
}

// apart reads what has a shell of its own.
func (r *reader) apart(read func()) {
	outer := r.flow
	r.flow = flow{}
	read()
	r.flow = outer
}

func (r *reader) command(st *state, cmd syntax.Command, io stdio) (ok, failed *state) {
	switch cmd := cmd.(type) {
	case nil:
		if io.in == nil {
			io.out.print(anyText) // $(<file)
		}
	case *syntax.CallExpr:
		return r.call(st, cmd, io)
	case *syntax.BinaryCmd:
		return r.binary(st, cmd, io)
	case *syntax.Block:
		return r.block(st, cmd.Stmts, io)
	case *syntax.Subshell:
		r.apart(func() { r.block(st, cmd.Stmts, io) })
	case *syntax.TimeClause:
		if cmd.Stmt != nil {
			return r.stmt(st, cmd.Stmt, io)
		}
	case *syntax.CoprocClause:
		r.stmt(st, cmd.Stmt, stdio{})
	case *syntax.IfClause:
		end := r.branches(st, cmd, io)
		return end, end
	case *syntax.CaseClause:
		end := r.cases(st, cmd, io)
		return end, end
	case *syntax.WhileClause:
		end := r.loop(st, func(at *state) *state {
			yes, no := r.block(at, cmd.Cond, io)
			if cmd.Until {
				yes, no = no, yes
			}
			if yes != nil {
				yes = r.join(r.block(yes, cmd.Do, io))
			}
			return r.join(yes, no)
		})
		return end, end
	case *syntax.ForClause:
		end := r.each(st, cmd, io)
		return end, end
	case *syntax.FuncDecl:
		if cmd.Name != nil {
			next := st.clone()
			next.funcs[cmd.Name.Value] = []*syntax.Stmt{cmd.Body}
			return next, nil
		}
		r.out.Unknown = true
	case *syntax.DeclClause:
		next := r.declare(st, cmd)
		return next, next
	case *syntax.TestClause:
		r.views(st, []syntax.Node{cmd}, func(v *view) { v.condition(cmd.X) })
	case *syntax.ArithmCmd:
		return r.counted(st, cmd), st
	case *syntax.LetClause:
		return r.counted(st, cmd), st
	default:
		r.out.Unknown = true
	}
	return st, st
}

func (r *reader) binary(st *state, cmd *syntax.BinaryCmd, io stdio) (ok, failed *state) {
	switch cmd.Op {
	case syntax.AndStmt:
		ok, failed = r.stmt(st, cmd.X, io)
		if ok == nil {
			return nil, failed
		}
		then, not := r.stmt(ok, cmd.Y, io)
		return then, r.join(failed, not)
	case syntax.OrStmt:
		ok, failed = r.stmt(st, cmd.X, io)
		if failed == nil {
			return ok, nil
		}
		printed := io.out != nil && io.out.text != ""
		before := 0
		if printed {
			before = len(io.out.text)
		}
		then, not := r.stmt(failed, cmd.Y, io)
		if printed && len(io.out.text) != before {
			io.out.either = true
		}
		return r.join(ok, then), not
	}
	// Both sides of a pipe have a shell of their own, but for the last one in
	// some shells.
	var text output
	r.apart(func() {
		r.stmt(st, cmd.X, stdio{io.in, &text})
		ok, failed = r.stmt(st, cmd.Y, stdio{&text.text, io.out})
	})
	end := r.join(st, ok, failed)
	return end, end
}

func (r *reader) branches(st *state, cmd *syntax.IfClause, io stdio) *state {
	if io.out != nil {
		defer func() { io.out.either = true }()
	}
	var ends []*state
	at := st
	for ; cmd != nil && at != nil; cmd = cmd.Else {
		yes, no := at, (*state)(nil)
		if len(cmd.Cond) > 0 {
			yes, no = r.block(at, cmd.Cond, io)
		}
		if yes != nil {
			ok, failed := r.block(yes, cmd.Then, io)
			ends = append(ends, ok, failed)
		}
		at = no
	}
	return r.join(append(ends, at)...)
}

func (r *reader) cases(st *state, cmd *syntax.CaseClause, io stdio) *state {
	if io.out != nil {
		defer func() { io.out.either = true }()
	}
	nodes, ends, all := []syntax.Node{cmd.Word}, []*state{}, false
	for _, item := range cmd.Items {
		for _, pattern := range item.Patterns {
			nodes = append(nodes, pattern)
			all = all || pattern.Lit() == "*"
		}
		ok, failed := r.block(st, item.Stmts, io)
		ends = append(ends, ok, failed)
	}
	r.views(st, nodes, func(v *view) {
		for _, node := range nodes {
			v.nested(node)
		}
	})
	if !all {
		ends = append(ends, st)
	}
	return r.join(ends...)
}

// once goes through the body of a loop one time. Every state it can end in
// counts, also those in which it stopped early.
func (r *reader) once(at *state, body func(*state) *state) *state {
	outer := r.broke
	r.broke = nil
	r.loops++
	end := r.join(append([]*state{body(at)}, r.broke...)...)
	r.loops--
	r.broke = append(outer, r.far...)
	return end
}

// loop goes through the body of a loop until nothing new can come of it.
func (r *reader) loop(st *state, around func(*state) *state) *state {
	body := func(at *state) *state { return r.once(at, around) }
	at := st
	for range 4 {
		next := r.join(at, body(at))
		if next.size() == at.size() {
			return next
		}
		at = next
	}
	// It goes on changing. What does can have any value.
	next := at.clone()
	for name, values := range at.vars {
		if len(values) != len(st.vars[name]) {
			next.set(name, stringValue(anyText))
		}
	}
	if len(at.dirs) != len(st.dirs) {
		next.dirs = withText(next.dirs, "")
	}
	return r.join(next, body(next))
}

func (r *reader) each(st *state, cmd *syntax.ForClause, io stdio) *state {
	body := func(at *state) *state { return r.join(r.block(at, cmd.Do, io)) }
	list, words := cmd.Loop.(*syntax.WordIter)
	if !words {
		if loop, ok := cmd.Loop.(*syntax.CStyleLoop); ok {
			st = r.counted(st, loop)
			return r.loop(st, func(at *state) *state { return r.join(at, body(r.counted(at, loop))) })
		}
		r.out.Unknown = true
		return st
	}
	var values []expand.Variable
	items := list.Items
	if !list.InPos.IsValid() {
		items = []*syntax.Word{{Parts: []syntax.WordPart{&syntax.DblQuoted{Parts: []syntax.WordPart{&syntax.ParamExp{Short: true, Param: &syntax.Lit{Value: "@"}}}}}}}
	}
	r.views(st, nodesOf(items), func(v *view) {
		for _, item := range v.args(items) {
			values = withValue(values, stringValue(item.text))
		}
	})
	if cmd.Select {
		values = []expand.Variable{stringValue(anyText)}
	}
	if len(values) == 0 || list.Name == nil {
		return st
	}
	with := func(at *state, values ...expand.Variable) *state {
		next := at.clone()
		next.set(list.Name.Value, values...)
		return next
	}
	if len(values) > 16 {
		return r.join(st, r.loop(with(st, values...), body))
	}
	// A short list is gone through as it is written.
	at, end := st, st
	for _, value := range values {
		if at = r.once(with(at, value), body); at == nil {
			break
		}
		end = r.join(end, at)
	}
	return end
}

// counted sets the names that an arithmetic expression assigns to a number.
func (r *reader) counted(st *state, node syntax.Node) *state {
	r.views(st, []syntax.Node{node}, func(v *view) { v.nested(node) })
	next := st
	number := func(name syntax.ArithmExpr) {
		word, ok := name.(*syntax.Word)
		if !ok || !syntax.ValidName(word.Lit()) {
			return
		}
		if next == st {
			next = st.clone()
		}
		next.set(word.Lit(), stringValue("0"))
	}
	syntax.Walk(node, func(node syntax.Node) bool {
		switch node := node.(type) {
		case *syntax.CmdSubst, *syntax.ProcSubst:
			return false
		case *syntax.BinaryArithm:
			switch node.Op {
			case syntax.Assgn, syntax.AddAssgn, syntax.SubAssgn, syntax.MulAssgn, syntax.QuoAssgn, syntax.RemAssgn,
				syntax.AndAssgn, syntax.OrAssgn, syntax.XorAssgn, syntax.ShlAssgn, syntax.ShrAssgn:
				number(node.X)
			}
		case *syntax.UnaryArithm:
			if node.Op == syntax.Inc || node.Op == syntax.Dec {
				number(node.X)
			}
		}
		return true
	})
	return next
}

func (r *reader) declare(st *state, cmd *syntax.DeclClause) *state {
	next := st.clone()
	local := cmd.Variant.Value == "local" || cmd.Variant.Value == "declare" || cmd.Variant.Value == "typeset"
	fixed := cmd.Variant.Value == "readonly"
	for _, assign := range append(slices.Clone(cmd.Assigns), cmd.Args...) {
		switch {
		case assign.Name == nil:
			// Options, or words that only running can tell the names from.
			r.views(st, []syntax.Node{assign}, func(v *view) {
				for _, field := range v.args([]*syntax.Word{assign.Value}) {
					if name, value, found := strings.Cut(field.text, "="); found && syntax.ValidName(name) {
						next.set(name, stringValue(value))
					} else if marked(field.text) {
						next.vars = map[string][]expand.Variable{}
					} else if strings.HasPrefix(field.text, "-") {
						fixed = fixed || strings.Contains(field.text, "r")
					}
				}
			})
		case assign.Naked:
			if _, found := next.vars[assign.Name.Value]; local && !found {
				next.set(assign.Name.Value, expand.Variable{})
			}
		default:
			r.assign(next, assign, cmd.Variant.Value == "export")
			if values := slices.Clone(next.vars[assign.Name.Value]); fixed {
				for i := range values {
					values[i].ReadOnly = true
				}
				next.vars[assign.Name.Value] = values
			}
		}
	}
	return next
}

// assign sets a name in st, which nothing else has yet. given is set when
// programs get the value too.
func (r *reader) assign(st *state, assign *syntax.Assign, given bool) {
	var values []expand.Variable
	r.views(st, []syntax.Node{assign}, func(v *view) {
		value := v.assigned(assign)
		values = withValue(values, value)
		if given {
			v.given(assign, value)
		}
	})
	st.set(assign.Name.Value, values...)
}

// call follows a program with its arguments, or assignments alone.
func (r *reader) call(st *state, call *syntax.CallExpr, io stdio) (ok, failed *state) {
	env := st
	if len(call.Assigns) > 0 {
		env = st.clone()
		for _, assign := range call.Assigns {
			r.assign(env, assign, len(call.Args) > 0)
		}
	}
	if len(call.Args) == 0 {
		return env, env
	}
	// The words are read before the assignments in front of them count.
	r.views(st, nodesOf(call.Args), func(v *view) {
		v.io = io
		yes, no := r.invoke(v, env, v.args(call.Args), asWritten)
		ok, failed = r.join(ok, yes), r.join(failed, no)
	})
	return ok, failed
}

// What the name of a program can mean depends on what starts it.
const (
	asWritten = iota // a function, a builtin or a program
	asBuiltin        // behind "command" and "builtin": not a function
	asProgram        // behind another program, or with its path: only a program
)

// invoke follows one program or builtin with the arguments it gets. env has
// what a script that it starts can see.
func (r *reader) invoke(v *view, env *state, args []argument, as int) (ok, failed *state) {
	if !r.step() {
		return v.st, v.st
	}
	replaces := len(args) > 0 && args[0].text == "exec" && !r.execfail
	v, args, as = v.unwrap(args, as)
	if len(args) == 0 {
		return v.st, v.st
	}
	if as != asWritten {
		env = &state{vars: env.vars, dirs: env.dirs, been: env.been}
	}
	if as == asProgram {
		// Whatever it does to itself, this shell stays as it is.
		r.apart(func() { r.started(v, env, args) })
		ok, failed = v.st, v.st
	} else {
		ok, failed = r.started(v, env, args)
	}
	if replaces && !marked(args[0].text) {
		return nil, nil // it takes the place of this shell
	}
	return ok, failed
}

func (r *reader) started(v *view, env *state, args []argument) (ok, failed *state) {
	st, name, rest := v.st, args[0].text, args[1:]
	if marked(name) {
		v.operand(args[0])
		name = ""
	} else if strings.Contains(name, "/") {
		v.path(name)
		inside := v.fixed()
		inside.set("@", listValue(fieldTexts(rest)))
		v.follow(args[0], inside)
		name = filepath.Base(name)
	} else if bodies := env.funcs[name]; len(bodies) > 0 {
		return r.function(v, env, bodies, rest)
	}
	switch name {
	case "cd", "pushd":
		return v.chdir(name, rest)
	case "popd":
		next := st.clone()
		next.dirs, next.been = withText(st.been, v.dir), withText(st.been, v.dir)
		return next, st
	case "exit", "return", "break", "continue":
		// With an argument that it does not take, the shell goes on.
		stays := len(rest) > 1 || len(rest) == 1 && (rest[0].text == "" || strings.Trim(rest[0].text, "0123456789") != "")
		switch name {
		case "exit":
		case "return":
			r.left = append(r.left, st)
			stays = stays || r.calls == 0
		default:
			r.broke = append(r.broke, st)
			if len(rest) > 0 {
				r.far = append(r.far, st)
			}
			stays = stays || r.loops == 0
		}
		if stays {
			return st, st
		}
		return nil, nil
	case "true", ":":
		return st, nil
	case "false":
		return nil, st
	case "eval":
		if text := joinedFields(rest); marked(text) {
			v.operand(argument{text: text, word: markedField(rest).word})
		} else {
			return r.script(st, text, v.io)
		}
	case "source", ".":
		return r.sourced(v, rest)
	case "trap":
		if len(rest) > 0 && !marked(rest[0].text) && rest[0].text != "-" {
			r.apart(func() { r.script(st, rest[0].text, stdio{}) })
		}
	case "shift":
		return v.builtin(name, rest), st
	case "shopt":
		r.execfail = r.execfail || slices.Contains(fieldTexts(rest), "execfail")
	case "unset", "set", "read", "mapfile", "readarray", "getopts":
		next := v.builtin(name, rest)
		return next, next
	}
	if hasOption(shells, name) {
		v.shell(name, env, rest)
		return st, st
	}
	if name == "printf" && len(rest) > 1 && rest[0].text == "-v" {
		next := st.clone()
		next.set(rest[1].text, stringValue(v.printed("printf", rest[2:])))
		return next, st
	}
	v.operands(name, rest)
	if v.io.out != nil {
		v.io.out.print(v.printed(name, rest))
	}
	return st, st
}

// sourced follows a file that this shell reads. It can set every name there
// is. Where it goes is only known when the command has written it.
func (r *reader) sourced(v *view, args []argument) (ok, failed *state) {
	for len(args) > 0 && len(args[0].text) > 1 && args[0].text[0] == '-' {
		if args[0].text == "-p" && len(args) > 1 {
			args = args[1:]
		}
		args = args[1:]
	}
	next := v.st.clone()
	next.vars = map[string][]expand.Variable{}
	if len(args) == 0 {
		return next, v.st
	}
	v.operand(args[0])
	inside := v.fixed()
	if len(args) > 1 {
		inside.set("@", listValue(fieldTexts(args[1:])))
	}
	outer := r.left
	r.left = nil
	r.calls++ // "return" ends the file
	ok, failed = v.follow(args[0], inside)
	r.calls--
	end := r.join(append(r.left, next, ok, failed)...)
	r.left = outer
	return end, end
}

func (r *reader) function(v *view, env *state, bodies []*syntax.Stmt, args []argument) (ok, failed *state) {
	if !r.enter() {
		return v.st, v.st
	}
	outer, loops := r.left, r.loops
	r.left, r.loops = nil, 0
	r.calls++
	defer func() { r.depth, r.calls, r.left, r.loops = r.depth-1, r.calls-1, outer, loops }()
	inside := env.clone()
	inside.dirs = []string{v.dir}
	inside.set("@", listValue(fieldTexts(args)))
	for _, body := range bodies {
		yes, no := r.stmt(inside, body, v.io)
		ok, failed = r.join(ok, yes), r.join(failed, no)
	}
	back := func(st *state) *state {
		if st == nil {
			return nil
		}
		next := st.clone()
		if own, found := v.st.vars["@"]; found {
			next.vars["@"] = own
		} else {
			delete(next.vars, "@")
		}
		return next
	}
	left := r.join(r.left...)
	return back(r.join(ok, left)), back(r.join(failed, left))
}

// redirect goes through the files a statement reads and writes, and gives
// what it reads and prints after that, and the files that it prints into.
func (r *reader) redirect(st *state, stmt *syntax.Stmt, io stdio) (after stdio, files []string) {
	if len(stmt.Redirs) == 0 {
		return io, nil
	}
	nodes := make([]syntax.Node, len(stmt.Redirs))
	for i, redirect := range stmt.Redirs {
		nodes[i] = redirect
	}
	var texts []string
	r.views(st, nodes, func(v *view) {
		for _, redirect := range stmt.Redirs {
			first := redirect.N == nil || redirect.N.Value == "1"
			switch redirect.Op {
			case syntax.Hdoc, syntax.DashHdoc:
				texts = withText(texts, v.document(redirect.Hdoc))
				continue
			case syntax.WordHdoc:
				texts = withText(texts, v.word(redirect.Word))
				continue
			case syntax.DplIn, syntax.DplOut:
				if to := redirect.Word.Lit(); to == "-" || to != "" && strings.Trim(to, "0123456789-") == "" {
					if redirect.Op == syntax.DplOut && first && to != "1" {
						io.out = nil
					}
					continue
				}
			case syntax.RdrIn, syntax.RdrInOut:
				io.in = nil
				if text, ok := v.printedInto(redirect.Word); ok {
					io.in = &text
					continue
				}
				first = false
			}
			for _, field := range v.fields(redirect.Word) {
				v.operand(field)
				if path := v.absolute(field.text); first && path != "" {
					files = withText(files, path)
				}
			}
			if first {
				io.out = nil
			}
		}
	})
	if len(texts) > 0 {
		text := strings.Join(texts, "\n")
		io.in = &text
	}
	return io, files
}
