/*
Package git tests exercise gitdir discovery and validation, including normal,
bare, worktree, submodule-style, and malformed repository layouts.
*/
package git

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Writes a fixture file, creating any missing parent directories.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Creates the minimum gitdir layout needed to pass Resolve validation.
func makeGitDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "refs"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "HEAD"), "ref: refs/heads/main\n")
}

// Covers .git directories, missing entries, gitfile pointers, symlinks, and invalid gitfiles.
func TestResolveDotGit(t *testing.T) {
	t.Run("directory", func(t *testing.T) {
		root := t.TempDir()
		gitDir := filepath.Join(root, ".git")
		if err := os.Mkdir(gitDir, 0o755); err != nil {
			t.Fatal(err)
		}

		got, found, err := resolveDotGit(root)
		if err != nil {
			t.Fatalf("resolveDotGit() error = %v", err)
		}
		if !found {
			t.Fatal("found = false, want true")
		}
		if got != gitDir {
			t.Fatalf("gitDir = %q, want %q", got, gitDir)
		}
	})

	t.Run("missing", func(t *testing.T) {
		got, found, err := resolveDotGit(t.TempDir())
		if err != nil {
			t.Fatalf("resolveDotGit() error = %v, want nil fallback signal", err)
		}
		if found {
			t.Fatal("found = true, want false")
		}
		if got != "" {
			t.Fatalf("gitDir = %q, want empty", got)
		}
	})

	t.Run("gitfile relative target", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, ".git"), "gitdir: real-gitdir\n")

		got, found, err := resolveDotGit(root)
		if err != nil {
			t.Fatalf("resolveDotGit() error = %v", err)
		}
		if !found {
			t.Fatal("found = false, want true")
		}
		want := filepath.Join(root, "real-gitdir")
		if got != want {
			t.Fatalf("gitDir = %q, want %q", got, want)
		}
	})

	t.Run("symlink to directory", func(t *testing.T) {
		root := t.TempDir()
		target := filepath.Join(t.TempDir(), "actual-git")
		if err := os.Mkdir(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, ".git")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}

		got, found, err := resolveDotGit(root)
		if err != nil {
			t.Fatalf("resolveDotGit() error = %v", err)
		}
		if !found {
			t.Fatal("found = false, want true")
		}
		if want := filepath.Join(root, ".git"); got != want {
			t.Fatalf("gitDir = %q, want %q", got, want)
		}
	})

	t.Run("garbage gitfile", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, ".git"), "not a gitdir pointer\n")

		_, found, err := resolveDotGit(root)
		if found {
			t.Fatal("found = true, want false")
		}
		if !errors.Is(err, ErrInvalidGitDir) {
			t.Fatalf("error = %v, want ErrInvalidGitDir", err)
		}
	})
}

// Verifies gitfile parsing for relative/absolute targets, line endings, spaces, and invalid contents.
func TestParseGitFile(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	gitFile := filepath.Join(repo, ".git")

	absTarget := filepath.Join(root, "somewhere", "else")
	wantAbs, err := filepath.Abs(absTarget)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		content string
		want    string
		wantErr bool
	}{
		{
			name:    "relative target with newline",
			content: "gitdir: ../main/.git/worktrees/wt\n",
			want:    filepath.Join(root, "main", ".git", "worktrees", "wt"),
		},
		{
			name:    "absolute target",
			content: "gitdir: " + wantAbs + "\n",
			want:    wantAbs,
		},
		{
			name:    "CRLF line ending",
			content: "gitdir: sub\r\n",
			want:    filepath.Join(repo, "sub"),
		},
		{
			name:    "path with spaces",
			content: "gitdir: my git dir\n",
			want:    filepath.Join(repo, "my git dir"),
		},
		{
			name:    "first line only",
			content: "gitdir: first\nextra junk\n",
			want:    filepath.Join(repo, "first"),
		},
		{
			name:    "missing prefix",
			content: "foo: /some/path\n",
			wantErr: true,
		},
		{
			name:    "empty file",
			content: "",
			wantErr: true,
		},
		{
			name:    "empty target",
			content: "gitdir: \n",
			wantErr: true,
		},
	}

	// Each case rewrites the same .git file and checks the parsed target or error.
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			writeFile(t, gitFile, tc.content)

			got, err := parseGitFile(gitFile)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseGitFile() = %q, want error", got)
				}
				if !errors.Is(err, ErrInvalidGitDir) {
					t.Fatalf("error = %v, want ErrInvalidGitDir", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseGitFile() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("gitDir = %q, want %q", got, tc.want)
			}
		})
	}
}

