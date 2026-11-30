package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/russlank/gitlab-backup-explorer/internal/backup"
	"github.com/russlank/gitlab-backup-explorer/internal/gitexec"
	"github.com/russlank/gitlab-backup-explorer/internal/inventory"
	"github.com/russlank/gitlab-backup-explorer/internal/recovery"
)

type int64List []int64

func (l *int64List) String() string { return fmt.Sprint(*l) }
func (l *int64List) Set(v string) error {
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n <= 0 {
			return fmt.Errorf("%q is not a positive ID", s)
		}
		*l = append(*l, n)
	}
	return nil
}

// multiSelector holds repeatable selectors; the selection is their union.
type multiSelector struct {
	projects, matches, diskPaths stringList
	ids, snippetIDs              int64List
	all                          bool
	kind, storage                string
}

func (m *multiSelector) register(fs *flag.FlagSet) {
	fs.Var(&m.projects, "project", "exact project full path (repeatable)")
	fs.Var(&m.ids, "id", "project ID (repeatable, comma-separated)")
	fs.Var(&m.snippetIDs, "snippet-id", "snippet ID (repeatable, comma-separated)")
	fs.Var(&m.diskPaths, "disk-path", "exact disk path (repeatable)")
	fs.Var(&m.matches, "match", "glob on full path (repeatable): * and ? do not cross '/', ** does")
	fs.BoolVar(&m.all, "all", false, "every repository of the selected --kind")
	fs.StringVar(&m.kind, "kind", "", "project (default), wiki, design, snippet, group_wiki, pool, unknown or all")
	fs.StringVar(&m.storage, "storage", "", "storage name qualifying --disk-path")
}

func (m *multiSelector) selectors() []inventory.Selector {
	base := inventory.Selector{Kind: m.kind}
	var out []inventory.Selector
	for _, p := range m.projects {
		s := base
		s.Project = p
		out = append(out, s)
	}
	for _, id := range m.ids {
		s := base
		s.ID = id
		out = append(out, s)
	}
	for _, id := range m.snippetIDs {
		s := base
		s.SnippetID = id
		out = append(out, s)
	}
	for _, d := range m.diskPaths {
		s := base
		s.DiskPath, s.Storage = d, m.storage
		out = append(out, s)
	}
	for _, g := range m.matches {
		s := base
		s.Match = g
		out = append(out, s)
	}
	if m.all {
		s := base
		s.All = true
		out = append(out, s)
	}
	return out
}

// resolve returns the union of all selectors in inventory order.
func (m *multiSelector) resolve(rs []inventory.Repository) ([]inventory.Repository, error) {
	sels := m.selectors()
	if len(sels) == 0 {
		return nil, errors.New("select repositories with --project, --id, --snippet-id, --disk-path, --match or --all")
	}
	if m.storage != "" && len(m.diskPaths) == 0 {
		return nil, errors.New("--storage qualifies --disk-path and cannot be used alone")
	}
	chosen := map[string]bool{}
	for _, s := range sels {
		got, err := inventory.Select(rs, s, string(backup.KindProject))
		if err != nil {
			return nil, err
		}
		if len(got) == 0 {
			return nil, fmt.Errorf("%w: %s", inventory.ErrNoMatch, describeSelector(s))
		}
		for _, r := range got {
			chosen[r.ID()] = true
		}
	}
	var out []inventory.Repository
	for _, r := range rs {
		if chosen[r.ID()] {
			out = append(out, r)
		}
	}
	return out, nil
}

func describeSelector(s inventory.Selector) string {
	switch {
	case s.Project != "":
		return "--project " + s.Project
	case s.ID != 0:
		return fmt.Sprintf("--id %d", s.ID)
	case s.SnippetID != 0:
		return fmt.Sprintf("--snippet-id %d", s.SnippetID)
	case s.DiskPath != "":
		return "--disk-path " + s.DiskPath
	case s.Match != "":
		return "--match " + s.Match
	}
	return "--all"
}

// withWikis adds the wiki of every selected project that has content.
func withWikis(all, selected []inventory.Repository) []inventory.Repository {
	projects := map[int64]bool{}
	chosen := map[string]bool{}
	for _, r := range selected {
		chosen[r.ID()] = true
		if r.Kind == backup.KindProject && r.ProjectID != 0 {
			projects[r.ProjectID] = true
		}
	}
	var out []inventory.Repository
	for _, r := range all {
		if chosen[r.ID()] || (r.Kind == backup.KindWiki && projects[r.ProjectID] && r.State == backup.StateOK) {
			out = append(out, r)
		}
	}
	return out
}

