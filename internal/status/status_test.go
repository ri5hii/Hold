/*
Package status tests cover combined repository status, dirty detection, and
differential checks against git status --porcelain=v2.
*/
package status

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/ri5hii/hold/internal/git"
)

// Parses git status --porcelain=v2 into staged, unstaged, untracked, and conflict sets.
func parseGitStatusV2(t *testing.T, repo string) (map[string]git.StagedChangeKind, map[string]UnstagedChangeKind, []string, map[string]bool) {
	t.Helper()
	staged := make(map[string]git.StagedChangeKind)
	unstaged := make(map[string]UnstagedChangeKind)
	var untracked []string
	conflicts := make(map[string]bool)

	raw := runGit(t, repo, "status", "--porcelain=v2", "-z", "--untracked-files=all", "--no-renames")
	for _, record := range strings.Split(string(raw), "\x00") {
		if record == "" {
			continue
		}
		switch {
		case strings.HasPrefix(record, "1 "):
			fields := strings.SplitN(record, " ", 9)
			if len(fields) != 9 {
				t.Fatalf("malformed porcelain v2 record %q", record)
			}
			xy := fields[1]
			path := fields[8]
			if xy[0] != '.' {
				staged[path] = stagedKindFromGit(t, xy[0])
			}
			if xy[1] != '.' {
				unstaged[path] = unstagedKindFromGit(t, xy[1])
			}
		case strings.HasPrefix(record, "u "):
			fields := strings.SplitN(record, " ", 11)
			if len(fields) != 11 {
				t.Fatalf("malformed unmerged porcelain v2 record %q", record)
			}
			conflicts[fields[10]] = true
		case strings.HasPrefix(record, "? "):
			untracked = append(untracked, record[2:])
		case strings.HasPrefix(record, "2 "):
			t.Fatalf("unexpected rename record %q", record)
		default:
			t.Fatalf("unexpected porcelain v2 record %q", record)
		}
	}
	sort.Strings(untracked)
	return staged, unstaged, untracked, conflicts
}

// Maps a Git staged status letter to Hold's staged change kind.
func stagedKindFromGit(t *testing.T, status byte) git.StagedChangeKind {
	t.Helper()
	switch status {
	case 'A':
		return git.StagedAdded
	case 'M':
		return git.StagedModified
	case 'D':
		return git.StagedDeleted
	case 'T':
		return git.StagedTypeChanged
	default:
		t.Fatalf("unexpected staged status %q", status)
		return ""
	}
}

// Maps a Git worktree status letter to Hold's unstaged change kind.
func unstagedKindFromGit(t *testing.T, status byte) UnstagedChangeKind {
	t.Helper()
	switch status {
	case 'A':
		return UnstagedAdded
	case 'M':
		return UnstagedModified
	case 'D':
		return UnstagedDeleted
	case 'T':
		return UnstagedTypeChanged
	default:
		t.Fatalf("unexpected unstaged status %q", status)
		return ""
	}
}

// Asserts Hold's status matches git status for a fixture repository.
func assertStatusMatchesGit(t *testing.T, repo string) Status {
	t.Helper()
	info, err := git.Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	got, err := Read(info)
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}

	wantStaged, wantUnstaged, wantUntracked, wantConflicts := parseGitStatusV2(t, repo)
	gotStaged := make(map[string]git.StagedChangeKind)
	for _, change := range got.Staged {
		gotStaged[change.Path] = change.Kind
	}
	gotUnstaged := make(map[string]UnstagedChangeKind)
	for _, change := range got.Unstaged {
		gotUnstaged[change.Path] = change.Kind
	}
	gotConflicts := make(map[string]bool)
	for _, conflict := range got.Conflicts {
		gotConflicts[conflict.Path] = true
	}

	if !reflect.DeepEqual(gotStaged, wantStaged) {
		t.Fatalf("staged = %v, git reports %v", gotStaged, wantStaged)
	}
	if !reflect.DeepEqual(gotUnstaged, wantUnstaged) {
		t.Fatalf("unstaged = %v, git reports %v", gotUnstaged, wantUnstaged)
	}
	if !reflect.DeepEqual(got.Untracked, wantUntracked) {
		t.Fatalf("untracked = %v, git reports %v", got.Untracked, wantUntracked)
	}
	if !reflect.DeepEqual(gotConflicts, wantConflicts) {
		t.Fatalf("conflicts = %v, git reports %v", gotConflicts, wantConflicts)
	}
	wantDirty := len(wantStaged) > 0 || len(wantUnstaged) > 0 || len(wantUntracked) > 0 || len(wantConflicts) > 0
	if got.Dirty != wantDirty {
		t.Fatalf("Dirty = %v, want %v", got.Dirty, wantDirty)
	}
	return got
}

