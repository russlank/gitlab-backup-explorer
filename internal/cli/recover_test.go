package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/russlank/gitlab-backup-explorer/internal/testfixture"
)

func TestExtractCommand(t *testing.T) {
	p := standard(t)
	out := filepath.Join(t.TempDir(), "out")
	code, stdout, stderr := run(t, "extract", p, "--project", "group/alpha", "--with-wiki", "--output", out)
	if code != ExitOK {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	// group/alpha's wiki is empty, so --with-wiki adds nothing.
	if !strings.Contains(stdout, "recovered") || !strings.Contains(stdout, "group/alpha.git") || !strings.Contains(stderr, "[1/1]") {
		t.Errorf("output:\n%s\n%s", stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(out, "group", "alpha.git", "HEAD")); err != nil {
		t.Error("repository not published")
	}
	// Second run: destination exists → that repository fails → exit 5.
	if code, stdout, _ := run(t, "extract", p, "--id", "1", "--output", out); code != ExitFailed || !strings.Contains(stdout, "destination already exists") {
		t.Errorf("rerun: exit %d\n%s", code, stdout)
	}
	// --with-wiki on a project whose wiki has content; several selectors.
	code, stdout, _ = run(t, "extract", p, "--id", "2", "--snippet-id", "1", "--with-wiki", "--output", out, "--json")
	if code != ExitOK {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	doc := decode(t, stdout)
	if n := len(doc["results"].([]any)); n != 3 { // beta, beta wiki, snippet 1
		t.Errorf("results = %d", n)
	}
	for _, rel := range []string{"group/sub/beta.git", "group/sub/beta.wiki.git", "snippets/1.git"} {
		if _, err := os.Stat(filepath.Join(out, filepath.FromSlash(rel))); err != nil {
			t.Errorf("%s missing", rel)
		}
	}
}

func TestExtractDryRun(t *testing.T) {
	p := standard(t)
	out := filepath.Join(t.TempDir(), "never")
	code, stdout, stderr := run(t, "extract", p, "--all", "--output", out, "--dry-run")
	if code != ExitFailed { // the database-only project cannot be extracted
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "planned") || !strings.Contains(stderr, "plan for") {
		t.Errorf("output:\n%s\n%s", stdout, stderr)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("dry run created the output directory")
	}
	// Dry run does not need git.
	t.Setenv("PATH", t.TempDir())
	if code, _, stderr := run(t, "extract", p, "--id", "1", "--output", out, "--dry-run"); code != ExitOK {
		t.Errorf("dry run without git: exit %d: %s", code, stderr)
	}
}

func TestVerifyCommandDeterministic(t *testing.T) {
	p := standard(t)
	strip := func(s string) string {
		var doc map[string]any
		if err := json.Unmarshal([]byte(s), &doc); err != nil {
			t.Fatal(err)
		}
		for _, r := range doc["results"].([]any) {
			delete(r.(map[string]any), "duration_ms")
		}
		b, _ := json.Marshal(doc["results"])
		return string(b)
	}
	code1, out1, err1 := run(t, "verify", p, "--all", "--kind", "all", "--json")
	code4, out4, _ := run(t, "verify", p, "--all", "--kind", "all", "--json", "--workers", "4")
	if code1 != ExitFailed || code4 != ExitFailed { // database-only project
		t.Fatalf("exit %d/%d: %s", code1, code4, err1)
	}
	if strip(out1) != strip(out4) {
		t.Error("results differ between 1 and 4 workers")
	}
	doc := decode(t, out1)
	if s := doc["summary"].(map[string]any); s["verified"] != float64(9) || s["skipped"] != float64(1) || s["failed"] != float64(1) {
		t.Errorf("summary = %v", s)
	}
	if code, _, _ := run(t, "verify", p, "--project", "group/sub/beta"); code != ExitOK {
		t.Errorf("verify one: exit %d", code)
	}
}

func TestRecoveryErrors(t *testing.T) {
	p := standard(t)
	incremental := testfixture.Build(t, testfixture.Spec{OmitDump: true, Repos: []testfixture.Repo{{DiskPath: testfixture.HashedPath(1), Steps: 2}}}).Path
	out := t.TempDir()
	tests := []struct {
		name   string
		args   []string
		code   int
		stderr string
	}{
		{"no selector", []string{"extract", p, "--output", out}, ExitUsage, "select repositories"},
		{"no output", []string{"extract", p, "--all"}, ExitUsage, "--output is required"},
		{"bad format", []string{"extract", p, "--all", "--output", out, "--format", "zip"}, ExitUsage, "--format"},
		{"bad refs", []string{"extract", p, "--all", "--output", out, "--refs", "some"}, ExitUsage, "--refs"},
		{"bad workers", []string{"verify", p, "--all", "--workers", "0"}, ExitUsage, "--workers"},
		{"bad id", []string{"verify", p, "--id", "x"}, ExitUsage, "not a positive ID"},
		{"no match", []string{"verify", p, "--project", "nope/nope"}, ExitNoMatch, "--project nope/nope"},
		{"output is a file", []string{"extract", p, "--all", "--output", p}, ExitError, "not a directory"},
		{"unsupported", []string{"verify", incremental, "--disk-path", testfixture.HashedPath(1)}, ExitUnsupported, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, stderr := run(t, tt.args...)
			if code != tt.code || !strings.Contains(stderr, tt.stderr) {
				t.Errorf("exit %d (want %d), stderr %q (want %q)", code, tt.code, stderr, tt.stderr)
			}
		})
	}
}

// T16: recovery needs git and says so.
func TestRecoveryWithoutGit(t *testing.T) {
	p := standard(t)
	t.Setenv("PATH", t.TempDir())
	code, _, stderr := run(t, "verify", p, "--all")
	if code != ExitError || !strings.Contains(stderr, "git not found") {
		t.Errorf("exit %d: %s", code, stderr)
	}
}
