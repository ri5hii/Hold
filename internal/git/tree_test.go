/*
Package git tests cover tree object parsing, recursive flattening, malformed
tree payloads, and differential checks against git ls-tree.
*/
package git

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Creates an object ID filled with the given byte for tree tests.
func treeTestOID(value byte) ObjectID {
	var oid ObjectID
	for i := range oid {
		oid[i] = value
	}
	return oid
}

// Encodes tree entries into Git's raw tree object payload format.
func buildTreeTestPayload(entries []TreeEntry) []byte {
	var buf bytes.Buffer
	for _, entry := range entries {
		fmt.Fprintf(&buf, "%o ", entry.Mode)
		buf.WriteString(entry.Name)
		buf.WriteByte(0)
		buf.Write(entry.OID[:])
	}
	return buf.Bytes()
}

// Verifies parsing of empty and populated tree payloads.
func TestParseTree(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		got, err := parseTree(nil)
		if err != nil {
			t.Fatalf("parseTree() error = %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("parseTree() = %v, want empty", got)
		}
	})

	t.Run("all modes", func(t *testing.T) {
		want := []TreeEntry{
			{Mode: treeModeDir, Name: "dir", OID: treeTestOID(1)},
			{Mode: treeModeFile, Name: "file.txt", OID: treeTestOID(2)},
			{Mode: treeModeExec, Name: "run.sh", OID: treeTestOID(3)},
			{Mode: treeModeSymlink, Name: "link", OID: treeTestOID(4)},
			{Mode: treeModeGitlink, Name: "module", OID: treeTestOID(5)},
		}
		got, err := parseTree(buildTreeTestPayload(want))
		if err != nil {
			t.Fatalf("parseTree() error = %v", err)
		}
		if len(got) != len(want) {
			t.Fatalf("parseTree() returned %d entries, want %d", len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("entry %d = %+v, want %+v", i, got[i], want[i])
			}
		}
	})
}

// Rejects malformed and truncated tree entry payloads.
func TestParseTreeMalformed(t *testing.T) {
	oidBytes := make([]byte, 20)
	baseValid := buildTreeTestPayload([]TreeEntry{
		{Mode: treeModeFile, Name: "file", OID: treeTestOID(1)},
	})

	tests := []struct {
		name string
		data []byte
	}{
		{name: "missing space", data: []byte("100644")},
		{name: "empty mode", data: append([]byte(" file\x00"), oidBytes...)},
		{name: "invalid octal mode", data: append([]byte("10064x file\x00"), oidBytes...)},
		{name: "unsupported mode", data: append([]byte("100600 file\x00"), oidBytes...)},
		{name: "missing name NUL", data: []byte("100644 file")},
		{name: "empty name", data: append([]byte("100644 \x00"), oidBytes...)},
		{name: "slash in name", data: append([]byte("100644 a/b\x00"), oidBytes...)},
		{name: "truncated OID", data: append([]byte("100644 file\x00"), make([]byte, 19)...)},
		{name: "trailing garbage", data: append(append([]byte(nil), baseValid...), []byte("junk")...)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseTree(tc.data); !errors.Is(err, ErrInvalidObject) {
				t.Fatalf("parseTree() error = %v, want ErrInvalidObject", err)
			}
		})
	}
}

