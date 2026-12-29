/*
Package git tests cover commit header decoding, including tree/parent object
IDs, malformed payloads, and differential checks against Git.
*/
package git

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// Parses a test object ID from hex, failing the test on invalid input.
func mustCommitTestObjectID(t *testing.T, hexID string) ObjectID {
	t.Helper()
	oid, err := parseObjectID(hexID)
	if err != nil {
		t.Fatalf("parseObjectID(%q) error = %v", hexID, err)
	}
	return oid
}

// Verifies commit tree and parent decoding, including extra headers.
func TestParseCommit(t *testing.T) {
	tree := mustCommitTestObjectID(t, "1111111111111111111111111111111111111111")
	parent := mustCommitTestObjectID(t, "2222222222222222222222222222222222222222")
	secondParent := mustCommitTestObjectID(t, "3333333333333333333333333333333333333333")

	t.Run("no parents", func(t *testing.T) {
		data := []byte(fmt.Sprintf("tree %x\nauthor A <a@example.com> 0 +0000\ncommitter A <a@example.com> 0 +0000\n\ninitial\n", tree[:]))
		got, err := parseCommit(data)
		if err != nil {
			t.Fatalf("parseCommit() error = %v", err)
		}
		if got.Tree != tree {
			t.Fatalf("Tree = %x, want %x", got.Tree, tree)
		}
		if len(got.Parents) != 0 {
			t.Fatalf("Parents = %v, want none", got.Parents)
		}
	})

	t.Run("multiple parents and continuation header", func(t *testing.T) {
		data := []byte(fmt.Sprintf(
			"tree %x\nparent %x\nparent %x\ngpgsig -----BEGIN PGP SIGNATURE-----\n continuation line\n -----END PGP SIGNATURE-----\nauthor A <a@example.com> 0 +0000\ncommitter A <a@example.com> 0 +0000\n\nmerge\n",
			tree[:], parent[:], secondParent[:],
		))
		got, err := parseCommit(data)
		if err != nil {
			t.Fatalf("parseCommit() error = %v", err)
		}
		if got.Tree != tree {
			t.Fatalf("Tree = %x, want %x", got.Tree, tree)
		}
		if len(got.Parents) != 2 || got.Parents[0] != parent || got.Parents[1] != secondParent {
			t.Fatalf("Parents = %x, want [%x %x]", got.Parents, parent, secondParent)
		}
	})

	t.Run("empty message", func(t *testing.T) {
		data := []byte(fmt.Sprintf("tree %x\n\n", tree[:]))
		got, err := parseCommit(data)
		if err != nil {
			t.Fatalf("parseCommit() error = %v", err)
		}
		if got.Tree != tree || len(got.Parents) != 0 {
			t.Fatalf("parseCommit() = %+v, want tree %x", got, tree)
		}
	})
}

// Rejects malformed and truncated commit payloads.
func TestParseCommitMalformed(t *testing.T) {
	tree := "1111111111111111111111111111111111111111"
	parent := "2222222222222222222222222222222222222222"

	tests := []struct {
		name string
		data []byte
	}{
		{name: "empty", data: nil},
		{name: "truncated tree line", data: []byte("tree " + tree)},
		{name: "missing tree header", data: []byte("parent " + parent + "\n\n")},
		{name: "tree without space", data: []byte("tree" + tree + "\n\n")},
		{name: "invalid tree oid", data: []byte("tree abc\n\n")},
		{name: "short tree oid", data: []byte("tree 111111111111111111111111111111111111111\n\n")},
		{name: "missing header terminator", data: []byte("tree " + tree + "\n")},
		{name: "missing blank line", data: []byte("tree " + tree + "\nparent " + parent + "\n")},
		{name: "truncated parent line", data: []byte("tree " + tree + "\nparent " + parent)},
		{name: "invalid parent oid", data: []byte("tree " + tree + "\nparent bad\n\n")},
		{name: "malformed header", data: []byte("tree " + tree + "\nno-space\n\n")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseCommit(tc.data); !errors.Is(err, ErrInvalidObject) {
				t.Fatalf("parseCommit() error = %v, want ErrInvalidObject", err)
			}
		})
	}
}

// Compares parsed commit tree and parents with Git's own interpretation.
func TestParseCommitDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	writeFile(t, filepath.Join(repo, "file.txt"), "one\n")
	runGit(t, repo, "add", "file.txt")
	runGit(t, repo, "commit", "-q", "-m", "first")
	writeFile(t, filepath.Join(repo, "file.txt"), "two\n")
	runGit(t, repo, "add", "file.txt")
	runGit(t, repo, "commit", "-q", "-m", "second")

	raw := runGitOutput(t, repo, "cat-file", "commit", "HEAD")
	got, err := parseCommit(raw)
	if err != nil {
		t.Fatalf("parseCommit() error = %v", err)
	}

	treeHex := strings.TrimSpace(string(runGitOutput(t, repo, "rev-parse", "HEAD^{tree}")))
	wantTree := mustCommitTestObjectID(t, treeHex)
	if got.Tree != wantTree {
		t.Fatalf("Tree = %x, want %x", got.Tree, wantTree)
	}

	parentHex := strings.TrimSpace(string(runGitOutput(t, repo, "rev-parse", "HEAD^")))
	wantParent := mustCommitTestObjectID(t, parentHex)
	if len(got.Parents) != 1 || got.Parents[0] != wantParent {
		t.Fatalf("Parents = %x, want [%x]", got.Parents, wantParent)
	}
}
