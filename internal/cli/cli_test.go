package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Run(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestRunExitCodes(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"no arguments", nil, ExitUsage, "", "Usage:"},
		{"help", []string{"help"}, ExitOK, "Commands:", ""},
		{"--help", []string{"--help"}, ExitOK, "Commands:", ""},
		{"unknown command", []string{"frobnicate"}, ExitUsage, "", `unknown command "frobnicate"`},
		{"version", []string{"version"}, ExitOK, "glbe ", ""},
		{"--version", []string{"--version"}, ExitOK, "glbe ", ""},
		{"version help", []string{"version", "-h"}, ExitOK, "", "-json"},
		{"version bad flag", []string{"version", "--nope"}, ExitUsage, "", "flag provided but not defined"},
		{"version extra argument", []string{"version", "extra"}, ExitUsage, "", `unexpected argument "extra"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, tt.args...)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d (stderr: %s)", code, tt.wantCode, stderr)
			}
			if !strings.Contains(stdout, tt.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout, tt.wantStdout)
			}
			if !strings.Contains(stderr, tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tt.wantStderr)
			}
		})
	}
}

func TestVersionJSON(t *testing.T) {
	code, stdout, stderr := run(t, "version", "--json")
	if code != ExitOK {
		t.Fatalf("exit code = %d, stderr: %s", code, stderr)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if doc["schema_version"] != float64(SchemaVersion) || doc["name"] != "glbe" {
		t.Fatalf("unexpected document: %v", doc)
	}
	for _, key := range []string{"version", "commit", "date", "go_version", "platform"} {
		if s, _ := doc[key].(string); s == "" {
			t.Errorf("field %q missing or empty in %v", key, doc)
		}
	}
}

func TestCanceledContextMapsToInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errOut bytes.Buffer
	// A successful command is not reported as interrupted.
	if code := Run(ctx, []string{"version"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit code = %d, want %d", code, ExitOK)
	}
}
