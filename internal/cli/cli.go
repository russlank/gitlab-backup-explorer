// Package cli parses glbe command lines, renders output and maps results to
// exit codes. Domain logic lives in other internal packages.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/russlank/gitlab-backup-explorer/internal/buildinfo"
)

// Exit codes. They are part of the public CLI contract (doc/cli.md).
const (
	ExitOK          = 0   // everything requested succeeded
	ExitError       = 1   // runtime error: I/O, Git missing, corrupt archive, internal
	ExitUsage       = 2   // invalid arguments
	ExitNoMatch     = 3   // selection matched nothing, or was ambiguous where one was required
	ExitUnsupported = 4   // unsupported input: incremental, server-side, sha256, unknown layout
	ExitFailed      = 5   // some or all repositories failed recovery or verification
	ExitInterrupted = 130 // interrupted by the user
)

// SchemaVersion is the version of the JSON output envelope.
const SchemaVersion = 1

type command struct {
	name    string
	summary string
	run     func(ctx context.Context, args []string, out, errOut io.Writer) int
}

func commands() []command {
	return []command{
		{"info", "Show backup metadata and repository counts", runInfo},
		{"list", "List repositories with names, kinds and states", runList},
		{"show", "Show one repository in detail", runShow},
		{"extract", "Rebuild repositories as verified bare repositories or bundles", runExtract},
		{"verify", "Rebuild repositories in a temporary directory and check them", runVerify},
		{"version", "Print version and build information", runVersion},
	}
}

// Run executes glbe with the given arguments (without the program name) and
// returns the process exit code.
func Run(ctx context.Context, args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		usage(errOut)
		return ExitUsage
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		usage(out)
		return ExitOK
	case "--version":
		return runVersion(ctx, nil, out, errOut)
	}
	for _, c := range commands() {
		if c.name == args[0] {
			code := c.run(ctx, args[1:], out, errOut)
			if ctx.Err() != nil && code != ExitOK {
				return ExitInterrupted
			}
			return code
		}
	}
	fmt.Fprintf(errOut, "glbe: unknown command %q\n\n", args[0])
	usage(errOut)
	return ExitUsage
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "glbe - explore and recover Git repositories from GitLab backup archives")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  glbe <command> [flags]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	for _, c := range commands() {
		fmt.Fprintf(w, "  %-10s %s\n", c.name, c.summary)
	}
	fmt.Fprintf(w, "  %-10s %s\n", "help", "Show this help")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Run 'glbe <command> -h' for command flags.")
}

// parseFlags parses fs and maps -h and parse errors to exit codes.
// It returns ok=false with the exit code when the caller must stop.
func parseFlags(fs *flag.FlagSet, args []string) (code int, ok bool) {
	err := fs.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return ExitOK, false
	case err != nil:
		return ExitUsage, false
	case fs.NArg() > 0:
		fmt.Fprintf(fs.Output(), "glbe %s: unexpected argument %q\n", fs.Name(), fs.Arg(0))
		return ExitUsage, false
	}
	return ExitOK, true
}

func runVersion(_ context.Context, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "write JSON to stdout")
	fs.Usage = func() {
		fmt.Fprintln(errOut, "Usage: glbe version [--json]")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	info := buildinfo.Get()
	if !*asJSON {
		fmt.Fprintln(out, info.String())
		return ExitOK
	}
	doc := struct {
		SchemaVersion int `json:"schema_version"`
		buildinfo.Info
	}{SchemaVersion, info}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		fmt.Fprintf(errOut, "glbe version: %v\n", err)
		return ExitError
	}
	return ExitOK
}
