package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"encoding/json"

	"github.com/russlank/gitlab-backup-explorer/internal/archive"
	"github.com/russlank/gitlab-backup-explorer/internal/backup"
	"github.com/russlank/gitlab-backup-explorer/internal/inventory"
)

// envelope is the JSON document of every command (schema_version 1).
type envelope struct {
	SchemaVersion int         `json:"schema_version"`
	Backup        *backupJSON `json:"backup"`
	Results       any         `json:"results"`
	Warnings      []string    `json:"warnings"`
	Summary       any         `json:"summary"`
}

type backupJSON struct {
	Path          string             `json:"path"`
	Size          int64              `json:"size"`
	BackupID      string             `json:"backup_id"`
	GitLabVersion string             `json:"gitlab_version,omitempty"`
	CreatedAt     string             `json:"created_at,omitempty"`
	Installation  string             `json:"installation_type,omitempty"`
	Layout        string             `json:"layout"`
	Incremental   bool               `json:"incremental"`
	ServerSide    bool               `json:"repositories_server_side"`
	Skipped       []string           `json:"skipped"`
	Storages      []string           `json:"storages"`
	Catalog       string             `json:"catalog"`
	CatalogError  string             `json:"catalog_error,omitempty"`
	Components    []backup.Component `json:"components"`
}

type repoJSON struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	State      string   `json:"state"`
	FullPath   string   `json:"full_path,omitempty"`
	ProjectID  int64    `json:"project_id,omitempty"`
	SnippetID  int64    `json:"snippet_id,omitempty"`
	GroupID    int64    `json:"group_id,omitempty"`
	Storage    string   `json:"storage"`
	DiskPath   string   `json:"disk_path"`
	BundleSize int64    `json:"bundle_size"`
	RefCount   *int     `json:"ref_count,omitempty"`
	Head       string   `json:"head,omitempty"`
	Output     string   `json:"output_path"`
	Mapping    string   `json:"mapping,omitempty"`
	InArchive  bool     `json:"in_archive"`
	Unsupport  string   `json:"unsupported,omitempty"`
	Issues     []string `json:"issues,omitempty"`
}

// parseInterleaved parses flags that may appear before or after positional
// arguments ("glbe list backup.tar --kind wiki").
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, int, bool) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, ExitOK, false
			}
			return nil, ExitUsage, false
		}
		if fs.NArg() == 0 {
			return pos, ExitOK, true
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func usageError(errOut io.Writer, cmd, format string, a ...any) int {
	fmt.Fprintf(errOut, "glbe %s: %s\n", cmd, fmt.Sprintf(format, a...))
	return ExitUsage
}

// loadInventory opens the backup and maps errors to exit codes.
func loadInventory(ctx context.Context, cmd, path string, errOut io.Writer) (*inventory.Inventory, int) {
	if st, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(errOut, "glbe %s: %s: file not found\n", cmd, path)
		return nil, ExitError
	} else if err != nil {
		fmt.Fprintf(errOut, "glbe %s: %v\n", cmd, err)
		return nil, ExitError
	} else if st.IsDir() {
		fmt.Fprintf(errOut, "glbe %s: %s is a directory; extracted backups are not supported yet (exit %d)\n", cmd, path, ExitUnsupported)
		return nil, ExitUnsupported
	}
	inv, err := inventory.Load(ctx, path, inventory.Options{})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ExitInterrupted
		}
		fmt.Fprintf(errOut, "glbe %s: %v\n", cmd, err)
		return nil, ExitError
	}
	return inv, ExitOK
}