// Verifies a clean repository reports no changes and Dirty false.
func TestReadStatusClean(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	writeStatusFile(t, filepath.Join(repo, "file.txt"), "base\n")
	runGit(t, repo, "add", "file.txt")
	runGit(t, repo, "commit", "-q", "-m", "base")

	status := assertStatusMatchesGit(t, repo)
	if status.Dirty {
		t.Fatal("clean repository reported Dirty = true")
	}
}

// Compares combined status against git status for mixed staged, unstaged, and untracked changes.
func TestReadStatusMixedDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")

	writeStatusFile(t, filepath.Join(repo, ".gitignore"), "*.log\n")
	writeStatusFile(t, filepath.Join(repo, "modify-stage.txt"), "base\n")
	writeStatusFile(t, filepath.Join(repo, "delete-stage.txt"), "base\n")
	writeStatusFile(t, filepath.Join(repo, "modify-wt.txt"), "base\n")
	writeStatusFile(t, filepath.Join(repo, "delete-wt.txt"), "base\n")
	writeStatusFile(t, filepath.Join(repo, "exec-wt.txt"), "base\n")
	writeStatusFile(t, filepath.Join(repo, "type-wt.txt"), "base\n")
	writeStatusFile(t, filepath.Join(repo, "both.txt"), "base\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "base")

	writeStatusFile(t, filepath.Join(repo, "stage-add.txt"), "added\n")
	writeStatusFile(t, filepath.Join(repo, "modify-stage.txt"), "staged\n")
	runGit(t, repo, "add", "stage-add.txt", "modify-stage.txt")
	runGit(t, repo, "rm", "-q", "delete-stage.txt")

	writeStatusFile(t, filepath.Join(repo, "both.txt"), "staged\n")
	runGit(t, repo, "add", "both.txt")
	writeStatusFile(t, filepath.Join(repo, "both.txt"), "worktree\n")

	writeStatusFile(t, filepath.Join(repo, "modify-wt.txt"), "worktree\n")
	if err := os.Remove(filepath.Join(repo, "delete-wt.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(repo, "exec-wt.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "type-wt.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("modify-wt.txt", filepath.Join(repo, "type-wt.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	writeStatusFile(t, filepath.Join(repo, "untracked.txt"), "new\n")
	writeStatusFile(t, filepath.Join(repo, "nested", "untracked.txt"), "new\n")
	writeStatusFile(t, filepath.Join(repo, "ignored.log"), "ignored\n")

	status := assertStatusMatchesGit(t, repo)
	if !status.Dirty {
		t.Fatal("dirty repository reported Dirty = false")
	}
}

// Compares combined status against git status for a repository whose objects are packed.
func TestReadStatusPackedDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	for i := 0; i < 3; i++ {
		var content strings.Builder
		for line := 0; line < 100; line++ {
			fmt.Fprintf(&content, "line %d repeated payload for delta packing %d\n", line, i)
		}
		writeStatusFile(t, filepath.Join(repo, "file.txt"), content.String())
		runGit(t, repo, "add", "file.txt")
		runGit(t, repo, "commit", "-q", "-m", fmt.Sprintf("version %d", i))
	}
	runGit(t, repo, "repack", "-adfq", "--window=10", "--depth=50")
	runGit(t, repo, "prune-packed", "-q")

	writeStatusFile(t, filepath.Join(repo, "file.txt"), "staged change\n")
	runGit(t, repo, "add", "file.txt")
	writeStatusFile(t, filepath.Join(repo, "file.txt"), "worktree change\n")
	writeStatusFile(t, filepath.Join(repo, "untracked.txt"), "new\n")

	status := assertStatusMatchesGit(t, repo)
	if !status.Dirty {
		t.Fatal("packed dirty repository reported Dirty = false")
	}
}

// Compares skip-worktree, assume-unchanged, and intent-to-add handling with git status.
func TestReadStatusIndexFlagsDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")

	for _, name := range []string{
		"normal.txt", "skip-mod.txt", "skip-del.txt", "skip-staged.txt",
		"assume-mod.txt", "assume-del.txt", "da.txt",
	} {
		writeStatusFile(t, filepath.Join(repo, name), "base\n")
	}
	writeStatusFile(t, filepath.Join(repo, ".gitignore"), "ignored-intent.txt\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "base")

	writeStatusFile(t, filepath.Join(repo, "normal.txt"), "changed\n")

	writeStatusFile(t, filepath.Join(repo, "skip-mod.txt"), "changed\n")
	runGit(t, repo, "update-index", "--skip-worktree", "skip-mod.txt")
	if err := os.Remove(filepath.Join(repo, "skip-del.txt")); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "update-index", "--skip-worktree", "skip-del.txt")
	writeStatusFile(t, filepath.Join(repo, "skip-staged.txt"), "staged\n")
	runGit(t, repo, "add", "skip-staged.txt")
	runGit(t, repo, "update-index", "--skip-worktree", "skip-staged.txt")

	writeStatusFile(t, filepath.Join(repo, "assume-mod.txt"), "changed\n")
	runGit(t, repo, "update-index", "--assume-unchanged", "assume-mod.txt")
	if err := os.Remove(filepath.Join(repo, "assume-del.txt")); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "update-index", "--assume-unchanged", "assume-del.txt")

	writeStatusFile(t, filepath.Join(repo, "ita-new.txt"), "new\n")
	runGit(t, repo, "add", "-N", "ita-new.txt")
	writeStatusFile(t, filepath.Join(repo, "ita-deleted.txt"), "new\n")
	runGit(t, repo, "add", "-N", "ita-deleted.txt")
	if err := os.Remove(filepath.Join(repo, "ita-deleted.txt")); err != nil {
		t.Fatal(err)
	}

	// Intent-to-add plus staged removal shows staged D and unstaged A together.
	runGit(t, repo, "rm", "-q", "--cached", "da.txt")
	runGit(t, repo, "add", "-N", "da.txt")

	status := assertStatusMatchesGit(t, repo)
	if !status.Dirty {
		t.Fatal("dirty repository reported Dirty = false")
	}
}

