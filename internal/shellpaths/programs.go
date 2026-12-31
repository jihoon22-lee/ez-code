package shellpaths

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// program says which arguments of a program can name a path. Whatever is
// not in here can: an argument that is wrongly taken for a path only costs a
// lookup, or a question when nobody can tell its value.
type program struct {
	// text are the options whose value names no path, and code those whose
	// value is a program: folders are looked for in its text. look are the
	// ones in between: what they are given can name a folder, but nobody is
	// asked when it cannot be told.
	text, code, look string
	// file are the options with a path. In the files of lists there are names
	// of others, or options.
	file, lists string
	// lead are the first arguments that name no path, such as a pattern, but
	// for the options in by, which take their place. leadCode is set when they
	// are a program.
	lead     int
	by       string
	leadCode bool
	// names is set when the other arguments are names, numbers or addresses
	// unless they are written as a path.
	names bool
	// none is set when no argument is a path, but for the options in file.
	none bool
	// digits is set when there are options that are one, as in "-4i". In others
	// a number has letters of its own behind it: "tail -5c".
	digits bool
}

const (
	curlLists = "-K --config" // options and addresses

	grepText = "-e --regexp -A --after-context -B --before-context -C --context -m --max-count --include --exclude --exclude-dir --color --colour --label"
	logText  = "--format --pretty --grep --author --committer --since --until --after --before --date -n --max-count --skip -S -G -L --diff-filter -U --unified --abbrev --stat"
)

var programs = func() map[string]program {
	programs := map[string]program{
		"grep egrep fgrep zgrep ugrep": {text: grepText, file: "-f --file --exclude-from", lead: 1, by: "-e --regexp -f --file", digits: true},
		"rg ag ack": {text: grepText + " -g --glob --iglob -t --type -T --type-not --type-add -r --replace -M --max-columns -j --threads -d --max-depth --sort --sortr",
			file: "-f --file --ignore-file", lead: 1, by: "-e --regexp -f --file --files --type-list", digits: true},
		"sed gsed":                     {code: "-e --expression", file: "-f --file", lead: 1, by: "-e --expression -f --file", leadCode: true},
		"awk gawk mawk nawk":           {text: "-F --field-separator", look: "-v --assign", code: "-e --source", file: "-f --file", lead: 1, by: "-f --file -e --source", leadCode: true},
		"jq gojq yq":                   {text: "--arg --argjson --indent", file: "-f --from-file --slurpfile --rawfile", lead: 1, by: "-f --from-file", leadCode: true},
		"python python2 python3 pypy3": {code: "-c", text: "-m -W -X"},
		"node nodejs bun deno tsx":     {code: "-e --eval -p --print -pe", file: "-r --require --import --loader --experimental-loader --env-file --env-file-if-exists"},
		"ruby perl lua Rscript tclsh":  {code: "-e -E -pe -ne -ane -lne -lane -0pe -pie", text: "-M -m", digits: true},
		"php":                          {code: "-r"},
		"curl": {text: "-H --header -X --request -d --data --data-raw --data-ascii --data-urlencode --data-binary -F --form --form-string --json -u --user -A --user-agent -e --referer " +
			"-w --write-out -m --max-time --connect-timeout --retry --retry-delay --retry-max-time -x --proxy -r --range -b --cookie --resolve --limit-rate --url --url-query --proxy-header --variable",
			lists: curlLists,
			file: "-o --output --output-dir -T --upload-file -K --config -c --cookie-jar -D --dump-header -E --cert --key --cacert --capath --netrc-file --unix-socket --trace --trace-ascii " +
				"--stderr --hsts --etag-save --etag-compare", names: true, digits: true},
		"http https xh": {text: "-a --auth -A --auth-type -p --print --timeout --proxy --raw -s --style", file: "-o --output --session --session-read-only --cert --cert-key", names: true, digits: true},
		"wget": {text: "--header -U --user-agent --referer --post-data --body-data --method --user --password -e --execute --limit-rate -t --tries -T --timeout -w --wait -Q --quota -A --accept -R --reject -D --domains -l --level",
			lists: "-i --input-file", file: "-O --output-document -P --directory-prefix -i --input-file -o --output-file -a --append-output --post-file --body-file --load-cookies --save-cookies --certificate --private-key --ca-certificate --config", names: true, digits: true},
		"ssh":            {text: "-p -l -o -L -R -D -J -b -c -e -m -O -Q -W -w", file: "-i -F -E -S", none: true, digits: true},
		"scp rsync sftp": {text: "-P -o -l -c -e --rsh --exclude --include --filter -f --bwlimit --chmod --chown", file: "--files-from -b", lists: "--files-from -b", digits: true},
		"docker podman nerdctl": {text: "-e --env --name -p --publish --network --net --entrypoint -l --label --add-host -u --user -w --workdir --platform --memory --cpus --format --filter " +
			"--restart --hostname -h --build-arg --target --progress --since --until --tail"},
		"docker-compose podman-compose lxc incus adb vagrant multipass": {}, // what they start is elsewhere
		"kubectl oc helm":        {text: "-n --namespace -l --selector -o --output --context -c --container --type -p --patch --from-literal --tail --since --timeout --set --image"},
		"psql":                   {text: "-d --dbname -h --host -p --port -U --username -F --field-separator -P", look: "-c --command -v --set --variable", file: "-f --file -o --output -L --log-file", names: true, digits: true},
		"mysql mariadb":          {text: "-u --user -p --password -h --host -P --port -D --database", look: "-e --execute", file: "--defaults-file --defaults-extra-file --tee", names: true},
		"redis-cli mongosh":      {look: "--eval", file: "-f --file --rdb", names: true},
		"sqlite3":                {text: "-separator -newline -nullvalue", look: "-cmd", file: "-init"},
		"go":                     {text: "-run -bench -benchtime -count -timeout -tags -ldflags -gcflags -asmflags -p -parallel -cpu -skip -fuzz -fuzztime -covermode -coverpkg -vet -mod -shuffle"},
		"cargo":                  {text: "-p --package -F --features --test --example --bin --target -j --jobs --profile"},
		"pytest":                 {text: "-k -m -n --maxfail --tb -W --durations -o"},
		"vitest jest playwright": {text: "-t --testNamePattern -g --grep --reporter --reporters --project --workers --shard --timeout --retries"},
		"npm pnpm yarn npx bunx": {text: "--filter -F -w --workspace --tag --otp --reporter --loglevel --registry"},
		"make gmake":             {text: "-j --jobs -l --load-average", file: "-C --directory -f --file --makefile -I --include-dir -o --old-file -W --what-if", names: true},
		"just ninja":             {text: "-j --jobs", file: "-C -f --justfile -d --working-directory", names: true},
		"systemctl journalctl loginctl service launchctl": {file: "-D --directory --file --root --image", names: true},
		"gh glab": {text: "--title -t --body -b --repo -R --jq -q --json --label -l --assignee -a --reviewer -r --search -S --head -H --base -B --milestone -m --limit -L --state -s --notes -n " +
			"-f --raw-field --field --method -X --header --author --workflow -w --branch --event -e --job -j --description -d --commit -c --add-label --remove-label --color",
			file: "-F --body-file --notes-file --input -T --template --attach --recover -D --dir --clone-dir", names: true},
		"head tail":     {text: "-n --lines -c --bytes -s --sleep-interval --pid"},
		"sort":          {text: "-k --key -t --field-separator -S --buffer-size --parallel"},
		"cut paste":     {text: "-d --delimiter -f --fields -c --characters -b --bytes"},
		"uniq fold":     {text: "-f -s -w"},
		"split csplit":  {text: "-l -b -n -a --lines --bytes --number"},
		"stat":          {text: "-c --format --printf -f"},
		"date":          {text: "-d --date -s --set -I --iso-8601", file: "-r --reference -f --file", names: true},
		"chmod chown":   {lead: 1, by: "--reference"},
		"chgrp install": {text: "-m --mode -o --owner -g --group"},
		"touch":         {text: "-d --date -t"},
		"tree":          {text: "-L -I -P --filelimit"},
		"du":            {text: "-d --max-depth --exclude -B --block-size -t --threshold --time --time-style"},
		"ls":            {text: "-I --ignore --hide -w --width -T --tabsize --block-size --time --time-style --format --sort --color --indicator-style --quoting-style"},
		"tar bsdtar":    {text: "--exclude --transform --strip-components --use-compress-program -I", file: "-T --files-from", lists: "-T --files-from"},
		"mktemp":        {text: "--suffix", file: "-p --tmpdir", names: true},
		"lsof":          {text: "-i -p -u -c", names: true},
		"tmux screen":   {text: "-t -s -n -F -x -y"},
		"find fd fdfind": {text: "-name -iname -path -ipath -wholename -iwholename -regex -iregex -regextype -type -xtype -size -mtime -atime -ctime -mmin -amin -cmin " +
			"-maxdepth -mindepth -perm -user -group -printf -newermt -links -inum -t -e -E -g -d --type --extension --exclude --glob --max-depth"},
		// What these are given, they show or work out, or it is a process, a
		// time or a user. They open none of it.
		"echo printf kill pkill killall pgrep sleep exit return wait seq umask true false tr yes expr which type hash command basename dirname nproc whoami id uname hostname uptime " +
			"ulimit tput clear reset jobs fg bg disown logger ps top nslookup dig host ping getent groups locale factor": {none: true},
	}
	all := map[string]program{}
	for names, program := range programs {
		for name := range strings.FieldsSeq(names) {
			all[name] = program
		}
	}
	return all
}()

