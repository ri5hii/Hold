/*
Package git tests cover merging per-worktree config.worktree values onto the
shared repository config without altering ReadConfig behavior.
*/
package git

import (
	"path/filepath"
	"testing"
)

// Verifies config.worktree overrides shared config and ReadConfig remains shared-only.
func TestReadConfigForWorktreeOverlay(t *testing.T) {
	commonDir := t.TempDir()
	gitDir := filepath.Join(t.TempDir(), "worktree")
	writeFile(t, filepath.Join(commonDir, "config"), "[core]\n\texcludesFile = shared-ignore\n")
	writeFile(t, filepath.Join(gitDir, "config.worktree"), "[core]\n\texcludesFile = worktree-ignore\n\tsparseCheckout = true\n")

	shared, err := ReadConfig(commonDir)
	if err != nil {
		t.Fatal(err)
	}
	if value, ok := shared.Get("core", "", "excludesFile"); !ok || value != "shared-ignore" {
		t.Fatalf("ReadConfig excludesFile = %q, %v", value, ok)
	}

	merged, err := ReadConfigFor(Info{CommonDir: commonDir, GitDir: gitDir})
	if err != nil {
		t.Fatal(err)
	}
	if value, ok := merged.Get("core", "", "excludesFile"); !ok || value != "worktree-ignore" {
		t.Fatalf("ReadConfigFor excludesFile = %q, %v, want worktree override", value, ok)
	}
	if value, ok := merged.Get("core", "", "sparseCheckout"); !ok || value != "true" {
		t.Fatalf("ReadConfigFor sparseCheckout = %q, %v", value, ok)
	}

	missing, err := ReadConfigFor(Info{CommonDir: t.TempDir(), GitDir: t.TempDir()})
	if err != nil {
		t.Fatalf("ReadConfigFor(missing) error = %v", err)
	}
	if _, ok := missing.Get("core", "", "excludesFile"); ok {
		t.Fatal("ReadConfigFor(missing) unexpectedly returned a value")
	}
}
