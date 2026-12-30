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

// Parses an object ID from hex for ref tests.
func mustRefTestOID(t *testing.T, hexID string) ObjectID {
	t.Helper()
	oid, err := parseObjectID(hexID)
	if err != nil {
		t.Fatal(err)
	}
	return oid
}

// Verifies ref enumeration across loose, packed, symbolic, and malformed refs.
func TestListRefs(t *testing.T) {
	t.Run("merges loose and packed with loose precedence", func(t *testing.T) {
		commonDir := t.TempDir()
		mainHash := "1111111111111111111111111111111111111111"
		packedMainHash := "2222222222222222222222222222222222222222"
		packedHash := "3333333333333333333333333333333333333333"
		remoteHash := "4444444444444444444444444444444444444444"
		featureHash := "5555555555555555555555555555555555555555"

		writeFile(t, filepath.Join(commonDir, "packed-refs"), "# pack-refs\n"+packedMainHash+" refs/heads/main\n"+packedHash+" refs/heads/packed\n")
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "main"), mainHash+"\n")
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "feature", "x"), featureHash+"\n")
		writeFile(t, filepath.Join(commonDir, "refs", "remotes", "origin", "main"), remoteHash+"\n")
		writeFile(t, filepath.Join(commonDir, "refs", "remotes", "origin", "HEAD"), "ref: refs/remotes/origin/main\n")

		got, err := ListRefs(commonDir, "refs/")
		if err != nil {
			t.Fatalf("ListRefs() error = %v", err)
		}
		want := []Ref{
			{Name: "refs/heads/feature/x", OID: mustRefTestOID(t, featureHash)},
			{Name: "refs/heads/main", OID: mustRefTestOID(t, mainHash)},
			{Name: "refs/heads/packed", OID: mustRefTestOID(t, packedHash)},
			{Name: "refs/remotes/origin/HEAD", OID: mustRefTestOID(t, remoteHash), Symref: "refs/remotes/origin/main"},
			{Name: "refs/remotes/origin/main", OID: mustRefTestOID(t, remoteHash)},
		}
		if len(got) != len(want) {
			t.Fatalf("ListRefs() = %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("ListRefs()[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}

		heads, err := ListRefs(commonDir, "refs/heads/")
		if err != nil {
			t.Fatalf("ListRefs(heads) error = %v", err)
		}
		if len(heads) != 3 || heads[1].Name != "refs/heads/main" || heads[1].OID != mustRefTestOID(t, mainHash) {
			t.Fatalf("ListRefs(heads) = %+v", heads)
		}
	})

	t.Run("missing refs directory with packed refs", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "packed-refs"), "1111111111111111111111111111111111111111 refs/heads/main\n")
		got, err := ListRefs(commonDir, "refs/heads/")
		if err != nil {
			t.Fatalf("ListRefs() error = %v", err)
		}
		if len(got) != 1 || got[0].Name != "refs/heads/main" {
			t.Fatalf("ListRefs() = %+v", got)
		}
	})

	t.Run("invalid ref hash", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "main"), "not-an-oid\n")
		if _, err := ListRefs(commonDir, "refs/heads/"); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("ListRefs() error = %v, want ErrInvalidObject", err)
		}
	})

	t.Run("broken symbolic ref", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "refs", "heads", "alias"), "ref: refs/heads/missing\n")
		if _, err := ListRefs(commonDir, "refs/heads/"); !errors.Is(err, ErrRefNotFound) {
			t.Fatalf("ListRefs() error = %v, want ErrRefNotFound", err)
		}
	})
}

// Checks typed HEAD resolution for attached, detached, and unborn states.
func TestReadHeadState(t *testing.T) {
	t.Run("attached branch", func(t *testing.T) {
		dir := t.TempDir()
		hash := "1111111111111111111111111111111111111111"
		writeFile(t, filepath.Join(dir, "HEAD"), "ref: refs/heads/feature/x\n")
		writeFile(t, filepath.Join(dir, "refs", "heads", "feature", "x"), hash+"\n")

		got, err := ReadHeadState(Info{GitDir: dir, CommonDir: dir})
		if err != nil {
			t.Fatalf("ReadHeadState() error = %v", err)
		}
		want := HeadState{
			Ref:    "refs/heads/feature/x",
			Branch: "feature/x",
			OID:    mustRefTestOID(t, hash),
		}
		if got != want {
			t.Fatalf("ReadHeadState() = %+v, want %+v", got, want)
		}
	})

	t.Run("detached", func(t *testing.T) {
		dir := t.TempDir()
		hash := "2222222222222222222222222222222222222222"
		writeFile(t, filepath.Join(dir, "HEAD"), hash+"\n")

		got, err := ReadHeadState(Info{GitDir: dir, CommonDir: dir})
		if err != nil {
			t.Fatalf("ReadHeadState() error = %v", err)
		}
		if !got.Detached || got.OID != mustRefTestOID(t, hash) || got.Ref != "" || got.Branch != "" {
			t.Fatalf("ReadHeadState() = %+v", got)
		}
	})

	t.Run("unborn", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "HEAD"), "ref: refs/heads/main\n")

		got, err := ReadHeadState(Info{GitDir: dir, CommonDir: dir})
		if err != nil {
			t.Fatalf("ReadHeadState() error = %v", err)
		}
		if !got.Unborn || got.Ref != "refs/heads/main" || got.Branch != "main" || got.Detached {
			t.Fatalf("ReadHeadState() = %+v", got)
		}
	})

	t.Run("invalid detached hash", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "HEAD"), "bad\n")
		if _, err := ReadHeadState(Info{GitDir: dir, CommonDir: dir}); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("ReadHeadState() error = %v, want ErrInvalidObject", err)
		}
	})

	t.Run("invalid resolved ref hash", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "HEAD"), "ref: refs/heads/main\n")
		writeFile(t, filepath.Join(dir, "refs", "heads", "main"), "bad\n")
		if _, err := ReadHeadState(Info{GitDir: dir, CommonDir: dir}); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("ReadHeadState() error = %v, want ErrInvalidObject", err)
		}
	})
}
