package shellpaths

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// needs is where a program is that a test compares the reader with.
func needs(t *testing.T, program string) string {
	t.Helper()
	path, err := exec.LookPath(program)
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal(err)
		}
		t.Skip(program + " is not installed")
	}
	return path
}

// run is what Bash prints for a command in the folder of the Session.
func (w world) run(bash, command string) string {
	run := exec.Command(bash, "--norc", "--noprofile", "-c", command)
	run.Dir, run.Env = w.app, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + w.home}
	printed, _ := run.CombinedOutput()
	return string(printed)
}

// Where Bash goes on, so does the reader: a command after one that fails, or
// after a "return" that returns from nothing, is still run. MARK stands for
// that command.
func TestReaderGoesOnWhereBashDoes(t *testing.T) {
	bash, w := needs(t, "bash"), newWorld(t)
	reached := func(command string) bool {
		return slices.Contains(strings.Split(w.run(bash, strings.ReplaceAll(command, "MARK", "echo REACHED")), "\n"), "REACHED")
	}
	ended := 0
	for _, command := range []string{
		// Statements that stop nothing where they are.
		`return; MARK`, `return 1; MARK`, `return 1 || MARK`, `break; MARK`, `continue; MARK`, `break 2; MARK`,
		`{ return; }; MARK`, `! return; MARK`, `return & MARK`, `return | cat; MARK`, `true | return; MARK`,
		`case x in x) return;; esac; MARK`, `if break; then MARK; fi`, `if return; then :; else MARK; fi`,
		`eval "return; MARK"`, `trap "return; MARK" EXIT`, `f() { break; MARK; }; for i in 1; do f; done`,
		`for i in 1; do (break; MARK); done`, `for i in 1; do break | cat; MARK; done`,
		`f() { (return; true); MARK; }; f`, `f() { x=$(return); MARK; }; f`, `f() { return | cat; MARK; }; f`,
		`bash -c "return; MARK"`, `f() { bash -c "return; MARK"; }; f`, `echo "return; MARK" | bash`, `(exit); MARK`, `exit | cat; MARK`,
		`exit & MARK`, `x=$(exit 1); MARK`, `exit abc || MARK`, `exit ""; MARK`, `x=abc; exit $x; MARK`,

		// Names that mean something else to the program that starts them.
		`exec -c; MARK`, `exec --; MARK`, `exec -a name; MARK`, `command exec; MARK`, `exec $NOTHING; MARK`,
		`./exit; MARK`, `env exit; MARK`, `timeout 5 exit; MARK`, `nohup return; MARK`, `f() { env return; MARK; }; f`,
		`for i in 1; do env break; MARK; done`, `for i in 1; do ./continue; MARK; done`, `echo 1 | xargs exit; MARK`,

		// Commands that fail.
		`true > /nonexistent/x || MARK`, `: > /nonexistent/x || MARK`, `true < /nonexistent/x || MARK`, `{ true; } 2> /nonexistent/x || MARK`,
		`export 1a=2 || MARK`, `declare -Z x || MARK`, `set -Z || MARK`, `shift 5 || MARK`, `read -Z || MARK`,
		`cd /tmp /usr || MARK`, `cd ""; MARK`, `pushd || MARK`, `popd || MARK`, `cd /nonexistent || MARK`, `cd - || MARK`,
		`source /nonexistent || MARK`, `source /nonexistent; MARK`, `. /nonexistent || MARK`,
		`nosuchprogram || MARK`, `nosuchprogram; MARK`, `test a = b || MARK`, `[[ a = b ]] || MARK`, `((0)) || MARK`, `let 0 || MARK`,
		`shopt -s execfail; exec nosuchprogram; MARK`, "readonly a=1\na=2\nMARK", "readonly a=1\nreadonly a=2 || MARK",
		`eval "false" || MARK`, `f() { false; }; f || MARK`, `f() { return 1; }; f || MARK`, `f() { return; }; f && MARK`, `f() { return 1; }; if f; then :; else MARK; fi`,
		`for i in; do :; done; MARK`, `while false; do :; done; MARK`, `until true; do :; done; MARK`, `case x in y) exit;; esac; MARK`,
		`if false; then exit; fi; MARK`, `true || exit; MARK`, `false && exit; MARK`, `false || false || MARK`, `! true || MARK`, `! false && MARK`,

		// Files that the command writes and then starts.
		"cat > a.sh <<'EOF'\nMARK\nEOF\nbash a.sh", `echo "MARK" > a.sh; bash ./a.sh`, `echo "MARK" > a.sh; source ./a.sh`, `echo "MARK" > a.sh; . ./a.sh`,
		"printf '#!/bin/sh\\nMARK\\n' > b.sh; chmod +x b.sh; ./b.sh", `echo "MARK" | tee a.sh > /dev/null; sh a.sh`, `{ echo "true"; echo "MARK"; } > a.sh; bash a.sh`,
		`echo "return; exit" > a.sh; . ./a.sh; MARK`, `echo "MARK; exit" > a.sh; . ./a.sh`, `echo "return" > a.sh; f() { . ./a.sh; MARK; }; f`,
		`bash <(echo "MARK")`, `source <(echo "MARK")`, `echo exit > a.sh; bash a.sh; MARK`,
		`echo "true" > a.sh; echo "MARK" >> a.sh; bash a.sh`, `echo 'cat "$1" >/dev/null; MARK' > a.sh; bash a.sh a.md`, `echo "MARK" > "$PWD/a.sh"; bash web/../a.sh`,
	} {
		if !reached(command) {
			ended++ // versions of Bash differ in a few of them
			t.Logf("%s: this Bash ends", command)
			continue
		}
		if _, result := w.read(strings.ReplaceAll(command, "MARK", "cat ROOT/docs/a.md")); !result.Unknown && !slices.Contains(result.Paths, w.root+"/docs/a.md") {
			t.Errorf("%s: Bash goes on, the reader does not", command)
		}
	}
	if ended > 4 {
		t.Errorf("Bash ended %d times: the commands are wrong", ended)
	}
	// What certainly ends is not read further.
	for _, command := range []string{
		`exit; MARK`, `exit 1; MARK`, `true && exit; MARK`, `f() { return; MARK; }; f`, `f() { exit; }; f; MARK`, `for i in 1 2; do break; MARK; done`,
		`for i in 1 2; do continue; MARK; done`, `f() { eval "return; MARK"; }; f`, `true || MARK`, `false && MARK`, `exec true; MARK`, `(exit; MARK)`,
		`command exit; MARK`, `builtin exit; MARK`, `exec cd web; MARK`, `exec env true; MARK`,
	} {
		if reached(command) {
			t.Errorf("%s: Bash goes on", command)
		}
		if targets, result := w.read(strings.ReplaceAll(command, "MARK", "cat ROOT/docs/a.md")); targets != "" || result.Unknown {
			t.Errorf("%s: the reader goes on (%q, unknown %v)", command, targets, result.Unknown)
		}
	}
}