// Git takes files of its own repository only, but for the commands left out
// here. The other arguments are names of commits and branches.
var gitCommands = func() map[string]program {
	programs := map[string]program{
		"commit": {text: logText + " -m --message -C -c --fixup --squash --trailer --cleanup --reuse-message --reedit-message", file: "-F --file -t --template", names: true},
		"log show rev-list shortlog blame diff range-diff whatchanged format-patch": {text: logText, file: "--output -o --output-directory -O --contents --ignore-revs-file", names: true},
		"grep": {text: grepText, file: "-f", lead: 1, by: "-e -f", names: true, digits: true},
		"tag merge notes stash revert cherry-pick rebase": {text: "-m --message -u --local-user --onto -X --strategy-option -s --strategy", file: "-F --file", names: true},
		"add rm mv restore checkout switch reset branch status rev-parse merge-base describe ls-files ls-tree cat-file show-ref for-each-ref symbolic-ref update-ref " +
			"reflog bisect cherry name-rev blame gc fsck count-objects var help version": {text: "-b -B -c -C --orphan --format --sort --contains --merged --no-merged --points-at --match --exclude", file: "--pathspec-from-file", lists: "--pathspec-from-file", names: true},
		"push pull fetch ls-remote": {text: "-o --push-option --depth --refmap -j --jobs"},
		"worktree":                  {text: "-b -B --reason"},
		"clone":                     {text: "-b --branch --depth -o --origin -j --jobs --filter"},
	}
	all := map[string]program{}
	for names, program := range programs {
		for name := range strings.FieldsSeq(names) {
			all[name] = program
		}
	}
	return all
}()

// These commands of GitHub's program take files, or mean something else by a
// letter than the others do.
var ghCommands = func() map[string]program {
	programs := map[string]program{
		"api":                     {text: "--cache -F --field -H --header --hostname -q --jq -X --method -p --preview -f --raw-field -t --template", file: "--input", names: true},
		"release create":          {text: "-n --notes -t --title --target --notes-start-tag --discussion-category -R --repo", file: "-F --notes-file", lead: 1},
		"release upload":          {text: "-R --repo", lead: 1},
		"release download":        {text: "-A --archive -p --pattern -R --repo", file: "-D --dir -O --output", names: true},
		"repo clone":              {text: "-u --upstream-remote-name", lead: 1},
		"repo create":             {text: "-d --description -g --gitignore --hash-algorithm -h --homepage -l --license -r --remote -t --team -p --template", file: "-s --source", names: true},
		"run download":            {text: "-n --name -p --pattern -R --repo", file: "-D --dir", names: true},
		"workflow run":            {text: "-F --field -f --raw-field -r --ref -R --repo", names: true},
		"gist create":             {text: "-d --desc -f --filename"},
		"gist edit":               {text: "-d --desc -f --filename -r --remove", file: "-a --add", lead: 1},
		"gist clone":              {lead: 1},
		"pr checkout":             {text: "-b --branch -R --repo", file: "--worktree", names: true},
		"secret set;variable set": {text: "-a --app -b --body -e --env -o --org -r --repos -v --visibility -R --repo", file: "-f --env-file", names: true},
		"ssh-key add;gpg-key add": {text: "-t --title --type"},
		"attestation verify":      {text: "-R --repo -o --owner -d --digest-alg --format --hostname -q --jq -t --template -L --limit"},
		"extension":               {text: "--pin"},
	}
	all := map[string]program{}
	for names, program := range programs {
		for name := range strings.SplitSeq(names, ";") {
			all[name] = program
		}
	}
	return all
}()

// folderOptions have a folder as their argument in most programs that know
// them. The other arguments can be looked up from there.
const folderOptions = "-C --directory --dir --output-dir --prefix --cwd --root --chdir --working-directory --project-directory"

const shells = "sh bash dash zsh ksh ash"

// The long options of shells: those that read a file, and those that take
// nothing. With any other one nobody can tell what is behind it.
const (
	shellFiles = "--rcfile --init-file"
	shellFlags = "--login --noprofile --norc --rcs --no-rcs --posix --restricted --verbose --version --help --debug --debugger --dump-strings " +
		"--dump-po-strings --pretty-print --noediting --wordexp --protected"
)

