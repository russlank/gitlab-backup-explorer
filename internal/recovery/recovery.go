// Package recovery rebuilds repositories from a backup with native Git,
// verifies them and publishes them without overwriting anything.
//
// Per repository: plan (state, support, destination), stage a fresh bare
// repository (in the output directory for extract, in a temporary directory
// for verify), import the bundle with "git bundle verify" and
// "git bundle unbundle", write the backed-up refs in one "git update-ref
// --stdin" transaction, set HEAD from the manifest, verify (refs equal the
// expected set, "git fsck --full --strict"), optionally re-bundle and verify
// the bundle in another fresh repository, then publish by rename. Staging is
// removed on success, failure and cancellation.
package recovery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/russlank/gitlab-backup-explorer/internal/backup"
	"github.com/russlank/gitlab-backup-explorer/internal/gitexec"
	"github.com/russlank/gitlab-backup-explorer/internal/inventory"
)

// Mode selects extract (publish) or verify (rebuild and discard).
type Mode string

const (
	ModeExtract Mode = "extract"
	ModeVerify  Mode = "verify"
)

// Format is the output format of extract.
type Format string

const (
	FormatMirror Format = "mirror"
	FormatBundle Format = "bundle"
)

// RefFilter selects which backed-up refs are written.
type RefFilter string

const (
	RefsAll       RefFilter = "all"
	RefsHeadsTags RefFilter = "heads-tags"
)

// Status is the outcome for one repository.
type Status string

const (
	StatusRecovered   Status = "recovered"   // extract: published
	StatusVerified    Status = "verified"    // verify: rebuilt and checked
	StatusPlanned     Status = "planned"     // dry run
	StatusSkipped     Status = "skipped"     // nothing to do by design (never created, empty)
	StatusUnsupported Status = "unsupported" // detected but not supported (incremental, sha256)
	StatusFailed      Status = "failed"
	StatusCanceled    Status = "canceled"
)

// Options configure Run.
type Options struct {
	Mode         Mode
	Format       Format
	Refs         RefFilter
	IncludeEmpty bool // extract: create empty repositories (verify always checks them)
	DryRun       bool
	Workers      int
	Output       string // extract: destination root
	// Progress, when set, is called after each repository (serialized).
	Progress func(r Result, done, total int)
}

// Result is the outcome for one repository.
type Result struct {
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	State       string   `json:"state"`
	Storage     string   `json:"storage"`
	DiskPath    string   `json:"disk_path"`
	Status      Status   `json:"status"`
	Reason      string   `json:"reason,omitempty"`
	Output      string   `json:"output,omitempty"` // relative to the output root
	Refs        int      `json:"refs"`
	Head        string   `json:"head,omitempty"`
	HeadState   string   `json:"head_state,omitempty"` // ok, dangling (target ref absent), unborn (no refs)
	BundleBytes int64    `json:"bundle_bytes"`
	DurationMS  int64    `json:"duration_ms"`
	Warnings    []string `json:"warnings,omitempty"`
}

// OK reports whether the result counts as success.
func (r Result) OK() bool {
	switch r.Status {
	case StatusRecovered, StatusVerified, StatusPlanned, StatusSkipped:
		return true
	}
	return false
}

type job struct {
	index int
	repo  inventory.Repository
	rel   string // output path for extract
}

