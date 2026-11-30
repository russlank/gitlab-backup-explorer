// Package inventory combines the archive index, the backup layout and the
// database catalog into one sorted list of repositories with names.
package inventory

import (
	"compress/gzip"
	"context"
	"fmt"
	"path"
	"sort"
	"strconv"
	"time"

	"github.com/russlank/gitlab-backup-explorer/internal/archive"
	"github.com/russlank/gitlab-backup-explorer/internal/backup"
	"github.com/russlank/gitlab-backup-explorer/internal/catalog"
)

// CatalogStatus describes whether names could be mapped.
type CatalogStatus string

const (
	CatalogLoaded  CatalogStatus = "loaded"
	CatalogMissing CatalogStatus = "missing" // no dump in the archive
	CatalogFailed  CatalogStatus = "failed"  // dump present but unreadable or incomplete
	CatalogSkipped CatalogStatus = "skipped" // not requested
)

// Repository is one repository with its database identity, if known.
type Repository struct {
	backup.Repo
	ProjectID int64  `json:"project_id,omitempty"`
	SnippetID int64  `json:"snippet_id,omitempty"`
	GroupID   int64  `json:"group_id,omitempty"`
	FullPath  string `json:"full_path,omitempty"`
	Mapping   string `json:"mapping,omitempty"` // evidence for the name mapping
	InArchive bool   `json:"in_archive"`
}

// DisplayName is a human name: the full path (with a kind suffix), a
// snippet label, or the disk path when unmapped.
func (r Repository) DisplayName() string {
	switch {
	case r.Kind == backup.KindSnippet && r.SnippetID != 0:
		return "snippet/" + strconv.FormatInt(r.SnippetID, 10)
	case r.FullPath == "":
		return r.DiskPath
	case r.Kind == backup.KindWiki || r.Kind == backup.KindGroupWiki:
		return r.FullPath + " (wiki)"
	case r.Kind == backup.KindDesign:
		return r.FullPath + " (design)"
	}
	return r.FullPath
}

// OutputPath is the relative destination that extraction will use
// (before sanitization): "<full>.git", "<full>.wiki.git", "<full>.design.git",
// "snippets/<id>.git" or "_unmapped/<storage>/<disk>.git".
func (r Repository) OutputPath() string {
	switch {
	case r.Kind == backup.KindSnippet && r.SnippetID != 0:
		return "snippets/" + strconv.FormatInt(r.SnippetID, 10) + ".git"
	case r.FullPath == "":
		return path.Join("_unmapped", r.Storage, r.DiskPath) + ".git"
	case r.Kind == backup.KindWiki || r.Kind == backup.KindGroupWiki:
		return r.FullPath + ".wiki.git"
	case r.Kind == backup.KindDesign:
		return r.FullPath + ".design.git"
	}
	return r.FullPath + ".git"
}

// Inventory is the loaded backup.
type Inventory struct {
	Archive       *archive.Archive
	Backup        *backup.Backup
	Repos         []Repository
	CatalogStatus CatalogStatus
	CatalogError  string
	CatalogTables []string
	Warnings      []string
	Timings       map[string]time.Duration
}

// Options configure Load.
type Options struct {
	SkipCatalog bool
	Archive     archive.Options
}

// Load opens and interprets a backup archive. Close the returned inventory.
func Load(ctx context.Context, archivePath string, opts Options) (*Inventory, error) {
	t0 := time.Now()
	a, err := archive.Open(ctx, archivePath, opts.Archive)
	if err != nil {
		return nil, err
	}
	inv := &Inventory{Archive: a, Timings: map[string]time.Duration{"index": time.Since(t0)}}
	t1 := time.Now()
	b, err := backup.Read(ctx, a)
	if err != nil {
		a.Close()
		return nil, err
	}
	inv.Backup = b
	inv.Warnings = append(inv.Warnings, b.Warnings...)
	inv.Timings["layout"] = time.Since(t1)

	var cat *catalog.Catalog
	t2 := time.Now()
	switch {
	case opts.SkipCatalog:
		inv.CatalogStatus = CatalogSkipped
	case !hasDump(b):
		inv.CatalogStatus = CatalogMissing
		inv.Warnings = append(inv.Warnings, "no database dump in the archive: names unavailable; select by --disk-path or --all")
	default:
		cat, err = loadCatalog(ctx, a, mainDump(b))
		if err != nil {
			if ctx.Err() != nil {
				a.Close()
				return nil, ctx.Err()
			}
			inv.CatalogStatus = CatalogFailed
			inv.CatalogError = err.Error()
			inv.Warnings = append(inv.Warnings, "database dump: "+err.Error()+"; names unavailable")
		} else {
			inv.CatalogStatus = CatalogLoaded
			inv.CatalogTables = cat.Tables
			inv.Warnings = append(inv.Warnings, cat.Problems...)
		}
	}
	inv.Timings["catalog"] = time.Since(t2)
	inv.Repos = merge(b, cat)
	return inv, nil
}

