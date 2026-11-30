// Package archive indexes an uncompressed TAR file in place and gives
// random access to its members without extracting anything.
//
// Indexing reads only the TAR headers: entry bodies are skipped by seeking,
// so a multi-gigabyte archive is indexed by reading a few megabytes. Member
// contents are then read through io.SectionReader, which is safe for
// concurrent use.
//
// Every name is validated: absolute paths, "..", NUL bytes, backslashes,
// non-canonical paths and duplicates are recorded as problems and are never
// returned by Lookup. Only regular files can be opened.
package archive

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

// DefaultMaxEntries bounds the number of TAR entries indexed.
const DefaultMaxEntries = 2_000_000

// ErrNotFound is returned when a member does not exist or was rejected.
var ErrNotFound = errors.New("member not found")

// ErrTooLarge is returned when a member exceeds the size a caller allows.
var ErrTooLarge = errors.New("member too large")

// Kind classifies a TAR entry.
type Kind string

const (
	KindFile    Kind = "file"
	KindDir     Kind = "dir"
	KindOther   Kind = "other"   // links, devices, FIFOs: indexed, never opened
	KindSparse  Kind = "sparse"  // sparse files: data is not contiguous, never opened
	KindUnknown Kind = "unknown" // unknown type flags
)

// Member is one indexed TAR entry.
type Member struct {
	Name    string    // validated, slash-separated, no trailing slash
	Kind    Kind      //
	Offset  int64     // byte offset of the body in the archive file
	Size    int64     // body size in bytes
	ModTime time.Time //
}

// Problem records an entry that was rejected or is ambiguous.
type Problem struct {
	Name   string // raw name as found in the archive (may be unsafe to print verbatim; use %q)
	Reason string
}

// Options configure indexing.
type Options struct {
	MaxEntries int // 0 means DefaultMaxEntries
}

// Source is what an archive is read from: sequential reads with seeking
// for the header scan, and ReadAt for member bodies. *os.File and
// *bytes.Reader both qualify.
type Source interface {
	io.Reader
	io.Seeker
	io.ReaderAt
}

// Archive is an opened, indexed TAR file. Close releases the file.
type Archive struct {
	src       Source
	closer    io.Closer // nil for OpenReader
	path      string
	size      int64
	members   []Member
	byName    map[string]int
	problems  []Problem
	bytesRead int64
}

