// Package testfixture builds synthetic GitLab backup archives (manifest
// layout) for tests. Everything is generated: Git repositories are created
// with the git command line, bundled with "git bundle create", and assembled
// into a TAR together with manifests, backup_information.yml and a small
// gzip pg_dump. No real backup data is used.
//
// It is a test helper: it takes a testing.TB and fails the test on errors.
package testfixture

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// RepoState is the manifest state of a fixture repository.
type RepoState string

const (
	OK          RepoState = "ok"
	Empty       RepoState = "empty"
	NonExistent RepoState = "non-existent"
)

// Repo is one repository in the archive.
type Repo struct {
	Storage  string // default "default"
	DiskPath string // without ".git", for example HashedPath(1) + ".wiki"
	State    RepoState
	HeadRef  string   // default "refs/heads/main"
	Commits  int      // commits on the default branch (OK only), default 2
	Branches []string // extra branches pointing at HEAD~1 (or HEAD)
	Tags     []string // annotated tags on HEAD
	Internal []string // extra GitLab-internal refs on HEAD, for example "refs/keep-around/x", "refs/merge-requests/1/head"

	ManifestTOML  string // when set, written verbatim instead of the generated manifest
	OmitBundle    bool
	OmitRefs      bool
	CorruptBundle bool // keep only the first half of the bundle
	Steps         int  // number of manifest steps (default 1); >1 marks an incremental chain
}

// Project is a project row in the dump.
type Project struct {
	ID      int64
	Path    string // full path, for example "group/sub/name"
	Storage string // default "default"
	Disk    string // default HashedPath(ID)
}

// Snippet is a snippet row in the dump.
type Snippet struct {
	ID      int64
	Storage string
	Disk    string // default SnippetPath(ID)
}

// Member is an extra raw TAR member (for hostile-input tests).
type Member struct {
	Name     string
	Body     string
	Typeflag byte
	Linkname string
}

// Spec describes a fixture backup.
type Spec struct {
	BackupID      string // default "1700000000_2026_01_01_19.5.0"
	GitLabVersion string // default "19.5.0"
	FullBackupID  string
	ServerSide    bool
	Skipped       string
	Repos         []Repo
	Projects      []Project
	Snippets      []Snippet
	Namespaces    map[int64]string // namespace routes (id -> path)
	OmitDump      bool
	OmitInfo      bool
	DumpSQL       string // when set, used verbatim as the plain-SQL dump
	Extra         []Member
}

// Built is the result of Build.
type Built struct {
	Path string              // archive path
	Refs map[string][]string // disk path -> "oid refname" lines written (incl. HEAD)
	Spec Spec
}

// HashedPath returns GitLab's hashed storage path for a project ID.
func HashedPath(id int64) string { return hashed("@hashed", id) }

// SnippetPath returns the hashed storage path for a snippet ID.
func SnippetPath(id int64) string { return hashed("@snippets", id) }

func hashed(prefix string, id int64) string {
	sum := sha256.Sum256([]byte(strconv.FormatInt(id, 10)))
	h := hex.EncodeToString(sum[:])
	return prefix + "/" + h[:2] + "/" + h[2:4] + "/" + h
}

