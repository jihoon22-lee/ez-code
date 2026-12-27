package ade

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestMain keeps every test away from the operator's instance. Root() falls
// back to ~/.local/share/ez-code-dev when EZ_CODE_INSTANCE_ROOT is not set, so
// a plain `go test ./...` on a machine that also runs ez-code would otherwise
// read and write the live registry, sockets and profiles. Tests that need a
// specific root still call t.Setenv; this only replaces the default.
func TestMain(m *testing.M) {
	// Native processes started here begin as a gate run by this binary.
	if len(os.Args) > 1 && os.Args[1] == nativeGateArg {
		os.Exit(RunNativeGate(os.Args[2:]))
	}
	// And so do the registered commands and detached PTY hosts.
	if len(os.Args) == 3 && os.Args[1] == commandHelperArg {
		os.Exit(RunCommandHelper(os.Args[2]))
	}
	if len(os.Args) > 1 && os.Args[1] == ptyHostArg {
		os.Exit(RunPTYHost(os.Args[2:]))
	}
	os.Exit(runIsolated(m))
}

func runIsolated(m *testing.M) int {
	if testRootIsOperatorDefault(os.Getenv("EZ_CODE_INSTANCE_ROOT")) {
		// The directory is not created here. Many tests re-execute this
		// binary as a Provider or helper fixture and kill it, so a root made
		// eagerly would be left behind once per fixture. Code that needs the
		// root creates it, and whatever exists at exit is removed.
		root := filepath.Join("/tmp", fmt.Sprintf("ez-code-go-test-%d-%d", os.Getuid(), os.Getpid()))
		// A killed fixture with the same PID may have left its root. Reuse
		// the name only when it is this user's own plain directory.
		if info, err := os.Lstat(root); err == nil {
			stat, ok := info.Sys().(*syscall.Stat_t)
			if !info.IsDir() || !ok || int(stat.Uid) != os.Getuid() {
				fmt.Fprintln(os.Stderr, "cannot use the isolated instance root:", root)
				return 1
			}
			if err = os.RemoveAll(root); err != nil {
				fmt.Fprintln(os.Stderr, "cannot clear the isolated instance root:", err)
				return 1
			}
		}
		defer os.RemoveAll(root)
		os.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	}
	return runObservingNativeRequests(m)
}

// testRootIsOperatorDefault reports whether the given EZ_CODE_INSTANCE_ROOT
// value would make Root() resolve to the default instance of this OS user.
func testRootIsOperatorDefault(value string) bool {
	if value == "" || !filepath.IsAbs(value) {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return true
	}
	operator := filepath.Join(home, ".local/share/ez-code-dev")
	if filepath.Clean(value) == operator {
		return true
	}
	// A symlinked path to the same directory is the same instance.
	resolved, err := filepath.EvalSymlinks(value)
	if err != nil {
		return false
	}
	target, err := filepath.EvalSymlinks(operator)
	return err == nil && resolved == target
}

func TestGoTestsNeverUseTheOperatorInstance(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	operator := filepath.Join(home, ".local/share/ez-code-dev")
	if Root() == operator {
		t.Fatalf("tests resolved the operator instance root %s", operator)
	}
	for _, value := range []string{"", "relative/root", operator, operator + "/"} {
		if !testRootIsOperatorDefault(value) {
			t.Errorf("%q must be replaced with a temporary root", value)
		}
	}
	if testRootIsOperatorDefault(t.TempDir()) {
		t.Error("a caller's own temporary root must be kept")
	}
}
