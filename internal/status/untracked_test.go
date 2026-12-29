/*
Package status tests cover untracked-file discovery, layered ignore rules,
nested repositories, gitlinks, and differential checks against git status.
*/
package status

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/ri5hii/hold/internal/git"
)

// Verifies untracked discovery with ignores, tracked paths, symlinks, and nested repos.
func TestFindUntracked(t *testing.T) {
	root := t.TempDir()
	commonDir := t.TempDir()

	writeStatusFile(t, filepath.Join(commonDir, "info", "exclude"), "excluded.txt\n*.excluded\n")
	writeStatusFile(t, filepath.Join(root, ".gitignore"), "*.log\nbuild/\n")
	writeStatusFile(t, filepath.Join(root, "tracked.txt"), "tracked\n")
	writeStatusFile(t, filepath.Join(root, "untracked.txt"), "untracked\n")
	writeStatusFile(t, filepath.Join(root, "ignored.log"), "ignored\n")
	writeStatusFile(t, filepath.Join(root, "excluded.txt"), "ignored\n")
	writeStatusFile(t, filepath.Join(root, "other.excluded"), "ignored\n")
	writeStatusFile(t, filepath.Join(root, "dir", ".gitignore"), "!keep.log\n")
	writeStatusFile(t, filepath.Join(root, "dir", "tracked.txt"), "tracked\n")
	writeStatusFile(t, filepath.Join(root, "dir", "untracked.txt"), "untracked\n")
	writeStatusFile(t, filepath.Join(root, "dir", "keep.log"), "kept\n")
	writeStatusFile(t, filepath.Join(root, "dir", "ignored.log"), "ignored\n")
	writeStatusFile(t, filepath.Join(root, "build", "file.txt"), "ignored\n")
	writeStatusFile(t, filepath.Join(root, ".git", "config"), "")
	writeStatusFile(t, filepath.Join(root, "nestedrepo", "file.txt"), "nested\n")
	writeStatusFile(t, filepath.Join(root, "nestedrepo", ".git", "HEAD"), "")
	writeStatusFile(t, filepath.Join(root, "gitlinkdir", "file.txt"), "submodule\n")
	writeStatusFile(t, filepath.Join(root, "gitlinkdir", ".git", "HEAD"), "")
	if err := os.MkdirAll(filepath.Join(root, "emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("untracked.txt", filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	index := git.Index{Entries: []git.IndexEntry{
		worktreeTestIndexEntry(".gitignore", modeRegular, git.ObjectID{}),
		worktreeTestIndexEntry("tracked.txt", modeRegular, git.ObjectID{}),
		worktreeTestIndexEntry("dir/.gitignore", modeRegular, git.ObjectID{}),
		worktreeTestIndexEntry("dir/tracked.txt", modeRegular, git.ObjectID{}),
		worktreeTestIndexEntry("gitlinkdir", modeGitlink, git.ObjectID{}),
	}}

	got, err := findUntracked(root, commonDir, index)
	if err != nil {
		t.Fatalf("findUntracked() error = %v", err)
	}
	want := []string{
		"dir/keep.log",
		"dir/untracked.txt",
		"link",
		"nestedrepo/",
		"untracked.txt",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("findUntracked() = %v, want %v", got, want)
	}
}

// Verifies untracked discovery in an index-less repository and bare repositories.
func TestReadUntrackedPathsNoIndexAndBare(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	writeStatusFile(t, filepath.Join(repo, "new.txt"), "new\n")
	info, err := git.Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	got, err := ReadUntrackedPaths(info)
	if err != nil {
		t.Fatalf("ReadUntrackedPaths() error = %v", err)
	}
	want := []string{"new.txt"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadUntrackedPaths() = %v, want %v", got, want)
	}

	bare := t.TempDir()
	runGit(t, bare, "init", "-q", "--bare")
	bareInfo, err := git.Resolve(bare)
	if err != nil {
		t.Fatalf("Resolve(bare) error = %v", err)
	}
	got, err = ReadUntrackedPaths(bareInfo)
	if err != nil {
		t.Fatalf("ReadUntrackedPaths(bare) error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ReadUntrackedPaths(bare) = %v, want none", got)
	}
}

// Compares untracked discovery with git status --porcelain=v2 -uall.
func TestReadUntrackedPathsDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")

	writeStatusFile(t, filepath.Join(repo, ".gitignore"), strings.Join([]string{
		"*.log",
		"build/",
		"!important.log",
	}, "\n")+"\n")
	writeStatusFile(t, filepath.Join(repo, "dir", ".gitignore"), "!keep.log\nlocal.tmp\n")
	writeStatusFile(t, filepath.Join(repo, ".git", "info", "exclude"), "*.excluded\n")
	writeStatusFile(t, filepath.Join(repo, "tracked.txt"), "tracked\n")
	writeStatusFile(t, filepath.Join(repo, "dir", "tracked.txt"), "tracked\n")
	runGit(t, repo, "add", ".gitignore", "dir/.gitignore", "tracked.txt", "dir/tracked.txt")
	runGit(t, repo, "commit", "-q", "-m", "base")

	writeStatusFile(t, filepath.Join(repo, "untracked.txt"), "new\n")
	writeStatusFile(t, filepath.Join(repo, "dir", "untracked.txt"), "new\n")
	writeStatusFile(t, filepath.Join(repo, "dir", "keep.log"), "kept\n")
	writeStatusFile(t, filepath.Join(repo, "ignored.log"), "ignored\n")
	writeStatusFile(t, filepath.Join(repo, "dir", "ignored.log"), "ignored\n")
	writeStatusFile(t, filepath.Join(repo, "important.log"), "kept\n")
	writeStatusFile(t, filepath.Join(repo, "build", "file.txt"), "ignored\n")
	writeStatusFile(t, filepath.Join(repo, "dir", "local.tmp"), "ignored\n")
	writeStatusFile(t, filepath.Join(repo, "excluded.excluded"), "ignored\n")
	if err := os.MkdirAll(filepath.Join(repo, "emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("untracked.txt", filepath.Join(repo, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	nested := filepath.Join(repo, "nestedrepo")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, nested, "init", "-q")
	writeStatusFile(t, filepath.Join(nested, "file.txt"), "nested\n")

	info, err := git.Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	got, err := ReadUntrackedPaths(info)
	if err != nil {
		t.Fatalf("ReadUntrackedPaths() error = %v", err)
	}

	var want []string
	raw := runGit(t, repo, "status", "--porcelain=v2", "-z", "--untracked-files=all", "--no-renames")
	for _, record := range strings.Split(string(raw), "\x00") {
		if strings.HasPrefix(record, "? ") {
			want = append(want, record[2:])
		}
	}
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadUntrackedPaths() = %v, git reports %v", got, want)
	}
}