// RequireGit skips the test when git is not installed.
func RequireGit(t testing.TB) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// Build writes the fixture archive into t.TempDir().
func Build(t testing.TB, spec Spec) Built {
	t.Helper()
	if spec.BackupID == "" {
		spec.BackupID = "1700000000_2026_01_01_19.5.0"
	}
	if spec.GitLabVersion == "" {
		spec.GitLabVersion = "19.5.0"
	}
	tw := newTarWriter()
	built := Built{Refs: map[string][]string{}, Spec: spec}

	if !spec.OmitInfo {
		tw.file("backup_information.yml", infoYAML(spec))
	}
	if !spec.OmitDump {
		sql := spec.DumpSQL
		if sql == "" {
			sql = DumpSQL(spec)
		}
		tw.file("db/database.sql.gz", gz(t, sql))
	}
	tw.file("repositories/backup_ids/"+spec.BackupID, "")
	work := t.TempDir()
	for i, r := range spec.Repos {
		if r.Storage == "" {
			r.Storage = "default"
		}
		if r.HeadRef == "" {
			r.HeadRef = "refs/heads/main"
		}
		if r.State == "" {
			r.State = OK
		}
		steps := r.Steps
		if steps == 0 {
			steps = 1
		}
		dir := r.Storage + "/" + r.DiskPath + ".git/" + spec.BackupID
		var stepTOML strings.Builder
		for s := 1; s <= steps; s++ {
			fmt.Fprintf(&stepTOML, "\n[[steps]]\nbundle_path = '%s/%03d.bundle'\nref_path = '%s/%03d.refs'\ncustom_hooks_path = '%s/%03d.custom_hooks.tar'\n", dir, s, dir, s, dir, s)
		}
		manifest := r.ManifestTOML
		if manifest == "" {
			format := "sha1"
			if r.State == NonExistent {
				format = ""
			}
			manifest = fmt.Sprintf("empty = %t\nnon_existent = %t\nobject_format = '%s'\nhead_reference = '%s'\n%s",
				r.State != OK, r.State == NonExistent, format, r.HeadRef, stepTOML.String())
		}
		tw.file("repositories/manifests/"+r.Storage+"/"+r.DiskPath+".git/"+spec.BackupID+".toml", manifest)

		switch r.State {
		case Empty:
			for s := 1; s <= steps; s++ {
				if !r.OmitRefs {
					tw.file(fmt.Sprintf("repositories/%s/%03d.refs", dir, s), "")
				}
			}
		case OK:
			bundle, refs := gitRepo(t, filepath.Join(work, strconv.Itoa(i)), r)
			built.Refs[r.DiskPath] = refs
			if r.CorruptBundle {
				bundle = bundle[:len(bundle)/2]
			}
			for s := 1; s <= steps; s++ {
				if !r.OmitBundle {
					tw.file(fmt.Sprintf("repositories/%s/%03d.bundle", dir, s), string(bundle))
				}
				if !r.OmitRefs {
					tw.file(fmt.Sprintf("repositories/%s/%03d.refs", dir, s), strings.Join(refs, "\n")+"\n")
				}
			}
		}
	}
	for _, name := range []string{"uploads.tar.gz", "artifacts.tar.gz", "lfs.tar.gz"} {
		tw.file(name, gz(t, ""))
	}
	for _, m := range spec.Extra {
		tw.raw(t, m)
	}
	p := filepath.Join(t.TempDir(), spec.BackupID+"_gitlab_backup.tar")
	if err := os.WriteFile(p, tw.bytes(t), 0o600); err != nil {
		t.Fatal(err)
	}
	built.Path = p
	return built
}

func infoYAML(s Spec) string {
	return fmt.Sprintf(`:db_version: '20260101000000'
:backup_created_at: !ruby/object:ActiveSupport::TimeWithZone
  utc: 2026-01-01 00:00:00.000000000 Z
  zone: !ruby/object:ActiveSupport::TimeZone
    name: Etc/UTC
  time: 2026-01-01 00:00:00.000000000 Z
:gitlab_version: %s
:tar_version: tar (GNU tar) 1.35
:installation_type: gitlab-docker
:skipped: '%s'
:repositories_storages: ''
:repositories_paths: ''
:skip_repositories_paths: ''
:repositories_server_side: %t
:backup_id: %s
:full_backup_id:%s
`, s.GitLabVersion, s.Skipped, s.ServerSide, s.BackupID, prefixSpace(s.FullBackupID))
}

func prefixSpace(s string) string {
	if s == "" {
		return ""
	}
	return " " + s
}

