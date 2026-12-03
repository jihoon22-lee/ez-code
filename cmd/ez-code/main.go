package main

import (
	"context"
	"ez-code/internal/ade"
	"log"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	syscall.Umask(0077)
	if len(os.Args) == 2 && os.Args[1] == "terminal-helper" {
		os.Exit(ade.RunTerminalHelper())
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	var err error
	switch {
	case len(os.Args) == 2 && os.Args[1] == "check-ipc":
		err = ade.CheckIPC(ctx)
	case len(os.Args) == 2 && os.Args[1] == "daemon":
		err = ade.Daemon(ctx)
	case len(os.Args) == 3 && os.Args[1] == "gateway":
		err = ade.Gateway(ctx, os.Args[2])
	default:
		log.Fatal("use daemon, check-ipc or gateway DIST")
	}
	if err != nil {
		log.Fatal(err)
	}
}
