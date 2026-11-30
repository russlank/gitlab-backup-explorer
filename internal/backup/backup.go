// Package backup interprets the contents of an indexed GitLab backup archive:
// metadata, repository layout, manifests and refs files.
package backup

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/russlank/gitlab-backup-explorer/internal/archive"
)

// Size limits for small metadata members.
const (
	MaxInfoSize     = 1 << 20  // backup_information.yml
	MaxManifestSize = 1 << 20  // one manifest
	MaxRefsSize     = 64 << 20 // one refs file
)

// Layout is the repository layout found in the archive.
type Layout string

const (
	LayoutManifest Layout = "manifest" // GitLab 16.x and later (TOML manifests)
	LayoutPointer  Layout = "pointer"  // LATEST pointer files
	LayoutLegacy   Layout = "legacy"   // bundles directly under repository paths
	LayoutNone     Layout = "none"     // no repository data (skipped or server-side)
	LayoutUnknown  Layout = "unknown"
)

// Kind is the kind of repository.
type Kind string

const (
	KindProject   Kind = "project"
	KindWiki      Kind = "wiki"
	KindDesign    Kind = "design"
	KindSnippet   Kind = "snippet"
	KindGroupWiki Kind = "group_wiki"
	KindPool      Kind = "pool"
	KindUnknown   Kind = "unknown"
)

// Kinds lists all kinds in display order.
var Kinds = []Kind{KindProject, KindWiki, KindDesign, KindSnippet, KindGroupWiki, KindPool, KindUnknown}

// State is the data state of a repository.
type State string

const (
	StateOK          State = "ok"           // repository data present
	StateEmpty       State = "empty"        // backed up as empty: no bundle
	StateNonExistent State = "non-existent" // recorded as never created
	StateMissingData State = "missing-data" // expected data is not in the archive
	StateInvalid     State = "invalid"      // manifest unreadable
	StateOrphan      State = "orphan"       // set by the catalog: data without a database entry
)

// States lists all states in display order.
var States = []State{StateOK, StateEmpty, StateNonExistent, StateMissingData, StateInvalid, StateOrphan}

// Repo is one repository found in the archive.
type Repo struct {
	Storage      string         `json:"storage"`
	DiskPath     string         `json:"disk_path"` // relative path without ".git", for example "@hashed/ab/cd/<sha256>.wiki"
	Kind         Kind           `json:"kind"`
	State        State          `json:"state"`
	ManifestPath string         `json:"manifest_path,omitempty"`
	Manifest     *Manifest      `json:"manifest,omitempty"`
	Steps        []ResolvedStep `json:"steps,omitempty"`
	Unsupported  string         `json:"unsupported,omitempty"` // non-empty when recovery cannot be planned
	Issues       []string       `json:"issues,omitempty"`
	BundleSize   int64          `json:"bundle_size"`
}

// ID is the repository identity: storage plus disk path.
func (r Repo) ID() string { return r.Storage + ":" + r.DiskPath }

// ResolvedStep is a manifest step with its archive members.
type ResolvedStep struct {
	Bundle *archive.Member `json:"bundle,omitempty"` // nil when absent
	Refs   *archive.Member `json:"refs,omitempty"`
	Hooks  *archive.Member `json:"hooks,omitempty"`
	Step   Step            `json:"paths"`
}

// Component is a non-repository part of the backup (database dump, uploads, ...).
type Component struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// Backup is the interpreted archive.
type Backup struct {
	Info        Info        `json:"info"`
	InfoError   string      `json:"info_error,omitempty"`
	Layout      Layout      `json:"layout"`
	BackupID    string      `json:"backup_id"`
	Repos       []Repo      `json:"-"`
	Components  []Component `json:"components"`
	DumpPaths   []string    `json:"dump_paths,omitempty"`
	Incremental bool        `json:"incremental"`
	Warnings    []string    `json:"warnings,omitempty"`
}