// DumpSQL renders the plain-SQL dump for spec: the mapping tables plus an
// unrelated table with escapes and very long rows that must be skipped.
func DumpSQL(s Spec) string {
	var b strings.Builder
	b.WriteString("--\n-- PostgreSQL database dump (synthetic)\n--\nSET client_encoding = 'UTF8';\n\n")
	b.WriteString("COPY public.issues (id, title, description) FROM stdin;\n")
	fmt.Fprintf(&b, "1\tTab\\there\tline\\nbreak \\\\ backslash\n2\t%s\t\\N\n\\.\n\n", strings.Repeat("x", 3<<20))
	b.WriteString("COPY public.shards (id, name) FROM stdin;\n1\tdefault\n2\tsecond\n\\.\n\n")
	// Columns deliberately in a different order than GitLab uses.
	b.WriteString("COPY public.project_repositories (project_id, object_format, id, disk_path, shard_id) FROM stdin;\n")
	for i, p := range s.Projects {
		fmt.Fprintf(&b, "%d\t0\t%d\t%s\t%d\n", p.ID, i+1, copyEscape(diskOf(p.Disk, HashedPath(p.ID))), shardID(p.Storage))
	}
	b.WriteString("\\.\n\n")
	b.WriteString("COPY public.routes (id, source_id, source_type, path, created_at, updated_at, name, namespace_id) FROM stdin;\n")
	id := 1
	var nsIDs []int64
	for k := range s.Namespaces {
		nsIDs = append(nsIDs, k)
	}
	sort.Slice(nsIDs, func(i, j int) bool { return nsIDs[i] < nsIDs[j] })
	for _, k := range nsIDs {
		fmt.Fprintf(&b, "%d\t%d\tNamespace\t%s\t2026-01-01 00:00:00\t2026-01-01 00:00:00\t%s\t%d\n", id, k, copyEscape(s.Namespaces[k]), copyEscape(path.Base(s.Namespaces[k])), k)
		id++
	}
	for _, p := range s.Projects {
		fmt.Fprintf(&b, "%d\t%d\tProject\t%s\t2026-01-01 00:00:00\t2026-01-01 00:00:00\t%s\t\\N\n", id, p.ID, copyEscape(p.Path), copyEscape(path.Base(p.Path)))
		id++
	}
	b.WriteString("\\.\n\n")
	b.WriteString("COPY public.snippet_repositories (shard_id, snippet_id, disk_path, verification_state) FROM stdin;\n")
	for _, sn := range s.Snippets {
		fmt.Fprintf(&b, "%d\t%d\t%s\t0\n", shardID(sn.Storage), sn.ID, copyEscape(diskOf(sn.Disk, SnippetPath(sn.ID))))
	}
	b.WriteString("\\.\n\n-- PostgreSQL database dump complete\n")
	return b.String()
}

func diskOf(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func shardID(storage string) int {
	if storage == "second" {
		return 2
	}
	return 1
}

func copyEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)
	return r.Replace(s)
}

func gz(t testing.TB, s string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// gitRepo creates a repository, returns "git bundle create --all" output and
// the refs file lines ("<oid> HEAD" first, then "<oid> <ref>").
func gitRepo(t testing.TB, dir string, r Repo) ([]byte, []string) {
	t.Helper()
	RequireGit(t)
	branch := strings.TrimPrefix(r.HeadRef, "refs/heads/")
	git(t, "", "init", "-q", "-b", branch, dir)
	commits := r.Commits
	if commits == 0 {
		commits = 2
	}
	for c := 1; c <= commits; c++ {
		name := filepath.Join(dir, "file.txt")
		if err := os.WriteFile(name, []byte(fmt.Sprintf("%s commit %d\n", r.DiskPath, c)), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", "file.txt")
		git(t, dir, "commit", "-q", "-m", fmt.Sprintf("commit %d", c))
	}
	base := "HEAD"
	if commits > 1 {
		base = "HEAD~1"
	}
	for _, b := range r.Branches {
		git(t, dir, "branch", b, base)
	}
	for _, tag := range r.Tags {
		git(t, dir, "tag", "-a", "-m", tag, tag)
	}
	for _, ref := range r.Internal {
		git(t, dir, "update-ref", ref, "HEAD")
	}
	bundle := filepath.Join(dir, "repo.bundle")
	git(t, dir, "bundle", "create", "-q", bundle, "--all")
	data, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))
	refs := []string{head + " HEAD"}
	for _, line := range strings.Split(strings.TrimSpace(git(t, dir, "for-each-ref", "--format=%(objectname) %(refname)")), "\n") {
		if line != "" {
			refs = append(refs, line)
		}
	}
	return data, refs
}

