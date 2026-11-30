package testfixture

import (
	"archive/tar"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHashedPath(t *testing.T) {
	// sha256("1") and sha256("4"), as GitLab's hashed storage uses.
	if got := HashedPath(1); got != "@hashed/6b/86/6b86b273ff34fce19d6b804eff5a3f5747ada4eaa22f1d49c01e52ddb7875b4b" {
		t.Fatalf("HashedPath(1) = %s", got)
	}
	if got := SnippetPath(4); got != "@snippets/4b/22/4b227777d4dd1fc61c6f884f48641d02b4d121d3fd328cb08b5531fcacdabf8a" {
		t.Fatalf("SnippetPath(4) = %s", got)
	}
}

// TestStandardLayout checks that the builder produces the manifest layout of
// a real GitLab backup, with bundles that Git itself accepts.
func TestStandardLayout(t *testing.T) {
	RequireGit(t)
	b := Standard(t)
	f, err := os.Open(b.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	members := map[string]int64{}
	tr := tar.NewReader(f)
	var bundle []byte
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		members[h.Name] = h.Size
		if strings.HasPrefix(h.Name, "repositories/default/"+HashedPath(1)+".git/") && strings.HasSuffix(h.Name, "001.bundle") {
			bundle, _ = io.ReadAll(tr)
		}
	}
	id := "1700000000_2026_01_01_19.5.0"
	for _, want := range []string{
		"backup_information.yml",
		"db/database.sql.gz",
		"repositories/backup_ids/" + id,
		"repositories/manifests/default/" + HashedPath(1) + ".git/" + id + ".toml",
		"repositories/manifests/default/" + HashedPath(1) + ".design.git/" + id + ".toml",
		"repositories/default/" + HashedPath(1) + ".git/" + id + "/001.bundle",
		"repositories/default/" + HashedPath(1) + ".git/" + id + "/001.refs",
		"repositories/default/" + HashedPath(3) + ".git/" + id + "/001.refs",
		"repositories/default/" + SnippetPath(1) + ".git/" + id + "/001.bundle",
	} {
		if _, ok := members[want]; !ok {
			t.Errorf("missing member %s", want)
		}
	}
	if n := members["repositories/default/"+HashedPath(3)+".git/"+id+"/001.refs"]; n != 0 {
		t.Errorf("empty repository refs file has %d bytes", n)
	}
	if _, ok := members["repositories/default/"+HashedPath(3)+".git/"+id+"/001.bundle"]; ok {
		t.Error("empty repository has a bundle")
	}
	if _, ok := members["repositories/default/"+HashedPath(1)+".design.git/"+id+"/001.refs"]; ok {
		t.Error("non-existent repository has a refs file")
	}

	// git accepts the bundle and lists the refs recorded in the refs file.
	p := filepath.Join(t.TempDir(), "x.bundle")
	if err := os.WriteFile(p, bundle, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("git", "bundle", "list-heads", p).CombinedOutput()
	if err != nil {
		t.Fatalf("git bundle list-heads: %v\n%s", err, out)
	}
	for _, line := range b.Refs[HashedPath(1)] {
		if !strings.Contains(string(out), line) {
			t.Errorf("bundle heads lack %q", line)
		}
	}
	// HEAD, main, develop, v1.0, keep-around, merge request
	if got := len(b.Refs[HashedPath(1)]); got != 6 {
		t.Errorf("refs lines = %d: %v", got, b.Refs[HashedPath(1)])
	}
}