// Read interprets an indexed archive. It fails only on I/O errors or
// cancellation; format problems become warnings, repository issues or an
// unknown layout.
func Read(ctx context.Context, a *archive.Archive) (*Backup, error) {
	b := &Backup{Layout: LayoutUnknown}
	if data, err := a.ReadFile("backup_information.yml", MaxInfoSize); err != nil {
		b.InfoError = err.Error()
		b.Warnings = append(b.Warnings, "backup_information.yml: "+err.Error())
	} else if info, err := ParseInfo(data); err != nil {
		b.InfoError = err.Error()
		b.Warnings = append(b.Warnings, err.Error())
	} else {
		b.Info = info
	}
	b.Incremental = b.Info.Incremental()
	for _, p := range a.Problems() {
		b.Warnings = append(b.Warnings, fmt.Sprintf("archive entry %q rejected: %s", p.Name, p.Reason))
	}
	collectComponents(a, b)

	manifests := a.WithPrefix("repositories/manifests/")
	switch {
	case hasFile(manifests, ".toml"):
		b.Layout = LayoutManifest
		if err := readManifestLayout(ctx, a, b, manifests); err != nil {
			return nil, err
		}
	case hasSuffixUnder(a, "repositories/", "/LATEST"):
		b.Layout = LayoutPointer
	case hasSuffixUnder(a, "repositories/", ".bundle"):
		b.Layout = LayoutLegacy
	case b.Info.SkippedComponent("repositories") || b.Info.RepositoriesServerSide:
		b.Layout = LayoutNone
	}
	switch b.Layout {
	case LayoutPointer, LayoutLegacy:
		b.Warnings = append(b.Warnings, fmt.Sprintf("repository layout %q (older GitLab) is not supported yet", b.Layout))
	case LayoutUnknown:
		b.Warnings = append(b.Warnings, "no recognizable repository layout in the archive")
	}
	if b.Info.RepositoriesServerSide {
		b.Warnings = append(b.Warnings, "repositories were backed up server-side (object storage); their data is not in this archive")
	}
	if b.Incremental {
		b.Warnings = append(b.Warnings, "incremental backup: recovery needs the full backup chain and is not supported yet")
	}
	return b, nil
}

func collectComponents(a *archive.Archive, b *Backup) {
	for _, m := range a.Members() {
		if m.Kind != archive.KindFile {
			continue
		}
		switch {
		case strings.HasPrefix(m.Name, "db/") && strings.HasSuffix(m.Name, ".sql.gz"):
			b.DumpPaths = append(b.DumpPaths, m.Name)
			b.Components = append(b.Components, Component{Name: "db", Path: m.Name, Size: m.Size})
		case !strings.Contains(m.Name, "/") && strings.HasSuffix(m.Name, ".tar.gz"):
			b.Components = append(b.Components, Component{Name: strings.TrimSuffix(m.Name, ".tar.gz"), Path: m.Name, Size: m.Size})
		}
	}
	sort.Strings(b.DumpPaths)
	sort.Slice(b.Components, func(i, j int) bool { return b.Components[i].Path < b.Components[j].Path })
}

func hasFile(ms []archive.Member, suffix string) bool {
	for _, m := range ms {
		if m.Kind == archive.KindFile && strings.HasSuffix(m.Name, suffix) {
			return true
		}
	}
	return false
}

func hasSuffixUnder(a *archive.Archive, prefix, suffix string) bool {
	for _, m := range a.Members() {
		if m.Kind == archive.KindFile && strings.HasPrefix(m.Name, prefix) && strings.HasSuffix(m.Name, suffix) {
			return true
		}
	}
	return false
}

// manifestKey identifies a manifest candidate: storage, disk path, backup id.
type manifestKey struct{ storage, disk, id string }

