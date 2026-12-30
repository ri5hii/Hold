/*
Package status tests cover test helper behavior for config.worktree overlays,
tilde expansion, and status warning integration.
*/
package status

import (
	"path/filepath"
	"testing"

	"github.com/ri5hii/hold/internal/git"
)

// Verifies ~ and relative core.excludesFile values resolve deterministically.
func TestResolveExcludesFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := t.TempDir()

	tests := []struct {
		value string
		want  string
	}{
		{value: "~", want: home},
		{value: "~/ignore", want: filepath.Join(home, "ignore")},
		{value: "relative/ignore", want: filepath.Join(root, "relative/ignore")},
		{value: filepath.Join(root, "abs"), want: filepath.Join(root, "abs")},
	}
	for _, tc := range tests {
		got, err := resolveExcludesFile(tc.value, root)
		if err != nil {
			t.Fatalf("resolveExcludesFile(%q) error = %v", tc.value, err)
		}
		if got != tc.want {
			t.Fatalf("resolveExcludesFile(%q) = %q, want %q", tc.value, got, tc.want)
		}
	}
}

// Verifies status.Read surfaces warnings for unsupported features it can still parse.
func TestReadStatusWarnings(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	writeStatusFile(t, filepath.Join(repo, "tracked.txt"), "base\n")
	runGit(t, repo, "add", "tracked.txt")
	runGit(t, repo, "commit", "-q", "-m", "base")
	runGit(t, repo, "sparse-checkout", "init", "--cone")

	info, err := git.Resolve(repo)
	if err != nil {
		t.Fatal(err)
	}
	status, err := Read(info)
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	found := false
	for _, warning := range status.Warnings {
		if warning.Kind == git.WarningSparseCheckout {
			found = true
		}
	}
	if !found {
		t.Fatalf("Warnings = %+v, want sparse checkout warning", status.Warnings)
	}
}
