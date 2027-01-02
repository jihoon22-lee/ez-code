package ade

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// A repository's configuration can name programs that Git runs: a filter on
// every file it reads or writes, a diff or merge driver, a signing program,
// a filesystem monitor. Anything that can write into the workspace can change
// that file, and the program would then run inside the Daemon the next time
// a status is read or a checkpoint taken. Git has no switch that ignores one
// scope, so every command gets overrides that are read after the
// repository's file.
//
// The overrides travel in GIT_CONFIG_COUNT, not in `-c`: `-c name=value`
// splits at the first "=", and a driver's name may contain one. They are
// inherited by the Git a command starts inside a submodule.
//
// Not covered: a setting written between the listing and the command.
//
// A populated submodule has a configuration of its own, and Git starts a
// `git status` inside it to learn whether it has changes. The pins reach that
// child, but its filters have names of its choosing. Commands that print a
// diff or a status are told not to look inside (gitPins, withoutPrograms);
// `git add` and `git checkout` cannot be told, so the commands that change
// the index or the working tree, and every command that uses the network,
// also get the drivers of every populated submodule taken away
// (submoduleConfig).

// gitPins hold for every command.
var gitPins = [][2]string{
	{"core.fsmonitor", "false"},
	{"core.hooksPath", "/dev/null"},
	// `submodule.<name>.update = !command` in the repository's file is run
	// by a submodule update, which a recursing pull would start.
	{"submodule.recurse", "false"},
	{"fetch.recurseSubmodules", "false"},
	// Collection started by a commit or a fetch runs gc.recentObjectsHook.
	{"gc.auto", "0"},
	{"maintenance.auto", "false"},
	{"log.showSignature", "false"},
	// Looking for changes inside a populated submodule starts a Git there,
	// with that submodule's own filters. A .gitmodules file can ask for the
	// look all the same, which is why submoduleConfig exists.
	{"diff.ignoreSubmodules", "dirty"},
	{"diff.submodule", "short"},
	{"status.submoduleSummary", "false"},
}

// gitLocalPins hold for the commands that use no configuration of the user.
var gitLocalPins = [][2]string{
	// A signature would run gpg.program. The commit handler refuses instead
	// of leaving the signature out without a word (see gitSigningRequested).
	{"commit.gpgSign", "false"},
	{"tag.gpgSign", "false"},
	// A merge driver named here runs for paths without a merge attribute.
	{"merge.default", "text"},
}

type gitConfigEntry struct {
	scope, key, value string
	// bare is a key written without "=", which Git reads as true.
	bare bool
}

func (e gitConfigEntry) own() bool { return e.scope == "system" || e.scope == "global" }

func (e gitConfigEntry) enabled() bool {
	if e.bare {
		return true
	}
	switch strings.ToLower(e.value) {
	case "true", "yes", "on":
		return true
	case "", "false", "no", "off":
		return false
	}
	// Git also takes a number, where anything but zero is true.
	return strings.Trim(e.value, "0") != ""
}

// readGitConfigScopes lists the configuration Git would use in dir with the
// scope each value comes from. Listing runs nothing the configuration names.
func readGitConfigScopes(ctx context.Context, git, dir string, env []string) ([]gitConfigEntry, error) {
	cmd := exec.CommandContext(ctx, git, "config", "--show-scope", "--includes", "-z", "--list")
	cmd.Dir = dir
	cmd.Env = env
	output := &boundedGitOutput{left: 1 << 20}
	cmd.Stdout = output
	if err := cmd.Run(); err != nil || output.truncated {
		return nil, errors.New("cannot read Git configuration")
	}
	// Each entry is "scope NUL key LF value NUL"; a key without "=" has no LF.
	fields := strings.Split(output.String(), "\x00")
	var entries []gitConfigEntry
	for i := 0; i+1 < len(fields); i += 2 {
		key, value, found := strings.Cut(fields[i+1], "\n")
		entries = append(entries, gitConfigEntry{scope: fields[i], key: key, value: value, bare: !found})
	}
	return entries, nil
}

