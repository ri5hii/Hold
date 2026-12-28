/*
Package git tests cover HEAD parsing, packed-refs parsing, and ref resolution
across loose refs, packed refs, symbolic chains, and malformed inputs.
*/
package git

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Checks symbolic, detached, CRLF, missing, and malformed HEAD files.
func TestReadHead(t *testing.T) {
	t.Run("symbolic ref", func(t *testing.T) {
		gitDir := t.TempDir()
		writeFile(t, filepath.Join(gitDir, "HEAD"), "ref: refs/heads/main\n")

		got, err := ReadHead(gitDir)
		if err != nil {
			t.Fatalf("ReadHead() error = %v", err)
		}
		want := Head{Ref: "refs/heads/main"}
		if got != want {
			t.Fatalf("ReadHead() = %+v, want %+v", got, want)
		}
	})

	t.Run("symbolic ref with CRLF", func(t *testing.T) {
		gitDir := t.TempDir()
		writeFile(t, filepath.Join(gitDir, "HEAD"), "ref: refs/heads/main\r\n")

		got, err := ReadHead(gitDir)
		if err != nil {
			t.Fatalf("ReadHead() error = %v", err)
		}
		if got.Ref != "refs/heads/main" || got.Detached || got.Hash != "" {
			t.Fatalf("ReadHead() = %+v, want symbolic ref refs/heads/main", got)
		}
	})

	t.Run("detached HEAD", func(t *testing.T) {
		gitDir := t.TempDir()
		hash := "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
		writeFile(t, filepath.Join(gitDir, "HEAD"), hash+"\n")

		got, err := ReadHead(gitDir)
		if err != nil {
			t.Fatalf("ReadHead() error = %v", err)
		}
		want := Head{Hash: hash, Detached: true}
		if got != want {
			t.Fatalf("ReadHead() = %+v, want %+v", got, want)
		}
	})

	t.Run("missing HEAD", func(t *testing.T) {
		_, err := ReadHead(t.TempDir())
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("error = %v, want os.ErrNotExist", err)
		}
	})

	t.Run("empty HEAD", func(t *testing.T) {
		gitDir := t.TempDir()
		writeFile(t, filepath.Join(gitDir, "HEAD"), "")

		_, err := ReadHead(gitDir)
		if !errors.Is(err, ErrInvalidGitDir) {
			t.Fatalf("error = %v, want ErrInvalidGitDir", err)
		}
	})

	t.Run("empty symbolic ref", func(t *testing.T) {
		gitDir := t.TempDir()
		writeFile(t, filepath.Join(gitDir, "HEAD"), "ref: \n")

		_, err := ReadHead(gitDir)
		if !errors.Is(err, ErrInvalidGitDir) {
			t.Fatalf("error = %v, want ErrInvalidGitDir", err)
		}
	})
}

// Verifies missing files, comment/peeled filtering, CRLF, and malformed packed-refs lines.
func TestReadPackedRefs(t *testing.T) {
	t.Run("missing packed-refs returns empty map", func(t *testing.T) {
		refs, err := ReadPackedRefs(t.TempDir())
		if err != nil {
			t.Fatalf("ReadPackedRefs() error = %v", err)
		}
		if len(refs) != 0 {
			t.Fatalf("len(refs) = %d, want 0", len(refs))
		}
	})

	t.Run("parses refs and ignores comments and peeled lines", func(t *testing.T) {
		commonDir := t.TempDir()
		content := "# pack-refs with: peeled fully-peeled sorted\n" +
			"1111111111111111111111111111111111111111 refs/heads/main\r\n" +
			"2222222222222222222222222222222222222222 refs/tags/v1.0\n" +
			"^3333333333333333333333333333333333333333\n" +
			"\n"
		writeFile(t, filepath.Join(commonDir, "packed-refs"), content)

		refs, err := ReadPackedRefs(commonDir)
		if err != nil {
			t.Fatalf("ReadPackedRefs() error = %v", err)
		}
		if len(refs) != 2 {
			t.Fatalf("len(refs) = %d, want 2", len(refs))
		}
		if refs["refs/heads/main"] != "1111111111111111111111111111111111111111" {
			t.Fatalf("main ref = %q", refs["refs/heads/main"])
		}
		if refs["refs/tags/v1.0"] != "2222222222222222222222222222222222222222" {
			t.Fatalf("tag ref = %q", refs["refs/tags/v1.0"])
		}
	})

	t.Run("malformed line", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "packed-refs"), "bad-line\n")

		_, err := ReadPackedRefs(commonDir)
		if !errors.Is(err, ErrInvalidGitDir) {
			t.Fatalf("error = %v, want ErrInvalidGitDir", err)
		}
	})
}

