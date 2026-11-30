package recovery

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/russlank/gitlab-backup-explorer/internal/gitexec"
	"github.com/russlank/gitlab-backup-explorer/internal/inventory"
	"github.com/russlank/gitlab-backup-explorer/internal/testfixture"
)

type env struct {
	inv   *inventory.Inventory
	git   *gitexec.Runner
	built testfixture.Built
}

func setup(t *testing.T, spec testfixture.Spec) env {
	t.Helper()
	testfixture.RequireGit(t)
	built := testfixture.Build(t, spec)
	inv, err := inventory.Load(context.Background(), built.Path, inventory.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inv.Close() })
	g, err := gitexec.New(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return env{inv: inv, git: g, built: built}
}

func (e env) pick(t *testing.T, sel inventory.Selector, kind string) []inventory.Repository {
	t.Helper()
	rs, err := inventory.Select(e.inv.Repos, sel, kind)
	if err != nil || len(rs) == 0 {
		t.Fatalf("select %+v: %d, %v", sel, len(rs), err)
	}
	return rs
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"--git-dir=" + dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func refsOf(t *testing.T, dir string) []string {
	t.Helper()
	out := gitOut(t, dir, "for-each-ref", "--format=%(objectname) %(refname)")
	lines := strings.Split(out, "\n")
	sort.Strings(lines)
	return lines
}

func expectedRefs(built testfixture.Built, disk string, filter func(string) bool) []string {
	var want []string
	for _, l := range built.Refs[disk] {
		if strings.HasSuffix(l, " HEAD") {
			continue
		}
		if filter == nil || filter(strings.SplitN(l, " ", 2)[1]) {
			want = append(want, l)
		}
	}
	sort.Strings(want)
	return want
}

func noStaging(t *testing.T, out string) {
	t.Helper()
	entries, _ := os.ReadDir(out)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".glbe-staging-") {
			t.Errorf("staging directory left behind: %s", e.Name())
		}
	}
}

// T01, T02, T03: mirrors equal the backed-up refs; HEAD is symbolic;
// empty repositories are skipped unless requested; never-created ones are skipped.
func TestExtractMirror(t *testing.T) {
	e := setup(t, testfixture.StandardSpec())
	out := filepath.Join(t.TempDir(), "out")
	repos := e.pick(t, inventory.Selector{Project: "group/alpha", Kind: "all"}, "project") // project ok, wiki empty, design non-existent
	results, err := Run(context.Background(), e.inv, e.git, repos, Options{Mode: ModeExtract, Output: out})
	if err != nil {
		t.Fatal(err)
	}
	status := map[string]Result{}
	for _, r := range results {
		status[r.Kind] = r
	}
	if r := status["project"]; r.Status != StatusRecovered || r.Refs != 5 || r.HeadState != "ok" || r.Output != "group/alpha.git" {
		t.Fatalf("project: %+v", r)
	}
	if r := status["wiki"]; r.Status != StatusSkipped || !strings.Contains(r.Reason, "--include-empty") {
		t.Errorf("wiki: %+v", r)
	}
	if r := status["design"]; r.Status != StatusSkipped || r.Reason != "never created" {
		t.Errorf("design: %+v", r)
	}
	repo := filepath.Join(out, "group", "alpha.git")
	if got, want := refsOf(t, repo), expectedRefs(e.built, testfixture.HashedPath(1), nil); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("refs:\n got %v\nwant %v", got, want)
	}
	if head := gitOut(t, repo, "symbolic-ref", "HEAD"); head != "refs/heads/main" {
		t.Errorf("HEAD = %s", head)
	}
	gitOut(t, repo, "fsck", "--full", "--strict")
	if _, err := os.Stat(filepath.Join(repo, "hooks")); err == nil {
		t.Error("recovered repository has a hooks directory (templates were used)")
	}
	// A clone of the mirror works and has the content.
	clone := filepath.Join(t.TempDir(), "clone")
	if o, err := exec.Command("git", "clone", "-q", repo, clone).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v %s", err, o)
	}
	if b, _ := os.ReadFile(filepath.Join(clone, "file.txt")); !strings.Contains(string(b), "commit 3") {
		t.Errorf("clone content = %q", b)
	}
	noStaging(t, out)

	// --include-empty creates the empty wiki with an unborn HEAD.
	wiki := e.pick(t, inventory.Selector{Project: "group/alpha", Kind: "wiki"}, "project")
	results, _ = Run(context.Background(), e.inv, e.git, wiki, Options{Mode: ModeExtract, Output: out, IncludeEmpty: true})
	if r := results[0]; r.Status != StatusRecovered || r.HeadState != "unborn" || r.Output != "group/alpha.wiki.git" {
		t.Fatalf("empty wiki: %+v", r)
	}
	if head := gitOut(t, filepath.Join(out, "group", "alpha.wiki.git"), "symbolic-ref", "HEAD"); head != "refs/heads/main" {
		t.Errorf("empty wiki HEAD = %s", head)
	}
}