// runners start a program that is in a file, besides the interpreters above.
const runners = "uv uvx poetry pipenv pdm hatch rye conda npx bunx npm pnpm yarn ts-node osascript"

func hasOption(options, name string) bool {
	return name != "" && slices.Contains(strings.Fields(options), name)
}

// wrappers only start another program. The value has their options that take
// an argument, those that name the folder to start it in, those that take
// nothing, and how many arguments come before the program. With any other
// option nobody can tell what is started.
var wrappers = map[string]struct {
	program
	folder, alone string
	lead          int
}{
	"env": {program{text: "-u --unset", code: "-S --split-string"}, "-C --chdir",
		"-i --ignore-environment -0 --null -v --debug --block-signal --default-signal --ignore-signal --list-signal-handling", 0},
	"sudo": {program{text: "-u --user -g --group -h --host -p --prompt -C --close-from -T --command-timeout -U --other-user -r --role -t --type", file: "-R --chroot"}, "-D --chdir",
		"-A --askpass -b --background -B --bell -E --preserve-env -e --edit -H --set-home -i --login -K --remove-timestamp -k --reset-timestamp -l --list -n --non-interactive " +
			"-P --preserve-groups -S --stdin -s --shell -v --validate -V --version --help", 0},
	"doas":       {program{text: "-u", file: "-C"}, "", "-L -n -s", 0},
	"timeout":    {program{text: "-k --kill-after -s --signal"}, "", "-f --foreground -p --preserve-status -v --verbose", 1},
	"nice":       {program{text: "-n --adjustment"}, "", "-0 -1 -2 -3 -4 -5 -6 -7 -8 -9", 0},
	"ionice":     {program{text: "-c -n -p -P -u --class --classdata --pid --pgid --uid"}, "", "-t --ignore", 0},
	"stdbuf":     {program{text: "-i -o -e --input --output --error"}, "", "", 0},
	"exec":       {program{text: "-a"}, "", "-c -l", 0},
	"time":       {program{text: "-f --format", file: "-o --output"}, "", "-a --append -p --portability -q --quiet -v --verbose", 0},
	"setsid":     {program{}, "", "-c --ctty -f --fork -w --wait", 0},
	"command":    {program{}, "", "-p", 0},
	"unbuffer":   {program{}, "", "-p", 0},
	"caffeinate": {program{text: "-t -w"}, "", "-d -i -m -s -u", 0},
	"chronic":    {program{}, "", "-v -e", 0},
	"nohup":      {}, "builtin": {}, "xargs": {},
}

// unwrap takes off the programs that only start another one. as is what the
// name of that one can mean.
func (v *view) unwrap(args []argument, as int) (*view, []argument, int) {
	for n := 0; ; n++ {
		if len(args) == 0 {
			break
		}
		if n == 16 {
			v.r.giveUp()
			break
		}
		name := filepath.Base(args[0].text)
		if marked(args[0].text) {
			break
		}
		if strings.Contains(args[0].text, "/") {
			as = asProgram
		}
		wrapper, found := wrappers[name]
		if !found || name == "command" && len(args) > 1 && strings.HasPrefix(args[1].text, "-") && strings.ContainsAny(args[1].text, "vV") {
			break
		}
		switch {
		case args[0].text != name:
			v.path(args[0].text)
		case name == "command" || name == "builtin":
			as = max(as, asBuiltin)
		default:
			as = asProgram
		}
		if name == "xargs" {
			v, args = v.xargs(args[1:])
			continue
		}
		options := wrapper.program
		options.file += " " + wrapper.folder
		rest, lead := args[1:], wrapper.lead
		for len(rest) > 0 {
			arg := rest[0]
			if arg.text == "--" {
				rest = rest[1:]
				break
			}
			if strings.HasPrefix(arg.text, "-") {
				rest = rest[1:]
				option, value, attached, known := exactOption(options.options(), wrapper.alone, arg.text)
				if !known {
					v.r.unknown(v.part(arg.word))
					v.r.giveUp()
				}
				if letters := strings.TrimSuffix(arg.text, value); name == "sudo" && (option == "--login" || !strings.HasPrefix(letters, "--") && strings.Contains(letters, "i")) {
					v = v.in("") // the home folder of the other user
				}
				field := argument{value, arg.word}
				if !attached && hasOption(options.options(), option) && len(rest) > 0 {
					field, rest = rest[0], rest[1:]
				}
				switch {
				case hasOption(options.code, option):
					rest = append(v.split(field), rest...)
				case hasOption(wrapper.folder, option):
					v = v.at(field)
				case hasOption(options.file, option):
					v.operand(field)
				}
				continue
			}
			if key, value, set := strings.Cut(arg.text, "="); set && (name == "env" || name == "sudo") && !strings.Contains(key, "/") {
				v.operand(argument{value, arg.word})
			} else if lead > 0 {
				lead--
			} else {
				break
			}
			rest = rest[1:]
		}
		if args = rest; len(args) == 0 {
			switch name {
			case "env":
				v.io.out.print(anyText)
			case "sudo", "doas":
				args = []argument{{text: "sh"}} // when it is asked for one
			}
		}
	}
	return v, args, as
}

// exactOption takes an option apart the way most programs do, "-ab" being "-a"
// and "-b". It reports false for what is none of the program's options, also
// when it is the beginning of a long one, which some programs take for it.
func exactOption(takes, alone, text string) (option, value string, attached, known bool) {
	if strings.HasPrefix(text, "--") {
		option, value, attached = strings.Cut(text, "=")
		return option, value, attached, hasOption(takes, option) || hasOption(alone, option)
	}
	for i := 1; i < len(text); i++ {
		if option = "-" + text[i:i+1]; hasOption(takes, option) {
			return option, text[i+1:], i+1 < len(text), true
		}
		if !hasOption(alone, option) {
			return text, "", false, false
		}
	}
	return text, "", false, true
}

// split gives the arguments that "env -S" makes of one. Its backslashes, names
// and comments are not those of a shell.
func (v *view) split(field argument) (args []argument) {
	words, whole := quotedWords(field.text, false)
	if !whole || strings.ContainsAny(field.text, `\$#`+anyText) {
		v.r.unknown(v.part(field.word))
		v.program(field.text)
		return nil
	}
	for _, word := range words {
		args = append(args, argument{word, field.word})
	}
	return args
}

const blanks = " \t\n\v\f\r"

