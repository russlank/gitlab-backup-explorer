package backup

import (
	"archive/tar"
	"context"
	"strings"
	"testing"

	"github.com/russlank/gitlab-backup-explorer/internal/archive"
	"github.com/russlank/gitlab-backup-explorer/internal/testfixture"
)

func TestParseInfo(t *testing.T) {
	data := []byte(`---
:db_version: '20261016070913'
:backup_created_at: !ruby/object:ActiveSupport::TimeWithZone
  utc: 2026-11-23 00:05:51.169132597 Z
  zone: !ruby/object:ActiveSupport::TimeZone
    name: Etc/UTC
  time: 2026-11-23 00:05:51.169132597 Z
:gitlab_version: 19.5.8
:tar_version: tar (GNU tar) 1.35
:installation_type: gitlab-docker
:skipped: 'builds,artifacts'
:repositories_storages: ''
:repositories_server_side: false
:backup_id: 1795392351_2026_11_23_19.5.8
:full_backup_id:
:quoted: "a\tb"
:single: 'it''s'
`)
	info, err := ParseInfo(data)
	if err != nil {
		t.Fatal(err)
	}
	if info.BackupID != "1795392351_2026_11_23_19.5.8" || info.GitLabVersion != "19.5.8" || info.DBVersion != "20261016070913" {
		t.Errorf("info = %+v", info)
	}
	if info.CreatedAt != "2026-11-23 00:05:51.169132597 Z" {
		t.Errorf("CreatedAt = %q", info.CreatedAt)
	}
	if info.Incremental() || info.RepositoriesServerSide || info.FullBackupID != "" {
		t.Errorf("flags = %+v", info)
	}
	if !info.SkippedComponent("artifacts") || info.SkippedComponent("repositories") {
		t.Errorf("Skipped = %v", info.Skipped)
	}
	if info.Raw["quoted"] != "a\tb" || info.Raw["single"] != "it's" || info.TarVersion != "tar (GNU tar) 1.35" {
		t.Errorf("raw = %q", info.Raw)
	}
	inc, _ := ParseInfo([]byte(":backup_id: b\n:full_backup_id: a\n"))
	if !inc.Incremental() {
		t.Error("incremental not detected")
	}
	for _, bad := range []string{"no colon here\n", ":repositories_server_side: maybe\n"} {
		if _, err := ParseInfo([]byte(bad)); err == nil {
			t.Errorf("ParseInfo(%q) accepted", bad)
		}
	}
}