// T08: heads-tags drops GitLab-internal refs.
func TestRefsHeadsTags(t *testing.T) {
	e := setup(t, testfixture.StandardSpec())
	out := t.TempDir()
	results, _ := Run(context.Background(), e.inv, e.git, e.pick(t, inventory.Selector{ID: 1}, "project"), Options{Mode: ModeExtract, Output: out, Refs: RefsHeadsTags})
	if results[0].Status != StatusRecovered || results[0].Refs != 3 {
		t.Fatalf("result: %+v", results[0])
	}
	want := expectedRefs(e.built, testfixture.HashedPath(1), func(n string) bool {
		return strings.HasPrefix(n, "refs/heads/") || strings.HasPrefix(n, "refs/tags/")
	})
	if got := refsOf(t, filepath.Join(out, "group", "alpha.git")); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("refs:\n got %v\nwant %v", got, want)
	}
}

// T15: the bundle format verifies and clones in a fresh repository.
func TestExtractBundle(t *testing.T) {
	e := setup(t, testfixture.StandardSpec())
	out := t.TempDir()
	repos := e.pick(t, inventory.Selector{Match: "**", Kind: "all"}, "project")
	results, _ := Run(context.Background(), e.inv, e.git, repos, Options{Mode: ModeExtract, Output: out, Format: FormatBundle, Workers: 3})
	recovered := 0
	for _, r := range results {
		switch {
		case r.Status == StatusRecovered:
			recovered++
			if !strings.HasSuffix(r.Output, ".bundle") {
				t.Errorf("output %s", r.Output)
			}
		case r.Status == StatusSkipped && strings.Contains(r.Reason, "bundle cannot be empty"), r.Reason == "never created",
			r.Status == StatusFailed && r.State == "missing-data":
		default:
			t.Errorf("unexpected result %+v", r)
		}
	}
	if recovered != 4 { // alpha, beta, beta wiki, beta design
		t.Errorf("recovered %d", recovered)
	}
	b := filepath.Join(out, "group", "alpha.bundle")
	clone := filepath.Join(t.TempDir(), "c")
	if o, err := exec.Command("git", "clone", "-q", "--mirror", b, clone).CombinedOutput(); err != nil {
		t.Fatalf("clone bundle: %v %s", err, o)
	}
	if got, want := refsOf(t, clone), expectedRefs(e.built, testfixture.HashedPath(1), nil); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("bundle refs:\n got %v\nwant %v", got, want)
	}
}

