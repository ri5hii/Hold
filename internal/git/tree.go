/*
Package git decodes tree objects without invoking the git binary.

This file parses raw tree entries and flattens nested tree objects into full
path entries for comparison with the index.
*/
package git

import (
	"bytes"
	"fmt"
	"strconv"
)

const (
	treeModeDir     = 0o040000
	treeModeFile    = 0o100644
	treeModeExec    = 0o100755
	treeModeSymlink = 0o120000
	treeModeGitlink = 0o160000
	maxTreeDepth    = 1024
)

type TreeEntry struct {
	Mode uint32
	Name string
	OID  ObjectID
}

type FlatTreeEntry struct {
	Path string
	Mode uint32
	OID  ObjectID
}

// Parses one raw tree object payload into its immediate entries.
func parseTree(data []byte) ([]TreeEntry, error) {
	var entries []TreeEntry
	offset := 0
	for offset < len(data) {
		// Tree entries begin with an octal mode followed by a single space.
		space := bytes.IndexByte(data[offset:], ' ')
		if space <= 0 {
			return nil, fmt.Errorf("%w: malformed tree mode in entry at offset %d", ErrInvalidObject, offset)
		}
		modeText := data[offset : offset+space]
		modeValue, err := strconv.ParseUint(string(modeText), 8, 32)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid tree mode %q", ErrInvalidObject, modeText)
		}
		mode := uint32(modeValue)
		if !validTreeMode(mode) {
			return nil, fmt.Errorf("%w: unsupported tree mode %o", ErrInvalidObject, mode)
		}

		// The pathname is NUL-terminated and cannot contain a slash.
		nameStart := offset + space + 1
		nulOffset := bytes.IndexByte(data[nameStart:], 0)
		if nulOffset == -1 {
			return nil, fmt.Errorf("%w: missing NUL terminator in tree entry", ErrInvalidObject)
		}
		name := data[nameStart : nameStart+nulOffset]
		if len(name) == 0 {
			return nil, fmt.Errorf("%w: empty tree entry name", ErrInvalidObject)
		}
		if bytes.IndexByte(name, '/') != -1 {
			return nil, fmt.Errorf("%w: tree entry name contains slash", ErrInvalidObject)
		}

		// Each entry ends with the raw 20-byte object ID.
		oidStart := nameStart + nulOffset + 1
		if len(data)-oidStart < len(ObjectID{}) {
			return nil, fmt.Errorf("%w: truncated tree entry object ID", ErrInvalidObject)
		}
		var oid ObjectID
		copy(oid[:], data[oidStart:oidStart+len(oid)])
		entries = append(entries, TreeEntry{
			Mode: mode,
			Name: string(name),
			OID:  oid,
		})
		offset = oidStart + len(oid)
	}

	return entries, nil
}

// Flattens a tree object and its subtrees into full path entries.
func FlattenTree(store *ObjectStore, treeOID ObjectID) ([]FlatTreeEntry, error) {
	var flat []FlatTreeEntry
	if err := flattenTree(store, treeOID, "", 0, &flat); err != nil {
		return nil, err
	}
	return flat, nil
}

// Walks tree entries recursively, appending non-tree leaves to flat.
func flattenTree(store *ObjectStore, treeOID ObjectID, prefix string, depth int, flat *[]FlatTreeEntry) error {
	// Block pathological nesting before recursing further.
	if depth > maxTreeDepth {
		return fmt.Errorf("%w: tree nesting depth exceeds %d", ErrInvalidObject, maxTreeDepth)
	}

	objectType, data, err := store.ReadObject(treeOID)
	if err != nil {
		return err
	}
	if objectType != ObjectTypeTree {
		return fmt.Errorf("%w: object %x is %s, want tree", ErrInvalidObject, treeOID[:], objectType)
	}

	entries, err := parseTree(data)
	if err != nil {
		return fmt.Errorf("tree %x: %w", treeOID[:], err)
	}

	for _, entry := range entries {
		path := entry.Name
		if prefix != "" {
			path = prefix + "/" + entry.Name
		}
		if entry.Mode == treeModeDir {
			if err := flattenTree(store, entry.OID, path, depth+1, flat); err != nil {
				return err
			}
			continue
		}
		// Gitlinks are leaves: submodule recursion is out of scope.
		*flat = append(*flat, FlatTreeEntry{
			Path: path,
			Mode: entry.Mode,
			OID:  entry.OID,
		})
	}
	return nil
}

// Reports whether mode is one of Git's supported tree entry modes.
func validTreeMode(mode uint32) bool {
	switch mode {
	case treeModeDir, treeModeFile, treeModeExec, treeModeSymlink, treeModeGitlink:
		return true
	default:
		return false
	}
}