// Compares core.excludesFile layering and precedence with git status.
func TestReadStatusCoreExcludesFileDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	runGit(t, repo, "config", "core.excludesFile", ".git/hold-excludes")

	writeStatusFile(t, filepath.Join(repo, ".git", "hold-excludes"),
		"*.excluded\nfrom-excludes.txt\nfrom-info.txt\nfrom-gitignore.txt\n")
	writeStatusFile(t, filepath.Join(repo, ".git", "info", "exclude"),
		"!from-info.txt\n!from-gitignore.txt\n")
	writeStatusFile(t, filepath.Join(repo, ".gitignore"),
		"!from-gitignore.txt\n*.ignored\n")
	writeStatusFile(t, filepath.Join(repo, "tracked.txt"), "tracked\n")
	runGit(t, repo, "add", "tracked.txt", ".gitignore")
	runGit(t, repo, "commit", "-q", "-m", "base")

	writeStatusFile(t, filepath.Join(repo, "untracked.txt"), "keep\n")
	writeStatusFile(t, filepath.Join(repo, "ignored.ignored"), "ignored\n")
	writeStatusFile(t, filepath.Join(repo, "file.excluded"), "ignored\n")
	writeStatusFile(t, filepath.Join(repo, "from-excludes.txt"), "re-included\n")
	writeStatusFile(t, filepath.Join(repo, "from-info.txt"), "re-included\n")
	writeStatusFile(t, filepath.Join(repo, "from-gitignore.txt"), "re-included\n")

	status := assertStatusMatchesGit(t, repo)
	if !status.Dirty {
		t.Fatal("dirty repository reported Dirty = false")
	}
}

// Compares combined conflict status against git status.
func TestReadStatusConflictDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	writeStatusFile(t, filepath.Join(repo, "conflict.txt"), "base\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "base")

	baseBranch := strings.TrimSpace(string(runGit(t, repo, "rev-parse", "--abbrev-ref", "HEAD")))
	runGit(t, repo, "checkout", "-q", "-b", "other")
	writeStatusFile(t, filepath.Join(repo, "conflict.txt"), "other\n")
	runGit(t, repo, "commit", "-q", "-am", "other")
	runGit(t, repo, "checkout", "-q", baseBranch)
	writeStatusFile(t, filepath.Join(repo, "conflict.txt"), "ours\n")
	runGit(t, repo, "commit", "-q", "-am", "ours")
	if _, err := runGitMayFail(t, repo, "merge", "other"); err == nil {
		t.Fatal("git merge succeeded, want conflict")
	}
	writeStatusFile(t, filepath.Join(repo, "untracked.txt"), "new\n")

	status := assertStatusMatchesGit(t, repo)
	if len(status.Conflicts) != 1 || status.Conflicts[0].Path != "conflict.txt" {
		t.Fatalf("Conflicts = %+v, want conflict.txt", status.Conflicts)
	}
	if !status.Dirty {
		t.Fatal("conflicted repository reported Dirty = false")
	}
}
