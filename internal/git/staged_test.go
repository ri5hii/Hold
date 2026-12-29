/*
Package git tests cover staged change comparison, conflict grouping, HEAD
resolution, and differential checks against git diff --cached.
*/
package git

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Builds a stage-0 index entry with the given path, mode, and object ID.
func stagedTestIndexEntry(path string, mode uint32, oid ObjectID) IndexEntry {
	return IndexEntry{Path: path, Mode: mode, SHA1: [20]byte(oid)}
}

// Builds an index entry at a specific stage with the given path, mode, and OID.
func stagedTestStageEntry(path string, stage uint16, mode uint32, oid ObjectID) IndexEntry {
	return IndexEntry{Path: path, Mode: mode, SHA1: [20]byte(oid), Flags: stage << 12}
}

// Verifies added, modified, deleted, and type-changed staged entries.
func TestCompareStagedChanges(t *testing.T) {
	oidA := treeTestOID(0x11)
	oidB := treeTestOID(0x22)
	oidC := treeTestOID(0x33)

	head := []FlatTreeEntry{
		{Path: "deleted.txt", Mode: treeModeFile, OID: oidA},
		{Path: "exec.txt", Mode: treeModeFile, OID: oidA},
		{Path: "modified.txt", Mode: treeModeFile, OID: oidA},
		{Path: "typechange.txt", Mode: treeModeFile, OID: oidA},
		{Path: "unchanged.txt", Mode: treeModeFile, OID: oidA},
	}
	index := Index{Entries: []IndexEntry{
		stagedTestIndexEntry("added.txt", treeModeFile, oidB),
		stagedTestIndexEntry("exec.txt", treeModeExec, oidA),
		stagedTestIndexEntry("modified.txt", treeModeFile, oidB),
		stagedTestIndexEntry("typechange.txt", treeModeSymlink, oidC),
		stagedTestIndexEntry("unchanged.txt", treeModeFile, oidA),
	}}

	got, err := compareStaged(head, index)
	if err != nil {
		t.Fatalf("compareStaged() error = %v", err)
	}
	want := []StagedChange{
		{Path: "added.txt", Kind: StagedAdded, IndexMode: treeModeFile, IndexOID: oidB},
		{Path: "deleted.txt", Kind: StagedDeleted, HeadMode: treeModeFile, HeadOID: oidA},
		{Path: "exec.txt", Kind: StagedModified, HeadMode: treeModeFile, HeadOID: oidA, IndexMode: treeModeExec, IndexOID: oidA},
		{Path: "modified.txt", Kind: StagedModified, HeadMode: treeModeFile, HeadOID: oidA, IndexMode: treeModeFile, IndexOID: oidB},
		{Path: "typechange.txt", Kind: StagedTypeChanged, HeadMode: treeModeFile, HeadOID: oidA, IndexMode: treeModeSymlink, IndexOID: oidC},
	}
	if len(got.Changes) != len(want) {
		t.Fatalf("compareStaged() returned %d changes, want %d: %+v", len(got.Changes), len(want), got.Changes)
	}
	for i := range want {
		if got.Changes[i] != want[i] {
			t.Fatalf("change %d = %+v, want %+v", i, got.Changes[i], want[i])
		}
	}
	if len(got.Conflicts) != 0 {
		t.Fatalf("compareStaged() conflicts = %+v, want none", got.Conflicts)
	}
}

// Verifies unmerged stages become conflicts and are excluded from staged changes.
func TestCompareStagedConflicts(t *testing.T) {
	base := stagedTestStageEntry("conflict.txt", 1, treeModeFile, treeTestOID(1))
	ours := stagedTestStageEntry("conflict.txt", 2, treeModeFile, treeTestOID(2))
	theirs := stagedTestStageEntry("conflict.txt", 3, treeModeFile, treeTestOID(3))

	head := []FlatTreeEntry{{Path: "conflict.txt", Mode: treeModeFile, OID: treeTestOID(1)}}
	index := Index{Entries: []IndexEntry{base, ours, theirs}}

	got, err := compareStaged(head, index)
	if err != nil {
		t.Fatalf("compareStaged() error = %v", err)
	}
	if len(got.Changes) != 0 {
		t.Fatalf("compareStaged() changes = %+v, want none", got.Changes)
	}
	if len(got.Conflicts) != 1 {
		t.Fatalf("compareStaged() conflicts = %+v, want 1", got.Conflicts)
	}
	conflict := got.Conflicts[0]
	if conflict.Path != "conflict.txt" {
		t.Fatalf("conflict path = %q, want %q", conflict.Path, "conflict.txt")
	}
	if conflict.Base == nil || conflict.Base.SHA1 != base.SHA1 {
		t.Fatalf("conflict base = %+v, want %+v", conflict.Base, base)
	}
	if conflict.Ours == nil || conflict.Ours.SHA1 != ours.SHA1 {
		t.Fatalf("conflict ours = %+v, want %+v", conflict.Ours, ours)
	}
	if conflict.Theirs == nil || conflict.Theirs.SHA1 != theirs.SHA1 {
		t.Fatalf("conflict theirs = %+v, want %+v", conflict.Theirs, theirs)
	}
}

