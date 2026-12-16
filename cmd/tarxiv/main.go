// Command tarxiv is a tig-style TUI reader for arXiv with local LLM
// summaries, plus a scriptable command line (internal/cli).
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/thegriglat/tarxiv/internal/cli"
)

// version is set at build time: -ldflags "-X main.version=…".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	home, _ := os.UserHomeDir()
	code := cli.Main(ctx, os.Args[1:], cli.Env{Home: home, Version: version})
	stop()
	os.Exit(code)
}