// Run processes repos and returns one result per repository, in input order.
// It returns an error only when the run cannot start (output directory).
func Run(ctx context.Context, inv *inventory.Inventory, git *gitexec.Runner, repos []inventory.Repository, opts Options) ([]Result, error) {
	if opts.Format == "" {
		opts.Format = FormatMirror
	}
	if opts.Refs == "" {
		opts.Refs = RefsAll
	}
	if opts.Workers < 1 {
		opts.Workers = 1
	}
	results := make([]Result, len(repos))
	var jobs []job
	var targets []target
	for i, r := range repos {
		res := Result{Name: r.DisplayName(), Kind: string(r.Kind), State: string(r.State), Storage: r.Storage, DiskPath: r.DiskPath, BundleBytes: r.BundleSize}
		if r.Manifest != nil {
			res.Head = r.Manifest.HeadReference
		}
		status, reason := plan(r, opts)
		res.Status, res.Reason = status, reason
		if status == "" { // to be processed
			rel, note := outputRel(r, opts.Format)
			if note != "" {
				res.Warnings = append(res.Warnings, note)
			}
			if opts.Mode == ModeExtract {
				res.Output = rel
				targets = append(targets, target{index: i, rel: rel})
			}
			jobs = append(jobs, job{index: i, repo: r, rel: rel})
		}
		results[i] = res
	}

	outAbs := ""
	if opts.Mode == ModeExtract {
		var err error
		if outAbs, err = prepareOutput(opts.Output, opts.DryRun); err != nil {
			return nil, err
		}
		problems := assignTargets(targets)
		kept := jobs[:0]
		for _, j := range jobs {
			if p, bad := problems[j.index]; bad {
				results[j.index].Status, results[j.index].Reason = StatusFailed, p
				continue
			}
			if _, err := os.Lstat(filepath.Join(outAbs, filepath.FromSlash(j.rel))); err == nil {
				results[j.index].Status, results[j.index].Reason = StatusFailed, "destination already exists"
				continue
			} else if !errors.Is(err, os.ErrNotExist) {
				results[j.index].Status, results[j.index].Reason = StatusFailed, "cannot check destination: "+err.Error()
				continue
			}
			kept = append(kept, j)
		}
		jobs = kept
	}

	var mu sync.Mutex
	done := 0
	total := len(repos)
	report := func(i int) {
		if opts.Progress == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		done++
		opts.Progress(results[i], done, total)
	}
	for i := range results {
		if results[i].Status != "" {
			report(i)
		}
	}

	if opts.DryRun {
		for _, j := range jobs {
			results[j.index].Status = StatusPlanned
			report(j.index)
		}
		return results, nil
	}

	work := make(chan job)
	var wg sync.WaitGroup
	for w := 0; w < opts.Workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range work {
				res := &results[j.index]
				if ctx.Err() != nil {
					res.Status, res.Reason = StatusCanceled, "interrupted"
				} else {
					start := time.Now()
					wk := worker{inv: inv, git: git, opts: opts, outAbs: outAbs}
					refs, headState, warnings, err := wk.process(ctx, j)
					res.DurationMS = time.Since(start).Milliseconds()
					res.Refs, res.HeadState = refs, headState
					res.Warnings = append(res.Warnings, warnings...)
					switch {
					case ctx.Err() != nil:
						res.Status, res.Reason = StatusCanceled, "interrupted"
					case err != nil:
						res.Status, res.Reason = StatusFailed, err.Error()
					case opts.Mode == ModeExtract:
						res.Status = StatusRecovered
					default:
						res.Status = StatusVerified
					}
				}
				report(j.index)
			}
		}()
	}
	for _, j := range jobs {
		work <- j
	}
	close(work)
	wg.Wait()
	return results, nil
}

// plan returns a final status for repositories that are not processed, or "".
func plan(r inventory.Repository, opts Options) (Status, string) {
	switch {
	case !r.InArchive:
		return StatusFailed, "in the database, but not in this backup"
	case r.State == backup.StateNonExistent:
		return StatusSkipped, "never created"
	case r.State == backup.StateInvalid || r.State == backup.StateMissingData:
		return StatusFailed, string(r.State) + ": " + strings.Join(r.Issues, "; ")
	case r.Unsupported != "":
		return StatusUnsupported, r.Unsupported
	case r.Manifest == nil:
		return StatusFailed, "no manifest"
	}
	if r.Manifest.Empty {
		switch {
		case opts.Mode == ModeVerify:
			return "", ""
		case opts.Format == FormatBundle:
			return StatusSkipped, "empty repository (a bundle cannot be empty)"
		case !opts.IncludeEmpty:
			return StatusSkipped, "empty repository (use --include-empty to create it)"
		}
	}
	return "", ""
}

// outputRel returns the relative output path, falling back to the
// storage/disk-path location when the name-based path is unsafe.
func outputRel(r inventory.Repository, f Format) (string, string) {
	rel, note := r.OutputPath(), ""
	if err := CheckRelPath(rel); err != nil {
		fallback := r
		fallback.FullPath = ""
		fallback.SnippetID = 0
		note = fmt.Sprintf("name-based output path is unsafe (%v); using the disk path location", err)
		rel = fallback.OutputPath()
	}
	if f == FormatBundle {
		rel = strings.TrimSuffix(rel, ".git") + ".bundle"
	}
	return rel, note
}

