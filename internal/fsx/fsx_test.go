package fsx

import (
	"path/filepath"
	"runtime"
	"testing"
)

// A power cut cannot be tested here: this only checks that a directory syncs, and that a missing one is an
// error except on Windows, which skips the sync.
func TestSyncDir(t *testing.T) {
	dir := t.TempDir()
	if err := SyncDir(dir); err != nil {
		t.Fatal(err)
	}
	err := SyncDir(filepath.Join(dir, "missing"))
	if (err == nil) != (runtime.GOOS == "windows") {
		t.Fatalf("missing directory: %v", err)
	}
}