func TestParseManifest(t *testing.T) {
	m, err := ParseManifest([]byte(`empty = false
non_existent = false
object_format = 'sha1'
head_reference = 'refs/heads/master'
future_field = 1

[[steps]]
bundle_path = 'default/@hashed/a.git/id/001.bundle'
ref_path = 'default/@hashed/a.git/id/001.refs'
custom_hooks_path = 'default/@hashed/a.git/id/001.custom_hooks.tar'
`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Empty || m.NonExistent || m.ObjectFormat != "sha1" || m.HeadReference != "refs/heads/master" || len(m.Steps) != 1 {
		t.Fatalf("manifest = %+v", m)
	}
	if len(m.UnknownKeys) != 1 || m.UnknownKeys[0] != "future_field" {
		t.Errorf("UnknownKeys = %v", m.UnknownKeys)
	}
	if _, err := ParseManifest([]byte("empty = 'yes'")); err == nil {
		t.Error("type error accepted")
	}
}

func TestParseRefs(t *testing.T) {
	oid := strings.Repeat("a", 40)
	refs, head, err := ParseRefs([]byte(oid + " HEAD\n" + oid + " refs/heads/main\n" + oid + " refs/keep-around/" + oid + "\n"))
	if err != nil || head != oid || len(refs) != 2 {
		t.Fatalf("ParseRefs = %v, %q, %v", refs, head, err)
	}
	if refs, head, err := ParseRefs(nil); err != nil || head != "" || refs != nil {
		t.Errorf("empty refs file: %v %q %v", refs, head, err)
	}
	for _, bad := range []string{
		"xyz refs/heads/a\n",
		oid + "\n",
		oid + " refs/heads/a b\n",
		oid + " HEAD\n" + oid + " HEAD\n",
		oid + " refs/heads/a\n" + oid + " refs/heads/a\n",
		oid + " heads/outside\n",
		strings.ToUpper(oid) + " refs/heads/a\n",
	} {
		if _, _, err := ParseRefs([]byte(bad)); err == nil {
			t.Errorf("ParseRefs(%q) accepted", bad)
		}
	}
	if got := RefNamespace("refs/merge-requests/1/head"); got != "refs/merge-requests" {
		t.Errorf("RefNamespace = %q", got)
	}
}

func TestKindFromDiskPath(t *testing.T) {
	tests := map[string]Kind{
		"@hashed/aa/bb/x":        KindProject,
		"@hashed/aa/bb/x.wiki":   KindWiki,
		"@hashed/aa/bb/x.design": KindDesign,
		"@snippets/aa/bb/x":      KindSnippet,
		"@groups/aa/bb/x.wiki":   KindGroupWiki,
		"@groups/aa/bb/x":        KindUnknown,
		"@pools/aa/bb/x":         KindPool,
		"legacy-group/project":   KindProject,
	}
	for in, want := range tests {
		if got := KindFromDiskPath(in); got != want {
			t.Errorf("KindFromDiskPath(%q) = %s, want %s", in, got, want)
		}
	}
}

func read(t *testing.T, path string) *Backup {
	t.Helper()
	a, err := archive.Open(context.Background(), path, archive.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	b, err := Read(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadStandard(t *testing.T) {
	testfixture.RequireGit(t)
	built := testfixture.Standard(t)
	b := read(t, built.Path)
	if b.Layout != LayoutManifest || b.BackupID != "1700000000_2026_01_01_19.5.0" || b.Incremental {
		t.Fatalf("backup = %+v", b)
	}
	if len(b.Repos) != 10 {
		t.Fatalf("repos = %d", len(b.Repos))
	}
	want := map[string]State{
		testfixture.HashedPath(1):             StateOK,
		testfixture.HashedPath(1) + ".wiki":   StateEmpty,
		testfixture.HashedPath(1) + ".design": StateNonExistent,
		testfixture.HashedPath(3):             StateEmpty,
		testfixture.SnippetPath(1):            StateOK,
	}
	for _, r := range b.Repos {
		if s, ok := want[r.DiskPath]; ok && r.State != s {
			t.Errorf("%s: state %s, want %s (issues %v)", r.DiskPath, r.State, s, r.Issues)
		}
		if r.Unsupported != "" {
			t.Errorf("%s: unsupported %q", r.DiskPath, r.Unsupported)
		}
		if r.State == StateOK && (r.BundleSize == 0 || r.Steps[0].Refs == nil || r.Steps[0].Hooks != nil) {
			t.Errorf("%s: steps %+v", r.DiskPath, r.Steps)
		}
	}
	if len(b.DumpPaths) != 1 || b.DumpPaths[0] != "db/database.sql.gz" {
		t.Errorf("dumps = %v", b.DumpPaths)
	}
	if len(b.Components) != 4 { // db, uploads, artifacts, lfs
		t.Errorf("components = %+v", b.Components)
	}
}

// T10: incremental chains, sha256, server-side backups and unknown layouts are reported.
func TestUnsupportedInputs(t *testing.T) {
	testfixture.RequireGit(t)
	spec := testfixture.Spec{
		FullBackupID: "1600000000_2025_12_01_19.5.0",
		ServerSide:   true,
		Repos: []testfixture.Repo{
			{DiskPath: testfixture.HashedPath(1), Steps: 2},
			{DiskPath: testfixture.HashedPath(2), ManifestTOML: "empty = false\nnon_existent = false\nobject_format = 'sha256'\nhead_reference = 'refs/heads/main'\n[[steps]]\nbundle_path = 'default/x/001.bundle'\nref_path = 'default/x/001.refs'\n"},
			{DiskPath: testfixture.HashedPath(3), ManifestTOML: "[[steps]]\nbundle_path = '../../../etc/passwd'\nref_path = '/abs.refs'\n"},
			{DiskPath: testfixture.HashedPath(4), ManifestTOML: "this is not toml ="},
			{DiskPath: testfixture.HashedPath(5), OmitBundle: true},
		},
		OmitDump: true,
	}
	b := read(t, testfixture.Build(t, spec).Path)
	if !b.Incremental || !b.Info.RepositoriesServerSide {
		t.Errorf("flags: incremental=%v server-side=%v", b.Incremental, b.Info.RepositoriesServerSide)
	}
	joined := strings.Join(b.Warnings, "\n")
	for _, w := range []string{"incremental backup", "server-side"} {
		if !strings.Contains(joined, w) {
			t.Errorf("warnings lack %q: %v", w, b.Warnings)
		}
	}
	byPath := map[string]Repo{}
	for _, r := range b.Repos {
		byPath[r.DiskPath] = r
	}
	if r := byPath[testfixture.HashedPath(1)]; !strings.Contains(r.Unsupported, "incremental chain") {
		t.Errorf("2 steps: %+v", r)
	}
	if r := byPath[testfixture.HashedPath(2)]; !strings.Contains(r.Unsupported, `object format "sha256"`) {
		t.Errorf("sha256: %+v", r)
	}
	if r := byPath[testfixture.HashedPath(3)]; r.State != StateInvalid {
		t.Errorf("unsafe paths: state %s issues %v", r.State, r.Issues)
	}
	if r := byPath[testfixture.HashedPath(4)]; r.State != StateInvalid {
		t.Errorf("bad TOML: state %s", r.State)
	}
	if r := byPath[testfixture.HashedPath(5)]; r.State != StateMissingData {
		t.Errorf("missing bundle: state %s", r.State)
	}
}

func TestOtherLayouts(t *testing.T) {
	tests := []struct {
		name  string
		extra []testfixture.Member
		info  bool
		want  Layout
	}{
		{"legacy", []testfixture.Member{{Name: "repositories/group/project.bundle", Body: "x"}}, true, LayoutLegacy},
		{"pointer", []testfixture.Member{{Name: "repositories/default/@hashed/aa/bb/x/LATEST", Body: "id"}}, true, LayoutPointer},
		{"nothing", nil, false, LayoutUnknown},
		{"hostile", []testfixture.Member{{Name: "../evil", Body: "x"}, {Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc"}}, false, LayoutUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := read(t, testfixture.Build(t, testfixture.Spec{Extra: tt.extra, OmitDump: true, OmitInfo: !tt.info}).Path)
			if b.Layout != tt.want {
				t.Errorf("layout = %s, want %s", b.Layout, tt.want)
			}
			if !tt.info && b.InfoError == "" {
				t.Error("missing backup_information.yml not reported")
			}
			if tt.name == "hostile" && !strings.Contains(strings.Join(b.Warnings, "\n"), "rejected") {
				t.Errorf("rejected entries not reported: %v", b.Warnings)
			}
		})
	}
}

func FuzzParseInfo(f *testing.F) {
	f.Add([]byte(":backup_id: x\n:created: !ruby/object:T\n  utc: 2026\n"))
	f.Add([]byte("---\n:a: 'b''c'\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = ParseInfo(data)
	})
}

func FuzzParseManifest(f *testing.F) {
	f.Add([]byte("empty = true\n[[steps]]\nref_path = 'a'\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = ParseManifest(data)
	})
}

func FuzzParseRefs(f *testing.F) {
	f.Add([]byte(strings.Repeat("a", 40) + " HEAD\n" + strings.Repeat("b", 40) + " refs/heads/x\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		refs, head, err := ParseRefs(data)
		if err != nil {
			return
		}
		if head != "" && !validOID(head) {
			t.Fatalf("invalid HEAD accepted: %q", head)
		}
		for _, r := range refs {
			if !validOID(r.OID) || !strings.HasPrefix(r.Name, "refs/") {
				t.Fatalf("invalid ref accepted: %+v", r)
			}
		}
	})
}
