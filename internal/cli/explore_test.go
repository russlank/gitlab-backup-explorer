package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/russlank/gitlab-backup-explorer/internal/testfixture"
)

func standard(t *testing.T) string {
	t.Helper()
	testfixture.RequireGit(t)
	return testfixture.Standard(t).Path
}

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(s), &doc); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, s)
	}
	if doc["schema_version"] != float64(SchemaVersion) {
		t.Fatalf("schema_version = %v", doc["schema_version"])
	}
	for _, k := range []string{"backup", "results", "warnings", "summary"} {
		if _, ok := doc[k]; !ok {
			t.Fatalf("envelope lacks %q", k)
		}
	}
	return doc
}

func TestInfo(t *testing.T) {
	p := standard(t)
	code, stdout, stderr := run(t, "info", p)
	if code != ExitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{"Backup ID:", "1700000000_2026_01_01_19.5.0", "Repository layout:", "manifest", "Name mapping:", "loaded", "Repositories: 11 (10 with names)", "orphan", "uploads.tar.gz"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("info output lacks %q:\n%s", want, stdout)
		}
	}
	code, stdout, _ = run(t, "info", "--json", p)
	doc := decode(t, stdout)
	if code != ExitOK || doc["summary"].(map[string]any)["total"] != float64(11) {
		t.Errorf("info --json: %v", doc["summary"])
	}
}

func TestList(t *testing.T) {
	p := standard(t)
	code, stdout, stderr := run(t, "list", p, "--kind", "project")
	if code != ExitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != 6 || !strings.HasPrefix(lines[0], "NAME") || !strings.HasPrefix(lines[1], "group/alpha ") {
		t.Fatalf("list output:\n%s", stdout)
	}
	if !strings.Contains(lines[1], " 5 ") { // 5 refs: main, develop, v1.0, keep-around, MR
		t.Errorf("ref count missing: %q", lines[1])
	}
	// Flags before and after the archive, JSON, deterministic results.
	_, out1, _ := run(t, "list", "--json", p, "--match", "group/**", "--kind", "all")
	_, out2, _ := run(t, "list", "--json", p, "--match", "group/**", "--kind", "all")
	if out1 != out2 {
		t.Error("list --json is not deterministic")
	}
	doc := decode(t, out1)
	results := doc["results"].([]any)
	if len(results) != 7 { // alpha x3, gone, beta x3
		t.Errorf("results = %d", len(results))
	}
	first := results[0].(map[string]any)
	if first["name"] != "group/alpha" || first["output_path"] != "group/alpha.git" || first["ref_count"] != float64(5) {
		t.Errorf("first result = %v", first)
	}
	code, stdout, _ = run(t, "list", p, "--state", "orphan,missing-data")
	if code != ExitOK || strings.Count(stdout, "\n") != 3 {
		t.Errorf("state filter:\n%s", stdout)
	}
}

func TestShow(t *testing.T) {
	p := standard(t)
	code, stdout, stderr := run(t, "show", p, "--project", "group/alpha")
	if code != ExitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{"State:", "ok", "Project ID:", "refs/heads 2", "refs/keep-around 1", "Extract:", "group/alpha.git", "absent (normal)"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("show output lacks %q:\n%s", want, stdout)
		}
	}
	code, stdout, _ = run(t, "show", p, "--id", "1", "--kind", "design", "--json")
	doc := decode(t, stdout)
	r := doc["results"].([]any)[0].(map[string]any)
	if code != ExitOK || r["state"] != "non-existent" || !strings.Contains(r["extract"].(string), "never created") {
		t.Errorf("design: %v", r)
	}
	code, stdout, _ = run(t, "show", p, "--id", "3")
	if code != ExitOK || !strings.Contains(stdout, "--include-empty") {
		t.Errorf("empty project: %d\n%s", code, stdout)
	}
}

func TestExploreErrors(t *testing.T) {
	p := standard(t)
	tests := []struct {
		name   string
		args   []string
		code   int
		stderr string
	}{
		{"no archive", []string{"info"}, ExitUsage, "expected one backup archive"},
		{"two archives", []string{"list", p, p}, ExitUsage, "got 2 arguments"},
		{"missing file", []string{"info", filepath.Join(t.TempDir(), "nope.tar")}, ExitError, "nope.tar: file not found"},
		{"directory", []string{"info", t.TempDir()}, ExitUnsupported, "is a directory"},
		{"bad kind", []string{"list", p, "--kind", "x"}, ExitUsage, "unknown --kind"},
		{"show needs selector", []string{"show", p}, ExitUsage, "select one repository"},
		{"show two selectors", []string{"show", p, "--id", "1", "--project", "a"}, ExitUsage, "select one repository"},
		{"show no match", []string{"show", p, "--project", "nope"}, ExitNoMatch, "no repository matches"},
		{"show ambiguous", []string{"show", p, "--project", "group/alpha", "--kind", "all"}, ExitNoMatch, "more than one"},
		{"storage alone", []string{"list", p, "--storage", "default"}, ExitUsage, "--storage qualifies"},
		{"list help", []string{"list", "-h"}, ExitOK, "Usage: glbe list"},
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

func TestNotAnArchive(t *testing.T) {
	p := filepath.Join(t.TempDir(), "junk.tar")
	if err := os.WriteFile(p, []byte(strings.Repeat("not a tar archive ", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := run(t, "info", p); code != ExitError || !strings.Contains(stderr, "invalid TAR") {
		t.Errorf("exit %d: %s", code, stderr)
	}
}

func TestUnsupportedLayoutList(t *testing.T) {
	p := testfixture.Build(t, testfixture.Spec{OmitDump: true, Extra: []testfixture.Member{{Name: "repositories/g/p.bundle", Body: "x"}}}).Path
	if code, _, stderr := run(t, "list", p); code != ExitUnsupported || !strings.Contains(stderr, "legacy") {
		t.Errorf("exit %d: %s", code, stderr)
	}
	if code, stdout, _ := run(t, "info", p); code != ExitOK || !strings.Contains(stdout, "legacy") {
		t.Errorf("info on legacy layout: %d\n%s", code, stdout)
	}
}

// T16: info, list and show do not need Git.
func TestExploreWithoutGit(t *testing.T) {
	p := standard(t) // built while git is still on PATH
	t.Setenv("PATH", t.TempDir())
	for _, args := range [][]string{{"info", p}, {"list", p}, {"show", p, "--id", "2"}} {
		if code, _, stderr := run(t, args...); code != ExitOK {
			t.Errorf("%v without git: exit %d: %s", args, code, stderr)
		}
	}
}
