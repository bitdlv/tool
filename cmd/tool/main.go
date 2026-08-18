package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/bitdlv/tool/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(signalContext(), os.Interrupt)
	defer stop()
	command := cli.New(os.Stdout, os.Stderr)
	command.SetContext(ctx)
	if err := command.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func signalContext() context.Context { return context.Background() }