// T09: a corrupt or missing bundle fails that repository only; nothing is published.
func TestFailuresAreIsolated(t *testing.T) {
	spec := testfixture.Spec{
		Projects: []testfixture.Project{{ID: 1, Path: "g/good"}, {ID: 2, Path: "g/corrupt"}, {ID: 3, Path: "g/nobundle"}},
		Repos: []testfixture.Repo{
			{DiskPath: testfixture.HashedPath(1)},
			{DiskPath: testfixture.HashedPath(2), CorruptBundle: true},
			{DiskPath: testfixture.HashedPath(3), OmitBundle: true},
		},
	}
	e := setup(t, spec)
	out := t.TempDir()
	results, _ := Run(context.Background(), e.inv, e.git, e.pick(t, inventory.Selector{All: true}, "project"), Options{Mode: ModeExtract, Output: out, Workers: 2})
	got := map[string]Status{}
	for _, r := range results {
		got[r.Name] = r.Status
	}
	if got["g/good"] != StatusRecovered || got["g/corrupt"] != StatusFailed || got["g/nobundle"] != StatusFailed {
		t.Fatalf("results: %+v", results)
	}
	for _, name := range []string{"corrupt.git", "nobundle.git"} {
		if _, err := os.Stat(filepath.Join(out, "g", name)); err == nil {
			t.Errorf("%s was published", name)
		}
	}
	noStaging(t, out)
}

// T12, T13: unsafe names fall back to the disk path; collisions and existing
// destinations fail without touching existing data.
func TestOutputPathSafety(t *testing.T) {
	spec := testfixture.Spec{
		Projects: []testfixture.Project{
			{ID: 1, Path: "../escape"},
			{ID: 2, Path: "Team/App"},
			{ID: 3, Path: "team/app"},
			{ID: 4, Path: "keep/existing"},
			{ID: 5, Path: "dev/CON"},
		},
		Repos: []testfixture.Repo{
			{DiskPath: testfixture.HashedPath(1), Commits: 1},
			{DiskPath: testfixture.HashedPath(2), Commits: 1},
			{DiskPath: testfixture.HashedPath(3), Commits: 1},
			{DiskPath: testfixture.HashedPath(4), Commits: 1},
			{DiskPath: testfixture.HashedPath(5), Commits: 1},
		},
	}
	e := setup(t, spec)
	root := t.TempDir()
	out := filepath.Join(root, "out")
	existing := filepath.Join(out, "keep", "existing.git")
	if err := os.MkdirAll(existing, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existing, "marker"), []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	results, _ := Run(context.Background(), e.inv, e.git, e.pick(t, inventory.Selector{All: true}, "project"), Options{Mode: ModeExtract, Output: out})
	byName := map[string]Result{}
	for _, r := range results {
		byName[r.Name] = r
	}
	if r := byName["../escape"]; r.Status != StatusRecovered || !strings.HasPrefix(r.Output, "_unmapped/default/@hashed/") || len(r.Warnings) == 0 {
		t.Errorf("unsafe name: %+v", r)
	}
	if r := byName["dev/CON"]; r.Status != StatusRecovered || !strings.HasPrefix(r.Output, "_unmapped/") {
		t.Errorf("reserved name: %+v", r)
	}
	for _, n := range []string{"Team/App", "team/app"} {
		if r := byName[n]; r.Status != StatusFailed || !strings.Contains(r.Reason, "collides") {
			t.Errorf("%s: %+v", n, r)
		}
	}
	if r := byName["keep/existing"]; r.Status != StatusFailed || r.Reason != "destination already exists" {
		t.Errorf("existing: %+v", r)
	}
	if b, _ := os.ReadFile(filepath.Join(existing, "marker")); string(b) != "keep me" {
		t.Error("existing destination was modified")
	}
	if _, err := os.Stat(filepath.Join(root, "escape.git")); err == nil {
		t.Error("wrote outside the output directory")
	}
}

