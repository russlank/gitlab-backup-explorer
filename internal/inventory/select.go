package inventory

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/russlank/gitlab-backup-explorer/internal/backup"
)

// ErrNoMatch and ErrAmbiguous map to exit code 3.
var (
	ErrNoMatch   = errors.New("no repository matches the selection")
	ErrAmbiguous = errors.New("the selection matches more than one repository")
)

// Selector chooses repositories. Exactly one of Project, ID, SnippetID,
// DiskPath, Match or All selects; Kind, Storage and States narrow.
type Selector struct {
	Project   string
	ID        int64
	SnippetID int64
	DiskPath  string
	Match     string
	All       bool
	Kind      string // "" (command default), "all", or a backup.Kind
	Storage   string
	States    []string
}

// Primaries counts the selecting fields that are set.
func (s Selector) Primaries() int {
	n := 0
	for _, set := range []bool{s.Project != "", s.ID != 0, s.SnippetID != 0, s.DiskPath != "", s.Match != "", s.All} {
		if set {
			n++
		}
	}
	return n
}

// Validate checks the selector; defaultKind applies when Kind is empty.
func (s Selector) Validate() error {
	if s.Primaries() > 1 {
		return errors.New("use only one of --project, --id, --snippet-id, --disk-path, --match, --all")
	}
	if s.Kind != "" && s.Kind != "all" && !validKind(s.Kind) {
		return fmt.Errorf("unknown --kind %q", s.Kind)
	}
	for _, st := range s.States {
		if !validState(st) {
			return fmt.Errorf("unknown --state %q", st)
		}
	}
	if s.Match != "" {
		if _, err := CompileGlob(s.Match); err != nil {
			return err
		}
	}
	if s.Storage != "" && s.DiskPath == "" {
		return errors.New("--storage qualifies --disk-path and cannot be used alone")
	}
	return nil
}

func validKind(k string) bool {
	for _, x := range backup.Kinds {
		if string(x) == k {
			return true
		}
	}
	return false
}

func validState(s string) bool {
	for _, x := range backup.States {
		if string(x) == s {
			return true
		}
	}
	return false
}

// Select returns the matching repositories in inventory order. With no
// primary selector every repository (of the kind) matches.
func Select(rs []Repository, s Selector, defaultKind string) ([]Repository, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	kind := s.Kind
	if kind == "" {
		kind = defaultKind
		switch {
		case s.DiskPath != "":
			kind = "all" // a disk path identifies the kind itself
		case s.SnippetID != 0:
			kind = string(backup.KindSnippet)
		}
	}
	var glob *regexp.Regexp
	if s.Match != "" {
		glob, _ = CompileGlob(s.Match)
	}
	disk := strings.TrimSuffix(s.DiskPath, ".git")
	var out []Repository
	for _, r := range rs {
		if kind != "all" && kind != "" && string(r.Kind) != kind {
			continue
		}
		if len(s.States) > 0 && !contains(s.States, string(r.State)) {
			continue
		}
		switch {
		case s.Project != "" && r.FullPath != s.Project:
			continue
		case s.ID != 0 && r.ProjectID != s.ID:
			continue
		case s.SnippetID != 0 && r.SnippetID != s.SnippetID:
			continue
		case s.DiskPath != "" && (r.DiskPath != disk || (s.Storage != "" && r.Storage != s.Storage)):
			continue
		case glob != nil && (r.FullPath == "" || !glob.MatchString(r.FullPath)):
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// SelectOne returns exactly one repository or ErrNoMatch / ErrAmbiguous
// (with the candidates).
func SelectOne(rs []Repository, s Selector, defaultKind string) (Repository, []Repository, error) {
	if s.Primaries() != 1 || s.All || s.Match != "" {
		return Repository{}, nil, errors.New("select one repository with --project, --id, --snippet-id or --disk-path")
	}
	got, err := Select(rs, s, defaultKind)
	if err != nil {
		return Repository{}, nil, err
	}
	switch len(got) {
	case 0:
		return Repository{}, nil, ErrNoMatch
	case 1:
		return got[0], nil, nil
	}
	return Repository{}, got, ErrAmbiguous
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// CompileGlob converts a slash-aware glob to an anchored regexp: "*" and "?"
// do not cross "/", "**" does. "[...]" classes are not supported.
func CompileGlob(pattern string) (*regexp.Regexp, error) {
	if pattern == "" {
		return nil, errors.New("empty --match pattern")
	}
	if strings.ContainsAny(pattern, "[]{}") {
		return nil, fmt.Errorf("--match %q: only *, ** and ? are supported", pattern)
	}
	var sb strings.Builder
	sb.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c == '*' && i+1 < len(pattern) && pattern[i+1] == '*':
			i++
			if i+1 < len(pattern) && pattern[i+1] == '/' { // "**/" also matches zero directories
				i++
				sb.WriteString("(?:.*/)?")
			} else {
				sb.WriteString(".*")
			}
		case c == '*':
			sb.WriteString("[^/]*")
		case c == '?':
			sb.WriteString("[^/]")
		default:
			sb.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	sb.WriteString("$")
	return regexp.Compile(sb.String())
}
