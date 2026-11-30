package catalog

import (
	"context"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/russlank/gitlab-backup-explorer/internal/backup"
	"github.com/russlank/gitlab-backup-explorer/internal/testfixture"
)

func TestDecodeField(t *testing.T) {
	tests := map[string]Value{
		`plain`:            {S: "plain"},
		`\N`:               {Null: true},
		`a\\N`:             {S: `a\N`},
		`tab\there`:        {S: "tab\there"},
		`nl\nr\rb\bf\fv\v`: {S: "nl\nr\rb\bf\fv\v"},
		`back\\slash`:      {S: `back\slash`},
		`oct\101\0612`:     {S: "octA12"},
		`hex\x41\x4a\xz`:   {S: "hexAJxz"},
		`other\q`:          {S: "otherq"},
		``:                 {S: ""},
	}
	for in, want := range tests {
		got, err := DecodeField([]byte(in))
		if err != nil || got != want {
			t.Errorf("DecodeField(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	if _, err := DecodeField([]byte(`trailing\`)); err == nil {
		t.Error("trailing backslash accepted")
	}
}

func TestParseCopyHeader(t *testing.T) {
	h, err := ParseCopyHeader(`COPY public.routes (id, source_id, "source type", "we""ird") FROM stdin;`)
	if err != nil {
		t.Fatal(err)
	}
	if h.Schema != "public" || h.Table != "routes" || strings.Join(h.Columns, "|") != `id|source_id|source type|we"ird` {
		t.Fatalf("header = %+v", h)
	}
	h, err = ParseCopyHeader(`COPY "Shards" (id) FROM stdin;`)
	if err != nil || h.Schema != "" || h.Table != "Shards" {
		t.Fatalf("header = %+v, %v", h, err)
	}
	for _, bad := range []string{`COPY x FROM stdin;`, `COPY x (a, ) FROM stdin;`, `COPY x (a) TO stdout;`, `COPY "x (a) FROM stdin;`} {
		if _, err := ParseCopyHeader(bad); err == nil {
			t.Errorf("ParseCopyHeader(%q) accepted", bad)
		}
	}
}

func TestScanCopyErrors(t *testing.T) {
	want := map[string][]string{"t": {"a"}}
	visit := func(string, []Value) error { return nil }
	tests := map[string]string{
		"wrong width":      "COPY public.t (a, b) FROM stdin;\n1\n\\.\n",
		"missing column":   "COPY public.t (b) FROM stdin;\n1\n\\.\n",
		"unterminated":     "COPY public.t (a) FROM stdin;\n1\n",
		"duplicate table":  "COPY public.t (a) FROM stdin;\n\\.\nCOPY public.t (a) FROM stdin;\n\\.\n",
		"malformed header": "COPY public.t a FROM stdin;\n\\.\n",
	}
	for name, sql := range tests {
		if _, err := ScanCopy(context.Background(), strings.NewReader(sql), want, visit); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Other schemas are not the wanted table; an unterminated unwanted table is still an error.
	found, err := ScanCopy(context.Background(), strings.NewReader("COPY other.t (a) FROM stdin;\nx\n\\.\n"), want, visit)
	if err != nil || found["t"] {
		t.Errorf("other schema: found=%v err=%v", found, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ScanCopy(ctx, strings.NewReader("x\n"), want, visit); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

func TestLoadFromFixtureDump(t *testing.T) {
	spec := testfixture.StandardSpec()
	spec.Projects = append(spec.Projects, testfixture.Project{ID: 7, Path: "odd/name\twith tab", Storage: "second"})
	c, err := Load(context.Background(), strings.NewReader(testfixture.DumpSQL(spec)))
	if err != nil {
		t.Fatal(err)
	}
	// 5 projects x (project, wiki, design) + 1 snippet
	if len(c.Entries) != 16 {
		t.Fatalf("entries = %d", len(c.Entries))
	}
	e, ok := c.Entries["default:"+testfixture.HashedPath(2)+".wiki"]
	if !ok || e.Kind != backup.KindWiki || e.FullPath != "group/sub/beta" || e.ProjectID != 2 {
		t.Errorf("wiki entry = %+v, %v", e, ok)
	}
	if e := c.Entries["second:"+testfixture.HashedPath(7)]; e.FullPath != "odd/name\twith tab" {
		t.Errorf("escaped path = %q", e.FullPath)
	}
	if e := c.Entries["default:"+testfixture.SnippetPath(1)]; e.Kind != backup.KindSnippet || e.SnippetID != 1 {
		t.Errorf("snippet entry = %+v", e)
	}
	if strings.Join(c.Tables, ",") != "project_repositories,routes,shards,snippet_repositories" {
		t.Errorf("tables = %v", c.Tables)
	}
}

func TestLoadProblems(t *testing.T) {
	sql := "COPY public.shards (id, name) FROM stdin;\n1\tdefault\n\\.\n" +
		"COPY public.routes (source_id, source_type, path) FROM stdin;\n1\tProject\ta/b\n\\.\n" +
		"COPY public.project_repositories (shard_id, disk_path, project_id) FROM stdin;\n" +
		"1\t@hashed/x\t1\n1\t@hashed/x\t2\n9\t@hashed/y\t3\n\\.\n"
	c, err := Load(context.Background(), strings.NewReader(sql))
	if err != nil {
		t.Fatal(err)
	}
	if e := c.Entries["default:@hashed/x"]; e.FullPath != "" || e.Source != "conflict" {
		t.Errorf("conflicting disk path kept a name: %+v", e)
	}
	joined := strings.Join(c.Problems, "\n")
	for _, want := range []string{"claimed by", "unknown shard id 9", "project 3: no route"} {
		if !strings.Contains(joined, want) {
			t.Errorf("problems lack %q: %v", want, c.Problems)
		}
	}
	if _, err := Load(context.Background(), strings.NewReader("COPY public.shards (id, name) FROM stdin;\n\\.\n")); err == nil {
		t.Error("dump without required tables accepted")
	}
}

// genReader produces a large dump on the fly without holding it in memory.
type genReader struct {
	rows, n int
	buf     []byte
	sample  func() // called every 10,000 rows while the scan is running
}

func (g *genReader) Read(p []byte) (int, error) {
	for len(g.buf) == 0 {
		switch {
		case g.n == 0:
			g.buf = []byte("COPY public.issues (id, body) FROM stdin;\n")
		case g.n <= g.rows:
			if g.sample != nil && g.n%10_000 == 0 {
				g.sample()
			}
			g.buf = []byte("1\t" + strings.Repeat("y", 2000) + "\n")
		case g.n == g.rows+1:
			g.buf = []byte("\\.\nCOPY public.shards (id, name) FROM stdin;\n1\tdefault\n\\.\n")
		default:
			return 0, io.EOF
		}
		g.n++
	}
	n := copy(p, g.buf)
	g.buf = g.buf[n:]
	return n, nil
}

// TestStreamsLargeDump scans ~200 MB of unrelated rows and checks that the
// live heap stays bounded while the scan runs. Live heap is measured after a
// forced collection, so uncollected garbage (GC timing differs between
// platforms) does not count.
func TestStreamsLargeDump(t *testing.T) {
	if testing.Short() {
		t.Skip("large input")
	}
	live := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	base := live()
	var peak uint64
	g := &genReader{rows: 100_000, sample: func() {
		if l := live(); l > peak {
			peak = l
		}
	}}
	found, err := ScanCopy(context.Background(), g, map[string][]string{"shards": {"id", "name"}}, func(string, []Value) error { return nil })
	if err != nil || !found["shards"] {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if peak == 0 {
		t.Fatal("no samples taken")
	}
	if grown := int64(peak) - int64(base); grown > 8<<20 {
		t.Errorf("live heap grew by %d bytes during the scan", grown)
	}
}

func FuzzScanCopy(f *testing.F) {
	f.Add([]byte("COPY public.shards (id, name) FROM stdin;\n1\tdefault\n\\.\n"))
	f.Add([]byte("COPY public.routes (\"a\", b) FROM stdin;\n\\N\t\\x41\\101\n\\.\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = ScanCopy(context.Background(), strings.NewReader(string(data)),
			map[string][]string{"shards": {"id", "name"}, "routes": {"a"}},
			func(string, []Value) error { return nil })
		_, _ = Load(context.Background(), strings.NewReader(string(data)))
	})
}