// Open indexes the TAR file at path.
func Open(ctx context.Context, path string, opts Options) (*Archive, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil && !st.Mode().IsRegular() {
		err = fmt.Errorf("%s: not a regular file", path)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	a, err := index(ctx, f, st.Size(), path, opts)
	if err != nil {
		f.Close()
		return nil, err
	}
	a.closer = f
	return a, nil
}

// OpenReader indexes an archive held by src (for example a *bytes.Reader);
// size is its length in bytes and name is used in messages. Close does not
// close src.
func OpenReader(ctx context.Context, src Source, size int64, name string, opts Options) (*Archive, error) {
	return index(ctx, src, size, name, opts)
}

// Close closes the underlying file (if Open opened it).
func (a *Archive) Close() error {
	if a.closer == nil {
		return nil
	}
	return a.closer.Close()
}

// Path returns the archive path given to Open.
func (a *Archive) Path() string { return a.path }

// Size returns the archive file size in bytes.
func (a *Archive) Size() int64 { return a.size }

// IndexBytesRead returns how many bytes indexing actually read from the file.
func (a *Archive) IndexBytesRead() int64 { return a.bytesRead }

// Members returns all accepted members in archive order.
func (a *Archive) Members() []Member { return a.members }

// Problems returns rejected or ambiguous entries in archive order.
func (a *Archive) Problems() []Problem { return a.problems }

// Lookup returns the accepted member with the given name.
func (a *Archive) Lookup(name string) (Member, bool) {
	i, ok := a.byName[name]
	if !ok {
		return Member{}, false
	}
	return a.members[i], true
}

// Open returns a reader for the body of a regular-file member.
func (a *Archive) Open(name string) (*io.SectionReader, Member, error) {
	m, ok := a.Lookup(name)
	if !ok {
		return nil, Member{}, fmt.Errorf("%s: %w", name, ErrNotFound)
	}
	if m.Kind != KindFile {
		return nil, m, fmt.Errorf("%s: not a regular file (%s)", name, m.Kind)
	}
	return io.NewSectionReader(a.src, m.Offset, m.Size), m, nil
}

// ReadFile reads a whole regular-file member of at most maxSize bytes.
func (a *Archive) ReadFile(name string, maxSize int64) ([]byte, error) {
	r, m, err := a.Open(name)
	if err != nil {
		return nil, err
	}
	if m.Size > maxSize {
		return nil, fmt.Errorf("%s: %d bytes: %w (limit %d)", name, m.Size, ErrTooLarge, maxSize)
	}
	buf := make([]byte, m.Size)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return buf, nil
}

// WithPrefix returns accepted members whose names start with prefix, sorted by name.
func (a *Archive) WithPrefix(prefix string) []Member {
	var out []Member
	for _, m := range a.members {
		if strings.HasPrefix(m.Name, prefix) {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// trackingReader exposes Read and Seek so tar.Reader skips bodies by seeking,
// and tracks the current position and the bytes actually read.
type trackingReader struct {
	f    Source
	pos  int64
	read int64
}

func (t *trackingReader) Read(p []byte) (int, error) {
	n, err := t.f.Read(p)
	t.pos += int64(n)
	t.read += int64(n)
	return n, err
}

func (t *trackingReader) Seek(offset int64, whence int) (int64, error) {
	pos, err := t.f.Seek(offset, whence)
	if err == nil {
		t.pos = pos
	}
	return pos, err
}

func index(ctx context.Context, src Source, size int64, name string, opts Options) (*Archive, error) {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	maxEntries := opts.MaxEntries
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	a := &Archive{src: src, path: name, size: size, byName: map[string]int{}}
	duplicates := map[string]bool{}
	tracker := &trackingReader{f: src}
	tr := tar.NewReader(tracker)
	for count := 0; ; count++ {
		if count%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if count >= maxEntries {
			return nil, fmt.Errorf("%s: more than %d entries", name, maxEntries)
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: invalid TAR at offset %d: %w", name, tracker.pos, err)
		}
		offset := tracker.pos
		if hdr.Size < 0 || offset+hdr.Size > a.size {
			return nil, fmt.Errorf("%s: truncated archive: entry %q needs %d bytes at offset %d", name, hdr.Name, hdr.Size, offset)
		}
		clean, err := CleanName(hdr.Name)
		if err != nil {
			a.problems = append(a.problems, Problem{Name: hdr.Name, Reason: err.Error()})
			continue
		}
		if clean == "" { // the archive root ("./")
			continue
		}
		m := Member{Name: clean, Kind: kindOf(hdr), Offset: offset, Size: hdr.Size, ModTime: hdr.ModTime}
		if m.Kind == KindDir {
			m.Size = 0
		}
		if duplicates[clean] {
			a.problems = append(a.problems, Problem{Name: hdr.Name, Reason: "duplicate entry"})
			continue
		}
		if i, seen := a.byName[clean]; seen {
			// Directories may legitimately repeat; anything else is ambiguous.
			if m.Kind == KindDir && a.members[i].Kind == KindDir {
				continue
			}
			duplicates[clean] = true
			delete(a.byName, clean)
			a.problems = append(a.problems,
				Problem{Name: clean, Reason: "duplicate entry (first occurrence)"},
				Problem{Name: hdr.Name, Reason: "duplicate entry"})
			continue
		}
		a.byName[clean] = len(a.members)
		a.members = append(a.members, m)
	}
	// Remove members that became ambiguous after they were first accepted.
	if len(duplicates) > 0 {
		kept := a.members[:0]
		for _, m := range a.members {
			if !duplicates[m.Name] {
				kept = append(kept, m)
			}
		}
		a.members = kept
		a.byName = make(map[string]int, len(kept))
		for i, m := range kept {
			a.byName[m.Name] = i
		}
	}
	a.bytesRead = tracker.read
	return a, nil
}

func kindOf(h *tar.Header) Kind {
	for k := range h.PAXRecords {
		if strings.HasPrefix(k, "GNU.sparse.") {
			return KindSparse
		}
	}
	switch h.Typeflag {
	case tar.TypeReg, '\x00': // '\x00' is the pre-POSIX regular-file flag
		return KindFile
	case tar.TypeDir:
		return KindDir
	case tar.TypeGNUSparse:
		return KindSparse
	case tar.TypeSymlink, tar.TypeLink, tar.TypeChar, tar.TypeBlock, tar.TypeFifo, tar.TypeCont:
		return KindOther
	default:
		return KindUnknown
	}
}

// CleanName validates a TAR entry name and returns it in canonical form
// (slash-separated, no leading "./", no trailing "/"). The archive root
// ("." or "./") returns "" without error.
func CleanName(name string) (string, error) {
	if strings.ContainsRune(name, 0) {
		return "", errors.New("name contains NUL")
	}
	if strings.ContainsRune(name, '\\') {
		return "", errors.New("name contains a backslash")
	}
	if strings.HasPrefix(name, "/") {
		return "", errors.New("absolute path")
	}
	n := name
	for strings.HasPrefix(n, "./") {
		n = n[2:]
	}
	n = strings.TrimSuffix(n, "/")
	if n == "" || n == "." {
		return "", nil
	}
	if len(n) >= 2 && n[1] == ':' {
		return "", errors.New("drive-letter path")
	}
	for _, seg := range strings.Split(n, "/") {
		if seg == ".." {
			return "", errors.New("path escapes the archive root")
		}
	}
	if path.Clean(n) != n {
		return "", errors.New("non-canonical path")
	}
	for _, r := range n {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("name contains control characters")
		}
	}
	return n, nil
}