func prepareOutput(dir string, dryRun bool) (string, error) {
	if dir == "" {
		return "", errors.New("--output is required")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(abs)
	switch {
	case err == nil && !st.IsDir():
		return "", fmt.Errorf("%s exists and is not a directory", dir)
	case errors.Is(err, os.ErrNotExist) && !dryRun:
		if err := os.MkdirAll(abs, 0o700); err != nil {
			return "", err
		}
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return "", err
	}
	return abs, nil
}

// worker processes one repository.
type worker struct {
	inv    *inventory.Inventory
	git    *gitexec.Runner
	opts   Options
	outAbs string
}

func (w worker) process(ctx context.Context, j job) (refCount int, headState string, warnings []string, err error) {
	r := j.repo
	var stageRoot string
	if w.opts.Mode == ModeExtract {
		stageRoot, err = os.MkdirTemp(w.outAbs, ".glbe-staging-")
	} else {
		stageRoot, err = os.MkdirTemp("", "glbe-verify-")
	}
	if err != nil {
		return 0, "", nil, fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(stageRoot)
	repoDir := filepath.Join(stageRoot, "repo.git")
	if _, err := w.git.Run(ctx, "", nil, "init", "--bare", "--quiet", "--template=", "--object-format=sha1", repoDir); err != nil {
		return 0, "", nil, err
	}

	refs, headOID, err := w.inv.Refs(r)
	if err != nil {
		return 0, "", nil, fmt.Errorf("refs file: %w", err)
	}
	expected := filterRefs(refs, w.opts.Refs)
	for _, ref := range expected {
		if err := CheckRefName(ref.Name); err != nil {
			return 0, "", nil, fmt.Errorf("refs file: %w", err)
		}
	}

	if !r.Manifest.Empty {
		if err := w.importBundle(ctx, r, stageRoot, repoDir); err != nil {
			return 0, "", nil, err
		}
	}
	if len(expected) > 0 {
		var sb strings.Builder
		for _, ref := range expected {
			fmt.Fprintf(&sb, "create %s %s\n", ref.Name, ref.OID)
		}
		if _, err := w.git.Run(ctx, repoDir, strings.NewReader(sb.String()), "update-ref", "--stdin"); err != nil {
			return 0, "", nil, fmt.Errorf("write refs: %w", err)
		}
	}

	headState, warnings, err = w.setHead(ctx, r, repoDir, expected, headOID)
	if err != nil {
		return 0, "", warnings, err
	}
	if err := w.verifyRepo(ctx, repoDir, expected); err != nil {
		return 0, headState, warnings, err
	}

	source := repoDir
	if w.opts.Format == FormatBundle && w.opts.Mode == ModeExtract {
		source = filepath.Join(stageRoot, "out.bundle")
		if err := w.makeBundle(ctx, stageRoot, repoDir, source, expected); err != nil {
			return 0, headState, warnings, err
		}
	}
	if w.opts.Mode == ModeExtract {
		if err := publish(source, filepath.Join(w.outAbs, filepath.FromSlash(j.rel))); err != nil {
			return 0, headState, warnings, err
		}
	}
	return len(expected), headState, warnings, nil
}

func (w worker) importBundle(ctx context.Context, r inventory.Repository, stageRoot, repoDir string) error {
	step := r.Steps[len(r.Steps)-1]
	if step.Bundle == nil {
		return errors.New("bundle missing from the archive")
	}
	src, _, err := w.inv.Archive.Open(step.Bundle.Name)
	if err != nil {
		return err
	}
	bundlePath := filepath.Join(stageRoot, "in.bundle")
	f, err := os.OpenFile(bundlePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, contextReader{ctx, src})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("copy bundle: %w", err)
	}
	defer os.Remove(bundlePath)
	if _, err := w.git.Run(ctx, repoDir, nil, "bundle", "verify", bundlePath); err != nil {
		return fmt.Errorf("bundle verify: %w", err)
	}
	if _, err := w.git.Run(ctx, repoDir, nil, "bundle", "unbundle", bundlePath); err != nil {
		return fmt.Errorf("bundle unbundle: %w", err)
	}
	return nil
}

func (w worker) setHead(ctx context.Context, r inventory.Repository, repoDir string, expected []backup.Ref, headOID string) (string, []string, error) {
	head := r.Manifest.HeadReference
	if head == "" {
		return "", []string{"manifest records no HEAD; the repository keeps Git's default HEAD"}, nil
	}
	if !strings.HasPrefix(head, "refs/heads/") {
		return "", nil, fmt.Errorf("manifest HEAD %q is not a branch", head)
	}
	if err := CheckRefName(head); err != nil {
		return "", nil, fmt.Errorf("manifest HEAD: %w", err)
	}
	if _, err := w.git.Run(ctx, repoDir, nil, "symbolic-ref", "HEAD", head); err != nil {
		return "", nil, fmt.Errorf("set HEAD: %w", err)
	}
	var state string
	var warnings []string
	switch {
	case len(expected) == 0:
		state = "unborn"
	case containsRef(expected, head):
		state = "ok"
		if headOID != "" {
			out, err := w.git.Run(ctx, repoDir, nil, "rev-parse", "--verify", "--quiet", "HEAD")
			if err != nil {
				return state, nil, fmt.Errorf("resolve HEAD: %w", err)
			}
			if got := strings.TrimSpace(string(out)); got != headOID {
				warnings = append(warnings, fmt.Sprintf("HEAD resolves to %s but the refs file recorded %s", got, headOID))
			}
		}
	default:
		state = "dangling"
		warnings = append(warnings, fmt.Sprintf("HEAD points to %s, which is not among the written refs", head))
	}
	return state, warnings, nil
}

func (w worker) verifyRepo(ctx context.Context, repoDir string, expected []backup.Ref) error {
	out, err := w.git.Run(ctx, repoDir, nil, "for-each-ref", "--format=%(objectname) %(refname)")
	if err != nil {
		return fmt.Errorf("list refs: %w", err)
	}
	if err := compareRefs(string(out), expected); err != nil {
		return err
	}
	if _, err := w.git.Run(ctx, repoDir, nil, "fsck", "--full", "--strict", "--no-dangling", "--no-progress"); err != nil {
		return fmt.Errorf("integrity check: %w", err)
	}
	return nil
}

func (w worker) makeBundle(ctx context.Context, stageRoot, repoDir, bundlePath string, expected []backup.Ref) error {
	if len(expected) == 0 {
		return errors.New("no refs to bundle")
	}
	if _, err := w.git.Run(ctx, repoDir, nil, "bundle", "create", "--quiet", bundlePath, "--all"); err != nil {
		return fmt.Errorf("bundle create: %w", err)
	}
	fresh := filepath.Join(stageRoot, "check.git")
	if _, err := w.git.Run(ctx, "", nil, "init", "--bare", "--quiet", "--template=", "--object-format=sha1", fresh); err != nil {
		return err
	}
	if _, err := w.git.Run(ctx, fresh, nil, "bundle", "verify", bundlePath); err != nil {
		return fmt.Errorf("new bundle does not verify in an empty repository: %w", err)
	}
	out, err := w.git.Run(ctx, fresh, nil, "bundle", "list-heads", bundlePath)
	if err != nil {
		return fmt.Errorf("bundle list-heads: %w", err)
	}
	var lines []string
	for _, l := range strings.Split(string(out), "\n") {
		if l != "" && !strings.HasSuffix(l, " HEAD") {
			lines = append(lines, l)
		}
	}
	if err := compareRefs(strings.Join(lines, "\n"), expected); err != nil {
		return fmt.Errorf("new bundle: %w", err)
	}
	return nil
}

// publish moves the staged repository or bundle into place, never over an
// existing path.
func publish(src, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	if _, err := os.Lstat(dest); err == nil {
		return errors.New("destination already exists")
	}
	if err := os.Rename(src, dest); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	return nil
}

func filterRefs(refs []backup.Ref, f RefFilter) []backup.Ref {
	var out []backup.Ref
	for _, r := range refs {
		if f == RefsHeadsTags && !strings.HasPrefix(r.Name, "refs/heads/") && !strings.HasPrefix(r.Name, "refs/tags/") {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func containsRef(refs []backup.Ref, name string) bool {
	for _, r := range refs {
		if r.Name == name {
			return true
		}
	}
	return false
}

// compareRefs checks "<oid> <name>" lines against the expected refs.
func compareRefs(listing string, expected []backup.Ref) error {
	want := map[string]string{}
	for _, r := range expected {
		want[r.Name] = r.OID
	}
	seen := 0
	for _, line := range strings.Split(strings.TrimSpace(listing), "\n") {
		if line == "" {
			continue
		}
		oid, name, _ := strings.Cut(line, " ")
		w, ok := want[name]
		switch {
		case !ok:
			return fmt.Errorf("unexpected ref %s after recovery", name)
		case w != oid:
			return fmt.Errorf("ref %s is %s, expected %s", name, oid, w)
		}
		seen++
	}
	if seen != len(want) {
		return fmt.Errorf("%d of %d refs present after recovery", seen, len(want))
	}
	return nil
}

// CheckRefName validates a full ref name with Git's check-ref-format rules
// (stricter where convenient: no spaces).
func CheckRefName(name string) error {
	bad := func(why string) error { return fmt.Errorf("invalid ref name %q: %s", name, why) }
	if !strings.HasPrefix(name, "refs/") {
		return bad("not under refs/")
	}
	if strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") {
		return bad("ends with '/' or '.'")
	}
	if strings.Contains(name, "..") || strings.Contains(name, "@{") || strings.Contains(name, "//") {
		return bad("contains '..', '@{' or '//'")
	}
	for _, c := range name {
		if c < 0x20 || c == 0x7f || strings.ContainsRune(" ~^:?*[\\", c) {
			return bad("forbidden character")
		}
	}
	for _, comp := range strings.Split(name, "/") {
		if strings.HasPrefix(comp, ".") || strings.HasSuffix(comp, ".lock") {
			return bad("component starts with '.' or ends with '.lock'")
		}
	}
	return nil
}

// contextReader stops a long copy when the context is canceled.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
