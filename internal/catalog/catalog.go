package catalog

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"

	"github.com/russlank/gitlab-backup-explorer/internal/backup"
)

// Entry is one repository known to the database.
type Entry struct {
	Kind      backup.Kind `json:"kind"`
	Storage   string      `json:"storage"`
	DiskPath  string      `json:"disk_path"`
	ProjectID int64       `json:"project_id,omitempty"`
	SnippetID int64       `json:"snippet_id,omitempty"`
	GroupID   int64       `json:"group_id,omitempty"`
	FullPath  string      `json:"full_path,omitempty"` // project or group path; "" for snippets
	Source    string      `json:"source"`              // how the entry was derived
}

// Key returns the identity used to match archive repositories.
func (e Entry) Key() string { return e.Storage + ":" + e.DiskPath }

// Catalog is the mapping read from the dump.
type Catalog struct {
	Entries  map[string]Entry // by Key
	Tables   []string         // wanted tables found in the dump
	Problems []string         // rows that could not be mapped (no secrets, no row data)
}

// Tables and columns read from the dump. Required tables must be present.
var (
	requiredTables = map[string][]string{
		"shards":               {"id", "name"},
		"project_repositories": {"shard_id", "disk_path", "project_id"},
		"routes":               {"source_id", "source_type", "path"},
	}
	optionalTables = map[string][]string{
		"snippet_repositories":    {"shard_id", "snippet_id", "disk_path"},
		"group_wiki_repositories": {"shard_id", "group_id", "disk_path"},
	}
)

type projectRow struct {
	shard, project int64
	disk           string
}

type groupWikiRow struct {
	shard, group int64
	disk         string
}

type snippetRow struct {
	shard, snippet int64
	disk           string
}

// Load reads the mapping from a plain-SQL dump stream.
func Load(ctx context.Context, r io.Reader) (*Catalog, error) {
	want := map[string][]string{}
	for t, c := range requiredTables {
		want[t] = c
	}
	for t, c := range optionalTables {
		want[t] = c
	}
	shards := map[int64]string{}
	routes := map[string]map[int64]string{} // source_type -> id -> path
	var projects []projectRow
	var snippets []snippetRow
	var groupWikis []groupWikiRow

	found, err := ScanCopy(ctx, r, want, func(table string, v []Value) error {
		switch table {
		case "shards":
			id, err := intValue(v[0])
			if err != nil {
				return fmt.Errorf("shards: %w", err)
			}
			shards[id] = v[1].S
		case "routes":
			id, err := intValue(v[0])
			if err != nil {
				return fmt.Errorf("routes: %w", err)
			}
			if routes[v[1].S] == nil {
				routes[v[1].S] = map[int64]string{}
			}
			routes[v[1].S][id] = v[2].S
		case "project_repositories":
			shard, err1 := intValue(v[0])
			id, err2 := intValue(v[2])
			if err1 != nil || err2 != nil || v[1].Null {
				return fmt.Errorf("project_repositories: malformed row")
			}
			projects = append(projects, projectRow{shard: shard, project: id, disk: v[1].S})
		case "snippet_repositories":
			shard, err1 := intValue(v[0])
			id, err2 := intValue(v[1])
			if err1 != nil || err2 != nil || v[2].Null {
				return fmt.Errorf("snippet_repositories: malformed row")
			}
			snippets = append(snippets, snippetRow{shard: shard, snippet: id, disk: v[2].S})
		case "group_wiki_repositories":
			shard, err1 := intValue(v[0])
			id, err2 := intValue(v[1])
			if err1 != nil || err2 != nil || v[2].Null {
				return fmt.Errorf("group_wiki_repositories: malformed row")
			}
			groupWikis = append(groupWikis, groupWikiRow{shard: shard, group: id, disk: v[2].S})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	c := &Catalog{Entries: map[string]Entry{}}
	for t := range found {
		c.Tables = append(c.Tables, t)
	}
	sort.Strings(c.Tables)
	for t := range requiredTables {
		if !found[t] {
			return nil, fmt.Errorf("dump has no %s table: name mapping unavailable", t)
		}
	}

	add := func(e Entry) {
		k := e.Key()
		if prev, dup := c.Entries[k]; dup {
			c.Problems = append(c.Problems, fmt.Sprintf("disk path %s claimed by %s and %s; both left unmapped", k, describe(prev), describe(e)))
			e.FullPath, e.ProjectID, e.SnippetID, e.GroupID = "", 0, 0, 0
			e.Source = "conflict"
		}
		c.Entries[k] = e
	}
	storage := func(shard int64, what string) string {
		name, ok := shards[shard]
		if !ok {
			c.Problems = append(c.Problems, fmt.Sprintf("%s: unknown shard id %d", what, shard))
			return "shard-" + strconv.FormatInt(shard, 10)
		}
		return name
	}
	for _, p := range projects {
		what := "project " + strconv.FormatInt(p.project, 10)
		full, ok := routes["Project"][p.project]
		if !ok {
			c.Problems = append(c.Problems, what+": no route (full path unknown)")
		}
		st := storage(p.shard, what)
		add(Entry{Kind: backup.KindProject, Storage: st, DiskPath: p.disk, ProjectID: p.project, FullPath: full, Source: "project_repositories, routes"})
		add(Entry{Kind: backup.KindWiki, Storage: st, DiskPath: p.disk + ".wiki", ProjectID: p.project, FullPath: full, Source: "project disk path + .wiki"})
		add(Entry{Kind: backup.KindDesign, Storage: st, DiskPath: p.disk + ".design", ProjectID: p.project, FullPath: full, Source: "project disk path + .design"})
	}
	for _, s := range snippets {
		what := "snippet " + strconv.FormatInt(s.snippet, 10)
		add(Entry{Kind: backup.KindSnippet, Storage: storage(s.shard, what), DiskPath: s.disk, SnippetID: s.snippet, Source: "snippet_repositories"})
	}
	for _, g := range groupWikis {
		what := "group " + strconv.FormatInt(g.group, 10)
		full, ok := routes["Namespace"][g.group]
		if !ok {
			c.Problems = append(c.Problems, what+": no route (full path unknown)")
		}
		add(Entry{Kind: backup.KindGroupWiki, Storage: storage(g.shard, what), DiskPath: g.disk, GroupID: g.group, FullPath: full, Source: "group_wiki_repositories, routes"})
	}
	sort.Strings(c.Problems)
	return c, nil
}

func describe(e Entry) string {
	switch {
	case e.ProjectID != 0:
		return fmt.Sprintf("%s of project %d", e.Kind, e.ProjectID)
	case e.SnippetID != 0:
		return fmt.Sprintf("snippet %d", e.SnippetID)
	case e.GroupID != 0:
		return fmt.Sprintf("group wiki %d", e.GroupID)
	}
	return string(e.Kind)
}

func intValue(v Value) (int64, error) {
	if v.Null {
		return 0, fmt.Errorf("unexpected NULL")
	}
	n, err := strconv.ParseInt(v.S, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("not an integer")
	}
	return n, nil
}