// gitDriverKey reports whether key, as Git lists it, names the program of a
// driver: a filter, a merge driver, or a diff driver's command or text
// conversion. The repository chooses the driver's name, which may hold dots.
func gitDriverKey(key string) (section, name, variable string, ok bool) {
	if key == "diff.external" {
		return "diff", "", "external", true
	}
	section, rest, found := strings.Cut(key, ".")
	if !found {
		return "", "", "", false
	}
	name, variable, found = cutLast(rest, ".")
	if !found {
		return "", "", "", false
	}
	switch section {
	case "filter":
		ok = variable == "clean" || variable == "smudge" || variable == "process"
	case "merge":
		ok = variable == "driver"
	case "diff":
		ok = variable == "command" || variable == "textconv"
	}
	return section, name, variable, ok
}

// gitHookKey splits a setting of a hook the configuration names:
// hook.<name>.<variable>. The name is the configuration's choice and may
// hold dots; hook.jobs has none.
func gitHookKey(key string) (name, variable string, ok bool) {
	rest, found := strings.CutPrefix(key, "hook.")
	if !found {
		return "", "", false
	}
	return cutLast(rest, ".")
}

// gitConfiguredHook reports whether the configuration names a hook for
// event that Git 2.54 or later would run: an empty event clears the events
// of a name read so far, and the last word on enabled counts, for a name or
// for the whole event.
func gitConfiguredHook(entries []gitConfigEntry, event string) bool {
	named, off := map[string]bool{}, map[string]bool{}
	for _, entry := range entries {
		name, variable, ok := gitHookKey(entry.key)
		switch {
		case !ok:
		case variable == "event" && entry.value == "":
			delete(named, name)
		case variable == "event" && entry.value == event:
			named[name] = true
		case variable == "enabled":
			off[name] = !entry.enabled()
		}
	}
	if off[event] {
		return false
	}
	for name := range named {
		if !off[name] {
			return true
		}
	}
	return false
}

// gitProgramPairs returns the settings that take programs away from the
// repository's own configuration. Entries of the user's scopes keep their
// values; a local command has none, since it reads no file of the user.
func gitProgramPairs(entries []gitConfigEntry, local bool) [][2]string {
	last := func(key string) (string, bool) {
		value, found := "", false
		for _, entry := range entries {
			if entry.own() && entry.key == key {
				value, found = entry.value, true
			}
		}
		return value, found
	}
	pairs := slices.Clone(gitPins)
	if local {
		pairs = append(pairs, gitLocalPins...)
	}
	pairs = append(pairs, gitProgramValues(entries)...)
	// A driver the repository's file defines gets the user's program, or
	// none. An empty filter passes content through; an empty diff or merge
	// program makes the one command that would have used it fail.
	seen := map[string]bool{}
	for _, entry := range entries {
		section, name, _, ok := gitDriverKey(entry.key)
		if !ok || entry.own() || seen[entry.key] {
			continue
		}
		seen[entry.key] = true
		value, _ := last(entry.key)
		pairs = append(pairs, [2]string{entry.key, value})
		if required := "filter." + name + ".required"; section == "filter" && value == "" && !seen[required] {
			// A required filter without a program fails every checkout.
			seen[required] = true
			pairs = append(pairs, [2]string{required, "false"})
		}
	}
	// Git 2.54 and later run the hooks the configuration names, wherever
	// core.hooksPath points. Each name found is switched off and taken from
	// every event, the user's own included: no hook runs under a command of
	// this package. An older Git reads neither setting.
	for _, entry := range entries {
		name, _, ok := gitHookKey(entry.key)
		if !ok || seen["hook."+name] {
			continue
		}
		seen["hook."+name] = true
		pairs = append(pairs, [2]string{"hook." + name + ".enabled", "false"}, [2]string{"hook." + name + ".event", ""})
	}
	return append(pairs, gitCredentialHelpers(entries)...)
}