func describeBackup(inv *inventory.Inventory) *backupJSON {
	b := inv.Backup
	storages := map[string]bool{}
	for _, r := range inv.Repos {
		storages[r.Storage] = true
	}
	var st []string
	for s := range storages {
		st = append(st, s)
	}
	sort.Strings(st)
	skipped := b.Info.Skipped
	if skipped == nil {
		skipped = []string{}
	}
	if st == nil {
		st = []string{}
	}
	comps := b.Components
	if comps == nil {
		comps = []backup.Component{}
	}
	return &backupJSON{
		Path: inv.Archive.Path(), Size: inv.Archive.Size(), BackupID: b.BackupID,
		GitLabVersion: b.Info.GitLabVersion, CreatedAt: b.Info.CreatedAt, Installation: b.Info.InstallationType,
		Layout: string(b.Layout), Incremental: b.Incremental, ServerSide: b.Info.RepositoriesServerSide,
		Skipped: skipped, Storages: st, Catalog: string(inv.CatalogStatus), CatalogError: inv.CatalogError, Components: comps,
	}
}

func toJSON(inv *inventory.Inventory, r inventory.Repository, withRefs bool) repoJSON {
	j := repoJSON{
		Name: r.DisplayName(), Kind: string(r.Kind), State: string(r.State), FullPath: r.FullPath,
		ProjectID: r.ProjectID, SnippetID: r.SnippetID, GroupID: r.GroupID, Storage: r.Storage, DiskPath: r.DiskPath,
		BundleSize: r.BundleSize, Output: r.OutputPath(), Mapping: r.Mapping, InArchive: r.InArchive,
		Unsupport: r.Unsupported, Issues: r.Issues,
	}
	if r.Manifest != nil {
		j.Head = r.Manifest.HeadReference
	}
	if withRefs {
		if refs, _, err := inv.Refs(r); err == nil && len(r.Steps) > 0 && r.Steps[len(r.Steps)-1].Refs != nil {
			n := len(refs)
			j.RefCount = &n
		} else if err != nil {
			j.Issues = append(j.Issues, "refs: "+err.Error())
		}
	}
	return j
}

func warnings(inv *inventory.Inventory) []string {
	if inv.Warnings == nil {
		return []string{}
	}
	return inv.Warnings
}

