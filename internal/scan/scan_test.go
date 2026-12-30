/*
Package scan tests cover canonical path handling, strict repository resolution,
and nearest-repository walk-up behavior, including symlinks and file inputs.
*/
package scan

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ri5hii/hold/internal/git"
)

// Writes a test fixture file, creating parent directories as needed.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Creates the minimum layout git.Resolve accepts for a normal repository.
func makeRepo(t *testing.T, root string) {
	t.Helper()
	gitDir := filepath.Join(root, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(gitDir, "HEAD"), "ref: refs/heads/main\n")
}

// Resolves symlinks in an expected path so comparisons hold on systems with symlinked temp directories.
func mustEvalSymlinks(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// Verifies relative paths, final and intermediate symlinks, and missing-path errors.
func TestCanonical(t *testing.T) {
	t.Run("relative path becomes absolute", func(t *testing.T) {
		base := t.TempDir()
		if err := os.Mkdir(filepath.Join(base, "repo"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(base)

		got, err := Canonical("repo")
		if err != nil {
			t.Fatalf("Canonical() error = %v", err)
		}
		want := mustEvalSymlinks(t, filepath.Join(base, "repo"))
		if got != want {
			t.Fatalf("Canonical() = %q, want %q", got, want)
		}
	})

	t.Run("final symlink resolved", func(t *testing.T) {
		base := t.TempDir()
		target := filepath.Join(base, "real")
		if err := os.Mkdir(target, 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(base, "link")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}

		got, err := Canonical(link)
		if err != nil {
			t.Fatalf("Canonical() error = %v", err)
		}
		want := mustEvalSymlinks(t, target)
		if got != want {
			t.Fatalf("Canonical() = %q, want %q", got, want)
		}
	})

	t.Run("intermediate symlink resolved", func(t *testing.T) {
		base := t.TempDir()
		target := filepath.Join(base, "real")
		if err := os.MkdirAll(filepath.Join(target, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(base, "link")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}

		got, err := Canonical(filepath.Join(link, "sub"))
		if err != nil {
			t.Fatalf("Canonical() error = %v", err)
		}
		want := mustEvalSymlinks(t, filepath.Join(target, "sub"))
		if got != want {
			t.Fatalf("Canonical() = %q, want %q", got, want)
		}
	})

	t.Run("missing path errors with ErrNotExist", func(t *testing.T) {
		_, err := Canonical(filepath.Join(t.TempDir(), "missing"))
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("error = %v, want os.ErrNotExist", err)
		}
	})
}

// Checks strict root resolution, rejection of files/subdirectories, symlink canonicalization, and missing paths.
func TestResolve(t *testing.T) {
	t.Run("repo root", func(t *testing.T) {
		root := t.TempDir()
		makeRepo(t, root)
		// TempDir may itself contain symlinks, so compare against the resolved path.
		canonicalRoot := mustEvalSymlinks(t, root)

		got, err := Resolve(root)
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		gitDir := filepath.Join(canonicalRoot, ".git")
		want := git.Info{Root: canonicalRoot, GitDir: gitDir, CommonDir: gitDir, Bare: false}
		if got != want {
			t.Fatalf("Resolve() = %+v, want %+v", got, want)
		}
	})

	t.Run("nested subdirectory is not a repo root", func(t *testing.T) {
		root := t.TempDir()
		makeRepo(t, root)
		sub := filepath.Join(root, "a", "b")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}

		_, err := Resolve(sub)
		if !errors.Is(err, git.ErrNotRepository) {
			t.Fatalf("error = %v, want git.ErrNotRepository", err)
		}
	})

	t.Run("regular file is not a repo root", func(t *testing.T) {
		root := t.TempDir()
		makeRepo(t, root)
		file := filepath.Join(root, "file.txt")
		writeFile(t, file, "hello\n")

		_, err := Resolve(file)
		if !errors.Is(err, git.ErrNotRepository) {
			t.Fatalf("error = %v, want git.ErrNotRepository", err)
		}
	})

	t.Run("missing path errors with ErrNotExist", func(t *testing.T) {
		_, err := Resolve(filepath.Join(t.TempDir(), "missing"))
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("error = %v, want os.ErrNotExist", err)
		}
	})

	t.Run("symlink resolves to canonical root", func(t *testing.T) {
		base := t.TempDir()
		root := filepath.Join(base, "repo")
		makeRepo(t, root)
		link := filepath.Join(base, "link")
		if err := os.Symlink(root, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		canonicalRoot := mustEvalSymlinks(t, root)

		got, err := Resolve(link)
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		gitDir := filepath.Join(canonicalRoot, ".git")
		want := git.Info{Root: canonicalRoot, GitDir: gitDir, CommonDir: gitDir, Bare: false}
		if got != want {
			t.Fatalf("Resolve() = %+v, want %+v", got, want)
		}
	})
}

// Covers walk-up from repo roots, nested directories, files, symlinks, outside paths, and broken nested repos.
func TestNearest(t *testing.T) {
	t.Run("from repo root", func(t *testing.T) {
		root := t.TempDir()
		makeRepo(t, root)
		canonicalRoot := mustEvalSymlinks(t, root)

		got, err := Nearest(root)
		if err != nil {
			t.Fatalf("Nearest() error = %v", err)
		}
		gitDir := filepath.Join(canonicalRoot, ".git")
		want := git.Info{Root: canonicalRoot, GitDir: gitDir, CommonDir: gitDir, Bare: false}
		if got != want {
			t.Fatalf("Nearest() = %+v, want %+v", got, want)
		}
	})

	t.Run("from nested directory", func(t *testing.T) {
		root := t.TempDir()
		makeRepo(t, root)
		sub := filepath.Join(root, "a", "b")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		canonicalRoot := mustEvalSymlinks(t, root)

		got, err := Nearest(sub)
		if err != nil {
			t.Fatalf("Nearest() error = %v", err)
		}
		if got.Root != canonicalRoot {
			t.Fatalf("Root = %q, want %q", got.Root, canonicalRoot)
		}
	})

	t.Run("from file inside repo", func(t *testing.T) {
		root := t.TempDir()
		makeRepo(t, root)
		file := filepath.Join(root, "a", "file.txt")
		writeFile(t, file, "hello\n")
		canonicalRoot := mustEvalSymlinks(t, root)

		got, err := Nearest(file)
		if err != nil {
			t.Fatalf("Nearest() error = %v", err)
		}
		if got.Root != canonicalRoot {
			t.Fatalf("Root = %q, want %q", got.Root, canonicalRoot)
		}
	})

	t.Run("from symlinked directory", func(t *testing.T) {
		base := t.TempDir()
		root := filepath.Join(base, "repo")
		makeRepo(t, root)
		sub := filepath.Join(root, "a")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(base, "link")
		if err := os.Symlink(sub, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		canonicalRoot := mustEvalSymlinks(t, root)

		got, err := Nearest(link)
		if err != nil {
			t.Fatalf("Nearest() error = %v", err)
		}
		if got.Root != canonicalRoot {
			t.Fatalf("Root = %q, want %q", got.Root, canonicalRoot)
		}
	})

	t.Run("outside any repo", func(t *testing.T) {
		_, err := Nearest(t.TempDir())
		if !errors.Is(err, git.ErrNotRepository) {
			t.Fatalf("error = %v, want git.ErrNotRepository", err)
		}
	})

	t.Run("broken nested repo stops walkup", func(t *testing.T) {
		root := t.TempDir()
		makeRepo(t, root)
		broken := filepath.Join(root, "broken")
		writeFile(t, filepath.Join(broken, ".git"), "not a gitdir pointer\n")

		_, err := Nearest(broken)
		if !errors.Is(err, git.ErrInvalidGitDir) {
			t.Fatalf("error = %v, want git.ErrInvalidGitDir", err)
		}
	})
}