// Rejects duplicate stage entries and stage-0 entries mixed with conflicts.
func TestCompareStagedInvalidStages(t *testing.T) {
	tests := []struct {
		name    string
		entries []IndexEntry
	}{
		{
			name: "duplicate stage zero",
			entries: []IndexEntry{
				stagedTestIndexEntry("a.txt", treeModeFile, treeTestOID(1)),
				stagedTestIndexEntry("a.txt", treeModeFile, treeTestOID(2)),
			},
		},
		{
			name: "duplicate stage two",
			entries: []IndexEntry{
				stagedTestStageEntry("a.txt", 2, treeModeFile, treeTestOID(1)),
				stagedTestStageEntry("a.txt", 2, treeModeFile, treeTestOID(2)),
			},
		},
		{
			name: "stage zero mixed with stage one",
			entries: []IndexEntry{
				stagedTestIndexEntry("a.txt", treeModeFile, treeTestOID(1)),
				stagedTestStageEntry("a.txt", 1, treeModeFile, treeTestOID(2)),
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := compareStaged(nil, Index{Entries: tc.entries}); !errors.Is(err, ErrInvalidIndex) {
				t.Fatalf("compareStaged() error = %v, want ErrInvalidIndex", err)
			}
		})
	}
}

// Verifies unborn HEAD and staged changes in a real repository.
func TestReadStagedChangesWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")

	writeFile(t, filepath.Join(repo, "first.txt"), "first\n")
	runGit(t, repo, "add", "first.txt")
	info, err := Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	got, err := ReadStagedChanges(info)
	if err != nil {
		t.Fatalf("ReadStagedChanges() error = %v", err)
	}
	if len(got.Changes) != 1 || got.Changes[0].Path != "first.txt" || got.Changes[0].Kind != StagedAdded {
		t.Fatalf("unborn staged changes = %+v, want added first.txt", got.Changes)
	}

	runGit(t, repo, "commit", "-q", "-m", "initial")
	got, err = ReadStagedChanges(info)
	if err != nil {
		t.Fatalf("ReadStagedChanges() error = %v", err)
	}
	if len(got.Changes) != 0 || len(got.Conflicts) != 0 {
		t.Fatalf("clean staged changes = %+v, want none", got)
	}
}

// Compares staged changes against git diff --cached, including type changes.
func TestReadStagedChangesDiffDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	writeFile(t, filepath.Join(repo, "modify.txt"), "one\n")
	writeFile(t, filepath.Join(repo, "delete.txt"), "remove\n")
	writeFile(t, filepath.Join(repo, "typechange.txt"), "file\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "base")

	writeFile(t, filepath.Join(repo, "modify.txt"), "two\n")
	writeFile(t, filepath.Join(repo, "nested", "added.txt"), "new\n")
	runGit(t, repo, "rm", "-q", "delete.txt")
	if err := os.Remove(filepath.Join(repo, "typechange.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("modify.txt", filepath.Join(repo, "typechange.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	runGit(t, repo, "add", ".")

	info, err := Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	got, err := ReadStagedChanges(info)
	if err != nil {
		t.Fatalf("ReadStagedChanges() error = %v", err)
	}

	want := make(map[string]StagedChangeKind)
	raw := runGitOutput(t, repo, "diff", "--cached", "--name-status", "-z", "--no-renames")
	fields := bytes.Split(raw, []byte{0})
	for i := 0; i+1 < len(fields); i += 2 {
		if len(fields[i]) == 0 {
			continue
		}
		status := string(fields[i])
		path := string(fields[i+1])
		switch status {
		case "A":
			want[path] = StagedAdded
		case "M":
			want[path] = StagedModified
		case "D":
			want[path] = StagedDeleted
		case "T":
			want[path] = StagedTypeChanged
		default:
			t.Fatalf("unexpected git status %q for %q", status, path)
		}
	}

	if len(got.Changes) != len(want) {
		t.Fatalf("ReadStagedChanges() returned %d changes, git reports %d: %+v", len(got.Changes), len(want), got.Changes)
	}
	for _, change := range got.Changes {
		expected, ok := want[change.Path]
		if !ok {
			t.Fatalf("unexpected change %+v", change)
		}
		if change.Kind != expected {
			t.Fatalf("change %q = %q, git reports %q", change.Path, change.Kind, expected)
		}
	}
}

// Verifies merge conflicts are grouped with all stages.
func TestReadStagedChangesConflictDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	writeFile(t, filepath.Join(repo, "conflict.txt"), "base\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "base")

	baseBranch := strings.TrimSpace(string(runGitOutput(t, repo, "rev-parse", "--abbrev-ref", "HEAD")))
	runGit(t, repo, "checkout", "-q", "-b", "other")
	writeFile(t, filepath.Join(repo, "conflict.txt"), "other\n")
	runGit(t, repo, "commit", "-q", "-am", "other")

	runGit(t, repo, "checkout", "-q", baseBranch)
	writeFile(t, filepath.Join(repo, "conflict.txt"), "ours\n")
	runGit(t, repo, "commit", "-q", "-am", "ours")

	if _, err := runGitMayFail(t, repo, "merge", "other"); err == nil {
		t.Fatal("git merge succeeded, want conflict")
	}

	info, err := Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	got, err := ReadStagedChanges(info)
	if err != nil {
		t.Fatalf("ReadStagedChanges() error = %v", err)
	}
	if len(got.Changes) != 0 {
		t.Fatalf("conflicted staged changes = %+v, want none", got.Changes)
	}
	if len(got.Conflicts) != 1 {
		t.Fatalf("conflicts = %+v, want 1", got.Conflicts)
	}
	conflict := got.Conflicts[0]
	if conflict.Path != "conflict.txt" || conflict.Base == nil || conflict.Ours == nil || conflict.Theirs == nil {
		t.Fatalf("conflict = %+v, want all stages for conflict.txt", conflict)
	}
}

// Runs a git command with isolated config without failing the test on error.
func runGitMayFail(t *testing.T, dir string, args ...string) ([]byte, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
	)
	return cmd.CombinedOutput()
}
