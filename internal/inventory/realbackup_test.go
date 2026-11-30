package inventory

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/russlank/gitlab-backup-explorer/internal/backup"
)

// TestRealBackup runs against a real GitLab backup when GLBE_REAL_BACKUP
// points to one. It reports aggregate numbers only and never prints names,
// paths or content from the backup.
//
// Optional expectations, for example from an earlier manual analysis:
//
//	GLBE_REAL_BACKUP_EXPECT="total=634,ok=251,empty=226,non-existent=157,mapped=634"
func TestRealBackup(t *testing.T) {
	path := os.Getenv("GLBE_REAL_BACKUP")
	if path == "" {
		t.Skip("set GLBE_REAL_BACKUP to a real backup archive to run")
	}
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		t.Fatalf("GLBE_REAL_BACKUP=%q is not a backup archive file (is the variable set correctly in this shell?)", path)
	}
	start := time.Now()
	inv, err := Load(context.Background(), path, Options{})
	if err != nil {
		t.Fatalf("load failed: %v", err)
	}
	defer inv.Close()
	elapsed := time.Since(start)

	c := Count(inv.Repos)
	t.Logf("load %s (index %s, catalog %s); index read %d of %d bytes",
		elapsed.Round(time.Millisecond), inv.Timings["index"].Round(time.Millisecond),
		inv.Timings["catalog"].Round(time.Millisecond), inv.Archive.IndexBytesRead(), inv.Archive.Size())
	t.Logf("layout=%s catalog=%s total=%d mapped=%d by_state=%v warnings=%d",
		inv.Backup.Layout, inv.CatalogStatus, c.Total, c.Mapped, c.ByState, len(inv.Warnings))

	if inv.Backup.Layout != backup.LayoutManifest {
		t.Errorf("layout %s", inv.Backup.Layout)
	}
	if inv.CatalogStatus != CatalogLoaded {
		t.Errorf("catalog %s", inv.CatalogStatus)
	}
	if elapsed > 5*time.Second {
		t.Errorf("load took %s, budget 5s", elapsed)
	}
	if n := c.ByState[backup.StateInvalid]; n > 0 {
		t.Errorf("%d invalid repositories", n)
	}
	// Every refs file of a repository with data must parse.
	bad := 0
	for _, r := range inv.Repos {
		if r.State != backup.StateOK && r.State != backup.StateEmpty {
			continue
		}
		if _, _, err := inv.Refs(r); err != nil {
			bad++
		}
	}
	if bad > 0 {
		t.Errorf("%d refs files failed to parse", bad)
	}

	for _, kv := range strings.Split(os.Getenv("GLBE_REAL_BACKUP_EXPECT"), ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
		if !ok {
			continue
		}
		want, err := strconv.Atoi(v)
		if err != nil {
			t.Fatalf("GLBE_REAL_BACKUP_EXPECT: %q", kv)
		}
		var got int
		switch k {
		case "total":
			got = c.Total
		case "mapped":
			got = c.Mapped
		default:
			got = c.ByState[backup.State(k)]
		}
		if got != want {
			t.Errorf("%s = %d, want %d", k, got, want)
		}
	}
}
