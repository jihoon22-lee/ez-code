package shellpaths

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// Where Bash goes on, so does the reader: a command after one that fails, or
// after a "return" that returns from nothing, is still run. MARK stands for
// that command.
func TestReaderGoesOnWhereBashDoes(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal(err)
		}
		t.Skip("bash is not installed")
	}
	w := newWorld(t)
	reached := func(command string) bool {
		run := exec.Command(bash, "--norc", "--noprofile", "-c", strings.ReplaceAll(command, "MARK", "echo REACHED"))
		run.Dir, run.Env = w.app, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + w.home}
		printed, _ := run.CombinedOutput()
		return slices.Contains(strings.Split(string(printed), "\n"), "REACHED")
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