func runExtract(ctx context.Context, args []string, out, errOut io.Writer) int {
	return runRecovery(ctx, recovery.ModeExtract, args, out, errOut)
}

func runVerify(ctx context.Context, args []string, out, errOut io.Writer) int {
	return runRecovery(ctx, recovery.ModeVerify, args, out, errOut)
}

func runRecovery(ctx context.Context, mode recovery.Mode, args []string, out, errOut io.Writer) int {
	cmd := string(mode)
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(errOut)
	var sel multiSelector
	sel.register(fs)
	opts := recovery.Options{Mode: mode}
	var format, refs string
	var withWiki bool
	fs.IntVar(&opts.Workers, "workers", 1, "repositories processed in parallel")
	dryRunHelp := "resolve the selection and print the plan; run no Git, write nothing"
	if mode == recovery.ModeExtract {
		dryRunHelp = "resolve the selection, check destinations and print the plan; run no Git, write nothing"
	}
	fs.BoolVar(&opts.DryRun, "dry-run", false, dryRunHelp)
	asJSON := fs.Bool("json", false, "write JSON to stdout")
	if mode == recovery.ModeExtract {
		fs.StringVar(&opts.Output, "output", "", "destination directory (required)")
		fs.StringVar(&format, "format", "mirror", "mirror (bare repository) or bundle")
		fs.StringVar(&refs, "refs", "all", "all, or heads-tags to drop GitLab-internal refs")
		fs.BoolVar(&withWiki, "with-wiki", false, "also extract each selected project's wiki when it has content")
		fs.BoolVar(&opts.IncludeEmpty, "include-empty", false, "create empty repositories instead of skipping them")
	}
	fs.Usage = func() {
		if mode == recovery.ModeExtract {
			fmt.Fprintln(errOut, "Usage: glbe extract BACKUP.tar SELECTOR... --output DIR [options]")
		} else {
			fmt.Fprintln(errOut, "Usage: glbe verify BACKUP.tar SELECTOR... [options]")
		}
		fs.PrintDefaults()
	}
	pos, code, ok := parseInterleaved(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		return usageError(errOut, cmd, "expected one backup archive, got %d arguments", len(pos))
	}
	if opts.Workers < 1 || opts.Workers > 64 {
		return usageError(errOut, cmd, "--workers must be between 1 and 64")
	}
	if mode == recovery.ModeExtract {
		if opts.Output == "" {
			return usageError(errOut, cmd, "--output is required")
		}
		switch format {
		case "mirror", "bundle":
			opts.Format = recovery.Format(format)
		default:
			return usageError(errOut, cmd, "--format must be mirror or bundle")
		}
		switch refs {
		case "all", "heads-tags":
			opts.Refs = recovery.RefFilter(refs)
		default:
			return usageError(errOut, cmd, "--refs must be all or heads-tags")
		}
	}
	if len(sel.selectors()) == 0 {
		return usageError(errOut, cmd, "select repositories with --project, --id, --snippet-id, --disk-path, --match or --all")
	}
	for _, s := range sel.selectors() {
		if err := s.Validate(); err != nil {
			return usageError(errOut, cmd, "%v", err)
		}
	}

	var git *gitexec.Runner
	if !opts.DryRun {
		var err error
		if git, err = gitexec.New(ctx); err != nil {
			fmt.Fprintf(errOut, "glbe %s: %v\n", cmd, err)
			return ExitError
		}
	}
	inv, code := loadInventory(ctx, cmd, pos[0], errOut)
	if inv == nil {
		return code
	}
	defer inv.Close()
	if inv.Backup.Layout != backup.LayoutManifest {
		printWarnings(errOut, warnings(inv))
		fmt.Fprintf(errOut, "glbe %s: repository layout %q is not supported\n", cmd, inv.Backup.Layout)
		return ExitUnsupported
	}
	if inv.Backup.Info.RepositoriesServerSide {
		fmt.Fprintf(errOut, "glbe %s: repositories were backed up server-side; their data is not in this archive\n", cmd)
		return ExitUnsupported
	}
	repos, err := sel.resolve(inv.Repos)
	switch {
	case errors.Is(err, inventory.ErrNoMatch):
		fmt.Fprintf(errOut, "glbe %s: %v\n", cmd, err)
		return ExitNoMatch
	case err != nil:
		return usageError(errOut, cmd, "%v", err)
	}
	if withWiki {
		repos = withWikis(inv.Repos, repos)
	}
	printWarnings(errOut, warnings(inv))

	if !*asJSON || opts.DryRun {
		var largest int64
		var total int64
		for _, r := range repos {
			total += r.BundleSize
			if r.BundleSize > largest {
				largest = r.BundleSize
			}
		}
		fmt.Fprintf(errOut, "%s %d repositories (bundles %s, largest %s), %d worker(s)\n",
			map[bool]string{true: "plan for", false: cmd + "ing"}[opts.DryRun], len(repos), humanSize(total), humanSize(largest), opts.Workers)
	}
	opts.Progress = func(r recovery.Result, done, total int) {
		if opts.DryRun {
			return
		}
		line := fmt.Sprintf("[%d/%d] %s %s: %s", done, total, r.Kind, r.Name, r.Status)
		if r.Reason != "" {
			line += " (" + r.Reason + ")"
		}
		fmt.Fprintln(errOut, line)
	}
	results, err := recovery.Run(ctx, inv, git, repos, opts)
	if err != nil {
		fmt.Fprintf(errOut, "glbe %s: %v\n", cmd, err)
		return ExitError
	}

	summary := map[string]int{}
	for _, r := range results {
		summary[string(r.Status)]++
	}
	summary["total"] = len(results)
	if *asJSON {
		if c := writeJSON(out, errOut, envelope{SchemaVersion: SchemaVersion, Backup: describeBackup(inv), Results: results, Warnings: warnings(inv), Summary: summary}); c != ExitOK {
			return c
		}
	} else {
		printResults(out, results, opts)
	}
	return exitFor(ctx, results)
}