// gitProgramValues gives every setting that names one program (gitPrograms) the
// user's value, or Git's own where the user has none.
func gitProgramValues(entries []gitConfigEntry) [][2]string {
	var pairs [][2]string
	for _, program := range gitPrograms {
		value := program.fallback
		for _, entry := range entries {
			if entry.own() && (strings.EqualFold(entry.key, program.key) || slices.ContainsFunc(program.synonyms, func(name string) bool { return strings.EqualFold(entry.key, name) })) {
				value = entry.value
			}
		}
		pairs = append(pairs, [2]string{program.key, value})
	}
	return pairs
}

// gitCredentialHelpers has Git ask the user's credential helpers and no others.
// An empty helper clears the list built so far, including helpers the
// repository scoped to a URL. The user's follow in their order, with their own
// resets and URL scopes.
func gitCredentialHelpers(entries []gitConfigEntry) [][2]string {
	pairs := [][2]string{{"credential.helper", ""}}
	for _, entry := range entries {
		section, name, ok := cutLast(entry.key, ".")
		if ok && entry.own() && strings.EqualFold(name, "helper") && (strings.EqualFold(section, "credential") || len(section) > len("credential.") && strings.EqualFold(section[:len("credential.")], "credential.")) {
			pairs = append(pairs, [2]string{entry.key, entry.value})
		}
	}
	return pairs
}

func gitConfigEnv(pairs [][2]string) []string {
	out := []string{"GIT_CONFIG_COUNT=" + itoa(len(pairs))}
	for i, pair := range pairs {
		out = append(out, "GIT_CONFIG_KEY_"+itoa(i)+"="+pair[0], "GIT_CONFIG_VALUE_"+itoa(i)+"="+pair[1])
	}
	return out
}

// gitOverridesApply reports whether /usr/bin/git reads GIT_CONFIG_COUNT. A
// Git older than 2.31 ignores it without a word, and no command may run then.
var gitOverridesApply = sync.OnceValue(func() bool {
	probe := exec.Command("/usr/bin/git", "config", "--get", "ez-code.probe")
	probe.Dir = "/"
	probe.Env = append([]string{"PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}, gitConfigEnv([][2]string{{"ez-code.probe", "applied"}})...)
	out, err := probe.Output()
	return err == nil && string(out) == "applied\n"
})

var errGitConfiguration = errors.New("cannot read the Git configuration, so the command was not run")

// localGitOverrides lists the configuration the command will read, in its
// directory and environment, and returns the overrides for it. A listing that
// fails or does not fit means the command must not run.
func localGitOverrides(ctx context.Context, dir string, env []string, args []string) ([]string, error) {
	if !gitOverridesApply() {
		return nil, errGitConfiguration
	}
	entries, err := readGitConfigScopes(ctx, "/usr/bin/git", dir, env)
	if err != nil {
		return nil, errGitConfiguration
	}
	if i := gitSubcommand(args); i < len(args) && slices.Contains(gitEntersSubmodules, args[i]) {
		inner, err := submoduleConfig(ctx, "/usr/bin/git", dir, append(slices.Clone(env), gitConfigEnv(gitProgramPairs(entries, true))...))
		if errors.Is(err, errGitSubmodules) {
			return nil, err
		}
		if err != nil {
			return nil, errGitConfiguration
		}
		entries = append(entries, inner...)
	}
	return gitConfigEnv(gitProgramPairs(entries, true)), nil
}

var errGitSubmodules = errors.New("more checked-out submodules than can be examined, so the command was not run")

// gitEntersSubmodules are the commands that change the index or the working
// tree. `git add` is known to ask a populated submodule for its changes; the
// others are treated alike, since which do differs between Git versions.
var gitEntersSubmodules = []string{"add", "rm", "reset", "commit", "switch", "checkout", "clean", "apply", "merge", "stash", "update-index", "read-tree"}

const gitSubmoduleLimit = 64

// gitRepositoryEnv are the variables that tie a command to one repository.
// Git drops them from the environment of the Git it starts in a submodule,
// except the configuration given on the command line or in GIT_CONFIG_COUNT.
var gitRepositoryEnv = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE",
	"GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE", "GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE",
	"GIT_PREFIX", "GIT_SHALLOW_FILE", "GIT_COMMON_DIR",
}

// submoduleConfig lists the configuration of every submodule that is checked
// out below the repository of dir, and of the submodules checked out inside
// those: a .gitmodules file may tell the Git a command starts in a submodule
// to look into the submodules of that one in turn. env holds the fixed
// overrides, so listing an index runs nothing. The repository of dir is
// listed in env as it is, so with the index the command will use; a
// submodule is listed as Git would enter it, without the variables that
// belong to the repository above.
func submoduleConfig(ctx context.Context, git, dir string, env []string) ([]gitConfigEntry, error) {
	var entries []gitConfigEntry
	seen := map[string]bool{}
	inside := slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(gitRepositoryEnv, name)
	})
	var visit func(dir string, env []string) error
	visit = func(dir string, env []string) error {
		paths, err := populatedSubmodules(ctx, git, dir, env)
		if err != nil {
			return err
		}
		for _, inner := range paths {
			// A link in the path may lead to a repository already listed.
			key := inner
			if resolved, err := filepath.EvalSymlinks(inner); err == nil {
				key = resolved
			}
			if seen[key] {
				continue
			}
			if seen[key] = true; len(seen) > gitSubmoduleLimit {
				return errGitSubmodules
			}
			list, err := readGitConfigScopes(ctx, git, inner, inside)
			if err != nil {
				return err
			}
			for _, entry := range list {
				// The user's files are in the listing of the repository
				// above already: counted again, a credential helper would
				// be asked once more for every submodule.
				if entry.own() {
					continue
				}
				// What the submodule's own files say is not the user's.
				entry.scope = "submodule"
				entries = append(entries, entry)
			}
			if err := visit(inner, inside); err != nil {
				return err
			}
		}
		return nil
	}
	return entries, visit(dir, env)
}

