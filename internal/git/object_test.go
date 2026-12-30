/*
Package git tests cover loose object inflating, header validation, store lookup,
and differential checks against git cat-file.
*/
package git

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Compresses raw loose object content with zlib for test fixtures.
func compressTestObject(t *testing.T, raw []byte) []byte {
	t.Helper()
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	if _, err := writer.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}

// Writes an already compressed object at the path derived from its object ID.
func writeCompressedTestObject(t *testing.T, objectsDir string, oid ObjectID, compressed []byte) {
	t.Helper()
	hexID := fmt.Sprintf("%x", oid[:])
	path := filepath.Join(objectsDir, hexID[:2], hexID[2:])
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, compressed, 0o644); err != nil {
		t.Fatal(err)
	}
}

// Writes raw loose object content and returns its content-addressed object ID.
func writeRawTestObject(t *testing.T, objectsDir string, raw []byte) ObjectID {
	t.Helper()
	sum := sha1.Sum(raw)
	var oid ObjectID
	copy(oid[:], sum[:])
	writeCompressedTestObject(t, objectsDir, oid, compressTestObject(t, raw))
	return oid
}

// Writes a valid loose object with the standard "<type> <size>\0" header.
func writeTestObject(t *testing.T, objectsDir string, objectType ObjectType, payload []byte) ObjectID {
	t.Helper()
	raw := append([]byte(fmt.Sprintf("%s %d\x00", objectType, len(payload))), payload...)
	return writeRawTestObject(t, objectsDir, raw)
}

// Verifies reading valid loose commit, tree, blob, and tag objects.
func TestReadObject(t *testing.T) {
	commonDir := t.TempDir()
	store := NewObjectStore(commonDir)
	objectsDir := filepath.Join(commonDir, "objects")

	treePayload := append([]byte("100644 a\x00"), bytes.Repeat([]byte{1, 2, 3}, 7)...)
	tests := []struct {
		name       string
		objectType ObjectType
		payload    []byte
	}{
		{
			name:       "commit",
			objectType: ObjectTypeCommit,
			payload:    []byte("tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor A <a@example.com> 0 +0000\ncommitter A <a@example.com> 0 +0000\n\ninitial\n"),
		},
		{name: "tree with binary payload", objectType: ObjectTypeTree, payload: treePayload},
		{name: "blob", objectType: ObjectTypeBlob, payload: []byte("hello\n")},
		{name: "tag", objectType: ObjectTypeTag, payload: []byte("object 0123456789012345678901234567890123456789\ntype commit\ntag v1\n")},
		{name: "empty blob", objectType: ObjectTypeBlob, payload: nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			oid := writeTestObject(t, objectsDir, tc.objectType, tc.payload)

			gotType, gotPayload, err := store.ReadObject(oid)
			if err != nil {
				t.Fatalf("ReadObject() error = %v", err)
			}
			if gotType != tc.objectType {
				t.Fatalf("ReadObject() type = %q, want %q", gotType, tc.objectType)
			}
			if !bytes.Equal(gotPayload, tc.payload) {
				t.Fatalf("ReadObject() payload = %q, want %q", gotPayload, tc.payload)
			}
		})
	}
}

// Ensures missing loose objects return ErrObjectNotFound.
func TestReadObjectMissing(t *testing.T) {
	store := NewObjectStore(t.TempDir())
	oid := ObjectID{0xaa, 0xbb, 0xcc}

	gotType, gotPayload, err := store.ReadObject(oid)
	if !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("ReadObject() error = %v, want ErrObjectNotFound", err)
	}
	if gotType != "" || gotPayload != nil {
		t.Fatalf("ReadObject() = %q, %x; want zero values on error", gotType, gotPayload)
	}
}

