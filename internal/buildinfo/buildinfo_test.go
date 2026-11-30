package buildinfo

import (
	"runtime/debug"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	vcs := &debug.BuildInfo{
		Main: debug.Module{Version: "(devel)"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "0123456789abcdef0123"},
			{Key: "vcs.time", Value: "2026-11-30T12:00:00Z"},
			{Key: "vcs.modified", Value: "true"},
		},
	}
	tests := []struct {
		name                  string
		version, commit, date string
		bi                    *debug.BuildInfo
		wantVersion           string
		wantCommit            string
		wantDate              string
		wantModified          bool
	}{
		{"no information", "", "", "", nil, "dev", "unknown", "unknown", false},
		{"vcs fallback", "", "", "", vcs, "dev", "0123456789abcdef0123", "2026-11-30T12:00:00Z", true},
		{"linker flags win", "v0.1.0", "abc", "2026-12-01", vcs, "0.1.0", "abc", "2026-12-01", true},
		{"module version", "", "", "", &debug.BuildInfo{Main: debug.Module{Version: "v0.2.0"}}, "0.2.0", "unknown", "unknown", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolve(tt.version, tt.commit, tt.date, tt.bi)
			if got.Version != tt.wantVersion || got.Commit != tt.wantCommit || got.Date != tt.wantDate || got.Modified != tt.wantModified {
				t.Fatalf("resolve() = %+v", got)
			}
			if got.Name != Name || got.GoVersion == "" || !strings.Contains(got.Platform, "/") {
				t.Fatalf("resolve() runtime fields = %+v", got)
			}
		})
	}
}

func TestString(t *testing.T) {
	i := Info{Name: "glbe", Version: "0.1.0", Commit: "0123456789abcdef", Date: "2026-12-01", Modified: true, GoVersion: "go1.26.5", Platform: "linux/amd64"}
	want := "glbe 0.1.0 (commit 0123456789ab-dirty, built 2026-12-01, go1.26.5 linux/amd64)"
	if got := i.String(); got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}
