package archive

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type entry struct {
	name     string
	typeflag byte
	body     string
	link     string
}

func writeTar(t *testing.T, entries []entry) string {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Typeflag: tf, Mode: 0o644, Size: int64(len(e.body)), Linkname: e.link, Format: tar.FormatPAX}
		if tf != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("WriteHeader(%q): %v", e.name, err)
		}
		if tf == tar.TypeReg {
			if _, err := io.WriteString(tw, e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "test.tar")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func openTar(t *testing.T, p string) *Archive {
	t.Helper()
	a, err := Open(context.Background(), p, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

func TestIndexAndRead(t *testing.T) {
	long := "repositories/" + strings.Repeat("deep/", 40) + "file.toml" // > 100 bytes: PAX long name
	p := writeTar(t, []entry{
		{name: "./", typeflag: tar.TypeDir},
		{name: "backup_information.yml", body: ":backup_id: x\n"},
		{name: "db/", typeflag: tar.TypeDir},
		{name: "./db/database.sql.gz", body: "gzdata"},
		{name: long, body: "long"},
		{name: "empty.refs", body: ""},
	})
	a := openTar(t, p)
	if got := len(a.Members()); got != 5 {
		t.Fatalf("members = %d, want 5: %+v", got, a.Members())
	}
	if len(a.Problems()) != 0 {
		t.Fatalf("problems: %+v", a.Problems())
	}
	for name, want := range map[string]string{"backup_information.yml": ":backup_id: x\n", "db/database.sql.gz": "gzdata", long: "long", "empty.refs": ""} {
		got, err := a.ReadFile(name, 1024)
		if err != nil || string(got) != want {
			t.Errorf("ReadFile(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	if m, ok := a.Lookup("db"); !ok || m.Kind != KindDir {
		t.Errorf("Lookup(db) = %+v, %v", m, ok)
	}
	if _, _, err := a.Open("db"); err == nil {
		t.Error("Open(dir) succeeded")
	}
	if _, err := a.ReadFile("backup_information.yml", 3); !errors.Is(err, ErrTooLarge) {
		t.Errorf("size limit: err = %v", err)
	}
	if _, _, err := a.Open("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: err = %v", err)
	}
	if got := a.WithPrefix("db/"); len(got) != 1 || got[0].Name != "db/database.sql.gz" {
		t.Errorf("WithPrefix = %+v", got)
	}
}

func TestHostileEntriesAreRejected(t *testing.T) {
	p := writeTar(t, []entry{
		{name: "/etc/passwd", body: "x"},
		{name: "../escape", body: "x"},
		{name: "a/../../escape", body: "x"},
		{name: "a//b", body: "x"},
		{name: `a\b`, body: "x"},
		{name: "C:/win", body: "x"},
		{name: "link", typeflag: tar.TypeSymlink, link: "/etc/passwd"},
		{name: "hard", typeflag: tar.TypeLink, link: "ok"},
		{name: "dup", body: "one"},
		{name: "dup", body: "two"},
		{name: "ok", body: "fine"},
	})
	a := openTar(t, p)
	if _, ok := a.Lookup("ok"); !ok {
		t.Fatal("valid member missing")
	}
	if _, ok := a.Lookup("dup"); ok {
		t.Error("duplicate member is still visible")
	}
	for _, name := range []string{"link", "hard"} {
		m, ok := a.Lookup(name)
		if !ok || m.Kind != KindOther {
			t.Errorf("Lookup(%q) = %+v, %v; want KindOther", name, m, ok)
		}
		if _, _, err := a.Open(name); err == nil {
			t.Errorf("Open(%q) succeeded for a link", name)
		}
	}
	reasons := map[string]int{}
	for _, pr := range a.Problems() {
		reasons[pr.Reason]++
	}
	if len(a.Problems()) != 8 { // 6 bad names + 2 duplicate entries
		t.Errorf("problems = %d: %v", len(a.Problems()), a.Problems())
	}
	if reasons["duplicate entry"]+reasons["duplicate entry (first occurrence)"] != 2 {
		t.Errorf("duplicate reasons = %d", reasons["duplicate entry"])
	}
}

func TestCleanName(t *testing.T) {
	tests := map[string]string{
		"a":      "a",
		"./a/b/": "a/b",
		"././x":  "x",
		"./":     "",
		".":      "",
	}
	for in, want := range tests {
		got, err := CleanName(in)
		if err != nil || got != want {
			t.Errorf("CleanName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"/a", "..", "a/..", "a/./b", "a\x00b", "a\nb", `a\b`, "c:x", "a//b"} {
		if _, err := CleanName(bad); err == nil {
			t.Errorf("CleanName(%q) accepted", bad)
		}
	}
}

func TestTruncatedArchive(t *testing.T) {
	p := writeTar(t, []entry{{name: "big", body: strings.Repeat("x", 4096)}})
	data, _ := os.ReadFile(p)
	if err := os.WriteFile(p, data[:1024], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), p, Options{}); err == nil {
		t.Fatal("truncated archive accepted")
	}
}

func TestOpenReader(t *testing.T) {
	data, err := os.ReadFile(writeTar(t, []entry{{name: "a/b.txt", body: "hello"}}))
	if err != nil {
		t.Fatal(err)
	}
	a, err := OpenReader(context.Background(), bytes.NewReader(data), int64(len(data)), "mem.tar", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.ReadFile("a/b.txt", 16); err != nil || string(got) != "hello" || a.Close() != nil {
		t.Fatalf("ReadFile = %q, %v", got, err)
	}
}

func TestMaxEntries(t *testing.T) {
	p := writeTar(t, []entry{{name: "a"}, {name: "b"}, {name: "c"}})
	if _, err := Open(context.Background(), p, Options{MaxEntries: 2}); err == nil {
		t.Fatal("entry limit not enforced")
	}
}

func TestCanceledContext(t *testing.T) {
	p := writeTar(t, []entry{{name: "a"}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Open(ctx, p, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// TestIndexSkipsBodies builds a sparse 1 GiB archive (two members around a
// large hole) and checks that indexing reads only headers.
func TestIndexSkipsBodies(t *testing.T) {
	const bigSize = 1 << 30
	header := func(name string, size int64) []byte {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: size}); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()[:512]
	}
	p := filepath.Join(t.TempDir(), "sparse.tar")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite := func(b []byte) {
		if _, err := f.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(header("big.bundle", bigSize))
	if _, err := f.Seek(bigSize, io.SeekCurrent); err != nil { // hole: body of zeros
		t.Fatal(err)
	}
	mustWrite(header("after", 5))
	mustWrite(append([]byte("hello"), make([]byte, 512-5)...))
	mustWrite(make([]byte, 1024)) // end-of-archive marker
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	a := openTar(t, p)
	if a.IndexBytesRead() > 64*1024 {
		t.Fatalf("indexing read %d bytes of a %d-byte archive", a.IndexBytesRead(), a.Size())
	}
	got, err := a.ReadFile("after", 16)
	if err != nil || string(got) != "hello" {
		t.Fatalf("ReadFile(after) = %q, %v", got, err)
	}
	m, _ := a.Lookup("big.bundle")
	if m.Offset != 512 || m.Size != bigSize {
		t.Fatalf("big.bundle = %+v", m)
	}
}

func FuzzOpen(f *testing.F) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: "repositories/x.toml", Typeflag: tar.TypeReg, Size: 3, Mode: 0o644})
	_, _ = tw.Write([]byte("abc"))
	_ = tw.Close()
	f.Add(buf.Bytes())
	f.Add([]byte{})
	f.Add(make([]byte, 512))
	f.Fuzz(func(t *testing.T, data []byte) {
		a, err := OpenReader(context.Background(), bytes.NewReader(data), int64(len(data)), "fuzz.tar", Options{MaxEntries: 1000})
		if err != nil {
			return
		}
		defer a.Close()
		for _, m := range a.Members() {
			if _, err := CleanName(m.Name); err != nil || m.Name == "" {
				t.Fatalf("unsafe member name accepted: %q", m.Name)
			}
			if m.Offset < 0 || m.Offset+m.Size > a.Size() {
				t.Fatalf("member out of bounds: %+v (archive %d)", m, a.Size())
			}
			if m.Kind == KindFile {
				if _, err := a.ReadFile(m.Name, 1<<20); err != nil && !errors.Is(err, ErrTooLarge) {
					t.Fatalf("ReadFile(%q): %v", m.Name, err)
				}
			}
		}
	})
}