func git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid",
		"GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// tarWriter writes members with GNU-tar-like parent directory entries.
type tarWriter struct {
	buf  bytes.Buffer
	tw   *tar.Writer
	dirs map[string]bool
	err  error
}

func newTarWriter() *tarWriter {
	w := &tarWriter{dirs: map[string]bool{}}
	w.tw = tar.NewWriter(&w.buf)
	return w
}

var fixedTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func (w *tarWriter) dir(name string) {
	if name == "." || name == "" || w.dirs[name] || w.err != nil {
		return
	}
	w.dir(path.Dir(name))
	w.dirs[name] = true
	w.err = w.tw.WriteHeader(&tar.Header{Name: name + "/", Typeflag: tar.TypeDir, Mode: 0o755, ModTime: fixedTime})
}

func (w *tarWriter) file(name, body string) {
	w.dir(path.Dir(name))
	if w.err != nil {
		return
	}
	if w.err = w.tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body)), ModTime: fixedTime}); w.err != nil {
		return
	}
	_, w.err = w.tw.Write([]byte(body))
}

func (w *tarWriter) raw(t testing.TB, m Member) {
	t.Helper()
	tf := m.Typeflag
	if tf == 0 {
		tf = tar.TypeReg
	}
	hdr := &tar.Header{Name: m.Name, Typeflag: tf, Mode: 0o644, Linkname: m.Linkname, ModTime: fixedTime}
	if tf == tar.TypeReg {
		hdr.Size = int64(len(m.Body))
	}
	if err := w.tw.WriteHeader(hdr); err != nil {
		t.Fatalf("raw member %q: %v", m.Name, err)
	}
	if tf == tar.TypeReg {
		if _, err := w.tw.Write([]byte(m.Body)); err != nil {
			t.Fatal(err)
		}
	}
}

func (w *tarWriter) bytes(t testing.TB) []byte {
	t.Helper()
	if w.err == nil {
		w.err = w.tw.Close()
	}
	if w.err != nil {
		t.Fatalf("build fixture tar: %v", w.err)
	}
	return w.buf.Bytes()
}

// Standard is the fixture shared by most tests:
//
//	project 1 group/alpha        ok (branches, tags, keep-around and MR refs); wiki empty; design non-existent
//	project 2 group/sub/beta     ok; wiki ok; design ok
//	project 3 solo/empty         empty; wiki empty
//	project 4 group/gone         in the database only (missing-data)
//	snippet 1                    ok; shares the hash of project 1
//	@hashed path of id 99        ok, not in the database (orphan)
func Standard(t testing.TB) Built {
	t.Helper()
	return Build(t, StandardSpec())
}

// StandardSpec returns the spec used by Standard.
func StandardSpec() Spec {
	return Spec{
		Namespaces: map[int64]string{10: "group", 11: "group/sub", 12: "solo"},
		Projects: []Project{
			{ID: 1, Path: "group/alpha"},
			{ID: 2, Path: "group/sub/beta"},
			{ID: 3, Path: "solo/empty"},
			{ID: 4, Path: "group/gone"},
		},
		Snippets: []Snippet{{ID: 1}},
		Repos: []Repo{
			{DiskPath: HashedPath(1), State: OK, Commits: 3, Branches: []string{"develop"}, Tags: []string{"v1.0"},
				Internal: []string{"refs/keep-around/abc", "refs/merge-requests/1/head"}},
			{DiskPath: HashedPath(1) + ".wiki", State: Empty},
			{DiskPath: HashedPath(1) + ".design", State: NonExistent},
			{DiskPath: HashedPath(2), State: OK, HeadRef: "refs/heads/master"},
			{DiskPath: HashedPath(2) + ".wiki", State: OK},
			{DiskPath: HashedPath(2) + ".design", State: OK, Commits: 1},
			{DiskPath: HashedPath(3), State: Empty},
			{DiskPath: HashedPath(3) + ".wiki", State: Empty},
			{DiskPath: SnippetPath(1), State: OK, Commits: 1},
			{DiskPath: HashedPath(99), State: OK, Commits: 1},
		},
	}
}
