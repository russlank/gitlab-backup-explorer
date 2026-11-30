// Command glbe explores and recovers Git repositories from GitLab backup
// archives. This file only wires the process to the cli package.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/russlank/gitlab-backup-explorer/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