// Ensures an unreadable .git file returns an error.
func TestParseGitFileReadError(t *testing.T) {
	_, err := parseGitFile(filepath.Join(t.TempDir(), "missing"))
	if err == nil {
		t.Fatal("parseGitFile() error = nil, want read error")
	}
}

// Checks full repository resolution for normal, bare, worktree, submodule, and broken layouts.
func TestResolve(t *testing.T) {
	t.Run("normal repository", func(t *testing.T) {
		root := t.TempDir()
		gitDir := filepath.Join(root, ".git")
		makeGitDir(t, gitDir)

		got, err := Resolve(root)
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		want := Info{Root: root, GitDir: gitDir, CommonDir: gitDir, Bare: false}
		if got != want {
			t.Fatalf("Resolve() = %+v, want %+v", got, want)
		}
	})

	t.Run("bare repository", func(t *testing.T) {
		root := t.TempDir()
		makeGitDir(t, root)

		got, err := Resolve(root)
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		want := Info{Root: root, GitDir: root, CommonDir: root, Bare: true}
		if got != want {
			t.Fatalf("Resolve() = %+v, want %+v", got, want)
		}
	})

	// Linked worktrees point .git at worktrees/<name> and store shared data via commondir.
	t.Run("worktree", func(t *testing.T) {
		tmp := t.TempDir()
		main := filepath.Join(tmp, "main")
		wt := filepath.Join(tmp, "wt")
		mainGitDir := filepath.Join(main, ".git")
		makeGitDir(t, mainGitDir)

		wtGitDir := filepath.Join(mainGitDir, "worktrees", "wt")
		writeFile(t, filepath.Join(wtGitDir, "HEAD"), "ref: refs/heads/wt\n")
		writeFile(t, filepath.Join(wtGitDir, "commondir"), "../..\n")
		writeFile(t, filepath.Join(wt, ".git"), "gitdir: ../main/.git/worktrees/wt\n")

		got, err := Resolve(wt)
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		want := Info{Root: wt, GitDir: wtGitDir, CommonDir: mainGitDir, Bare: false}
		if got != want {
			t.Fatalf("Resolve() = %+v, want %+v", got, want)
		}
	})

	// A submodule gitfile has no commondir, so the module gitdir is also common.
	t.Run("submodule style gitfile has no commondir", func(t *testing.T) {
		tmp := t.TempDir()
		main := filepath.Join(tmp, "main")
		mainGitDir := filepath.Join(main, ".git")
		makeGitDir(t, mainGitDir)

		modGitDir := filepath.Join(mainGitDir, "modules", "sub")
		writeFile(t, filepath.Join(modGitDir, "HEAD"), "ref: refs/heads/main\n")
		app := filepath.Join(tmp, "app")
		writeFile(t, filepath.Join(app, ".git"), "gitdir: ../main/.git/modules/sub\n")

		got, err := Resolve(app)
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		want := Info{Root: app, GitDir: modGitDir, CommonDir: modGitDir, Bare: false}
		if got != want {
			t.Fatalf("Resolve() = %+v, want %+v", got, want)
		}
	})

	t.Run("not a repository", func(t *testing.T) {
		_, err := Resolve(t.TempDir())
		if !errors.Is(err, ErrNotRepository) {
			t.Fatalf("error = %v, want ErrNotRepository", err)
		}
	})

	t.Run("gitdir without HEAD", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}

		_, err := Resolve(root)
		if !errors.Is(err, ErrInvalidGitDir) {
			t.Fatalf("error = %v, want ErrInvalidGitDir", err)
		}
	})

	t.Run("dangling gitfile", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, ".git"), "gitdir: does-not-exist\n")

		_, err := Resolve(root)
		if !errors.Is(err, ErrInvalidGitDir) {
			t.Fatalf("error = %v, want ErrInvalidGitDir", err)
		}
	})

	t.Run("empty commondir", func(t *testing.T) {
		tmp := t.TempDir()
		main := filepath.Join(tmp, "main")
		wt := filepath.Join(tmp, "wt")
		mainGitDir := filepath.Join(main, ".git")
		makeGitDir(t, mainGitDir)

		wtGitDir := filepath.Join(mainGitDir, "worktrees", "wt")
		writeFile(t, filepath.Join(wtGitDir, "HEAD"), "ref: refs/heads/wt\n")
		writeFile(t, filepath.Join(wtGitDir, "commondir"), "\n")
		writeFile(t, filepath.Join(wt, ".git"), "gitdir: ../main/.git/worktrees/wt\n")

		_, err := Resolve(wt)
		if !errors.Is(err, ErrInvalidGitDir) {
			t.Fatalf("error = %v, want ErrInvalidGitDir", err)
		}
	})
}
