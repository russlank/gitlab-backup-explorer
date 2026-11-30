// Package gitexec is the only place where glbe starts git.
//
// Git runs without a shell, with a fixed argument list, a minimal explicit
// environment (no inherited GIT_* variables), system and global configuration
// disabled, hooks, templates and fsmonitor disabled, credential prompts
// disabled and no network transports allowed. Output is bounded, and a
// canceled context kills the process.
package gitexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// MinVersion is the oldest Git version glbe accepts (object-format init,
// transactional update-ref --stdin, bundle verify/unbundle).
var MinVersion = Version{2, 31, 0}

// DefaultMaxOutput bounds captured stdout per command.
const DefaultMaxOutput = 256 << 20

const maxStderr = 64 << 10

// ErrNotFound means git is not installed or not on PATH.
var ErrNotFound = errors.New("git not found on PATH")

// Version is a parsed Git version.
type Version [3]int

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) }

// Less reports whether v is older than o.
func (v Version) Less(o Version) bool {
	for i := range v {
		if v[i] != o[i] {
			return v[i] < o[i]
		}
	}
	return false
}

var versionRE = regexp.MustCompile(`git version (\d+)\.(\d+)(?:\.(\d+))?`)

// ParseVersion parses "git version 2.43.0" (and vendor suffixes).
func ParseVersion(s string) (Version, error) {
	m := versionRE.FindStringSubmatch(s)
	if m == nil {
		return Version{}, fmt.Errorf("unrecognized git version output %q", strings.TrimSpace(s))
	}
	var v Version
	for i := 0; i < 3; i++ {
		if m[i+1] != "" {
			v[i], _ = strconv.Atoi(m[i+1])
		}
	}
	return v, nil
}

// Runner runs git commands.
type Runner struct {
	Path      string
	Version   Version
	MaxOutput int
	env       []string
}

// Error is a failed git command.
type Error struct {
	Args     []string
	ExitCode int
	Stderr   string
	Err      error
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if i := strings.LastIndexByte(msg, '\n'); i >= 0 && len(msg) > 400 {
		msg = "..." + msg[i:]
	}
	if msg == "" && e.Err != nil {
		msg = e.Err.Error()
	}
	return fmt.Sprintf("git %s: exit %d: %s", subcommand(e.Args), e.ExitCode, msg)
}

func (e *Error) Unwrap() error { return e.Err }

func subcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-c" || args[i] == "-C":
			i++
		case strings.HasPrefix(args[i], "-"):
		default:
			return args[i]
		}
	}
	return "?"
}

// New finds git on PATH, checks its version and returns a Runner.
func New(ctx context.Context) (*Runner, error) {
	path, err := exec.LookPath("git")
	if err != nil {
		return nil, ErrNotFound
	}
	r := &Runner{Path: path, MaxOutput: DefaultMaxOutput, env: environment()}
	out, err := r.Run(ctx, "", nil, "--version")
	if err != nil {
		return nil, fmt.Errorf("probe git: %w", err)
	}
	v, err := ParseVersion(string(out))
	if err != nil {
		return nil, err
	}
	if v.Less(MinVersion) {
		return nil, fmt.Errorf("git %s is too old; glbe needs %s or newer", v, MinVersion)
	}
	r.Version = v
	return r, nil
}

// environment builds the child environment from scratch: only what git needs
// to find helpers and temporary space, plus settings that isolate it.
func environment() []string {
	keep := []string{"PATH", "TMPDIR", "TEMP", "TMP"}
	if runtime.GOOS == "windows" {
		keep = append(keep, "SystemRoot", "SYSTEMROOT", "ComSpec", "PATHEXT", "USERPROFILE")
	}
	var env []string
	for _, k := range keep {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"HOME="+os.TempDir(), // never the user's home: no ~/.gitconfig, credentials or XDG config
		"XDG_CONFIG_HOME="+os.TempDir(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
		"GIT_ALLOW_PROTOCOL=none", // no transport is allowed
		"GIT_PROTOCOL_FROM_USER=0",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
		"LC_ALL=C",
		"LANG=C",
	)
}

// isolation is prepended to every command line.
var isolation = []string{
	"-c", "core.hooksPath=" + os.DevNull,
	"-c", "core.fsmonitor=false",
	"-c", "protocol.allow=never",
	"-c", "credential.helper=",
	"-c", "gc.auto=0",
	"-c", "maintenance.auto=false",
}

// Run executes git with args. gitDir, when not empty, is passed as
// --git-dir and used as working directory. stdin may be nil.
func (r *Runner) Run(ctx context.Context, gitDir string, stdin io.Reader, args ...string) ([]byte, error) {
	full := append([]string{}, isolation...)
	if gitDir != "" {
		full = append(full, "--git-dir="+gitDir)
	}
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, r.Path, full...)
	cmd.Env = r.env
	if gitDir != "" {
		cmd.Dir = gitDir
	} else {
		cmd.Dir = os.TempDir()
	}
	cmd.Stdin = stdin
	max := r.MaxOutput
	if max <= 0 {
		max = DefaultMaxOutput
	}
	stdout := &limitedBuffer{max: max}
	stderr := &limitedBuffer{max: maxStderr, tail: true}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 5 * time.Second
	setProcessGroup(cmd)
	err := cmd.Run()
	if err == nil && stdout.overflow {
		return nil, &Error{Args: full, ExitCode: -1, Err: fmt.Errorf("output exceeds %d bytes", max)}
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		code := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		return nil, &Error{Args: full, ExitCode: code, Stderr: stderr.String(), Err: err}
	}
	return stdout.Bytes(), nil
}

// limitedBuffer keeps at most max bytes: the head (stdout) or the tail
// (stderr). It deliberately does not embed bytes.Buffer: an embedded
// ReadFrom would let io.Copy bypass the limit.
type limitedBuffer struct {
	buf      bytes.Buffer
	max      int
	tail     bool
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if b.buf.Len()+len(p) <= b.max {
		b.buf.Write(p)
		return n, nil
	}
	b.overflow = true
	if !b.tail {
		if room := b.max - b.buf.Len(); room > 0 {
			b.buf.Write(p[:room])
		}
		return n, nil
	}
	b.buf.Write(p)
	keep := append([]byte(nil), b.buf.Bytes()[b.buf.Len()-b.max:]...)
	b.buf.Reset()
	b.buf.Write(keep)
	return n, nil
}

func (b *limitedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *limitedBuffer) String() string { return b.buf.String() }