func printWarnings(errOut io.Writer, ws []string) {
	const limit = 20
	for i, w := range ws {
		if i == limit {
			fmt.Fprintf(errOut, "warning: ... and %d more (use --json for all)\n", len(ws)-limit)
			break
		}
		fmt.Fprintln(errOut, "warning: "+w)
	}
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// ---- info ----

func runInfo(ctx context.Context, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("info", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "write JSON to stdout")
	fs.Usage = func() {
		fmt.Fprintln(errOut, "Usage: glbe info BACKUP.tar [--json]")
		fs.PrintDefaults()
	}
	pos, code, ok := parseInterleaved(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		return usageError(errOut, "info", "expected one backup archive, got %d arguments", len(pos))
	}
	inv, code := loadInventory(ctx, "info", pos[0], errOut)
	if inv == nil {
		return code
	}
	defer inv.Close()
	counts := inventory.Count(inv.Repos)
	bj := describeBackup(inv)
	if *asJSON {
		return writeJSON(out, errOut, envelope{SchemaVersion: SchemaVersion, Backup: bj, Results: []any{}, Warnings: warnings(inv), Summary: counts})
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	row := func(k, v string) { fmt.Fprintf(w, "%s:\t%s\n", k, v) }
	row("Archive", fmt.Sprintf("%s (%s)", bj.Path, humanSize(bj.Size)))
	row("Backup ID", orDash(bj.BackupID))
	row("GitLab version", orDash(bj.GitLabVersion))
	row("Created at", orDash(bj.CreatedAt))
	row("Installation", orDash(bj.Installation))
	kind := "full"
	if bj.Incremental {
		kind = "incremental (not supported for recovery)"
	}
	row("Backup kind", kind)
	row("Repository layout", bj.Layout)
	row("Repositories server-side", fmt.Sprint(bj.ServerSide))
	row("Skipped components", orDash(strings.Join(bj.Skipped, ", ")))
	row("Storages", orDash(strings.Join(bj.Storages, ", ")))
	cat := bj.Catalog
	if bj.CatalogError != "" {
		cat += ": " + bj.CatalogError
	}
	row("Name mapping", cat)
	w.Flush()

	fmt.Fprintf(out, "\nRepositories: %d (%d with names), bundles %s\n", counts.Total, counts.Mapped, humanSize(counts.Bytes))
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', tabwriter.AlignRight)
	var states []backup.State
	for _, s := range backup.States {
		if counts.ByState[s] > 0 {
			states = append(states, s)
		}
	}
	fmt.Fprint(tw, "KIND\t")
	for _, s := range states {
		fmt.Fprintf(tw, "%s\t", s)
	}
	fmt.Fprint(tw, "total\t\n")
	for _, k := range backup.Kinds {
		if counts.ByKind[k] == 0 {
			continue
		}
		fmt.Fprintf(tw, "%s\t", k)
		for _, s := range states {
			fmt.Fprintf(tw, "%d\t", counts.Matrix[k][s])
		}
		fmt.Fprintf(tw, "%d\t\n", counts.ByKind[k])
	}
	tw.Flush()

	if len(bj.Components) > 0 {
		fmt.Fprintln(out, "\nOther components (not recovered by glbe):")
		cw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		for _, c := range bj.Components {
			fmt.Fprintf(cw, "  %s\t%s\t%s\n", c.Name, c.Path, humanSize(c.Size))
		}
		cw.Flush()
	}
	printWarnings(errOut, warnings(inv))
	return ExitOK
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// ---- list ----

func selectorFlags(fs *flag.FlagSet, s *inventory.Selector) {
	fs.StringVar(&s.Project, "project", "", "exact project full path (group/sub/name)")
	fs.Int64Var(&s.ID, "id", 0, "project ID")
	fs.Int64Var(&s.SnippetID, "snippet-id", 0, "snippet ID")
	fs.StringVar(&s.DiskPath, "disk-path", "", "exact disk path, for example @hashed/ab/cd/<hash>.wiki")
	fs.StringVar(&s.Storage, "storage", "", "storage name qualifying --disk-path")
	fs.StringVar(&s.Kind, "kind", "", "project, wiki, design, snippet, group_wiki, pool, unknown or all (default: project for show, all for list)")
}

type stringList []string

func (l *stringList) String() string { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error {
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			*l = append(*l, s)
		}
	}
	return nil
}

func runList(ctx context.Context, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var sel inventory.Selector
	selectorFlags(fs, &sel)
	fs.StringVar(&sel.Match, "match", "", "glob on full path: * and ? do not cross '/', ** does")
	var states stringList
	fs.Var(&states, "state", "only these states (ok, empty, non-existent, missing-data, invalid, orphan); repeatable or comma-separated")
	asJSON := fs.Bool("json", false, "write JSON to stdout")
	fs.Usage = func() {
		fmt.Fprintln(errOut, "Usage: glbe list BACKUP.tar [filters] [--json]")
		fs.PrintDefaults()
	}
	pos, code, ok := parseInterleaved(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		return usageError(errOut, "list", "expected one backup archive, got %d arguments", len(pos))
	}
	sel.States = states
	if err := sel.Validate(); err != nil {
		return usageError(errOut, "list", "%v", err)
	}
	inv, code := loadInventory(ctx, "list", pos[0], errOut)
	if inv == nil {
		return code
	}
	defer inv.Close()
	if inv.Backup.Layout != backup.LayoutManifest {
		printWarnings(errOut, warnings(inv))
		fmt.Fprintf(errOut, "glbe list: repository layout %q is not supported\n", inv.Backup.Layout)
		return ExitUnsupported
	}
	rs, err := inventory.Select(inv.Repos, sel, "all")
	if err != nil {
		return usageError(errOut, "list", "%v", err)
	}
	items := make([]repoJSON, 0, len(rs))
	for _, r := range rs {
		if err := ctx.Err(); err != nil {
			return ExitInterrupted
		}
		items = append(items, toJSON(inv, r, true))
	}
	if *asJSON {
		return writeJSON(out, errOut, envelope{SchemaVersion: SchemaVersion, Backup: describeBackup(inv), Results: items, Warnings: warnings(inv), Summary: inventory.Count(rs)})
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tKIND\tSTATE\tID\tSTORAGE\tDISK PATH\tBUNDLE\tREFS\tHEAD")
	for _, j := range items {
		id := "-"
		switch {
		case j.ProjectID != 0:
			id = fmt.Sprint(j.ProjectID)
		case j.SnippetID != 0:
			id = fmt.Sprint(j.SnippetID)
		case j.GroupID != 0:
			id = fmt.Sprint(j.GroupID)
		}
		refs := "-"
		if j.RefCount != nil {
			refs = fmt.Sprint(*j.RefCount)
		}
		size := "-"
		if j.BundleSize > 0 {
			size = humanSize(j.BundleSize)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", j.Name, j.Kind, j.State, id, j.Storage, j.DiskPath, size, refs, orDash(strings.TrimPrefix(j.Head, "refs/heads/")))
	}
	tw.Flush()
	fmt.Fprintf(errOut, "%d repositories\n", len(items))
	printWarnings(errOut, warnings(inv))
	return ExitOK
}

// ---- show ----

type showJSON struct {
	repoJSON
	ManifestPath string           `json:"manifest_path,omitempty"`
	Manifest     *backup.Manifest `json:"manifest,omitempty"`
	Artifacts    []artifactJSON   `json:"artifacts"`
	RefsByNS     map[string]int   `json:"refs_by_namespace,omitempty"`
	HeadOID      string           `json:"head_oid,omitempty"`
	Extract      string           `json:"extract"`
}

type artifactJSON struct {
	Step    int    `json:"step"`
	Role    string `json:"role"`
	Path    string `json:"path"`
	Present bool   `json:"present"`
	Size    int64  `json:"size"`
}

func runShow(ctx context.Context, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var sel inventory.Selector
	selectorFlags(fs, &sel)
	asJSON := fs.Bool("json", false, "write JSON to stdout")
	fs.Usage = func() {
		fmt.Fprintln(errOut, "Usage: glbe show BACKUP.tar (--project PATH | --id N | --snippet-id N | --disk-path PATH) [--json]")
		fs.PrintDefaults()
	}
	pos, code, ok := parseInterleaved(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		return usageError(errOut, "show", "expected one backup archive, got %d arguments", len(pos))
	}
	if sel.Primaries() != 1 {
		return usageError(errOut, "show", "select one repository with --project, --id, --snippet-id or --disk-path")
	}
	if err := sel.Validate(); err != nil {
		return usageError(errOut, "show", "%v", err)
	}
	inv, code := loadInventory(ctx, "show", pos[0], errOut)
	if inv == nil {
		return code
	}
	defer inv.Close()
	r, candidates, err := inventory.SelectOne(inv.Repos, sel, string(backup.KindProject))
	switch {
	case errors.Is(err, inventory.ErrNoMatch):
		fmt.Fprintln(errOut, "glbe show: no repository matches the selection")
		return ExitNoMatch
	case errors.Is(err, inventory.ErrAmbiguous):
		fmt.Fprintln(errOut, "glbe show: the selection matches more than one repository:")
		for _, c := range candidates {
			fmt.Fprintf(errOut, "  %s\t%s\t%s:%s\n", c.DisplayName(), c.Kind, c.Storage, c.DiskPath)
		}
		return ExitNoMatch
	case err != nil:
		return usageError(errOut, "show", "%v", err)
	}

	s := showJSON{repoJSON: toJSON(inv, r, false), ManifestPath: r.ManifestPath, Manifest: r.Manifest, Artifacts: []artifactJSON{}}
	for i, st := range r.Steps {
		for _, a := range []struct {
			role string
			path string
			size int64
			ok   bool
		}{
			{"bundle", st.Step.BundlePath, sizeOf(st.Bundle), st.Bundle != nil},
			{"refs", st.Step.RefPath, sizeOf(st.Refs), st.Refs != nil},
			{"custom hooks", st.Step.CustomHooksPath, sizeOf(st.Hooks), st.Hooks != nil},
		} {
			if a.path != "" {
				s.Artifacts = append(s.Artifacts, artifactJSON{Step: i + 1, Role: a.role, Path: "repositories/" + a.path, Present: a.ok, Size: a.size})
			}
		}
	}
	refs, head, rerr := inv.Refs(r)
	if rerr != nil {
		s.Issues = append(s.Issues, "refs: "+rerr.Error())
	} else if len(r.Steps) > 0 && r.Steps[len(r.Steps)-1].Refs != nil {
		n := len(refs)
		s.RefCount = &n
		s.HeadOID = head
		s.RefsByNS = map[string]int{}
		for _, ref := range refs {
			s.RefsByNS[backup.RefNamespace(ref.Name)]++
		}
	}
	s.Extract = extractPlan(r)

	if *asJSON {
		return writeJSON(out, errOut, envelope{SchemaVersion: SchemaVersion, Backup: describeBackup(inv), Results: []showJSON{s}, Warnings: warnings(inv), Summary: map[string]int{"matched": 1}})
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	row := func(k, v string) { fmt.Fprintf(w, "%s:\t%s\n", k, v) }
	row("Name", s.Name)
	row("Kind", s.Kind)
	row("State", s.State)
	if s.ProjectID != 0 {
		row("Project ID", fmt.Sprint(s.ProjectID))
	}
	if s.SnippetID != 0 {
		row("Snippet ID", fmt.Sprint(s.SnippetID))
	}
	if s.GroupID != 0 {
		row("Group ID", fmt.Sprint(s.GroupID))
	}
	row("Storage", s.Storage)
	row("Disk path", s.DiskPath)
	row("Name mapping", orDash(s.Mapping))
	if r.Manifest != nil {
		row("Manifest", s.ManifestPath)
		row("Object format", orDash(r.Manifest.ObjectFormat))
		row("HEAD", orDash(r.Manifest.HeadReference))
		row("Steps", fmt.Sprint(len(r.Manifest.Steps)))
	}
	if s.HeadOID != "" {
		row("HEAD commit", s.HeadOID)
	}
	if s.RefCount != nil {
		var ns []string
		for k := range s.RefsByNS {
			ns = append(ns, k)
		}
		sort.Strings(ns)
		var parts []string
		for _, k := range ns {
			parts = append(parts, fmt.Sprintf("%s %d", k, s.RefsByNS[k]))
		}
		row("Refs", fmt.Sprintf("%d (%s)", *s.RefCount, strings.Join(parts, ", ")))
	}
	row("Extract", s.Extract)
	w.Flush()
	if len(s.Artifacts) > 0 {
		fmt.Fprintln(out, "\nArtifacts:")
		aw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		for _, a := range s.Artifacts {
			state := "missing"
			if a.Role == "custom hooks" {
				state = "absent (normal)"
			}
			if a.Present {
				state = humanSize(a.Size)
			}
			fmt.Fprintf(aw, "  %d\t%s\t%s\t%s\n", a.Step, a.Role, a.Path, state)
		}
		aw.Flush()
	}
	for _, is := range s.Issues {
		fmt.Fprintln(out, "issue: "+is)
	}
	return ExitOK
}

func sizeOf(m *archive.Member) int64 {
	if m == nil {
		return 0
	}
	return m.Size
}

// extractPlan says in one line what extraction would do with r.
func extractPlan(r inventory.Repository) string {
	switch {
	case r.State == backup.StateNonExistent:
		return "nothing (repository was never created)"
	case r.State == backup.StateMissingData || r.State == backup.StateInvalid:
		return "not possible (" + string(r.State) + ")"
	case r.Unsupported != "":
		return "not supported: " + r.Unsupported
	case r.State == backup.StateEmpty:
		return "skipped by default (empty); --include-empty creates " + r.OutputPath()
	}
	return r.OutputPath()
}

func writeJSON(out, errOut io.Writer, v any) int {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(errOut, "glbe: write JSON: %v\n", err)
		return ExitError
	}
	return ExitOK
}