// quotedWords takes a text apart the way "xargs" does: at blanks, or at the ends
// of lines only, but for what is in quotes or behind a backslash. It reports
// false when a quote is left open.
func quotedWords(text string, lines bool) (words []string, whole bool) {
	var word strings.Builder
	quote, begun := byte(0), false
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote != 0 && c == quote:
			quote = 0
			continue
		case quote != 0:
		case c == '\'' || c == '"':
			quote, begun = c, true
			continue
		case c == '\\' && i+1 < len(text):
			i++
			c = text[i]
		case c == '\n' || strings.IndexByte(blanks, c) >= 0 && (!lines || !begun):
			if begun {
				words = append(words, word.String())
				word.Reset()
			}
			begun = false
			continue
		}
		word.WriteByte(c)
		begun = true
	}
	if begun {
		words = append(words, word.String())
	}
	return words, quote == 0
}

// The options of "xargs": those that take the next argument, those that take
// nothing, and those whose value can only be in the same one.
const (
	xargsTakes = "-a -d -E -I -L -n -P -s"
	xargsAlone = "-0 -o -p -r -t -x"
	xargsMaybe = "-e -i -l"
)

var xargsLong = map[string]string{
	"--null": "-0", "--arg-file": "-a", "--delimiter": "-d", "--eof": "-e", "--replace": "-i", "--max-lines": "-l", "--max-args": "-n",
	"--open-tty": "-o", "--interactive": "-p", "--max-procs": "-P", "--process-slot-var": "-P", "--no-run-if-empty": "-r", "--max-chars": "-s",
	"--verbose": "-t", "--exit": "-x",
}

