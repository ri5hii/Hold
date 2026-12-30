/*
Package git tests cover stash reflog parsing, newest-first ordering, worktree
sharing, missing metadata, malformed lines, and differential checks against Git.
*/
package git

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Verifies ReadStashes matches git stash list across messages, linked worktrees, and packing.
func TestReadStashesDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := filepath.Join(t.TempDir(), "main")
	writeFile(t, filepath.Join(repo, "base.txt"), "base\n")
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	runGit(t, repo, "add", "base.txt")
	runGit(t, repo, "commit", "-q", "-m", "base")

	writeFile(t, filepath.Join(repo, "base.txt"), "one\n")
	runGit(t, repo, "stash", "push", "-q", "-m", "first stash")
	writeFile(t, filepath.Join(repo, "base.txt"), "two\n")
	writeFile(t, filepath.Join(repo, "untracked.txt"), "extra\n")
	runGit(t, repo, "stash", "push", "-q", "-u", "-m", "second stash")

	info, err := Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	assertStashesMatchGit(t, repo, info)

	t.Run("linked worktree shares stash list", func(t *testing.T) {
		worktree := filepath.Join(t.TempDir(), "wt")
		runGit(t, repo, "worktree", "add", "-q", worktree, "-b", "other")
		writeFile(t, filepath.Join(worktree, "base.txt"), "from worktree\n")
		runGit(t, worktree, "stash", "push", "-q", "-m", "worktree stash")

		wtInfo, err := Resolve(worktree)
		if err != nil {
			t.Fatalf("Resolve(worktree) error = %v", err)
		}
		assertStashesMatchGit(t, worktree, wtInfo)
		assertStashesMatchGit(t, repo, info)
	})

	t.Run("packed objects", func(t *testing.T) {
		runGit(t, repo, "repack", "-adfq")
		runGit(t, repo, "prune-packed", "-q")
		assertStashesMatchGit(t, repo, info)
	})
}

// Compares ReadStashes against the fields printed by git stash list.
func assertStashesMatchGit(t *testing.T, repo string, info Info) []StashEntry {
	t.Helper()
	got, err := ReadStashes(info)
	if err != nil {
		t.Fatalf("ReadStashes() error = %v", err)
	}

	raw := string(runGit(t, repo, "stash", "list", "--format=%H%x00%gs"))
	var want []StashEntry
	for _, line := range strings.Split(raw, "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x00", 2)
		if len(parts) != 2 {
			t.Fatalf("malformed git stash list line %q", line)
		}
		oid, err := parseObjectID(parts[0])
		if err != nil {
			t.Fatalf("stash OID %q: %v", parts[0], err)
		}
		want = append(want, StashEntry{
			Index:   len(want),
			OID:     oid,
			Message: parts[1],
		})
	}
	if len(got) != len(want) || !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadStashes() = %+v, want %+v", got, want)
	}
	return got
}

// Covers missing refs/logs, malformed lines, and stale reflogs without a stash ref.
func TestReadStashesEdgeCases(t *testing.T) {
	t.Run("no repository metadata", func(t *testing.T) {
		got, err := ReadStashes(Info{CommonDir: t.TempDir()})
		if err != nil {
			t.Fatalf("ReadStashes() error = %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("ReadStashes() = %+v, want none", got)
		}
	})

	t.Run("ref without reflog", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "refs", "stash"), strings.Repeat("1", 40)+"\n")
		got, err := ReadStashes(Info{CommonDir: dir})
		if err != nil {
			t.Fatalf("ReadStashes() error = %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("ReadStashes() = %+v, want none", got)
		}
	})

	t.Run("stale reflog without ref", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "logs", "refs", "stash"),
			strings.Repeat("0", 40)+" "+strings.Repeat("1", 40)+" T <t@e> 1 +0000\tstale\n")
		got, err := ReadStashes(Info{CommonDir: dir})
		if err != nil {
			t.Fatalf("ReadStashes() error = %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("ReadStashes() = %+v, want none", got)
		}
	})

	t.Run("malformed lines", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "refs", "stash"), strings.Repeat("1", 40)+"\n")
		for _, line := range []string{
			"not-a-reflog-line\n",
			strings.Repeat("0", 40) + " " + strings.Repeat("1", 39) + " T <t@e> 1 +0000\tbad oid\n",
			strings.Repeat("0", 40) + " " + strings.Repeat("1", 40) + " missing tab\n",
		} {
			writeFile(t, filepath.Join(dir, "logs", "refs", "stash"), line)
			if _, err := ReadStashes(Info{CommonDir: dir}); !errors.Is(err, ErrInvalidGitDir) {
				t.Fatalf("ReadStashes(%q) error = %v, want ErrInvalidGitDir", line, err)
			}
		}
	})
}
