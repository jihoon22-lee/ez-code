package main

import (
	"context"
	"encoding/json"
	"ez-code/internal/ade"
	"log"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	// A Native process before it becomes the server (see RunNativeGate): it
	// keeps everything it was started with, its umask included.
	if len(os.Args) > 1 && os.Args[1] == "native-gate" {
		os.Exit(ade.RunNativeGate(os.Args[2:]))
	}
	role := ""
	if len(os.Args) > 1 {
		role = os.Args[1]
	}
	// Before anything is created or any child is started: the Daemon and its
	// helpers run with the user's umask, every other role with 077.
	ade.ApplyRoleUmask(role)
	if len(os.Args) == 2 && os.Args[1] == "terminal-helper" {
		os.Exit(ade.RunTerminalHelper())
	}
	if len(os.Args) > 1 && os.Args[1] == "pty-host" {
		os.Exit(ade.RunPTYHost(os.Args[2:]))
	}
	if len(os.Args) == 3 && os.Args[1] == "command-helper" {
		os.Exit(ade.RunCommandHelper(os.Args[2]))
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	var err error
	switch {
	case len(os.Args) == 2 && os.Args[1] == "ipc-contract":
		err = json.NewEncoder(os.Stdout).Encode(ade.ReleaseContract())
	case len(os.Args) == 2 && os.Args[1] == "check-ipc":
		err = ade.CheckIPC(ctx)
	case len(os.Args) == 2 && os.Args[1] == "daemon":
		ade.SetupRoleLogging("daemon")
		ade.RecordCrashes("daemon")
		err = ade.Daemon(ctx)
	case len(os.Args) == 3 && os.Args[1] == "gateway":
		ade.SetupRoleLogging("gateway")
		ade.RecordCrashes("gateway")
		err = ade.Gateway(ctx, os.Args[2])
	default:
		log.Fatal("use daemon, check-ipc, ipc-contract or gateway DIST")
	}
	if err != nil {
		log.Fatal(err)
	}
	// Told to end, and ended in order: the supervisor leaves it stopped.
	if ctx.Err() != nil && (role == "daemon" || role == "gateway") && len(os.Args) >= 2 {
		ade.NoteEndedOnRequest(role)
	}
}