// populatedSubmodules returns the directories of the submodules the index of
// dir's repository names and that hold a repository. The index is read as a
// stream: only the submodules are kept, however many files it lists.
func populatedSubmodules(ctx context.Context, git, dir string, env []string) ([]string, error) {
	cmd := exec.CommandContext(ctx, git, "--no-optional-locks", "ls-files", "-s", "-z", "--", ":(top)")
	cmd.Dir = dir
	cmd.Env = env
	cmd.WaitDelay = gitWaitDelay
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var paths []string
	records := bufio.NewScanner(stdout)
	records.Buffer(make([]byte, 0, 64<<10), 1<<20)
	records.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.IndexByte(data, 0); i >= 0 {
			return i + 1, data[:i], nil
		}
		if atEOF && len(data) > 0 {
			return len(data), data, nil
		}
		return 0, nil, nil
	})
	for records.Scan() {
		header, path, ok := strings.Cut(records.Text(), "\t")
		if !ok || !strings.HasPrefix(header, "160000 ") {
			continue
		}
		// The path is relative to dir, which may be a descriptor's name:
		// joined as text, since cleaning would resolve ".." in the name.
		inner := dir + "/" + path
		if _, err := os.Lstat(inner + "/.git"); err == nil {
			paths = append(paths, inner)
		}
	}
	scanErr := records.Err()
	if scanErr != nil {
		// Git must not be left writing into a pipe nobody reads.
		_, _ = io.Copy(io.Discard, stdout)
	}
	if err := cmd.Wait(); err != nil {
		if gitExit(err, 128) {
			// Not a repository, or one Git refuses: the command fails alike.
			return nil, nil
		}
		return nil, err
	}
	return paths, scanErr
}

// gitSubcommand returns the position of the subcommand in args, after the
// `-c name=value` options a caller put first.
func gitSubcommand(args []string) int {
	i := 0
	for i < len(args) {
		switch {
		case args[i] == "-c" && i+1 < len(args):
			i += 2
		case args[i] == "--no-literal-pathspecs":
			i++
		default:
			return i
		}
	}
	return i
}

