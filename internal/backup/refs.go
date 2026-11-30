package backup

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"
)

// Ref is one line of a refs file: "<oid> <name>".
type Ref struct {
	OID  string `json:"oid"`
	Name string `json:"name"`
}

// ParseRefs decodes a refs file. The HEAD line, when present, is returned
// separately; it holds a resolved object ID, not a symbolic target.
func ParseRefs(data []byte) (refs []Ref, head string, err error) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	line := 0
	seen := map[string]bool{}
	for sc.Scan() {
		line++
		text := sc.Text()
		if text == "" {
			continue
		}
		oid, name, ok := strings.Cut(text, " ")
		if !ok || !validOID(oid) || name == "" || strings.ContainsAny(name, " \t\x00") {
			return nil, "", fmt.Errorf("refs line %d: expected '<oid> <refname>'", line)
		}
		if name == "HEAD" {
			if head != "" {
				return nil, "", fmt.Errorf("refs line %d: duplicate HEAD", line)
			}
			head = oid
			continue
		}
		if !strings.HasPrefix(name, "refs/") {
			return nil, "", fmt.Errorf("refs line %d: unexpected ref name outside refs/", line)
		}
		if seen[name] {
			return nil, "", fmt.Errorf("refs line %d: duplicate ref", line)
		}
		seen[name] = true
		refs = append(refs, Ref{OID: oid, Name: name})
	}
	if err := sc.Err(); err != nil {
		return nil, "", fmt.Errorf("refs: %w", err)
	}
	return refs, head, nil
}

func validOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// RefNamespace returns the namespace of a ref for summaries:
// "refs/heads", "refs/tags", "refs/keep-around", "refs/merge-requests", ...
func RefNamespace(name string) string {
	parts := strings.SplitN(name, "/", 3)
	if len(parts) < 3 {
		return name
	}
	return parts[0] + "/" + parts[1]
}
