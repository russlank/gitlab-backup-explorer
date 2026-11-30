package inventory

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/russlank/gitlab-backup-explorer/internal/backup"
	"github.com/russlank/gitlab-backup-explorer/internal/testfixture"
)

func load(t *testing.T, path string) *Inventory {
	t.Helper()
	inv, err := Load(context.Background(), path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inv.Close() })
	return inv
}

func byDisk(inv *Inventory) map[string]Repository {
	m := map[string]Repository{}
	for _, r := range inv.Repos {
		m[r.DiskPath] = r
	}
	return m
}

// T04-T07: identities, names, orphans and database-only entries.
func TestStandardInventory(t *testing.T) {
	testfixture.RequireGit(t)
	inv := load(t, testfixture.Standard(t).Path)
	if inv.CatalogStatus != CatalogLoaded {
		t.Fatalf("catalog %s: %s", inv.CatalogStatus, inv.CatalogError)
	}
	if len(inv.Repos) != 11 {
		t.Fatalf("repos = %d", len(inv.Repos))
	}
	m := byDisk(inv)
	h1 := testfixture.HashedPath(1)
	tests := []struct {
		disk     string
		kind     backup.Kind
		state    backup.State
		fullPath string
		output   string
	}{
		{h1, backup.KindProject, backup.StateOK, "group/alpha", "group/alpha.git"},
		{h1 + ".wiki", backup.KindWiki, backup.StateEmpty, "group/alpha", "group/alpha.wiki.git"},
		{h1 + ".design", backup.KindDesign, backup.StateNonExistent, "group/alpha", "group/alpha.design.git"},
		{testfixture.HashedPath(2) + ".design", backup.KindDesign, backup.StateOK, "group/sub/beta", "group/sub/beta.design.git"},
		{testfixture.SnippetPath(1), backup.KindSnippet, backup.StateOK, "", "snippets/1.git"},
		{testfixture.HashedPath(99), backup.KindProject, backup.StateOrphan, "", "_unmapped/default/" + testfixture.HashedPath(99) + ".git"},
		{testfixture.HashedPath(4), backup.KindProject, backup.StateMissingData, "group/gone", "group/gone.git"},
	}
	for _, tt := range tests {
		r, ok := m[tt.disk]
		if !ok {
			t.Errorf("%s missing", tt.disk)
			continue
		}
		if r.Kind != tt.kind || r.State != tt.state || r.FullPath != tt.fullPath || r.OutputPath() != tt.output {
			t.Errorf("%s: got kind=%s state=%s path=%q out=%q", tt.disk, r.Kind, r.State, r.FullPath, r.OutputPath())
		}
	}
	if m[testfixture.HashedPath(4)].InArchive {
		t.Error("database-only project marked in archive")
	}
	// Project 1 and snippet 1 share a hash but stay distinct.
	if m[h1].ProjectID != 1 || m[testfixture.SnippetPath(1)].SnippetID != 1 {
		t.Error("shared hash mixed up identities")
	}
	// Deterministic order: projects first, mapped before unmapped.
	var order []string
	for _, r := range inv.Repos {
		order = append(order, string(r.Kind)+":"+r.DisplayName())
	}
	want := "project:group/alpha,project:group/gone,project:group/sub/beta,project:solo/empty,project:" + testfixture.HashedPath(99) +
		",wiki:group/alpha (wiki),wiki:group/sub/beta (wiki),wiki:solo/empty (wiki),design:group/alpha (design),design:group/sub/beta (design),snippet:snippet/1"
	if got := strings.Join(order, ","); got != want {
		t.Errorf("order:\n got %s\nwant %s", got, want)
	}

	c := Count(inv.Repos)
	if c.Total != 11 || c.ByState[backup.StateOK] != 5 || c.ByState[backup.StateEmpty] != 3 || c.Mapped != 10 {
		t.Errorf("counts = %+v", c)
	}
	refs, head, err := inv.Refs(m[h1])
	if err != nil || head == "" || len(refs) != 5 {
		t.Errorf("refs = %v, %q, %v", refs, head, err)
	}
}