// xargs gives the program that "xargs" starts, with what it hands to it of the
// list on its input: at the end, some at a time, or in place of a text that is
// written for it, one at a time. What nobody can tell of the list is not asked
// about: it is what another program prints, not a part of the command.
func (v *view) xargs(args []argument) (*view, []argument) {
	hole, by, size, lines, list := "", "", 0, 0, v.io.in
	count := func(value string) int {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 {
			v.r.giveUp()
		}
		return max(n, 1)
	}
	for len(args) > 0 && len(args[0].text) > 1 && args[0].text[0] == '-' {
		field := args[0]
		if args = args[1:]; field.text == "--" {
			break
		}
		option, value, attached := strings.Cut(field.text, "=")
		if strings.HasPrefix(option, "--") {
			option = xargsLong[option]
		} else {
			letters := field.text[1:]
			for len(letters) > 1 && hasOption(xargsAlone, "-"+letters[:1]) {
				if letters[0] == '0' {
					by = "\x00"
				}
				letters = letters[1:]
			}
			option, value, attached = "-"+letters[:1], letters[1:], len(letters) > 1
		}
		switch {
		case hasOption(xargsTakes, option):
			if !attached && len(args) > 0 {
				field, args = args[0], args[1:]
				value = field.text
			}
		case !hasOption(xargsAlone+" "+xargsMaybe, option):
			v.r.giveUp()
		}
		switch option {
		case "-I", "-i":
			hole, size, lines = cmp.Or(value, "{}"), 0, 0
		case "-n":
			if n := count(value); n > 1 || hole == "" {
				hole, size, lines = "", n, 0
			}
		case "-L", "-l":
			hole, size, lines = "", 0, count(cmp.Or(value, "1"))
		case "-s": // as many as fit
			hole, size, lines = "", 1, 0
			v.r.giveUp()
		case "-0":
			by = "\x00"
		case "-d":
			switch by = value; value {
			case `\n`:
				by = "\n"
			case `\t`:
				by = "\t"
			case `\0`:
				by = "\x00"
			case `\\`:
				by = `\`
			default:
				if len(value) != 1 {
					v.r.giveUp()
				}
			}
		case "-a":
			v.operand(argument{value, field.word})
			list = nil
			if written := v.r.written[v.absolute(value)]; written != "" {
				list = &written
			}
		}
	}
	if len(args) == 0 {
		args = []argument{{text: "echo"}}
	}
	// What one start of the program gets.
	var groups [][]string
	if list != nil {
		groups = v.handed(strings.TrimRight(*list, "\n"), by, hole != "", size, lines)
	}
	nothing := ""
	started := *v
	started.io.in = &nothing
	for i, group := range groups {
		one := slices.Clone(args)
		if hole == "" {
			for _, item := range group {
				one = append(one, argument{text: item})
			}
		} else {
			for j, arg := range one {
				one[j].text = strings.ReplaceAll(arg.text, hole, group[0])
			}
		}
		if i+1 == len(groups) {
			return &started, one
		}
		v.r.invoke(&started, v.st, one, asProgram)
	}
	return &started, args
}

// handed takes the list of "xargs" apart: into its lines when it goes by them,
// into words, or at a character, and gives as many of them together as it does.
func (v *view) handed(text, by string, each bool, size, lines int) (groups [][]string) {
	var items [][]string // those that stay together
	whole, total, left := true, 0, 0
	add := func(words ...string) {
		all := len(words)
		words = slices.DeleteFunc(words, marked)
		if left += all - len(words); len(words) > 0 {
			items = append(items, words)
			total += len(words)
		}
	}
	switch {
	case by == "" && lines > 0:
		for line := range strings.SplitSeq(text, "\n") {
			words, ended := quotedWords(line, false)
			// Such a line goes on in the next one.
			whole = whole && ended && strings.TrimRight(line, blanks+`\`) == line
			add(words...)
		}
	case by == "":
		var words []string
		words, whole = quotedWords(text, each)
		for _, word := range words {
			add(word)
		}
	default:
		if by == "\x00" && !strings.Contains(text, by) {
			by = "\n" // the lists that other programs print have lines here
		}
		for item := range strings.SplitSeq(strings.TrimSuffix(text, by), by) {
			add(item)
		}
	}
	if left > 0 && total > 0 {
		whole = false // nobody can tell which place the others have
	}
	if !whole || total > maxPaths {
		v.r.giveUp()
		items = items[:min(len(items), maxPaths)]
	}
	if len(items) == 0 {
		return nil
	}
	together := max(size, lines)
	if each {
		together = 1
	}
	if together == 0 {
		together = len(items)
	}
	for some := range slices.Chunk(items, together) {
		groups = append(groups, slices.Concat(some...))
	}
	return groups
}

// at is the view after a program went to a folder.
func (v *view) at(dir argument) *view {
	if dir.text == "" {
		return v
	}
	v.operand(dir)
	return v.in(v.gone(dir.text))
}

// gone is the folder that a program is in after it went to one, "" when nobody
// can tell. Behind a link ".." leads elsewhere than it does for "cd".
func (v *view) gone(to string) string {
	dir := v.absolute(to)
	if dir == "" || !strings.Contains(to, "..") {
		return dir
	}
	if !filepath.IsAbs(to) {
		to = v.dir + "/" + to
	}
	real, err := filepath.EvalSymlinks(to)
	if err != nil {
		return dir
	}
	if same, err := filepath.EvalSymlinks(dir); err == nil && same == real {
		return dir
	}
	return real
}

// shell follows a shell that is started with a script.
func (v *view) shell(name string, env *state, args []argument) {
	inside := v.fixed()
	for variable, values := range env.vars {
		if _, picked := v.pick[variable]; !picked {
			inside.vars[variable] = values
		}
	}
	inside.funcs, inside.been = map[string][]*syntax.Stmt{}, nil
	args, files, script, sure := shellOptions(name, args)
	for _, file := range files {
		v.r.apart(func() { v.follow(file, inside) })
		v.operand(file)
	}
	if !sure {
		v.r.unknown(v.part(args[0].word))
		v.r.giveUp()
	}
	if len(args) > 0 {
		text, rest := args[0].text, args[1:]
		if script && len(rest) > 0 {
			inside.set("0", stringValue(rest[0].text))
			rest = rest[1:]
		}
		inside.set("@", listValue(fieldTexts(rest)))
		switch {
		case !script: // a file with a script, and what it gets
			v.r.apart(func() { v.follow(args[0], inside) })
			for _, arg := range args {
				v.operand(arg)
			}
			v.io.out.print(anyText)
		case marked(text):
			v.operand(args[0])
			v.io.out.print(anyText)
		default:
			v.r.apart(func() { v.r.script(inside, text, v.io) })
		}
	} else if v.io.in != nil && *v.io.in != "" {
		// A script that another program prints cannot be read here.
		if marked(*v.io.in) {
			v.program(*v.io.in)
			v.io.out.print(anyText)
			return
		}
		v.r.apart(func() { v.r.script(inside, *v.io.in, stdio{out: v.io.out}) })
	}
}

// shellOptions goes through the options of a shell. rest are the arguments behind
// them, of which the first is a script when script is set. files are what it
// reads before. sure is false for an option that is not known.
func shellOptions(name string, args []argument) (rest, files []argument, script, sure bool) {
	for len(args) > 0 {
		text := args[0].text
		if len(text) < 2 || text == "--" || text[0] != '-' && text[0] != '+' {
			if text == "-" || text == "--" {
				args = args[1:]
			}
			break
		}
		takes := 0
		switch {
		case !strings.HasPrefix(text, "--"):
			// Every "o" takes the name of what is set, wherever it stands. In
			// zsh and ksh the name can follow right behind it.
			if letters, option, set := strings.Cut(text, "o"); set && (name == "zsh" || name == "ksh") {
				if text = letters; option == "" {
					takes = 1
				}
			} else {
				takes = strings.Count(text, "o") + strings.Count(text, "O")
			}
			script = script || strings.Contains(text, "c")
		case hasOption(shellFiles, text):
			takes = 1
			files = append(files, args[1:min(2, len(args))]...)
		case !hasOption(shellFlags, text):
			return args, files, script, false
		}
		args = args[min(1+takes, len(args)):]
	}
	return args, files, script, true
}

// operands goes through what a program is given.
func (v *view) operands(name string, args []argument) {
	switch name {
	case "test", "[":
		v.test(args)
		return
	case "git":
		v.git(args)
		return
	case "find":
		args = v.finds(args)
	case "tee":
		if v.io.in != nil {
			for _, arg := range args {
				if path := v.absolute(arg.text); path != "" {
					v.r.writes(path, *v.io.in)
				}
			}
		}
	case "curl":
		v.addresses(args)
	case "gh":
		for n := 1; n <= min(2, len(args)); n++ {
			if program, found := ghCommands[strings.Join(fieldTexts(args[:n]), " ")]; found {
				v.arguments(program, args[n:])
				return
			}
		}
	}
	program, found := programs[name]
	v.arguments(program, args)
	if program.code != "" || hasOption(runners, name) {
		for _, arg := range args {
			v.follow(arg, nil)
		}
	}
	if !found {
		v.starts(args)
	}
	v.reads(name, args)
}

// starts looks for a command in what a program is given that nothing is known
// about, such as "flock x sh -c 'cd ..; cat a'" and "watch 'cd ..; cat a'". The
// second can be a sentence as well, so what stays open in it is not asked about.
func (v *view) starts(args []argument) {
	out, sure := v.r.out, true
	for i, arg := range args {
		unknown, expression := out.Unknown, out.Expression
		name := filepath.Base(arg.text)
		if _, wraps := wrappers[name]; wraps || hasOption(shells, name) {
			inner := *v
			inner.io.out = nil
			v.r.invoke(&inner, v.st, args[i:], asProgram)
			// The ones behind the first can be arguments of it, or words. With a
			// script it is a shell all the same.
			if _, _, script, _ := shellOptions(name, args[i+1:]); sure || !wraps && script {
				sure = false
				continue
			}
		} else if strings.ContainsAny(arg.text, " \t\n;&|") && !marked(arg.text) {
			if _, err := syntax.NewParser().Parse(strings.NewReader(arg.text), ""); err == nil {
				v.r.apart(func() { v.r.script(v.fixed(), arg.text, stdio{}) })
			}
		}
		out.Unknown, out.Expression = unknown || v.r.spent, expression
	}
}

// addresses looks at the patterns of curl's own: in addresses, and for the
// files that it sends.
func (v *view) addresses(args []argument) {
	for i := 0; i < len(args); i++ {
		field, option := args[i], ""
		if len(field.text) > 1 && field.text[0] == '-' {
			value, attached := "", false
			if option, value, attached = splitOption(programs["curl"], field.text); attached {
				field = argument{value, field.word}
			} else if hasOption(programs["curl"].options(), option) && i+1 < len(args) {
				i++
				field = args[i]
			}
		}
		at := strings.IndexAny(field.text, "{[")
		if at < 0 || option != "" && option != "--url" && option != "-T" && option != "--upload-file" {
			continue
		}
		// Behind a host, or an address that nobody can tell, it is no file.
		if before := field.text[:at]; option != "-T" && option != "--upload-file" && (marked(before) || beginsWithHost(before)) {
			continue
		}
		v.r.unknown(source(field.word))
	}
}

// beginsWithHost is true for the beginning of an address of another scheme than
// "file:", which can be left out in front of a host.
func beginsWithHost(text string) bool {
	if scheme, _, found := strings.Cut(text, "://"); found {
		return isAddress(text) && !strings.EqualFold(scheme, "file")
	}
	host, _, found := strings.Cut(text, "/")
	host, _, _ = strings.Cut(host, ":")
	return found && host != "" && !strings.EqualFold(host, "file") && strings.Trim(host[:1], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") == ""
}

// reads looks at a program that is written on the input of an interpreter,
// or of a program that nothing is known about.
func (v *view) reads(name string, args []argument) {
	if v.io.in == nil || *v.io.in == "" {
		return
	}
	program, known := programs[name]
	switch name {
	case "cat", "tee", "git", "patch", "diff", "cmp", "wc", "dd", "tr", "nl", "rev", "tac", "less", "more", "column", "base64", "xxd", "od", "md5sum", "sha256sum", "sha1sum", "shasum", "xargs", "read":
		return
	}
	if known && program.code == "" && program.look == "" || program.leadCode {
		return
	}
	if name == "" || !known || !slices.ContainsFunc(args, func(arg argument) bool { return hasOption(program.code, arg.text) }) {
		v.program(*v.io.in)
	}
}

func (v *view) arguments(program program, args []argument) {
	lead := program.lead
	for _, arg := range args {
		if len(arg.text) < 2 || arg.text[0] != '-' {
			continue
		}
		// Cut short, a long name can be meant for more than one of them.
		option, _, _ := splitOption(program, arg.text)
		if hasOption(program.by, option) || len(option) > 2 && option[:2] == "--" && strings.Contains(" "+program.by, " "+option) {
			lead = 0
		}
	}
	places := v.places(program, args)
	look := func(arg argument) {
		for _, at := range places {
			at.operand(arg)
		}
	}
	take := func(arg argument) {
		if !program.none && (!program.names || !marked(arg.text)) {
			look(arg)
		}
	}
	given := func(option string, field argument) {
		switch {
		case hasOption(program.code, option):
			if marked(field.text) && !program.leadCode {
				v.operand(field)
			}
			v.program(field.text)
		case hasOption(program.text, option):
			for _, file := range program.filesIn(option, field.text) {
				look(argument{file, field.word})
			}
			if program.by == "" && leads(field.text) {
				look(field) // the option can mean something else, or take nothing
			}
		case hasOption(program.look, option):
			v.program(field.text)
		case hasOption(program.file, option) || hasOption(folderOptions, option):
			look(field)
			if hasOption(program.lists, option) {
				for _, name := range v.listed(field, program.lists == curlLists) {
					look(name)
				}
			}
		default:
			take(field)
		}
	}
	options := true
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if options && arg.text == "--" {
			options = false
			continue
		}
		if !options || len(arg.text) < 2 || arg.text[0] != '-' {
			if lead == 0 {
				take(arg)
				continue
			}
			if lead--; program.leadCode {
				v.program(arg.text)
			}
			continue
		}
		option, value, attached := splitOption(program, arg.text)
		switch {
		case attached:
			given(option, argument{value, arg.word})
		case i+1 == len(args):
		case hasOption(program.options(), option) || program.names && hasOption(folderOptions, option):
			i++
			given(option, args[i])
			if option == "--arg" || option == "--argjson" {
				i++ // a name, then the value
			}
		default:
			// Cut short, it can be another one as well that takes nothing. What is
			// behind it is then looked at once more, on its own.
			if option = fullOption(program.options(), option); hasOption(program.options(), option) {
				given(option, args[i+1])
			}
		}
	}
}

// listed are the names in a list that the command itself writes, to a file or to
// the input of the program. With options there are more than names in it, and
// they are looked for as in any text.
func (v *view) listed(file argument, options bool) (names []argument) {
	text := v.r.written[v.absolute(file.text)]
	if file.text == "-" && v.io.in != nil {
		text = *v.io.in
	} else if printed, nested := v.printedInto(file.word); nested {
		text = printed
	}
	if options {
		v.program(text)
		return nil
	}
	for _, name := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == 0 }) {
		names = append(names, argument{name, file.word})
	}
	return names
}

// places are the folders that the arguments of a program can be meant from:
// the current one, and those it is told to go to. Some programs go to each of
// them from the one before.
func (v *view) places(program program, args []argument) []*view {
	places := []*view{v}
	for i, arg := range args {
		if arg.text == "--" {
			break
		}
		if len(arg.text) < 2 || arg.text[0] != '-' {
			continue
		}
		option, value, attached := splitOption(program, arg.text)
		together := len(option) > 2 && option[1] != '-' && strings.HasSuffix(option, "C") // "tar -xzC"
		if !together && !hasOption(folderOptions, option) || hasOption(program.text, option) || !attached && i+1 == len(args) {
			continue
		}
		if !attached {
			value = args[i+1].text
		}
		for _, at := range places {
			dir := at.gone(value)
			if dir == "" || slices.ContainsFunc(places, func(place *view) bool { return place.dir == dir }) {
				continue
			}
			if len(places) == 32 {
				v.r.giveUp()
				return places
			}
			places = append(places, at.in(dir))
		}
	}
	return places
}

// leads is true for one word that is written like the way to another folder.
func leads(text string) bool {
	return !strings.ContainsAny(text, " \t\n"+anyText) &&
		(text == ".." || strings.HasPrefix(text, "/") || strings.HasPrefix(text, "../") || strings.HasPrefix(text, "~/") || strings.Contains(text, "/../"))
}

// options are all the options that take an argument.
func (p program) options() string { return p.text + " " + p.code + " " + p.look + " " + p.file }

// filesIn are the files that the value of an option names in the way of curl
// and gh.
func (p program) filesIn(option, value string) []string {
	if !p.names {
		return nil
	}
	switch option {
	case "-F", "--form":
		if hasOption(p.text, "--form") {
			return formFiles(value)
		}
		fallthrough
	case "--field":
		if _, file, found := strings.Cut(value, "=@"); found {
			return []string{file}
		}
		return nil
	case "--data-urlencode", "--url-query", "--variable": // "name@file", but "name=@text"
		if name, file, found := strings.Cut(value, "@"); found && !strings.Contains(name, "=") {
			return []string{file}
		}
		return nil
	case "-b", "--cookie":
		file, named := strings.CutPrefix(value, "@")
		if hasOption(p.text, "--cookie") && (named || !strings.Contains(value, "=")) {
			return []string{file}
		}
		return nil
	case "--data-raw", "--form-string":
		return nil
	case "--url":
		if len(fileAddress(value)) > 0 {
			return []string{value}
		}
		return nil
	}
	if file, found := strings.CutPrefix(value, "@"); found {
		return []string{file}
	}
	return nil
}

// formFiles are the files that curl can read for a field of a form: "name=@a,b",
// "name=<a" and "name=text;headers=@a". Every place where the name of one can
// begin counts, whatever is in front of it.
func formFiles(field string) (files []string) {
	_, text, _ := strings.Cut(field, "=")
	ends := ";"
	if strings.HasPrefix(text, "@") {
		ends = ";,"
	}
	const headers = "headers="
	for i := range len(text) {
		switch text[i] {
		case '@', '<':
			if i > 0 && (i < len(headers) || !strings.EqualFold(text[i-len(headers):i], headers)) {
				continue
			}
		case ',':
			if ends == ";" {
				continue
			}
		default:
			continue
		}
		files = append(files, formWord(text[i+1:], ends))
	}
	return files
}

// formWord is the word that a part of such a field begins with.
func formWord(text, ends string) string {
	text = strings.TrimLeft(text, blanks)
	if strings.HasPrefix(text, `"`) {
		var word strings.Builder
		for i := 1; i < len(text); i++ {
			if text[i] == '"' {
				return word.String()
			}
			if text[i] == '\\' && i+1 < len(text) && (text[i+1] == '\\' || text[i+1] == '"') {
				i++
			}
			word.WriteByte(text[i])
		}
	}
	if i := strings.IndexAny(text, ends); i >= 0 {
		text = text[:i]
	}
	return strings.TrimRight(text, blanks)
}

// fullOption is the whole name of a long option that is cut short: "--reg" for
// "--regexp". It stays as it is when no option begins with it, or several do.
func fullOption(options, name string) string {
	if len(name) < 3 || !strings.HasPrefix(name, "--") || hasOption(options, name) {
		return name
	}
	full := name
	for option := range strings.FieldsSeq(options) {
		if strings.HasPrefix(option, name) {
			if full != name {
				return name
			}
			full = option
		}
	}
	return full
}

// splitOption takes an option apart from a value written with it:
// "--name=value", "-nvalue", and "-am", where the last letter takes the next
// argument.
func splitOption(program program, text string) (option, value string, attached bool) {
	takes := program.options()
	if name, value, found := strings.Cut(text, "="); found && !marked(name) && (strings.HasPrefix(text, "--") || hasOption(takes, name)) {
		return fullOption(takes, name), value, true
	}
	if strings.HasPrefix(text, "--") || hasOption(takes, text) {
		return text, "", false
	}
	for i := 1; i < len(text) && text[i] < 0x80; i++ {
		letter := "-" + text[i:i+1]
		if !hasOption(takes, letter) {
			if (text[i] < 'a' || text[i] > 'z') && (text[i] < 'A' || text[i] > 'Z') && !(program.digits && strings.IndexByte("0123456789#:", text[i]) >= 0) {
				break
			}
			continue
		}
		if i+1 == len(text) {
			return letter, "", false
		}
		return letter, text[i+1:], true
	}
	// An option that is not known. "-C../docs" and "-I/usr/include" have a
	// path right behind the letter; "-$N" has nothing but the option.
	if strings.HasPrefix(text[1:], anyText) {
		return text, "", true
	}
	if _, value, found := strings.Cut(text, "="); found {
		return text[:2], value, true
	}
	if marked(text) || strings.Contains(text, "/") || strings.HasPrefix(text, "-C") && len(text) > 2 {
		return text[:2], text[2:], true
	}
	return text, "", false
}

// test looks at the files that "[ … ]" asks about.
func (v *view) test(args []argument) {
	for i := 0; i < len(args); i++ {
		if i+2 < len(args) {
			switch args[i+1].text {
			case "-nt", "-ot", "-ef":
				v.operand(args[i])
				v.operand(args[i+2])
				i += 2
				continue
			case "=", "==", "!=", "<", ">", "=~", "-eq", "-ne", "-lt", "-le", "-gt", "-ge":
				i += 2
				continue
			}
		}
		if text := args[i].text; i+1 < len(args) && len(text) == 2 && text[0] == '-' && strings.Contains("abcdefghkprstuwxGLNOS", text[1:]) &&
			text != "-a" && text != "-o" && text != "-t" {
			i++
			v.operand(args[i])
		}
	}
}

// finds goes through the commands "find" runs, and gives the other arguments.
func (v *view) finds(args []argument) (rest []argument) {
	for i := 0; i < len(args); i++ {
		switch args[i].text {
		case "-exec", "-execdir", "-ok", "-okdir":
			end := i + 1
			for end < len(args) && args[end].text != ";" && args[end].text != "+" {
				end++
			}
			inner := *v
			inner.io = stdio{}
			v.r.invoke(&inner, v.st, args[i+1:end], asProgram)
			i = end
		default:
			rest = append(rest, args[i])
		}
	}
	return rest
}

// gitGlobal follows the options in front of a Git command.
func (v *view) gitGlobal(args []argument) (*view, []argument) {
	for len(args) > 0 {
		text := args[0].text
		option, value, attached := strings.Cut(text, "=")
		switch {
		case text == "-C" && len(args) > 1:
			v = v.at(args[1])
			args = args[1:]
		case strings.HasPrefix(text, "-C") && len(text) > 2:
			v = v.at(argument{text[2:], args[0].word})
		case (text == "-c" || text == "--config-env") && len(args) > 1:
			if _, value, found := strings.Cut(args[1].text, "="); found && strings.Contains(value, "/") {
				v.operand(argument{value, args[1].word})
			}
			args = args[1:]
		case option == "--git-dir" || option == "--work-tree" || option == "--exec-path" || option == "--namespace" || option == "--super-prefix":
			if attached {
				v.operand(argument{value, args[0].word})
			} else if len(args) > 1 && option != "--exec-path" {
				v.operand(args[1])
				args = args[1:]
			}
		case strings.HasPrefix(text, "-"):
		default:
			return v, args
		}
		args = args[1:]
	}
	return v, nil
}

func (v *view) git(args []argument) {
	v, args = v.gitGlobal(args)
	if len(args) == 0 {
		return
	}
	program, rest := gitCommands[args[0].text], args[1:]
	switch args[0].text {
	case "push", "pull", "fetch":
		// The first argument can be a folder. Those behind it are branches.
		seen := false
		rest = slices.DeleteFunc(slices.Clone(rest), func(arg argument) bool {
			if strings.HasPrefix(arg.text, "-") {
				return false
			}
			first := !seen
			seen = true
			return !first
		})
	case "diff":
		if slices.ContainsFunc(rest, func(arg argument) bool { return arg.text == "--no-index" }) {
			program.names = false
		}
	}
	v.arguments(program, rest)
}

// printed is what a program prints, as far as its arguments and what it reads
// tell. A list has one line for each kind of thing in it: "web/x" stands for
// any file below web.
func (v *view) printed(name string, args []argument) string {
	texts := fieldTexts(args)
	operands := slices.DeleteFunc(slices.Clone(texts), func(text string) bool { return len(text) > 1 && text[0] == '-' })
	has := func(options string) bool {
		return slices.ContainsFunc(texts, func(text string) bool {
			option, _, _ := strings.Cut(text, "=")
			return hasOption(options, option)
		})
	}
	each := func(change func(string) string) string {
		lines := make([]string, len(operands))
		for i, text := range operands {
			if lines[i] = change(text); marked(text) {
				lines[i] = anyText
			}
		}
		return strings.Join(lines, "\n")
	}
	switch name {
	case "cd", "export", "unset", "set", "shopt", "mkdir", "touch", "rm", "cp", "mv", "ln", "chmod", "chown", "sleep", "wait", "test", "[", "kill", "trap", "alias", "umask", "ulimit":
		return ""
	case "pwd":
		return v.Get("PWD").Str
	case "echo":
		for len(texts) > 0 && len(texts[0]) > 1 && texts[0][0] == '-' && strings.Trim(texts[0][1:], "neE") == "" {
			texts = texts[1:]
		}
		return strings.Join(texts, " ")
	case "printf":
		if len(texts) > 0 && texts[0] == "--" {
			texts = texts[1:]
		}
		if len(texts) == 0 {
			return ""
		}
		var out strings.Builder
		for rest := texts[1:]; out.Len() < maxText; {
			text, used, err := expand.Format(v.config(), texts[0], rest)
			if err != nil {
				return anyText
			}
			out.WriteString(text)
			if rest = rest[min(used, len(rest)):]; len(rest) == 0 || used == 0 {
				break
			}
		}
		if text := out.String(); marked(strings.Join(texts, "")) && !marked(text) {
			return anyText
		} else {
			return strings.TrimSuffix(text, "\n")
		}
	case "cat", "tee":
		if name == "tee" || len(operands) == 0 || slices.Equal(operands, []string{"-"}) {
			return v.input()
		}
	case "dirname":
		return each(filepath.Dir)
	case "basename":
		if len(operands) == 2 && !has("-a --multiple -s --suffix") {
			operands[0] = strings.TrimSuffix(operands[0], operands[1])
			operands = operands[:1]
		}
		return each(filepath.Base)
	case "realpath", "readlink":
		if name == "readlink" && !has("-f -e -m --canonicalize") {
			return anyText
		}
		return each(func(text string) string {
			if filepath.IsAbs(text) || v.dir == "" {
				return text
			}
			return v.dir + "/" + text
		})
	case "mktemp":
		if len(operands) > 0 || has("-p --tmpdir") {
			return strings.Join(append([]string{"/tmp/" + someName}, operands...), "\n")
		}
		return "/tmp/" + someName
	case "which", "command", "type":
		return someName
	case "date", "seq", "nproc", "whoami", "id", "uname", "hostname", "arch", "uptime", "tput", "expr", "wc", "uuidgen", "getconf", "cksum":
		if name == "wc" && len(operands) > 0 {
			return each(func(text string) string { return "0 " + text })
		}
		return someName
	case "ls":
		if len(operands) == 0 {
			return someName
		}
		return each(func(text string) string { return text }) + "\n" + someName
	case "find":
		return v.found(texts)
	case "git":
		return v.gitPrinted(args)
	case "go":
		if len(texts) > 0 && texts[0] == "list" && !has("-f -json") {
			return someName // names of packages
		}
	case "head", "tail", "sort", "uniq", "tac", "shuf", "grep", "egrep", "fgrep", "rg":
		listing := strings.HasSuffix(name, "grep") || name == "rg"
		files := operands
		if listing && !has("-e --regexp -f --file --files") && len(files) > 0 {
			files = files[1:]
		}
		if listing && (slices.ContainsFunc(texts, listsNames) || has("--files-with-matches --files-without-match --files")) {
			if len(files) == 0 {
				return someName
			}
			operands = files
			return each(func(text string) string { return text + "\n" + filepath.Join(text, someName) })
		}
		if len(files) == 0 || !listing && slices.Equal(files, []string{"-"}) {
			return v.input() // some of the lines
		}
		if !listing && v.io.in != nil && *v.io.in != "" {
			return v.input() // "head -n 1", where 1 is no file
		}
	case "tr", "cut", "sed", "awk", "rev", "nl", "sha256sum", "sha1sum", "md5sum", "shasum", "base64", "xargs", "column":
		if in := v.input(); plain(in) && !slices.ContainsFunc(texts, func(text string) bool { return !plain(text) }) {
			return someName
		}
	}
	return anyText
}

// listsNames is true for the options of grep, written together or alone, that
// make it print the names of files and no lines.
func listsNames(option string) bool {
	if len(option) < 2 || option[0] != '-' || option[1] == '-' {
		return false
	}
	letters, _, _ := strings.Cut(option[1:], "e") // what follows is a pattern
	return strings.ContainsAny(letters, "lL") && !strings.ContainsAny(letters, "fgtABCm0123456789")
}

func (v *view) input() string {
	if v.io.in == nil {
		return anyText
	}
	return strings.TrimSuffix(*v.io.in, "\n")
}

// found is what "find" prints: files below the folders it starts in.
func (v *view) found(args []string) string {
	var roots []string
	for i, arg := range args {
		if strings.HasPrefix(arg, "-") && arg != "-L" && arg != "-H" && arg != "-P" || arg == "(" || arg == "!" {
			for _, action := range args[i:] {
				switch action {
				case "-printf", "-fprintf", "-exec", "-execdir", "-ok", "-ls":
					return anyText
				case "-delete":
					return ""
				}
			}
			break
		}
		if !strings.HasPrefix(arg, "-") {
			roots = append(roots, arg)
		}
	}
	if len(roots) == 0 {
		roots = []string{"."}
	}
	for i, root := range roots {
		if roots[i] = strings.TrimRight(root, "/") + "/" + someName; marked(root) {
			roots[i] = anyText
		}
	}
	return strings.Join(roots, "\n")
}

func (v *view) gitPrinted(args []argument) string {
	at := *v
	r := *v.r // only to find the folder: what it uses was noted already
	r.out, r.known = &Result{}, map[string]bool{}
	at.r = &r
	in, args := at.gitGlobal(args)
	if len(args) == 0 {
		return anyText
	}
	texts := fieldTexts(args[1:])
	has := func(options ...string) bool {
		return slices.ContainsFunc(texts, func(text string) bool {
			option, _, _ := strings.Cut(text, "=")
			return slices.Contains(options, option)
		})
	}
	switch args[0].text {
	case "rev-parse":
		switch {
		case has("--show-toplevel", "--git-dir", "--git-common-dir", "--absolute-git-dir"):
			for dir := in.dir; dir != "" && v.st.vars["GIT_DIR"] == nil && v.st.vars["GIT_WORK_TREE"] == nil; dir = filepath.Dir(dir) {
				if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
					return dir
				}
				if dir == filepath.Dir(dir) {
					break
				}
			}
			return anyText
		case has("--show-cdup", "--show-superproject-working-tree", "--git-path"):
			return anyText
		}
		return someName
	case "ls-files", "ls-tree", "status", "describe", "merge-base", "symbolic-ref", "rev-list", "branch", "tag", "stash", "for-each-ref", "show-ref", "name-rev", "hash-object", "write-tree":
		return someName
	case "diff", "show", "log", "grep":
		// Names of files are given from the top of the repository, or from
		// here, and never lead out of it.
		if has("--name-only", "-l", "--files-with-matches", "--shortstat", "--numstat") {
			return someName
		}
		for _, text := range texts {
			if _, format, found := strings.Cut(text, "="); found && (strings.HasPrefix(text, "--format=") || strings.HasPrefix(text, "--pretty=")) &&
				strings.Trim(strings.TrimPrefix(format, "format:"), "%HhTtPpctadisIr -_:") == "" {
				return someName
			}
		}
	}
	return anyText
}