// Rejects corrupt zlib streams and malformed loose object headers.
func TestReadObjectMalformed(t *testing.T) {
	commonDir := t.TempDir()
	store := NewObjectStore(commonDir)
	objectsDir := filepath.Join(commonDir, "objects")

	t.Run("invalid zlib", func(t *testing.T) {
		oid := ObjectID{0x01, 0x02, 0x03}
		writeCompressedTestObject(t, objectsDir, oid, []byte("not zlib data"))
		if _, _, err := store.ReadObject(oid); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("ReadObject() error = %v, want ErrInvalidObject", err)
		}
	})

	t.Run("truncated zlib", func(t *testing.T) {
		raw := []byte("blob 5\x00hello")
		compressed := compressTestObject(t, raw)
		sum := sha1.Sum(raw)
		var oid ObjectID
		copy(oid[:], sum[:])
		writeCompressedTestObject(t, objectsDir, oid, compressed[:len(compressed)-3])
		if _, _, err := store.ReadObject(oid); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("ReadObject() error = %v, want ErrInvalidObject", err)
		}
	})

	rawCases := []struct {
		name string
		raw  []byte
	}{
		{name: "missing NUL", raw: []byte("blob 5")},
		{name: "missing space", raw: []byte("blob5\x00hello")},
		{name: "empty header", raw: []byte("\x00hello")},
		{name: "empty type", raw: []byte(" 5\x00hello")},
		{name: "unknown type", raw: []byte("weird 5\x00hello")},
		{name: "uppercase type", raw: []byte("BLOB 5\x00hello")},
		{name: "non-numeric size", raw: []byte("blob nope\x00hello")},
		{name: "negative size", raw: []byte("blob -1\x00hello")},
		{name: "trailing size garbage", raw: []byte("blob 5x\x00hello")},
		{name: "size too large", raw: []byte("blob 6\x00hello")},
		{name: "size too small", raw: []byte("blob 4\x00hello")},
	}
	for _, tc := range rawCases {
		t.Run(tc.name, func(t *testing.T) {
			oid := writeRawTestObject(t, objectsDir, tc.raw)
			if _, _, err := store.ReadObject(oid); !errors.Is(err, ErrInvalidObject) {
				t.Fatalf("ReadObject() error = %v, want ErrInvalidObject", err)
			}
		})
	}
}

// Runs a git command and returns stdout bytes without combining stderr.
func runGitOutput(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

// Compares loose object parsing and payloads with git cat-file.
func TestReadObjectDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	writeFile(t, filepath.Join(repo, "file.txt"), "hello\n")
	runGit(t, repo, "add", "file.txt")
	runGit(t, repo, "commit", "-q", "-m", "initial")

	info, err := Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	store := NewObjectStore(info.CommonDir)

	refs := []struct {
		name       string
		revision   string
		objectType ObjectType
	}{
		{name: "commit", revision: "HEAD", objectType: ObjectTypeCommit},
		{name: "tree", revision: "HEAD^{tree}", objectType: ObjectTypeTree},
		{name: "blob", revision: "HEAD:file.txt", objectType: ObjectTypeBlob},
	}
	for _, ref := range refs {
		t.Run(ref.name, func(t *testing.T) {
			hexID := strings.TrimSpace(string(runGitOutput(t, repo, "rev-parse", ref.revision)))
			oid, err := parseObjectID(hexID)
			if err != nil {
				t.Fatalf("parseObjectID(%q) error = %v", hexID, err)
			}

			gotType, gotPayload, err := store.ReadObject(oid)
			if err != nil {
				t.Fatalf("ReadObject() error = %v", err)
			}

			gitType := strings.TrimSpace(string(runGitOutput(t, repo, "cat-file", "-t", hexID)))
			if string(gotType) != gitType {
				t.Fatalf("ReadObject() type = %q, git reports %q", gotType, gitType)
			}

			wantPayload := runGitOutput(t, repo, "cat-file", string(ref.objectType), hexID)
			if !bytes.Equal(gotPayload, wantPayload) {
				t.Fatalf("ReadObject() payload = %x, git reports %x", gotPayload, wantPayload)
			}
		})
	}
}

// Verifies linked worktrees read shared objects through their common dir.
func TestReadObjectFromWorktree(t *testing.T) {
	requireGit(t)

	main := filepath.Join(t.TempDir(), "main")
	if err := os.MkdirAll(main, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, main, "init", "-q")
	runGit(t, main, "config", "user.email", "hold@example.com")
	runGit(t, main, "config", "user.name", "Hold Test")
	writeFile(t, filepath.Join(main, "base.txt"), "base\n")
	runGit(t, main, "add", "base.txt")
	runGit(t, main, "commit", "-q", "-m", "base")

	wt := filepath.Join(t.TempDir(), "worktree")
	runGit(t, main, "worktree", "add", "-q", wt, "-b", "worktree-branch")
	info, err := Resolve(wt)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}

	hexID := strings.TrimSpace(string(runGitOutput(t, main, "rev-parse", "HEAD:base.txt")))
	oid, err := parseObjectID(hexID)
	if err != nil {
		t.Fatalf("parseObjectID(%q) error = %v", hexID, err)
	}
	store := NewObjectStore(info.CommonDir)
	gotType, gotPayload, err := store.ReadObject(oid)
	if err != nil {
		t.Fatalf("ReadObject() error = %v", err)
	}
	if gotType != ObjectTypeBlob || string(gotPayload) != "base\n" {
		t.Fatalf("ReadObject() = %q, %q; want blob %q", gotType, gotPayload, "base\n")
	}
}
