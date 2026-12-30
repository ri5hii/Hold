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

	meta := strings.TrimSuffix(string(runGitOutput(t, repo, "log", "-1", "--format=%an%x00%ae%x00%at%x00%cn%x00%ce%x00%ct%x00%s", "HEAD")), "\n")
	fields := strings.Split(meta, "\x00")
	if len(fields) != 7 {
		t.Fatalf("git metadata fields = %d (%q)", len(fields), fields)
	}
	if got.Author.Name != fields[0] || got.Author.Email != fields[1] || fmt.Sprintf("%d", got.Author.When.Unix()) != fields[2] {
		t.Fatalf("Author = %+v, git reports %q %q %q", got.Author, fields[0], fields[1], fields[2])
	}
	if got.Committer.Name != fields[3] || got.Committer.Email != fields[4] || fmt.Sprintf("%d", got.Committer.When.Unix()) != fields[5] {
		t.Fatalf("Committer = %+v, git reports %q %q %q", got.Committer, fields[3], fields[4], fields[5])
	}
	if got.Subject != fields[6] || got.Subject != "second" {
		t.Fatalf("Subject = %q, want %q", got.Subject, fields[6])
	}
	if got.Message != "second\n" {
		t.Fatalf("Message = %q, want %q", got.Message, "second\n")
	}
}

// Verifies author, committer, timezone, message, and subject extraction.
func TestParseCommitMetadata(t *testing.T) {
	tree := "1111111111111111111111111111111111111111"
	parent := "2222222222222222222222222222222222222222"
	message := "subject first\ncontinued line\n\nbody line\n"
	data := []byte(fmt.Sprintf(
		"tree %s\nparent %s\nauthor Alice <alice@example.com> 1700000000 +0530\ncommitter Bob <bob@example.com> 1700000100 -0700\n\n%s",
		tree, parent, message,
	))

	got, err := parseCommit(data)
	if err != nil {
		t.Fatalf("parseCommit() error = %v", err)
	}
	if got.Author.Name != "Alice" || got.Author.Email != "alice@example.com" || got.Author.When.Unix() != 1700000000 {
		t.Fatalf("Author = %+v", got.Author)
	}
	if _, offset := got.Author.When.Zone(); offset != 5*3600+30*60 {
		t.Fatalf("author timezone offset = %d", offset)
	}
	if got.Committer.Name != "Bob" || got.Committer.Email != "bob@example.com" || got.Committer.When.Unix() != 1700000100 {
		t.Fatalf("Committer = %+v", got.Committer)
	}
	if _, offset := got.Committer.When.Zone(); offset != -7*3600 {
		t.Fatalf("committer timezone offset = %d", offset)
	}
	if got.Message != message {
		t.Fatalf("Message = %q, want %q", got.Message, message)
	}
	if got.Subject != "subject first continued line" {
		t.Fatalf("Subject = %q", got.Subject)
	}

	t.Run("leading blank lines skipped in subject", func(t *testing.T) {
		data := []byte(fmt.Sprintf("tree %s\n\n\nleading subject\r\n\nbody\n", tree))
		got, err := parseCommit(data)
		if err != nil {
			t.Fatalf("parseCommit() error = %v", err)
		}
		if got.Subject != "leading subject" {
			t.Fatalf("Subject = %q, want %q", got.Subject, "leading subject")
		}
	})

	t.Run("author timezone preserved", func(t *testing.T) {
		signature, err := parseCommitSignature([]byte("A <a@example.com> 5 -0130"))
		if err != nil {
			t.Fatalf("parseCommitSignature() error = %v", err)
		}
		name, offset := signature.When.Zone()
		if name != "-0130" || offset != -5400 {
			t.Fatalf("Zone() = (%q, %d), want (-0130, -5400)", name, offset)
		}
	})
}

// Rejects malformed author and committer signatures.
func TestParseCommitMalformedSignatures(t *testing.T) {
	tree := "1111111111111111111111111111111111111111"
	badLines := []string{
		"author A <a@example.com>",
		"author A <a@example.com> nope +0000",
		"author A <a@example.com> 0 0000",
		"author A <a@example.com> 0 +9999",
		"author A <a@example.com> 0 +0060",
		"author A a@example.com 0 +0000",
		"author A<a@example.com> 0 +0000",
		"committer A <a@example.com> 0",
		"committer A <a@example.com> 0 +0000 extra",
		"committer <a@example.com> 0 +0000",
	}
	for i, line := range badLines {
		t.Run(fmt.Sprintf("case %d", i), func(t *testing.T) {
			data := []byte(fmt.Sprintf("tree %s\n%s\n\nmessage\n", tree, line))
			if _, err := parseCommit(data); !errors.Is(err, ErrInvalidObject) {
				t.Fatalf("parseCommit() error = %v, want ErrInvalidObject", err)
			}
		})
	}
}