// withoutPrograms adds the options that keep a command which prints a diff
// from running an external diff or a text conversion, and from starting a Git
// inside a populated submodule to look for changes there: the plumbing
// commands do not read diff.ignoreSubmodules. Emptying the diff settings
// alone would make the command fail instead.
func withoutPrograms(args []string) []string {
	i := gitSubcommand(args)
	if i >= len(args) {
		return args
	}
	options := []string{"--no-ext-diff", "--no-textconv", "--ignore-submodules=dirty"}
	switch args[i] {
	case "diff", "show", "log", "diff-index", "diff-tree", "diff-files":
	case "status":
		// Given as an option, it also holds against a .gitmodules file
		// that asks for a look inside; the setting alone does not.
		options = options[2:]
	default:
		return args
	}
	out := slices.Clone(args[:i+1])
	for _, option := range options {
		if !slices.Contains(args, option) {
			out = append(out, option)
		}
	}
	return append(out, args[i+1:]...)
}

// userGitEnv is the environment in which Git reads the user's own files.
// Only listings run in it: `git config` and `git check-attr` start nothing.
func userGitEnv() []string {
	env := []string{"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0"}
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME"} {
		if v := os.Getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	return env
}

// gitDrivers are the drivers that have a program in the repository's or the
// user's configuration, by name, and whether a commit is to be signed.
type gitDrivers struct {
	// filter and merge map a driver's name to whether the user's own
	// configuration defines it. A name only the repository defines is false.
	filter, merge map[string]bool
	signing       bool
	// attributes is the user's own attributes file, which the commands of
	// this package do not read: a filter may be given to a path there.
	attributes string
}

// userAttributesFile is where the user's Git reads attributes that hold for
// every repository: core.attributesFile, or the file in the user's
// configuration directory.
func userAttributesFile(configured string) string {
	home := os.Getenv("HOME")
	switch {
	case configured == "":
		if base := os.Getenv("XDG_CONFIG_HOME"); base != "" {
			return base + "/git/attributes"
		}
		if home == "" {
			return ""
		}
		return home + "/.config/git/attributes"
	case configured == "~" || strings.HasPrefix(configured, "~/"):
		return home + configured[1:]
	case strings.HasPrefix(configured, "~"):
		name, rest, _ := strings.Cut(configured[1:], "/")
		account, err := user.Lookup(name)
		if err != nil {
			return ""
		}
		return account.HomeDir + "/" + rest
	}
	return configured
}

// readGitDrivers reads what the user's Git would use in dir. The commands of
// this package use none of these programs; the answer says which operations
// would therefore differ from the user's Git.
func readGitDrivers(ctx context.Context, dir string) (gitDrivers, error) {
	drivers := gitDrivers{filter: map[string]bool{}, merge: map[string]bool{}}
	entries, err := readGitConfigScopes(ctx, "/usr/bin/git", dir, userGitEnv())
	if err != nil {
		return drivers, errGitConfiguration
	}
	// The last value of a key decides, as in Git.
	programs := map[string]gitConfigEntry{}
	configured := ""
	for _, entry := range entries {
		if entry.key == "commit.gpgsign" {
			drivers.signing = entry.enabled()
		}
		if entry.key == "core.attributesfile" {
			configured = entry.value
		}
		if _, _, _, ok := gitDriverKey(entry.key); ok {
			programs[entry.key] = entry
		}
	}
	for key, entry := range programs {
		section, name, _, _ := gitDriverKey(key)
		if entry.value == "" {
			continue
		}
		switch section {
		case "filter":
			drivers.filter[name] = drivers.filter[name] || entry.own()
		case "merge":
			drivers.merge[name] = drivers.merge[name] || entry.own()
		}
	}
	drivers.attributes = userAttributesFile(configured)
	return drivers, nil
}