// Close releases the archive.
func (inv *Inventory) Close() error { return inv.Archive.Close() }

func hasDump(b *backup.Backup) bool { return mainDump(b) != "" }

func mainDump(b *backup.Backup) string {
	for _, p := range b.DumpPaths {
		if p == "db/database.sql.gz" {
			return p
		}
	}
	if len(b.DumpPaths) > 0 {
		return b.DumpPaths[0]
	}
	return ""
}

func loadCatalog(ctx context.Context, a *archive.Archive, name string) (*catalog.Catalog, error) {
	r, _, err := a.Open(name)
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	defer gz.Close()
	return catalog.Load(ctx, gz)
}

func merge(b *backup.Backup, cat *catalog.Catalog) []Repository {
	var out []Repository
	matched := map[string]bool{}
	for _, r := range b.Repos {
		repo := Repository{Repo: r, InArchive: true}
		if cat != nil {
			if e, ok := cat.Entries[r.ID()]; ok {
				matched[r.ID()] = true
				repo.ProjectID, repo.SnippetID, repo.GroupID = e.ProjectID, e.SnippetID, e.GroupID
				repo.FullPath, repo.Mapping = e.FullPath, e.Source
				if e.Kind != r.Kind {
					repo.Issues = append(repo.Issues, fmt.Sprintf("database kind %s differs from path kind %s", e.Kind, r.Kind))
				}
			} else if r.State == backup.StateOK || r.State == backup.StateEmpty {
				repo.State = backup.StateOrphan
				repo.Issues = append(repo.Issues, "no database entry for this repository")
			}
		}
		out = append(out, repo)
	}
	// Database entries without archive data: projects, snippets and group
	// wikis are expected in every backup that includes repositories. Missing
	// project wikis and designs are normal (never created).
	if cat != nil && b.Layout == backup.LayoutManifest && !b.Info.RepositoriesServerSide {
		for k, e := range cat.Entries {
			if matched[k] || e.Kind == backup.KindWiki || e.Kind == backup.KindDesign || e.Source == "conflict" {
				continue
			}
			out = append(out, Repository{
				Repo: backup.Repo{Storage: e.Storage, DiskPath: e.DiskPath, Kind: e.Kind, State: backup.StateMissingData,
					Issues: []string{"in the database but not in the archive"}},
				ProjectID: e.ProjectID, SnippetID: e.SnippetID, GroupID: e.GroupID, FullPath: e.FullPath, Mapping: e.Source,
			})
		}
	}
	Sort(out)
	return out
}

// Sort orders repositories deterministically: kind, full path (mapped
// first), storage, disk path.
func Sort(rs []Repository) {
	order := map[backup.Kind]int{}
	for i, k := range backup.Kinds {
		order[k] = i
	}
	sort.SliceStable(rs, func(i, j int) bool {
		a, b := rs[i], rs[j]
		if order[a.Kind] != order[b.Kind] {
			return order[a.Kind] < order[b.Kind]
		}
		if (a.FullPath == "") != (b.FullPath == "") {
			return a.FullPath != ""
		}
		if a.FullPath != b.FullPath {
			return a.FullPath < b.FullPath
		}
		if a.SnippetID != b.SnippetID {
			return a.SnippetID < b.SnippetID
		}
		if a.Storage != b.Storage {
			return a.Storage < b.Storage
		}
		return a.DiskPath < b.DiskPath
	})
}

// Refs reads the final refs file of a repository (nil when it has none).
func (inv *Inventory) Refs(r Repository) ([]backup.Ref, string, error) {
	if len(r.Steps) == 0 {
		return nil, "", nil
	}
	m := r.Steps[len(r.Steps)-1].Refs
	if m == nil {
		return nil, "", nil
	}
	data, err := inv.Archive.ReadFile(m.Name, backup.MaxRefsSize)
	if err != nil {
		return nil, "", err
	}
	return backup.ParseRefs(data)
}

// Counts summarizes repositories by kind and state.
type Counts struct {
	Total   int                                  `json:"total"`
	ByKind  map[backup.Kind]int                  `json:"by_kind"`
	ByState map[backup.State]int                 `json:"by_state"`
	Matrix  map[backup.Kind]map[backup.State]int `json:"by_kind_and_state"`
	Mapped  int                                  `json:"mapped"`
	Bytes   int64                                `json:"bundle_bytes"`
}

// Count computes Counts for rs.
func Count(rs []Repository) Counts {
	c := Counts{ByKind: map[backup.Kind]int{}, ByState: map[backup.State]int{}, Matrix: map[backup.Kind]map[backup.State]int{}}
	for _, r := range rs {
		c.Total++
		c.ByKind[r.Kind]++
		c.ByState[r.State]++
		if c.Matrix[r.Kind] == nil {
			c.Matrix[r.Kind] = map[backup.State]int{}
		}
		c.Matrix[r.Kind][r.State]++
		if r.FullPath != "" || r.SnippetID != 0 {
			c.Mapped++
		}
		c.Bytes += r.BundleSize
	}
	return c
}