// Covers loose and packed resolution, precedence, symbolic refs, cycles, and invalid ref files.
func TestResolveRef(t *testing.T) {
	t.Run("loose ref", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "main"), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n")

		got, err := ResolveRef(commonDir, "refs/heads/main")
		if err != nil {
			t.Fatalf("ResolveRef() error = %v", err)
		}
		if got != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
			t.Fatalf("ResolveRef() = %q", got)
		}
	})

	t.Run("packed fallback", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "packed-refs"), "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb refs/heads/main\n")

		got, err := ResolveRef(commonDir, "refs/heads/main")
		if err != nil {
			t.Fatalf("ResolveRef() error = %v", err)
		}
		if got != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
			t.Fatalf("ResolveRef() = %q", got)
		}
	})

	t.Run("loose wins over packed", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "main"), "loosehash\n")
		writeFile(t, filepath.Join(commonDir, "packed-refs"), "packedhash refs/heads/main\n")

		got, err := ResolveRef(commonDir, "refs/heads/main")
		if err != nil {
			t.Fatalf("ResolveRef() error = %v", err)
		}
		if got != "loosehash" {
			t.Fatalf("ResolveRef() = %q, want loose ref to win", got)
		}
	})

	t.Run("symbolic ref resolves recursively", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "alias"), "ref: refs/heads/main\n")
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "main"), "cccccccccccccccccccccccccccccccccccccccc\n")

		got, err := ResolveRef(commonDir, "refs/heads/alias")
		if err != nil {
			t.Fatalf("ResolveRef() error = %v", err)
		}
		if got != "cccccccccccccccccccccccccccccccccccccccc" {
			t.Fatalf("ResolveRef() = %q", got)
		}
	})

	t.Run("symbolic ref resolves to packed ref", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "alias"), "ref: refs/heads/main\r\n")
		writeFile(t, filepath.Join(commonDir, "packed-refs"), "dddddddddddddddddddddddddddddddddddddddd refs/heads/main\n")

		got, err := ResolveRef(commonDir, "refs/heads/alias")
		if err != nil {
			t.Fatalf("ResolveRef() error = %v", err)
		}
		if got != "dddddddddddddddddddddddddddddddddddddddd" {
			t.Fatalf("ResolveRef() = %q", got)
		}
	})

	t.Run("missing ref", func(t *testing.T) {
		_, err := ResolveRef(t.TempDir(), "refs/heads/missing")
		if !errors.Is(err, ErrRefNotFound) {
			t.Fatalf("error = %v, want ErrRefNotFound", err)
		}
	})

	t.Run("symbolic ref cycle", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "a"), "ref: refs/heads/b\n")
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "b"), "ref: refs/heads/a\n")

		_, err := ResolveRef(commonDir, "refs/heads/a")
		if !errors.Is(err, ErrInvalidGitDir) {
			t.Fatalf("error = %v, want ErrInvalidGitDir", err)
		}
	})

	t.Run("empty loose ref", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "main"), "\n")

		_, err := ResolveRef(commonDir, "refs/heads/main")
		if !errors.Is(err, ErrInvalidGitDir) {
			t.Fatalf("error = %v, want ErrInvalidGitDir", err)
		}
	})

	t.Run("empty symbolic ref target", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "main"), "ref: \n")

		_, err := ResolveRef(commonDir, "refs/heads/main")
		if !errors.Is(err, ErrInvalidGitDir) {
			t.Fatalf("error = %v, want ErrInvalidGitDir", err)
		}
	})

	t.Run("CRLF trimmed", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "main"), "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee\r\n")

		got, err := ResolveRef(commonDir, "refs/heads/main")
		if err != nil {
			t.Fatalf("ResolveRef() error = %v", err)
		}
		if got != "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee" {
			t.Fatalf("ResolveRef() = %q", got)
		}
	})
}