// gitAttributeScan asks Git for the attributes attrs of every path of input
// and of every path the listing commands print, all NUL-terminated and
// relative to dir, and calls found with each answer. Attributes come from the
// .gitattributes files, the repository's info/attributes and the user's own
// file: of the working tree and the index, or of the tree source names where
// the paths are those of a commit that is not checked out.
//
// The listing is piped into check-attr and the answers are read as they
// come: only what found keeps stays in memory, however many paths there are.
// A path that was not asked about has not been judged, so a listing or an
// answer that ends early is an error, and so is one found returns.
func gitAttributeScan(ctx context.Context, dir string, env []string, drivers gitDrivers, source string, attrs []string, input []byte, listings [][]string, found func(path, attr, value string) error) error {
	// Whatever ends the scan stops both commands: neither is left writing
	// into a pipe nobody reads.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var args []string
	if drivers.attributes != "" {
		// Later than the option that keeps every other command from it.
		args = append(args, "-c", "core.attributesFile="+drivers.attributes)
	}
	args = append(args, "check-attr", "-z", "--stdin")
	if source != "" {
		args = append(args, "--source="+source)
	}
	// Answers are written a block at a time, not one write for each path.
	check, err := newGitCommand(ctx, dir, append(slices.Clone(env), "GIT_FLUSH=0"), append(args, attrs...)...)
	if err != nil {
		return err
	}
	paths, feed, err := os.Pipe()
	if err != nil {
		return err
	}
	check.Stdin = paths
	answers, err := check.StdoutPipe()
	if err == nil {
		err = check.Start()
	}
	// check-attr holds the only other reading end: once it has gone, a
	// listing that writes into feed stops instead of waiting.
	paths.Close()
	if err != nil {
		feed.Close()
		return err
	}
	listed := make(chan error, 1)
	go func() {
		err := gitListPaths(ctx, dir, env, feed, input, listings)
		feed.Close()
		listed <- err
	}()
	scanErr := gitScanAnswers(answers, found)
	if scanErr != nil {
		cancel()
		_, _ = io.Copy(io.Discard, answers)
	}
	checkErr := check.Wait()
	listErr := <-listed
	switch {
	case scanErr != nil:
		return scanErr
	case checkErr != nil:
		// A listing that stopped because check-attr had gone failed for
		// that reason: the status of check-attr says why (an old Git's 129).
		return checkErr
	}
	return listErr
}

// gitListPaths writes input into out, then what each listing command prints,
// one after the other. Given the pipe itself, Git writes into it directly.
func gitListPaths(ctx context.Context, dir string, env []string, out *os.File, input []byte, listings [][]string) error {
	if _, err := out.Write(input); err != nil {
		return err
	}
	for _, args := range listings {
		cmd, err := newGitCommand(ctx, dir, env, args...)
		if err != nil {
			return err
		}
		cmd.Stdout = out
		if err := cmd.Run(); err != nil {
			return err
		}
	}
	return nil
}

var errGitAnswer = errors.New("incomplete answer from git check-attr")

// gitScanAnswers reads the answers of `git check-attr -z`, "path NUL
// attribute NUL value NUL" each, and calls found with every one.
func gitScanAnswers(answers io.Reader, found func(path, attr, value string) error) error {
	fields := bufio.NewScanner(answers)
	fields.Buffer(make([]byte, 0, 64<<10), 1<<20)
	fields.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.IndexByte(data, 0); i >= 0 {
			return i + 1, data[:i], nil
		}
		if atEOF && len(data) > 0 {
			return 0, nil, errGitAnswer
		}
		return 0, nil, nil
	})
	var answer [3]string
	n := 0
	for fields.Scan() {
		answer[n] = fields.Text()
		if n++; n < len(answer) {
			continue
		}
		n = 0
		if err := found(answer[0], answer[1], answer[2]); err != nil {
			return err
		}
	}
	if err := fields.Err(); err != nil {
		return err
	}
	if n != 0 {
		return errGitAnswer
	}
	return nil
}

// gitGuard says which programs an operation would have needed.
type gitGuard struct {
	// merge: the operation merges file contents, so a merge driver counts.
	merge bool
	// remote: the command reads the user's configuration and runs the
	// user's filters, so only a filter the repository alone defines counts.
	remote bool
	// whole: the operation reaches the whole repository, not only the
	// directory the command runs in.
	whole bool
	// source: the operation writes the files of this commit or tree, which
	// is not checked out, so its paths and attributes are examined.
	source string
}