func printResults(out io.Writer, results []recovery.Result, opts recovery.Options) {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	header := "STATUS\tKIND\tNAME\tREFS\tHEAD\tDETAIL"
	if opts.Mode == recovery.ModeExtract {
		header = "STATUS\tKIND\tNAME\tREFS\tHEAD\tOUTPUT / DETAIL"
	}
	fmt.Fprintln(tw, header)
	for _, r := range results {
		detail := r.Reason
		if detail == "" {
			detail = r.Output
		}
		for _, w := range r.Warnings {
			detail += " [warning: " + w + "]"
		}
		refs := "-"
		if r.Status == recovery.StatusRecovered || r.Status == recovery.StatusVerified {
			refs = strconv.Itoa(r.Refs)
		}
		head := strings.TrimPrefix(r.Head, "refs/heads/")
		if r.HeadState != "" && r.HeadState != "ok" {
			head += " (" + r.HeadState + ")"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Status, r.Kind, r.Name, refs, orDash(head), detail)
	}
	tw.Flush()
	counts := map[recovery.Status]int{}
	for _, r := range results {
		counts[r.Status]++
	}
	var parts []string
	for _, s := range []recovery.Status{recovery.StatusRecovered, recovery.StatusVerified, recovery.StatusPlanned, recovery.StatusSkipped, recovery.StatusUnsupported, recovery.StatusFailed, recovery.StatusCanceled} {
		if counts[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[s], s))
		}
	}
	fmt.Fprintf(out, "\n%d repositories: %s\n", len(results), strings.Join(parts, ", "))
}

// exitFor maps results to the exit code: canceled 130, any failure 5,
// otherwise any unsupported 4, else 0.
func exitFor(ctx context.Context, results []recovery.Result) int {
	failed, unsupported := false, false
	for _, r := range results {
		switch r.Status {
		case recovery.StatusCanceled:
			return ExitInterrupted
		case recovery.StatusFailed:
			failed = true
		case recovery.StatusUnsupported:
			unsupported = true
		}
	}
	switch {
	case ctx.Err() != nil:
		return ExitInterrupted
	case failed:
		return ExitFailed
	case unsupported:
		return ExitUnsupported
	}
	return ExitOK
}