// Verifies recursive tree flattening and error propagation.
func TestFlattenTree(t *testing.T) {
	commonDir := t.TempDir()
	store := NewObjectStore(commonDir)
	objectsDir := filepath.Join(commonDir, "objects")

	leafA := treeTestOID(0x11)
	leafRun := treeTestOID(0x12)
	leafLink := treeTestOID(0x13)
	leafRoot := treeTestOID(0x14)
	gitlink := treeTestOID(0x15)

	innerOID := writeTestObject(t, objectsDir, ObjectTypeTree, buildTreeTestPayload([]TreeEntry{
		{Mode: treeModeFile, Name: "a.txt", OID: leafA},
		{Mode: treeModeExec, Name: "run.sh", OID: leafRun},
		{Mode: treeModeSymlink, Name: "link", OID: leafLink},
	}))
	outerOID := writeTestObject(t, objectsDir, ObjectTypeTree, buildTreeTestPayload([]TreeEntry{
		{Mode: treeModeDir, Name: "dir", OID: innerOID},
		{Mode: treeModeFile, Name: "root.txt", OID: leafRoot},
		{Mode: treeModeGitlink, Name: "module", OID: gitlink},
	}))

	got, err := FlattenTree(store, outerOID)
	if err != nil {
		t.Fatalf("FlattenTree() error = %v", err)
	}
	want := map[string]FlatTreeEntry{
		"dir/a.txt":  {Path: "dir/a.txt", Mode: treeModeFile, OID: leafA},
		"dir/run.sh": {Path: "dir/run.sh", Mode: treeModeExec, OID: leafRun},
		"dir/link":   {Path: "dir/link", Mode: treeModeSymlink, OID: leafLink},
		"root.txt":   {Path: "root.txt", Mode: treeModeFile, OID: leafRoot},
		"module":     {Path: "module", Mode: treeModeGitlink, OID: gitlink},
	}
	if len(got) != len(want) {
		t.Fatalf("FlattenTree() returned %d entries, want %d", len(got), len(want))
	}
	for _, entry := range got {
		expected, ok := want[entry.Path]
		if !ok {
			t.Fatalf("unexpected flattened entry %+v", entry)
		}
		if entry != expected {
			t.Fatalf("entry %q = %+v, want %+v", entry.Path, entry, expected)
		}
	}

	t.Run("empty tree", func(t *testing.T) {
		emptyOID := writeTestObject(t, objectsDir, ObjectTypeTree, nil)
		flat, err := FlattenTree(store, emptyOID)
		if err != nil {
			t.Fatalf("FlattenTree() error = %v", err)
		}
		if len(flat) != 0 {
			t.Fatalf("FlattenTree() = %v, want empty", flat)
		}
	})

	t.Run("root is not a tree", func(t *testing.T) {
		blobOID := writeTestObject(t, objectsDir, ObjectTypeBlob, []byte("data"))
		if _, err := FlattenTree(store, blobOID); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("FlattenTree() error = %v, want ErrInvalidObject", err)
		}
	})

	t.Run("nested directory is not a tree", func(t *testing.T) {
		blobOID := writeTestObject(t, objectsDir, ObjectTypeBlob, []byte("data"))
		badOID := writeTestObject(t, objectsDir, ObjectTypeTree, buildTreeTestPayload([]TreeEntry{
			{Mode: treeModeDir, Name: "bad", OID: blobOID},
		}))
		if _, err := FlattenTree(store, badOID); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("FlattenTree() error = %v, want ErrInvalidObject", err)
		}
	})

	t.Run("missing nested tree", func(t *testing.T) {
		missingOID := writeTestObject(t, objectsDir, ObjectTypeTree, buildTreeTestPayload([]TreeEntry{
			{Mode: treeModeDir, Name: "missing", OID: treeTestOID(0x77)},
		}))
		if _, err := FlattenTree(store, missingOID); !errors.Is(err, ErrObjectNotFound) {
			t.Fatalf("FlattenTree() error = %v, want ErrObjectNotFound", err)
		}
	})

	t.Run("depth limit", func(t *testing.T) {
		var flat []FlatTreeEntry
		err := flattenTree(store, outerOID, "", maxTreeDepth+1, &flat)
		if !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("flattenTree() error = %v, want ErrInvalidObject", err)
		}
	})
}

// Compares flattened tree entries with git ls-tree -r output.
func TestFlattenTreeDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	writeFile(t, filepath.Join(repo, "root.txt"), "root\n")
	writeFile(t, filepath.Join(repo, "dir", "nested.txt"), "nested\n")
	scriptPath := filepath.Join(repo, "run.sh")
	writeFile(t, scriptPath, "#!/bin/sh\n")
	if err := os.Chmod(scriptPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("root.txt", filepath.Join(repo, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "tree fixture")

	info, err := Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	store := NewObjectStore(info.CommonDir)

	treeHex := strings.TrimSpace(string(runGitOutput(t, repo, "rev-parse", "HEAD^{tree}")))
	treeOID, err := parseObjectID(treeHex)
	if err != nil {
		t.Fatalf("parseObjectID(%q) error = %v", treeHex, err)
	}
	got, err := FlattenTree(store, treeOID)
	if err != nil {
		t.Fatalf("FlattenTree() error = %v", err)
	}

	want := make(map[string]FlatTreeEntry)
	for _, record := range bytes.Split(runGitOutput(t, repo, "ls-tree", "-r", "-z", "HEAD"), []byte{0}) {
		if len(record) == 0 {
			continue
		}
		metaPart, pathPart, found := bytes.Cut(record, []byte{'\t'})
		if !found {
			t.Fatalf("git ls-tree record %q missing tab", record)
		}
		fields := bytes.Fields(metaPart)
		if len(fields) != 3 {
			t.Fatalf("git ls-tree record %q has %d fields", record, len(fields))
		}
		mode, err := strconv.ParseUint(string(fields[0]), 8, 32)
		if err != nil {
			t.Fatalf("parse mode %q: %v", fields[0], err)
		}
		oid, err := parseObjectID(string(fields[2]))
		if err != nil {
			t.Fatalf("parse oid %q: %v", fields[2], err)
		}
		path := string(pathPart)
		want[path] = FlatTreeEntry{Path: path, Mode: uint32(mode), OID: oid}
	}

	if len(got) != len(want) {
		t.Fatalf("FlattenTree() returned %d entries, git reports %d", len(got), len(want))
	}
	for _, entry := range got {
		expected, ok := want[entry.Path]
		if !ok {
			t.Fatalf("unexpected flattened entry %+v", entry)
		}
		if entry != expected {
			t.Fatalf("entry %q = %+v, git reports %+v", entry.Path, entry, expected)
		}
	}
}