// gitCounted holds, by name, the drivers an operation would have needed, and
// the first path in byte order that uses a filter of them and the first that
// uses a merge driver.
type gitCounted struct {
	filters, merges            map[string]bool
	filter, filterName         string
	mergePath, mergeDriverName string
}

// counted reads the drivers the user's Git would use in dir and keeps those
// the operation would have needed.
func (what gitGuard) counted(ctx context.Context, dir string) (gitDrivers, *gitCounted, error) {
	drivers, err := readGitDrivers(ctx, dir)
	if err != nil {
		return drivers, nil, err
	}
	c := &gitCounted{filters: map[string]bool{}, merges: map[string]bool{}}
	for name, own := range drivers.filter {
		if !own || !what.remote {
			c.filters[name] = true
		}
	}
	if what.merge {
		for name := range drivers.merge {
			c.merges[name] = true
		}
	}
	return drivers, c, nil
}

func (c *gitCounted) none() bool { return len(c.filters) == 0 && len(c.merges) == 0 }

// attrs are the attributes that name the drivers counted.
func (c *gitCounted) attrs() []string {
	var attrs []string
	if len(c.filters) > 0 {
		attrs = append(attrs, "filter")
	}
	if len(c.merges) > 0 {
		attrs = append(attrs, "merge")
	}
	return attrs
}

func (c *gitCounted) see(path, attr, value string) error {
	switch {
	case attr == "filter" && c.filters[value] && (c.filter == "" || path < c.filter):
		c.filter, c.filterName = path, value
	case attr == "merge" && c.merges[value] && (c.mergePath == "" || path < c.mergePath):
		c.mergePath, c.mergeDriverName = path, value
	}
	return nil
}

// reason says why the operation is refused, naming each path without the
// steps up that lead to the top of the working tree.
func (c *gitCounted) reason(up string) string {
	switch {
	case c.filter != "":
		return fmt.Sprintf("%s 경로는 Git 필터(%s)를 거칩니다. ez-code는 필터 프로그램을 실행하지 않으므로 이 작업은 터미널의 Git으로 실행하세요.", strings.TrimPrefix(c.filter, up), c.filterName)
	case c.mergePath != "":
		return fmt.Sprintf("%s 경로는 Git 병합 드라이버(%s)를 사용합니다. ez-code는 병합 드라이버를 실행하지 않으므로 이 작업은 터미널의 Git으로 실행하세요.", strings.TrimPrefix(c.mergePath, up), c.mergeDriverName)
	}
	return ""
}

