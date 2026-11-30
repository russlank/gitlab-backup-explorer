package gitexec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func newRunner(t *testing.T) *Runner {
	t.Helper()
	r, err := New(context.Background())
	if errors.Is(err, ErrNotFound) {
		t.Skip("git not installed")
	}
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestParseVersion(t *testing.T) {
	tests := map[string]Version{
		"git version 2.43.0\n":               {2, 43, 0},
		"git version 2.39.5 (Apple Git-154)": {2, 39, 5},
		"git version 2.47.1.windows.2":       {2, 47, 1},
		"git version 3.0":                    {3, 0, 0},
	}
	for in, want := range tests {
		got, err := ParseVersion(in)
		if err != nil || got != want {
			t.Errorf("ParseVersion(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseVersion("hello"); err == nil {
		t.Error("garbage accepted")
	}
	if !(Version{2, 30, 9}).Less(MinVersion) || (Version{2, 31, 0}).Less(MinVersion) {
		t.Error("Less")
	}
}

func TestMissingGit(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := New(context.Background()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

// The runner ignores the caller's Git environment, global configuration,
// init templates and hooks.
func TestIsolation(t *testing.T) {
	home := t.TempDir()
	templates := filepath.Join(home, "templates")
	if err := os.MkdirAll(filepath.Join(templates, "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(templates, "hooks", "marker"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitconfig := "[user]\n\tname = Leaked\n[init]\n\ttemplateDir = " + filepath.ToSlash(templates) + "\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(gitconfig), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_DIR", filepath.Join(home, "nowhere"))
	t.Setenv("GIT_CONFIG_PARAMETERS", "'user.name'='Injected'")
	r := newRunner(t) // created after the hostile environment is in place

	repo := filepath.Join(t.TempDir(), "r.git")
	if _, err := r.Run(context.Background(), "", nil, "init", "--bare", "-q", repo); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, "hooks", "marker")); err == nil {
		t.Error("init used the global template directory")
	}
	if out, err := r.Run(context.Background(), repo, nil, "config", "user.name"); err == nil {
		t.Errorf("user.name leaked into the runner: %q", out)
	}

	// A reference-transaction hook in the repository is not executed.
	if runtime.GOOS == "windows" {
		return
	}
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hook := filepath.Join(repo, "hooks", "reference-transaction")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	blob, err := r.Run(context.Background(), repo, strings.NewReader("data"), "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), repo, strings.NewReader("create refs/tags/x "+strings.TrimSpace(string(blob))+"\n"), "update-ref", "--stdin"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("repository hook was executed")
	}
}

func TestNoNetwork(t *testing.T) {
	r := newRunner(t)
	repo := filepath.Join(t.TempDir(), "r.git")
	if _, err := r.Run(context.Background(), "", nil, "init", "--bare", "-q", repo); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	if _, err := r.Run(context.Background(), "", nil, "init", "-q", src); err != nil {
		t.Fatal(err)
	}
	_, err := r.Run(context.Background(), repo, nil, "fetch", "file://"+filepath.ToSlash(src))
	if err == nil {
		t.Fatal("fetch over file:// succeeded")
	}
}

func TestErrorsAndLimits(t *testing.T) {
	r := newRunner(t)
	_, err := r.Run(context.Background(), t.TempDir(), nil, "rev-parse", "HEAD")
	var ge *Error
	if !errors.As(err, &ge) || ge.ExitCode == 0 || !strings.Contains(ge.Error(), "git rev-parse") {
		t.Fatalf("err = %v", err)
	}
	r.MaxOutput = 10 // "git version x.y.z\n" is longer
	if _, err := r.Run(context.Background(), "", nil, "--version"); err == nil || !strings.Contains(err.Error(), "output exceeds") {
		t.Errorf("output limit: %v", err)
	}
}

func TestCancel(t *testing.T) {
	r := newRunner(t)
	if _, err := exec.LookPath("sleep"); err != nil || runtime.GOOS == "windows" {
		t.Skip("needs sleep")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	// An alias that runs a shell command stands in for a long git operation.
	_, err := r.Run(ctx, "", nil, "-c", "alias.wait=!sleep 30", "wait")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 3*time.Second { // the process group is killed, not just git
		t.Fatal("cancellation did not stop git")
	}
}

func TestLimitedBufferTail(t *testing.T) {
	b := &limitedBuffer{max: 4, tail: true}
	b.Write([]byte("abcdef"))
	b.Write([]byte("gh"))
	if b.String() != "efgh" || !b.overflow {
		t.Errorf("tail = %q", b.String())
	}
}
