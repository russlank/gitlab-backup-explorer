// Package catalog reads the repository-to-name mapping from a GitLab
// pg_dump (plain SQL). It never executes SQL: it streams the dump, decodes
// only the COPY ... FROM stdin blocks of the tables it needs, maps columns by
// name from each COPY header, and discards everything else without keeping it.
package catalog

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// MaxRowSize bounds one COPY row of a table that is decoded.
const MaxRowSize = 16 << 20

// Value is a nullable COPY field.
type Value struct {
	S    string
	Null bool
}

// CopyHeader is a parsed "COPY [schema.]table (columns) FROM stdin;" line.
type CopyHeader struct {
	Schema  string
	Table   string
	Columns []string
}

// ScanCopy streams r and calls visit for every row of the wanted tables.
// want maps a table name (schema "public" or unqualified) to the columns the
// caller needs; visit receives the values in that order. It returns the set
// of wanted tables that were found. A wanted table whose header lacks a
// requested column is an error.
func ScanCopy(ctx context.Context, r io.Reader, want map[string][]string, visit func(table string, row []Value) error) (map[string]bool, error) {
	br := bufio.NewReaderSize(r, 1<<20)
	found := map[string]bool{}
	lineNo := 0
	for {
		if lineNo%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return found, err
			}
		}
		line, err := readLine(br, false)
		lineNo++
		if err == io.EOF {
			return found, nil
		}
		if err != nil {
			return found, fmt.Errorf("dump line %d: %w", lineNo, err)
		}
		if !bytes.HasPrefix(line, []byte("COPY ")) {
			continue
		}
		hdr, err := ParseCopyHeader(string(line))
		if err != nil {
			return found, fmt.Errorf("dump line %d: %w", lineNo, err)
		}
		cols, wanted := want[hdr.Table]
		if hdr.Schema != "" && hdr.Schema != "public" {
			wanted = false
		}
		var idx []int
		if wanted {
			if found[hdr.Table] {
				return found, fmt.Errorf("dump line %d: table %s appears twice", lineNo, hdr.Table)
			}
			found[hdr.Table] = true
			idx, err = columnIndexes(hdr, cols)
			if err != nil {
				return found, fmt.Errorf("dump line %d: %w", lineNo, err)
			}
		}
		// Data rows until "\.".
		for {
			if lineNo%4096 == 0 {
				if err := ctx.Err(); err != nil {
					return found, err
				}
			}
			row, err := readLine(br, !wanted)
			lineNo++
			if err == io.EOF {
				return found, fmt.Errorf("dump ends inside COPY data of %s", hdr.Table)
			}
			if err != nil {
				return found, fmt.Errorf("dump line %d: %w", lineNo, err)
			}
			if string(row) == `\.` {
				break
			}
			if !wanted {
				continue
			}
			values, err := decodeRow(row, len(hdr.Columns), idx)
			if err != nil {
				return found, fmt.Errorf("dump line %d (%s): %w", lineNo, hdr.Table, err)
			}
			if err := visit(hdr.Table, values); err != nil {
				return found, err
			}
		}
	}
}

var errLongLine = errors.New("row exceeds the size limit")

// readLine returns the next line without its newline. With discard=true a
// long line is skipped in chunks; only its first bytes are returned (enough
// to recognize "\.").
func readLine(br *bufio.Reader, discard bool) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		switch {
		case err == nil:
			if buf == nil {
				return trimNL(chunk), nil
			}
			buf = append(buf, chunk...)
			return trimNL(buf), nil
		case errors.Is(err, bufio.ErrBufferFull):
			if discard {
				if buf == nil {
					buf = []byte{'x'} // a long line is never "\."
				}
				continue
			}
			if len(buf)+len(chunk) > MaxRowSize {
				return nil, errLongLine
			}
			buf = append(buf, chunk...)
		case err == io.EOF:
			if len(chunk) == 0 && len(buf) == 0 {
				return nil, io.EOF
			}
			return append(buf, chunk...), nil
		default:
			return nil, err
		}
	}
}

func trimNL(b []byte) []byte {
	b = bytes.TrimSuffix(b, []byte("\n"))
	return bytes.TrimSuffix(b, []byte("\r"))
}

func columnIndexes(hdr CopyHeader, cols []string) ([]int, error) {
	pos := make(map[string]int, len(hdr.Columns))
	for i, c := range hdr.Columns {
		pos[c] = i
	}
	idx := make([]int, len(cols))
	for i, c := range cols {
		p, ok := pos[c]
		if !ok {
			return nil, fmt.Errorf("table %s has no column %q", hdr.Table, c)
		}
		idx[i] = p
	}
	return idx, nil
}