func readManifestLayout(ctx context.Context, a *archive.Archive, b *Backup, manifests []archive.Member) error {
	byRepo := map[[2]string][]manifestKey{}
	paths := map[manifestKey]string{}
	for _, m := range manifests {
		if m.Kind != archive.KindFile || !strings.HasSuffix(m.Name, ".toml") {
			continue
		}
		k, ok := parseManifestPath(m.Name)
		if !ok {
			b.Warnings = append(b.Warnings, fmt.Sprintf("unexpected manifest path %q ignored", m.Name))
			continue
		}
		if strings.HasPrefix(k.id, "+") { // "+latest.toml": mutable pointer, not a snapshot
			continue
		}
		repo := [2]string{k.storage, k.disk}
		byRepo[repo] = append(byRepo[repo], k)
		paths[k] = m.Name
	}

	b.BackupID = selectBackupID(a, b.Info, byRepo)
	keys := make([][2]string, 0, len(byRepo))
	for k := range byRepo {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	for n, repoKey := range keys {
		if n%256 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		repo := Repo{Storage: repoKey[0], DiskPath: repoKey[1], Kind: KindFromDiskPath(repoKey[1])}
		var chosen *manifestKey
		for _, k := range byRepo[repoKey] {
			if k.id == b.BackupID {
				k := k
				chosen = &k
			}
		}
		if chosen == nil {
			repo.State = StateMissingData
			repo.Issues = append(repo.Issues, fmt.Sprintf("no manifest for backup %s", b.BackupID))
			b.Repos = append(b.Repos, repo)
			continue
		}
		repo.ManifestPath = paths[*chosen]
		data, err := a.ReadFile(repo.ManifestPath, MaxManifestSize)
		if err != nil {
			repo.State = StateInvalid
			repo.Issues = append(repo.Issues, err.Error())
			b.Repos = append(b.Repos, repo)
			continue
		}
		man, err := ParseManifest(data)
		if err != nil {
			repo.State = StateInvalid
			repo.Issues = append(repo.Issues, err.Error())
			b.Repos = append(b.Repos, repo)
			continue
		}
		repo.Manifest = man
		resolveRepo(a, &repo)
		b.Repos = append(b.Repos, repo)
	}
	return nil
}

// selectBackupID picks the snapshot to use: the metadata's backup id, else
// the single id found in repositories/backup_ids/ or in the manifests.
func selectBackupID(a *archive.Archive, info Info, byRepo map[[2]string][]manifestKey) string {
	if info.BackupID != "" {
		return info.BackupID
	}
	ids := map[string]bool{}
	for _, m := range a.WithPrefix("repositories/backup_ids/") {
		if m.Kind == archive.KindFile {
			ids[path.Base(m.Name)] = true
		}
	}
	if len(ids) == 0 {
		for _, ks := range byRepo {
			for _, k := range ks {
				ids[k.id] = true
			}
		}
	}
	if len(ids) == 1 {
		for id := range ids {
			return id
		}
	}
	return ""
}

// parseManifestPath splits "repositories/manifests/<storage>/<disk>.git/<id>.toml".
func parseManifestPath(name string) (manifestKey, bool) {
	rest := strings.TrimPrefix(name, "repositories/manifests/")
	storage, rest, ok := strings.Cut(rest, "/")
	if !ok || storage == "" {
		return manifestKey{}, false
	}
	dir, file := path.Split(rest)
	dir = strings.TrimSuffix(dir, "/")
	if !strings.HasSuffix(dir, ".git") || !strings.HasSuffix(file, ".toml") {
		return manifestKey{}, false
	}
	disk := strings.TrimSuffix(dir, ".git")
	id := strings.TrimSuffix(file, ".toml")
	if disk == "" || id == "" {
		return manifestKey{}, false
	}
	return manifestKey{storage: storage, disk: disk, id: id}, true
}

// KindFromDiskPath derives the repository kind from its disk path.
func KindFromDiskPath(disk string) Kind {
	switch {
	case strings.HasPrefix(disk, "@snippets/"):
		return KindSnippet
	case strings.HasPrefix(disk, "@pools/"):
		return KindPool
	case strings.HasPrefix(disk, "@groups/"):
		if strings.HasSuffix(disk, ".wiki") {
			return KindGroupWiki
		}
		return KindUnknown
	case strings.HasSuffix(disk, ".wiki"):
		return KindWiki
	case strings.HasSuffix(disk, ".design"):
		return KindDesign
	default:
		return KindProject
	}
}

func resolveRepo(a *archive.Archive, r *Repo) {
	m := r.Manifest
	if len(m.UnknownKeys) > 0 {
		r.Issues = append(r.Issues, "manifest has unknown keys: "+strings.Join(m.UnknownKeys, ", "))
	}
	switch {
	case m.NonExistent:
		r.State = StateNonExistent
	case m.Empty:
		r.State = StateEmpty
	default:
		r.State = StateOK
	}
	for i, s := range m.Steps {
		rs := ResolvedStep{Step: s}
		var bad bool
		rs.Bundle, bad = member(a, s.BundlePath, r, i, "bundle")
		if bad {
			r.State = StateInvalid
		}
		rs.Refs, bad = member(a, s.RefPath, r, i, "refs")
		if bad {
			r.State = StateInvalid
		}
		rs.Hooks, _ = member(a, s.CustomHooksPath, r, i, "custom hooks")
		r.Steps = append(r.Steps, rs)
	}
	if r.State == StateOK {
		last := len(r.Steps) - 1
		switch {
		case last < 0:
			r.State = StateMissingData
			r.Issues = append(r.Issues, "manifest has no steps")
		case r.Steps[last].Refs == nil:
			r.State = StateMissingData
			r.Issues = append(r.Issues, "refs file missing from the archive")
		}
		for _, s := range r.Steps {
			if s.Bundle == nil && s.Step.BundlePath != "" && r.State == StateOK {
				r.State = StateMissingData
				r.Issues = append(r.Issues, "bundle missing from the archive")
			}
			if s.Bundle != nil {
				r.BundleSize += s.Bundle.Size
			}
		}
	}
	switch {
	case r.State == StateNonExistent || r.State == StateInvalid:
	case len(m.Steps) > 1:
		r.Unsupported = fmt.Sprintf("incremental chain with %d steps", len(m.Steps))
	case m.ObjectFormat != "" && m.ObjectFormat != "sha1":
		r.Unsupported = fmt.Sprintf("object format %q", m.ObjectFormat)
	case r.State == StateOK && m.ObjectFormat == "":
		r.Unsupported = "object format not recorded"
	}
}

// member resolves a manifest path (relative to repositories/) to an archive
// member. It reports bad=true for paths that are unsafe; a missing member
// returns nil without bad.
func member(a *archive.Archive, rel string, r *Repo, step int, what string) (*archive.Member, bool) {
	if rel == "" {
		return nil, false
	}
	clean, err := archive.CleanName(rel)
	if err != nil || clean == "" || clean != rel {
		r.Issues = append(r.Issues, fmt.Sprintf("step %d: unsafe %s path rejected", step+1, what))
		return nil, true
	}
	m, ok := a.Lookup("repositories/" + clean)
	if !ok || m.Kind != archive.KindFile {
		return nil, false
	}
	return &m, false
}
