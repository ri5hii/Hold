/*
Package status tests cover working-tree comparison with the index, including
mode changes, symlinks, deletions, conflicts, and differential checks.
*/
package status

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/ri5hii/hold/internal/git"
)

// Builds a stage-0 index entry for the given path, mode, and blob OID.
func worktreeTestIndexEntry(path string, mode uint32, oid git.ObjectID) git.IndexEntry {
	return git.IndexEntry{Path: path, Mode: mode, SHA1: [20]byte(oid)}
}

// Verifies modification, deletion, mode, symlink, and type-change detection.
func TestCompareWorkingTree(t *testing.T) {
	root := t.TempDir()

	writeStatusFile(t, filepath.Join(root, "unchanged.txt"), "same\n")
	writeStatusFile(t, filepath.Join(root, "modified.txt"), "old\n")
	writeStatusFile(t, filepath.Join(root, "exec.sh"), "script\n")
	if err := os.Chmod(filepath.Join(root, "exec.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeStatusFile(t, filepath.Join(root, "unchanged-exec.sh"), "script\n")
	if err := os.Chmod(filepath.Join(root, "unchanged-exec.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("unchanged.txt", filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink("unchanged.txt", filepath.Join(root, "typechange")); err != nil {
		t.Fatal(err)
	}
	writeStatusFile(t, filepath.Join(root, "replaced-dir", "inner.txt"), "inner\n")
	if err := os.MkdirAll(filepath.Join(root, "gitlink-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeStatusFile(t, filepath.Join(root, "modified.txt"), "new\n")

	unchangedOID := hashBlobBytes([]byte("same\n"))
	oldOID := hashBlobBytes([]byte("old\n"))
	scriptOID := hashBlobBytes([]byte("script\n"))
	newOID := hashBlobBytes([]byte("new\n"))
	linkOID := hashBlobBytes([]byte("unchanged.txt"))

	index := git.Index{Entries: []git.IndexEntry{
		worktreeTestIndexEntry("unchanged.txt", modeRegular, unchangedOID),
		worktreeTestIndexEntry("modified.txt", modeRegular, oldOID),
		worktreeTestIndexEntry("deleted.txt", modeRegular, oldOID),
		worktreeTestIndexEntry("exec.sh", modeRegular, scriptOID),
		worktreeTestIndexEntry("unchanged-exec.sh", modeExec, scriptOID),
		worktreeTestIndexEntry("link", modeSymlink, linkOID),
		worktreeTestIndexEntry("typechange", modeRegular, oldOID),
		worktreeTestIndexEntry("replaced-dir", modeRegular, oldOID),
		worktreeTestIndexEntry("gitlink-dir", modeGitlink, git.ObjectID{}),
		{
			Path:  "conflicted.txt",
			Mode:  modeRegular,
			SHA1:  [20]byte(oldOID),
			Flags: 2 << 12,
		},
	}}

	got, err := CompareWorkingTree(root, index)
	if err != nil {
		t.Fatalf("CompareWorkingTree() error = %v", err)
	}

	want := map[string]UnstagedChange{
		"deleted.txt": {
			Path:      "deleted.txt",
			Kind:      UnstagedDeleted,
			IndexMode: modeRegular,
			IndexOID:  oldOID,
		},
		"exec.sh": {
			Path:         "exec.sh",
			Kind:         UnstagedModified,
			IndexMode:    modeRegular,
			IndexOID:     scriptOID,
			WorktreeMode: modeExec,
			WorktreeOID:  scriptOID,
		},
		"modified.txt": {
			Path:         "modified.txt",
			Kind:         UnstagedModified,
			IndexMode:    modeRegular,
			IndexOID:     oldOID,
			WorktreeMode: modeRegular,
			WorktreeOID:  newOID,
		},
		"replaced-dir": {
			Path:      "replaced-dir",
			Kind:      UnstagedDeleted,
			IndexMode: modeRegular,
			IndexOID:  oldOID,
		},
		"typechange": {
			Path:         "typechange",
			Kind:         UnstagedTypeChanged,
			IndexMode:    modeRegular,
			IndexOID:     oldOID,
			WorktreeMode: modeSymlink,
			WorktreeOID:  linkOID,
		},
	}

	if len(got) != len(want) {
		t.Fatalf("CompareWorkingTree() returned %d changes, want %d: %+v", len(got), len(want), got)
	}
	for _, change := range got {
		expected, ok := want[change.Path]
		if !ok {
			t.Fatalf("unexpected change %+v", change)
		}
		if change != expected {
			t.Fatalf("change %q = %+v, want %+v", change.Path, change, expected)
		}
	}
}

// Verifies missing indexes and bare repositories produce no unstaged changes.
func TestReadUnstagedChangesMissingIndexAndBare(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	info, err := git.Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	got, err := ReadUnstagedChanges(info)
	if err != nil {
		t.Fatalf("ReadUnstagedChanges() error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ReadUnstagedChanges() = %+v, want none", got)
	}

	bare := t.TempDir()
	runGit(t, bare, "init", "-q", "--bare")
	bareInfo, err := git.Resolve(bare)
	if err != nil {
		t.Fatalf("Resolve(bare) error = %v", err)
	}
	got, err = ReadUnstagedChanges(bareInfo)
	if err != nil {
		t.Fatalf("ReadUnstagedChanges(bare) error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ReadUnstagedChanges(bare) = %+v, want none", got)
	}
}

// Compares unstaged changes with git status on a real repository.
func TestReadUnstagedChangesDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")

	writeStatusFile(t, filepath.Join(repo, "unchanged.txt"), "same\n")
	writeStatusFile(t, filepath.Join(repo, "modify.txt"), "old\n")
	writeStatusFile(t, filepath.Join(repo, "delete.txt"), "remove\n")
	writeStatusFile(t, filepath.Join(repo, "exec.txt"), "script\n")
	writeStatusFile(t, filepath.Join(repo, "typechange.txt"), "file\n")
	if err := os.Symlink("unchanged.txt", filepath.Join(repo, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	writeStatusFile(t, filepath.Join(repo, "nested", "modify.txt"), "old\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "base")

	writeStatusFile(t, filepath.Join(repo, "modify.txt"), "new\n")
	writeStatusFile(t, filepath.Join(repo, "nested", "modify.txt"), "new\n")
	if err := os.Remove(filepath.Join(repo, "delete.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(repo, "exec.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "typechange.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("modify.txt", filepath.Join(repo, "typechange.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("modify.txt", filepath.Join(repo, "link.txt")); err != nil {
		t.Fatal(err)
	}
	writeStatusFile(t, filepath.Join(repo, "untracked.txt"), "new\n")

	info, err := git.Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	got, err := ReadUnstagedChanges(info)
	if err != nil {
		t.Fatalf("ReadUnstagedChanges() error = %v", err)
	}

	want := make(map[string]UnstagedChangeKind)
	raw := runGit(t, repo, "status", "--porcelain=v1", "-z", "--untracked-files=no", "--no-renames")
	records := strings.Split(string(raw), "\x00")
	for _, record := range records {
		if len(record) < 4 {
			continue
		}
		status := record[:2]
		path := record[3:]
		if status[1] == ' ' {
			t.Fatalf("unexpected staged-only status %q for %q", status, path)
		}
		switch status[1] {
		case 'M':
			want[path] = UnstagedModified
		case 'D':
			want[path] = UnstagedDeleted
		case 'T':
			want[path] = UnstagedTypeChanged
		default:
			t.Fatalf("unexpected worktree status %q for %q", status, path)
		}
	}

	if len(got) != len(want) {
		t.Fatalf("ReadUnstagedChanges() returned %d changes, git reports %d: %+v", len(got), len(want), got)
	}
	gotPaths := make([]string, 0, len(got))
	for _, change := range got {
		gotPaths = append(gotPaths, change.Path)
		expected, ok := want[change.Path]
		if !ok {
			t.Fatalf("unexpected change %+v", change)
		}
		if change.Kind != expected {
			t.Fatalf("change %q = %q, git reports %q", change.Path, change.Kind, expected)
		}
	}
	if !sort.StringsAreSorted(gotPaths) {
		t.Fatalf("changes are not sorted by path: %v", gotPaths)
	}
}

// Verifies linked worktrees compare the worktree root with its own index.
func TestReadUnstagedChangesFromWorktree(t *testing.T) {
	requireGit(t)

	main := filepath.Join(t.TempDir(), "main")
	if err := os.MkdirAll(main, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, main, "init", "-q")
	runGit(t, main, "config", "user.email", "hold@example.com")
	runGit(t, main, "config", "user.name", "Hold Test")
	writeStatusFile(t, filepath.Join(main, "file.txt"), "base\n")
	runGit(t, main, "add", "file.txt")
	runGit(t, main, "commit", "-q", "-m", "base")

	wt := filepath.Join(t.TempDir(), "worktree")
	runGit(t, main, "worktree", "add", "-q", wt, "-b", "wt-branch")
	writeStatusFile(t, filepath.Join(wt, "file.txt"), "changed\n")

	info, err := git.Resolve(wt)
	if err != nil {
		t.Fatalf("Resolve(worktree) error = %v", err)
	}
	got, err := ReadUnstagedChanges(info)
	if err != nil {
		t.Fatalf("ReadUnstagedChanges() error = %v", err)
	}
	if len(got) != 1 || got[0].Path != "file.txt" || got[0].Kind != UnstagedModified {
		t.Fatalf("ReadUnstagedChanges() = %+v, want modified file.txt", got)
	}
}
