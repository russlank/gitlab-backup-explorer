package backup

import (
	"bufio"
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// Info is the content of backup_information.yml that glbe uses.
type Info struct {
	BackupID               string            `json:"backup_id,omitempty"`
	GitLabVersion          string            `json:"gitlab_version,omitempty"`
	DBVersion              string            `json:"db_version,omitempty"`
	CreatedAt              string            `json:"created_at,omitempty"`
	InstallationType       string            `json:"installation_type,omitempty"`
	TarVersion             string            `json:"tar_version,omitempty"`
	FullBackupID           string            `json:"full_backup_id,omitempty"`
	Skipped                []string          `json:"skipped,omitempty"`
	RepositoriesStorages   []string          `json:"repositories_storages,omitempty"`
	RepositoriesPaths      []string          `json:"repositories_paths,omitempty"`
	SkipRepositoriesPaths  []string          `json:"skip_repositories_paths,omitempty"`
	RepositoriesServerSide bool              `json:"repositories_server_side"`
	Raw                    map[string]string `json:"-"` // every top-level key, Ruby symbol colon removed
}

// Incremental reports whether the metadata describes an incremental backup.
func (i Info) Incremental() bool {
	return i.FullBackupID != "" && i.FullBackupID != i.BackupID
}

// SkippedComponent reports whether a component (for example "repositories"
// or "db") was skipped when the backup was created.
func (i Info) SkippedComponent(name string) bool {
	for _, s := range i.Skipped {
		if s == name {
			return true
		}
	}
	return false
}

// ParseInfo decodes backup_information.yml.
//
// The file is YAML written by Ruby: keys are symbols (":gitlab_version:"),
// and some values are tagged Ruby objects
// ("!ruby/object:ActiveSupport::TimeWithZone" with nested "utc:"). Only the
// flat top-level mapping is needed, so this is a small dedicated parser that
// never instantiates tagged objects: a tagged value is replaced by its nested
// "utc" (or "time") field when present, otherwise left empty.
func ParseInfo(data []byte) (Info, error) {
	raw := map[string]string{}
	var key, tagged string
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimRight(sc.Text(), " \t\r")
		trimmed := strings.TrimSpace(text)
		if trimmed == "" || trimmed == "---" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if text[0] == ' ' || text[0] == '\t' { // nested content of the previous key
			if tagged != "" && raw[tagged] == "" {
				if k, v, ok := splitKV(trimmed); ok && (k == "utc" || k == "time") && !strings.HasPrefix(v, "!") {
					raw[tagged] = unquote(v)
				}
			}
			continue
		}
		k, v, ok := splitKV(text)
		if !ok {
			return Info{}, fmt.Errorf("backup_information.yml line %d: expected 'key: value'", line)
		}
		key = strings.TrimPrefix(k, ":")
		tagged = ""
		if strings.HasPrefix(v, "!") {
			tagged = key
			raw[key] = ""
			continue
		}
		raw[key] = unquote(v)
	}
	if err := sc.Err(); err != nil {
		return Info{}, fmt.Errorf("backup_information.yml: %w", err)
	}
	info := Info{
		BackupID:              raw["backup_id"],
		GitLabVersion:         raw["gitlab_version"],
		DBVersion:             raw["db_version"],
		CreatedAt:             raw["backup_created_at"],
		InstallationType:      raw["installation_type"],
		TarVersion:            raw["tar_version"],
		FullBackupID:          raw["full_backup_id"],
		Skipped:               splitList(raw["skipped"]),
		RepositoriesStorages:  splitList(raw["repositories_storages"]),
		RepositoriesPaths:     splitList(raw["repositories_paths"]),
		SkipRepositoriesPaths: splitList(raw["skip_repositories_paths"]),
		Raw:                   raw,
	}
	if v := raw["repositories_server_side"]; v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Info{}, fmt.Errorf("backup_information.yml: repositories_server_side: %q is not a boolean", v)
		}
		info.RepositoriesServerSide = b
	}
	return info, nil
}

// splitKV splits "key: value" (the key may be a Ruby symbol ":key").
func splitKV(s string) (key, value string, ok bool) {
	start := 0
	if strings.HasPrefix(s, ":") {
		start = 1
	}
	i := strings.Index(s[start:], ":")
	if i < 0 {
		return "", "", false
	}
	i += start
	if i+1 < len(s) && s[i+1] != ' ' && s[i+1] != '\t' {
		return "", "", false
	}
	return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:]), true
}

func unquote(v string) string {
	switch {
	case len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'':
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	case len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"':
		if s, err := strconv.Unquote(v); err == nil {
			return s
		}
		return v[1 : len(v)-1]
	case v == "~" || v == "null":
		return ""
	}
	return v
}

func splitList(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
