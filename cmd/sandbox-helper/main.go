// Command sandbox-helper is a pure-Go helper binary copied into Docker sandbox
// containers to provide distro-neutral file search, framed loopback dialing,
// bounded directory listing, and network isolation probing without relying on
// shell dialect or pre-installed container tools.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: sandbox-helper <grep|dial|ls|slice|probe-net> [args...]")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	var err error
	switch os.Args[1] {
	case "grep":
		err = runGrep(ctx, os.Stdin, os.Stdout)
	case "dial":
		err = runDial(ctx, os.Args[2:], os.Stdin, os.Stdout)
	case "ls":
		err = runLS(os.Args[2:], os.Stdout)
	case "slice":
		err = runSlice(os.Args[2:], os.Stdout)
	case "probe-net":
		err = runProbeNet(ctx, os.Args[2:], os.Stdout)
	default:
		fmt.Fprintf(os.Stderr, "sandbox-helper: unknown subcommand %q\n", os.Args[1])
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