// gitBlocked says why an operation that moves file contents between the
// working tree and Git cannot run from here, or "" when it can. The commands
// of this package run no filter and no merge driver, so content would be
// stored or written as it is where the user's own Git would transform it: a
// Git LFS file staged whole, an encrypted file written back as ciphertext.
// Such an operation is refused with the reason and left to the user's Git.
//
// paths are relative to dir; without paths, every tracked and every new,
// nonignored path is examined. With what.source every path of the source is
// examined instead. A driver without a path that uses it blocks nothing.
func gitBlocked(ctx context.Context, dir string, what gitGuard, paths ...string) (string, error) {
	drivers, counted, err := what.counted(ctx, dir)
	if err != nil || counted.none() {
		return "", err
	}
	// up leads from dir to the top of the working tree: "" or "../" steps.
	up := ""
	if what.whole || what.source != "" {
		out, err := readGit(ctx, dir, 4096, "rev-parse", "--show-cdup")
		if err != nil {
			return "", err
		}
		up = strings.TrimSuffix(string(out), "\n")
	}
	where, input, listings := dir, []byte(nil), [][]string(nil)
	switch {
	case what.source != "":
		// The tree's paths start at the top, and are asked about there.
		where = dir + "/" + up
		listings = [][]string{{"ls-tree", "-r", "-z", "--name-only", "--full-tree", what.source}}
	case len(paths) == 0:
		scope := "."
		if what.whole && up != "" {
			scope = up
		}
		listings = [][]string{{"ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", scope}}
	default:
		for _, path := range paths {
			input = append(append(input, path...), 0)
		}
	}
	err = gitAttributeScan(ctx, where, nil, drivers, what.source, counted.attrs(), input, listings, counted.see)
	if what.source != "" && gitExit(err, 129) {
		// A Git older than 2.40 reads no attributes from a tree. The
		// files that are checked out have been examined all the same.
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return counted.reason(up), nil
}

func (g gitWorkspace) blocked(ctx context.Context, what gitGuard, paths ...string) (string, error) {
	return gitBlocked(ctx, workspaceFDPath(g.root), what, paths...)
}

// gitIncoming is what an operation writes of a commit that is not checked
// out: the files that differ between base and tree, counted from the merge
// base of the two where mergeBase is set, or every file of tree when base is
// "".
type gitIncoming struct {
	base, tree string
	mergeBase  bool
}

func (in gitIncoming) listing() []string {
	if in.base == "" {
		return []string{"ls-tree", "-r", "-z", "--name-only", "--full-tree", in.tree}
	}
	// A file the operation deletes is not written. --merge-base needs Git
	// 2.30; nothing here runs on a Git older than 2.31 (gitOverridesApply).
	args := []string{"diff-tree", "-r", "-z", "--name-only", "--diff-filter=d"}
	if in.mergeBase {
		args = append(args, "--merge-base")
	}
	return append(args, in.base, in.tree)
}

// gitIncomingBlocked says why an operation that writes files of commits
// that are not checked out cannot run from here, as gitBlocked does for the
// files that are; what.merge and what.remote say which drivers count. Git
// gives a file it writes the attributes of the tree it writes, and for a
// folder where that tree has none, those of the working tree. Every file of
// incoming is therefore judged by the attributes of each tree of incoming and
// by those of the working tree.
func gitIncomingBlocked(ctx context.Context, dir string, what gitGuard, incoming ...gitIncoming) (string, error) {
	drivers, counted, err := what.counted(ctx, dir)
	if err != nil || counted.none() {
		return "", err
	}
	out, err := readGit(ctx, dir, 4096, "rev-parse", "--show-cdup")
	if err != nil {
		return "", err
	}
	// The paths of a tree start at the top, and are asked about there.
	top := dir + "/" + strings.TrimSuffix(string(out), "\n")
	var listings [][]string
	sources := []string{""}
	for _, in := range incoming {
		listings = append(listings, in.listing())
		sources = append(sources, in.tree)
	}
	for _, source := range sources {
		err := gitAttributeScan(ctx, top, nil, drivers, source, counted.attrs(), nil, listings, counted.see)
		if source != "" && gitExit(err, 129) {
			// A Git older than 2.40 reads no attributes from a tree, as for
			// a branch switch: the files are judged by the attributes of
			// the working tree alone.
			continue
		}
		if err != nil {
			return "", err
		}
	}
	return counted.reason(""), nil
}

func (g gitWorkspace) blockedIncoming(ctx context.Context, what gitGuard, incoming ...gitIncoming) (string, error) {
	return gitIncomingBlocked(ctx, workspaceFDPath(g.root), what, incoming...)
}

const gitSigningReason = "저장소 또는 사용자 설정이 커밋 서명(commit.gpgSign)을 요구합니다. ez-code는 서명 프로그램을 실행하지 않으므로 터미널에서 git commit으로 커밋하세요."

// gitRefused answers a request whose operation is not run, with the reason,
// and reports whether it did.
func gitRefused(w http.ResponseWriter, reason string, err error) bool {
	var failed *hookFailure
	switch {
	case errors.As(err, &failed):
		failed.write(w)
	case errors.As(err, new(gitRemoteRefusal)):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil:
		http.Error(w, "Git 설정이나 속성을 확인할 수 없어 실행하지 않았습니다.", http.StatusBadGateway)
	case reason != "":
		http.Error(w, reason, http.StatusConflict)
	default:
		return false
	}
	return true
}