// Some programs have a syntax of their own for the files they are given. What
// the real one reads of another Project the reader finds, or it says that it
// cannot tell. URL is a server that sends back what it gets.
func TestReaderFindsWhatProgramsRead(t *testing.T) {
	bash, w := needs(t, "bash"), newWorld(t)
	for _, program := range []string{"curl", "env", "git", "tar", "xargs"} {
		needs(t, program)
	}
	const secret = "AnotherProject"
	if err := os.WriteFile(w.root+"/docs/a.md", []byte(secret+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../docs/api", w.app+"/web/link"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.Copy(w, r.Body) }))
	defer server.Close()
	quiet := 0
	for _, command := range []string{
		// The fields of a form, as curl reads them.
		`curl -s -F "f=@../docs/a.md" URL`, `curl -s -F "f=<../docs/a.md" URL`, `curl -s -F "f=@ ../docs/a.md ;type=a/b" URL`,
		`curl -s -F "f=@a.md; headers=@../docs/a.md" URL`, `curl -s -F "f=@a.md;HEADERS=@../docs/a.md" URL`, `curl -s -F "f=@a.md;headers=< ../docs/a.md" URL`,
		`curl -s -F 'f=@"a.md",../docs/a.md' URL`, `curl -s -F 'f=x"y;headers=@../docs/a.md' URL`, `curl -s -F 'f=<"../docs/a.md"' URL`,
		`cp a.md 'a"b'; curl -s -F 'f=@a"b,../docs/a.md' URL`, `curl -s -F 'f=@a.md;type=a"b/c,../docs/a.md' URL`, `curl -s -F '=(;headers=@../docs/a.md' -F 'f=x' -F '=)' URL`,
		`curl -s -F 'f=@"../docs/\a.md"' URL`, `mkdir -p 'x;y'; curl -s -F 'f=@"x;y/../../docs/a.md"' URL`,
		`curl -s --data-urlencode x@../docs/a.md URL`, `curl -s -d @../docs/a.md URL`, `curl -s -b @../docs/a.md FILE://ROOT/docs/a.md`,
		`curl -s -T "{a.md,../docs/a.md}" URL/`, `curl -s "file://ROOT/{docs,x}/a.md"`, `curl -s file://localhost/ROOT/docs/a.md`, `curl -s file://ROOT/%64ocs/a.md`,
		`curl -sT "{../docs/a.md,a.md}" URL/`, `curl -4sT "{../docs/a.md,a.md}" URL/`, `curl -s4T ../docs/a.md URL/`, `curl -s4T "{../docs/a.md,a.md}" URL/`, `curl -s#T "{../docs/a.md,a.md}" URL/`,
		`curl -s "file:ROOT/docs/a.md?%zz"`, `curl -s "file://ROOT/app/%2e%2e/docs/a.md"`, `curl -s "[f-f]ile:ROOT/docs/a.md"`, `curl -s file:ROOT/docs/a.md`, `curl -s FILE:ROOT/doc%73/a.md`,
		`curl -s "file:ROOT/{docs,x}/a.md"`, `curl -s "{file,x}://ROOT/docs/a.md"`, `curl -s --url file:ROOT/docs/a.md`, `curl -s "file://ROOT/docs/a.md?/../../app"`,
		`echo 'url = "file:ROOT/docs/a.md"' | curl -s -K -`, `echo '-T ../docs/a.md' > conf; curl -s -K conf URL/`,

		// The one argument of "env -S".
		`env --split='cat ../docs/a.md'`, `env --chd=.. cat docs/a.md`, `env -iC .. cat docs/a.md`, `env -iS 'cat ../docs/a.md'`, `env - cat ../docs/a.md`,
		`env -S 'cat ../docs/a.md'`, `env -S 'cat\_../docs/a.md'`, `env -S 'cat "../docs/a.md" # x'`, `D=../docs env -S 'cat ${D}/a.md'`, `env -vS 'cat ../docs/a.md'`,

		// The list that "xargs" reads.
		`echo "'../docs/a.md'" | xargs cat`, `echo '..\/docs/a.md' | xargs cat`, `echo '"../docs"/a.md' | xargs cat`, `printf 'a.md\0../docs/a.md' | xargs -0 cat`,
		`printf 'a.md,../docs/a.md' | xargs -d , cat`, `printf 'a.md\n../docs/a.md' | xargs -d '\n' cat`, `printf 'a.md\t../docs/a.md' | xargs --delimiter='\t' cat`,
		`printf 'a.mdx../docs/a.md' | xargs -d '\x78' cat`, `echo docs | xargs -i cat ../{}/a.md`, `echo docs | xargs -i% cat ../%/a.md`, `echo docs | xargs --replace=% cat ../%/a.md`,
		`echo docs | xargs --replace cat ../{}/a.md`, `printf docs | xargs -0I{} cat ../{}/a.md`, `echo docs | xargs -rtI {} cat ../{}/a.md`, `echo docs | xargs -n1 -I{} cat ../{}/a.md`,
		`printf 'x y\ndocs\n' | xargs -I{} cat '../{}/a.md'`, `mkdir -p 'd e'; echo 'd e/../../docs/a.md' | xargs -I{} cat {}`, `printf '..\n../docs\n' | xargs -I{} sh -c 'cd {} && cat a.md'`,
		`printf 'web\n../docs\n' | xargs -I{} sh -c 'cat {}/a.md; exit'`, `echo ../docs/a.md > list; xargs -a list cat`, `echo ../docs/a.md > list; xargs --arg-file=list -n 1 cat`,
		`echo 'cat ../docs/a.md' | xargs -I{} sh -c {}`, `echo ../docs/a.md | xargs -E end cat`, `echo ../docs/a.md | nice xargs -P2 -n1 env cat`,

		`printf 'a.md\n../docs/a.md\n' | xargs -n1 sh -c 'cat "$1"' _`, `printf 'a a.md b ../docs/a.md' | xargs -n 2 sh -c 'cat "$2"' _`, `printf 'a.md b\n../docs/a.md\n' | xargs -L1 sh -c 'cat "$1"' _`,
		`printf 'a.md \n../docs/a.md\n' | xargs -l sh -c 'cat "$2"' _`, `printf 'x\n../docs/a.md' | xargs -s 31 sh -c 'cat "$1"' _`, `printf 'a.md ../docs/a.md' | xargs -I{} -n2 cat`,
		`printf 'a.md ../docs/a.md' | xargs -I{} -L1 cat`, `printf 'a.md ../docs/a.md' | xargs -i -l cat`, `echo docs | xargs -I{} -n1 cat ../{}/a.md`, `echo docs | xargs -n2 -I{} cat ../{}/a.md`,
		`printf 'a.md\n../docs/a.md\n' | xargs --max-a=1 sh -c 'cat "$1"' _`, `printf 'a.md,../docs/a.md' | xargs --delim=, cat`, `printf 'a.md\0../docs/a.md' | xargs -r0n1 sh -c 'cat "$1"' _`,
		`printf '%s\n' "$(date +%Y)" x ../docs/a.md | xargs -n2 sh -c 'cat "$1"' _`, `printf 'a\nb\0../docs/a.md\0' | xargs -0 -n2 sh -c 'cat "$2"' _`, `printf 'x\0\0../docs/a.md' | xargs -0 sh -c 'cat "$3"' _`,
		`printf 'a.md\0../docs/a.md' | xargs --null --max-args 1 sh -c 'cat "$1"' _`, `printf 'b\na.md\nb\n../docs/a.md\n' | xargs -d '\n' -L2 sh -c 'cat "$2"' _`,

		// Lists of names that other programs read.
		`echo ../docs/a.md > list; tar cf - -T list`, `echo ../docs/a.md | tar cf - -T -`, `echo ../docs/a.md | tar cf - --files-from=-`,
		`echo docs/a.md > list; tar cf - -C .. -T list`, `echo docs/a.md > list; tar cf - -C .. -T "$PWD/list"`, `tar cf - -T <(echo ../docs/a.md)`,

		// Programs that start others, which the reader does not know.
		`flock x sh -c 'cd .. && cat docs/a.md'`, `flock x -c 'cd .. && cat docs/a.md'`, `prlimit --nofile=99 env -C .. cat docs/a.md`, `taskset 1 bash -c 'cd ../docs; cat a.md'`,
		`echo 'cat ../docs/a.md' | flock x sh`, `F=../docs/a.md flock x sh -c 'cat "$F"'`,
		`script -qc 'cd .. && cat docs/a.md' /dev/null`, `setarch -R bash -c 'cd .. && cat docs/a.md'`,

		// Programs that go to a folder themselves.
		`tar cf - -C web -C ../.. docs`, `tar cf - -C web src -C ../../docs a.md`, `tar cf - --directory=web --directory ../.. docs/a.md`, `tar cf - -C web -C src -C ../.. -C .. docs`,
		`env -C web/link/.. cat a.md`, `git -C web/link/.. diff --no-index /dev/null a.md`, `tar cf - -C web/link/.. a.md`,

		// A script that Bash reads up to the line it cannot.
		"printf 'cat ../docs/a.md\\n)' > x.sh; bash x.sh", "printf 'cd ../docs\\n)' > x.sh; . ./x.sh; cat a.md", `bash -c $'cat ../docs/a.md\n)'`, `eval $'cd ../docs\n)'; cat a.md`,
		strings.Repeat("nice ", 18) + `sh -c 'cd .. && cat docs/a.md'`,
		"for i in {1..900}; do echo ': " + strings.Repeat("a", 100) + "'; done > x.sh; echo 'cat ../docs/a.md' >> x.sh; bash x.sh",
	} {
		command = strings.ReplaceAll(strings.ReplaceAll(command, "ROOT", w.root), "URL", server.URL)
		if !strings.Contains(w.run(bash, command), secret) {
			quiet++ // versions of these programs differ in a few of them
			t.Logf("%s: does not read it here", command)
			continue
		}
		if targets, result := w.read(command); !result.Unknown && !slices.Contains(strings.Fields(targets), "docs") {
			t.Errorf("%s: reads another Project, the reader found %q in %q", command, targets, result.Paths)
		}
	}
	if quiet > 6 {
		t.Errorf("%d commands do not read the other Project: they are wrong", quiet)
	}
}