func TestCheckRelPath(t *testing.T) {
	for _, ok := range []string{"a/b.git", "g/sub/x.wiki.git", "_unmapped/default/@hashed/aa/bb/x.git", "snippets/1.git"} {
		if err := CheckRelPath(ok); err != nil {
			t.Errorf("CheckRelPath(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "/abs", "../x", "a/../b", "a//b", `a\b`, "c:/x", "-x/y", "a/b.", "a/b ", "con.git", "LPT1/x", "a/\x01", "a/b?", ".glbe-staging-1/x", strings.Repeat("x", 256)} {
		if err := CheckRelPath(bad); err == nil {
			t.Errorf("CheckRelPath(%q) accepted", bad)
		}
	}
	p := assignTargets([]target{{0, "a.git"}, {1, "A.git"}, {2, "b.git"}, {3, "b.git/c.git"}, {4, "ok.git"}})
	if len(p) != 4 || p[4] != "" {
		t.Errorf("problems = %v", p)
	}
}

func TestCheckRefName(t *testing.T) {
	for _, ok := range []string{"refs/heads/main", "refs/merge-requests/1/head", "refs/keep-around/abc", "refs/tags/v1.0"} {
		if err := CheckRefName(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"HEAD", "refs/heads/a..b", "refs/heads/.hidden", "refs/heads/x.lock", "refs/heads/a b", "refs/heads/a~1", "refs/heads/", "refs//x", "refs/heads/a@{1}", "refs/heads/x."} {
		if err := CheckRefName(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

// Verify rebuilds every repository with data, including empty ones, and
// leaves nothing behind.
func TestVerify(t *testing.T) {
	e := setup(t, testfixture.StandardSpec())
	tmp := t.TempDir()
	for _, v := range []string{"TMPDIR", "TMP", "TEMP"} { // os.TempDir: TMPDIR on Unix, TMP/TEMP on Windows
		t.Setenv(v, tmp)
	}
	if os.TempDir() != tmp {
		t.Fatalf("os.TempDir() = %s, want %s", os.TempDir(), tmp)
	}
	results, err := Run(context.Background(), e.inv, e.git, e.inv.Repos, Options{Mode: ModeVerify, Workers: 4})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[Status]int{}
	for _, r := range results {
		counts[r.Status]++
	}
	// 6 with data (5 mapped + the orphan) and 3 empty verified; 1 never
	// created skipped; 1 database-only project failed.
	if counts[StatusVerified] != 9 || counts[StatusSkipped] != 1 || counts[StatusFailed] != 1 {
		t.Errorf("counts = %v", counts)
	}
	if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
		t.Errorf("verify left %d entries in TMPDIR", len(entries))
	}
}

// T10 at the recovery level: unsupported repositories are reported, not attempted.
func TestUnsupported(t *testing.T) {
	e := setup(t, testfixture.Spec{Repos: []testfixture.Repo{{DiskPath: testfixture.HashedPath(1), Steps: 2}}, OmitDump: true})
	results, _ := Run(context.Background(), e.inv, e.git, e.inv.Repos, Options{Mode: ModeVerify})
	if results[0].Status != StatusUnsupported {
		t.Fatalf("result: %+v", results[0])
	}
}

// T14: canceling stops work, publishes nothing and removes staging.
func TestCancel(t *testing.T) {
	e := setup(t, testfixture.StandardSpec())
	out := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	var once bool
	opts := Options{Mode: ModeExtract, Output: out, Progress: func(r Result, done, total int) {
		if !once && r.Status == StatusRecovered {
			once = true
			cancel()
		}
	}}
	repos := e.pick(t, inventory.Selector{Match: "**", Kind: "all"}, "project")
	results, _ := Run(ctx, e.inv, e.git, repos, opts)
	canceled := 0
	for _, r := range results {
		if r.Status == StatusCanceled {
			canceled++
			if r.Output != "" {
				if _, err := os.Stat(filepath.Join(out, r.Output)); err == nil {
					t.Errorf("canceled repository %s was published", r.Name)
				}
			}
		}
	}
	if canceled == 0 {
		t.Error("no repository reported as canceled")
	}
	noStaging(t, out)
}

func TestDryRun(t *testing.T) {
	e := setup(t, testfixture.StandardSpec())
	out := filepath.Join(t.TempDir(), "not-created")
	results, err := Run(context.Background(), e.inv, nil, e.pick(t, inventory.Selector{All: true}, "project"), Options{Mode: ModeExtract, Output: out, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	planned := 0
	for _, r := range results {
		if r.Status == StatusPlanned {
			planned++
		}
	}
	if planned != 3 { // alpha, beta, orphan (empty project skipped, missing-data failed)
		t.Errorf("planned = %d: %+v", planned, results)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("dry run created the output directory")
	}
}
