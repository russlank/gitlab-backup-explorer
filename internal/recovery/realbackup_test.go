package recovery

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/russlank/gitlab-backup-explorer/internal/backup"
	"github.com/russlank/gitlab-backup-explorer/internal/gitexec"
	"github.com/russlank/gitlab-backup-explorer/internal/inventory"
)

// TestRealBackupRecovery verifies every repository of a real backup and
// extracts a sample into a temporary directory (deleted afterwards), then
// clones the sample. It needs GLBE_REAL_BACKUP and GLBE_REAL_BACKUP_RECOVERY=1
// (it reads every bundle). Only aggregate numbers are logged.
func TestRealBackupRecovery(t *testing.T) {
	path := os.Getenv("GLBE_REAL_BACKUP")
	if path == "" || os.Getenv("GLBE_REAL_BACKUP_RECOVERY") != "1" {
		t.Skip("set GLBE_REAL_BACKUP and GLBE_REAL_BACKUP_RECOVERY=1 to run")
	}
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		t.Fatalf("GLBE_REAL_BACKUP=%q is not a backup archive file (is the variable set correctly in this shell?)", path)
	}
	ctx := context.Background()
	inv, err := inventory.Load(ctx, path, inventory.Options{})
	if err != nil {
		t.Fatalf("load failed: %v", err)
	}
	defer inv.Close()
	git, err := gitexec.New(ctx)
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	results, err := Run(ctx, inv, git, inv.Repos, Options{Mode: ModeVerify, Workers: 4})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[Status]int{}
	heads := map[string]int{}
	warnings := 0
	for _, r := range results {
		counts[r.Status]++
		heads[r.HeadState]++
		warnings += len(r.Warnings)
	}
	t.Logf("verify: %s, statuses %v, head states %v, warnings %d", time.Since(start).Round(time.Second), counts, heads, warnings)
	if counts[StatusFailed]+counts[StatusUnsupported]+counts[StatusCanceled] > 0 {
		t.Errorf("%d failed, %d unsupported, %d canceled", counts[StatusFailed], counts[StatusUnsupported], counts[StatusCanceled])
	}

	// Extract the three smallest projects with data and clone them.
	var sample []inventory.Repository
	for _, r := range inv.Repos {
		if r.Kind == backup.KindProject && r.State == backup.StateOK && r.Unsupported == "" {
			sample = append(sample, r)
		}
	}
	sort.Slice(sample, func(i, j int) bool { return sample[i].BundleSize < sample[j].BundleSize })
	if len(sample) > 3 {
		sample = sample[:3]
	}
	out := t.TempDir()
	extracted, err := Run(ctx, inv, git, sample, Options{Mode: ModeExtract, Output: out})
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range extracted {
		if r.Status != StatusRecovered {
			t.Errorf("sample %d: %s %s", i, r.Status, r.Reason)
			continue
		}
		clone := filepath.Join(t.TempDir(), "clone")
		if o, err := exec.Command("git", "clone", "-q", filepath.Join(out, filepath.FromSlash(r.Output)), clone).CombinedOutput(); err != nil {
			t.Errorf("sample %d: clone failed: %v (%d bytes of output)", i, err, len(o))
		}
	}
	t.Logf("extracted and cloned %d sample repositories", len(extracted))
}
