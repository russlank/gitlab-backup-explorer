package recovery

import (
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"unicode/utf8"
)

// windowsReserved are device names that cannot be file names on Windows,
// with or without an extension. They are rejected on every platform so an
// output tree is portable.
var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// CheckRelPath validates a relative output path derived from backup data
// (project paths from the database dump are untrusted).
func CheckRelPath(p string) error {
	if p == "" {
		return errors.New("empty path")
	}
	if !utf8.ValidString(p) {
		return errors.New("path is not valid UTF-8")
	}
	if strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\:") {
		return errors.New("absolute path, drive letter or backslash")
	}
	for _, seg := range strings.Split(p, "/") {
		switch {
		case seg == "" || seg == "." || seg == "..":
			return fmt.Errorf("invalid path segment %q", seg)
		case strings.HasPrefix(seg, "-"):
			return fmt.Errorf("segment %q starts with '-'", seg)
		case strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " "):
			return fmt.Errorf("segment %q ends with a dot or space", seg)
		case len(seg) > 255:
			return fmt.Errorf("segment longer than 255 bytes")
		case strings.HasPrefix(seg, ".glbe-staging-"):
			return fmt.Errorf("segment %q is reserved", seg)
		}
		base := strings.ToUpper(seg)
		if i := strings.IndexByte(base, '.'); i >= 0 {
			base = base[:i]
		}
		if windowsReserved[base] {
			return fmt.Errorf("segment %q is a reserved device name", seg)
		}
		for _, r := range seg {
			if r < 0x20 || r == 0x7f || strings.ContainsRune(`<>"|?*`, r) {
				return fmt.Errorf("segment %q contains a forbidden character", seg)
			}
		}
	}
	return nil
}

// target is a planned output path for one repository.
type target struct {
	index int
	rel   string
}

// assignTargets validates paths and detects collisions, including
// case-insensitive ones and paths nested inside another target. It returns
// an error message per index for the targets that must not be written.
func assignTargets(ts []target) map[int]string {
	problems := map[int]string{}
	byKey := map[string][]int{}
	for _, t := range ts {
		if err := CheckRelPath(t.rel); err != nil {
			problems[t.index] = "unsafe output path: " + err.Error()
			continue
		}
		key := strings.ToLower(t.rel)
		byKey[key] = append(byKey[key], t.index)
	}
	rel := map[int]string{}
	for _, t := range ts {
		rel[t.index] = t.rel
	}
	for _, idx := range byKey {
		if len(idx) > 1 {
			sort.Ints(idx)
			for _, i := range idx {
				problems[i] = "output path collides (case-insensitively) with another selected repository"
			}
		}
	}
	// A target inside another target's directory.
	for key, idx := range byKey {
		for dir := path.Dir(key); dir != "."; dir = path.Dir(dir) {
			if other, ok := byKey[dir]; ok {
				for _, i := range append(append([]int{}, idx...), other...) {
					problems[i] = "output path is nested inside another selected repository"
				}
			}
		}
	}
	return problems
}