// T06: without a dump, inventory works by disk path only.
func TestWithoutDump(t *testing.T) {
	testfixture.RequireGit(t)
	spec := testfixture.StandardSpec()
	spec.OmitDump = true
	inv := load(t, testfixture.Build(t, spec).Path)
	if inv.CatalogStatus != CatalogMissing || len(inv.Repos) != 10 {
		t.Fatalf("status=%s repos=%d", inv.CatalogStatus, len(inv.Repos))
	}
	for _, r := range inv.Repos {
		if r.FullPath != "" || r.State == backup.StateOrphan {
			t.Errorf("%s: %+v", r.DiskPath, r)
		}
	}
	got, err := Select(inv.Repos, Selector{DiskPath: testfixture.HashedPath(2) + ".git"}, "project")
	if err != nil || len(got) != 1 {
		t.Errorf("disk-path selection: %v %v", got, err)
	}
}

func TestBrokenDump(t *testing.T) {
	testfixture.RequireGit(t)
	spec := testfixture.StandardSpec()
	spec.DumpSQL = "COPY public.shards (id, name) FROM stdin;\n1\tdefault\n" // unterminated
	inv := load(t, testfixture.Build(t, spec).Path)
	if inv.CatalogStatus != CatalogFailed || inv.CatalogError == "" {
		t.Fatalf("status=%s", inv.CatalogStatus)
	}
}

func TestSelect(t *testing.T) {
	testfixture.RequireGit(t)
	inv := load(t, testfixture.Standard(t).Path)
	tests := []struct {
		name  string
		sel   Selector
		def   string
		count int
	}{
		{"project path", Selector{Project: "group/alpha"}, "project", 1},
		{"project path all kinds", Selector{Project: "group/alpha", Kind: "all"}, "project", 3},
		{"project id", Selector{ID: 2}, "project", 1},
		{"project id wiki", Selector{ID: 2, Kind: "wiki"}, "project", 1},
		{"snippet id", Selector{SnippetID: 1}, "project", 1},
		{"disk path any kind", Selector{DiskPath: testfixture.HashedPath(1) + ".design"}, "project", 1},
		{"disk path with storage", Selector{DiskPath: testfixture.HashedPath(1), Storage: "other"}, "project", 0},
		{"match one level", Selector{Match: "group/*"}, "project", 2},
		{"match deep", Selector{Match: "group/**"}, "project", 3},
		{"match any wiki", Selector{Match: "**", Kind: "wiki"}, "all", 3},
		{"all", Selector{All: true}, "project", 5},
		{"list default", Selector{}, "all", 11},
		{"state filter", Selector{States: []string{"empty", "orphan"}}, "all", 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Select(inv.Repos, tt.sel, tt.def)
			if err != nil || len(got) != tt.count {
				t.Errorf("Select = %d repos, %v; want %d", len(got), err, tt.count)
			}
		})
	}
	if _, _, err := SelectOne(inv.Repos, Selector{Project: "nope"}, "project"); !errors.Is(err, ErrNoMatch) {
		t.Errorf("no match: %v", err)
	}
	if _, c, err := SelectOne(inv.Repos, Selector{Project: "group/alpha", Kind: "all"}, "project"); !errors.Is(err, ErrAmbiguous) || len(c) != 3 {
		t.Errorf("ambiguous: %v %d", err, len(c))
	}
	for _, bad := range []Selector{{Project: "a", ID: 1}, {Kind: "bogus"}, {States: []string{"x"}}, {Match: "[a]"}, {Storage: "default"}} {
		if err := bad.Validate(); err == nil {
			t.Errorf("Validate(%+v) accepted", bad)
		}
	}
}

func TestCompileGlob(t *testing.T) {
	tests := []struct {
		pattern, path string
		match         bool
	}{
		{"group/*", "group/a", true},
		{"group/*", "group/sub/a", false},
		{"group/**", "group/sub/a", true},
		{"**/api", "api", true},
		{"**/api", "x/y/api", true},
		{"g?oup/a", "group/a", true},
		{"g?oup/a", "g/oup/a", false},
		{"a.b", "aXb", false},
		{"*", "a/b", false},
	}
	for _, tt := range tests {
		re, err := CompileGlob(tt.pattern)
		if err != nil {
			t.Fatal(err)
		}
		if got := re.MatchString(tt.path); got != tt.match {
			t.Errorf("%q ~ %q = %v, want %v", tt.pattern, tt.path, got, tt.match)
		}
	}
}