// decodeRow splits a COPY text row and decodes the selected fields.
func decodeRow(row []byte, width int, idx []int) ([]Value, error) {
	fields := bytes.Split(row, []byte{'\t'})
	if len(fields) != width {
		return nil, fmt.Errorf("row has %d fields, header has %d", len(fields), width)
	}
	out := make([]Value, len(idx))
	for i, p := range idx {
		v, err := DecodeField(fields[p])
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

// DecodeField decodes one PostgreSQL COPY text-format field.
func DecodeField(f []byte) (Value, error) {
	if string(f) == `\N` {
		return Value{Null: true}, nil
	}
	if bytes.IndexByte(f, '\\') < 0 {
		return Value{S: string(f)}, nil
	}
	var sb strings.Builder
	sb.Grow(len(f))
	for i := 0; i < len(f); i++ {
		c := f[i]
		if c != '\\' {
			sb.WriteByte(c)
			continue
		}
		i++
		if i >= len(f) {
			return Value{}, errors.New("field ends with a backslash")
		}
		switch e := f[i]; e {
		case 'b':
			sb.WriteByte('\b')
		case 'f':
			sb.WriteByte('\f')
		case 'n':
			sb.WriteByte('\n')
		case 'r':
			sb.WriteByte('\r')
		case 't':
			sb.WriteByte('\t')
		case 'v':
			sb.WriteByte('\v')
		case 'x':
			n, v := 0, 0
			for n < 2 && i+1 < len(f) && isHex(f[i+1]) {
				i++
				v = v*16 + hexVal(f[i])
				n++
			}
			if n == 0 {
				sb.WriteByte('x')
			} else {
				sb.WriteByte(byte(v))
			}
		case '0', '1', '2', '3', '4', '5', '6', '7':
			v := int(e - '0')
			for n := 1; n < 3 && i+1 < len(f) && f[i+1] >= '0' && f[i+1] <= '7'; n++ {
				i++
				v = v*8 + int(f[i]-'0')
			}
			sb.WriteByte(byte(v))
		default:
			sb.WriteByte(e)
		}
	}
	return Value{S: sb.String()}, nil
}

func isHex(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	default:
		return int(c-'A') + 10
	}
}

// ParseCopyHeader parses `COPY [schema.]table (col, ...) FROM stdin;`.
// Identifiers may be double-quoted.
func ParseCopyHeader(line string) (CopyHeader, error) {
	s := strings.TrimPrefix(line, "COPY ")
	if !strings.HasSuffix(s, " FROM stdin;") {
		return CopyHeader{}, errors.New("COPY header without 'FROM stdin;'")
	}
	s = strings.TrimSuffix(s, " FROM stdin;")
	var h CopyHeader
	first, rest, err := ident(s)
	if err != nil {
		return h, err
	}
	if strings.HasPrefix(rest, ".") {
		second, r2, err := ident(rest[1:])
		if err != nil {
			return h, err
		}
		h.Schema, h.Table, rest = first, second, r2
	} else {
		h.Table = first
	}
	rest = strings.TrimSpace(rest)
	if !strings.HasPrefix(rest, "(") || !strings.HasSuffix(rest, ")") {
		return h, errors.New("COPY header without a column list")
	}
	list := rest[1 : len(rest)-1]
	for {
		list = strings.TrimSpace(list)
		col, r, err := ident(list)
		if err != nil {
			return h, err
		}
		h.Columns = append(h.Columns, col)
		r = strings.TrimSpace(r)
		if r == "" {
			break
		}
		if !strings.HasPrefix(r, ",") {
			return h, errors.New("malformed COPY column list")
		}
		list = r[1:]
	}
	return h, nil
}

// ident reads a bare or double-quoted SQL identifier from the start of s.
func ident(s string) (string, string, error) {
	if strings.HasPrefix(s, `"`) {
		var sb strings.Builder
		for i := 1; i < len(s); i++ {
			if s[i] == '"' {
				if i+1 < len(s) && s[i+1] == '"' {
					sb.WriteByte('"')
					i++
					continue
				}
				return sb.String(), s[i+1:], nil
			}
			sb.WriteByte(s[i])
		}
		return "", "", errors.New("unterminated quoted identifier")
	}
	end := strings.IndexAny(s, " .,()\t")
	if end < 0 {
		end = len(s)
	}
	if end == 0 {
		return "", "", errors.New("empty identifier")
	}
	return s[:end], s[end:], nil
}
