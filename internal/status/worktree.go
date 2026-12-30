/*
Package status derives working-tree state without invoking the git binary.

This file compares stage-0 index entries with files in the working tree by
checking file type, executable mode, and blob content hash.
*/
package status

import (
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/ri5hii/hold/internal/git"
)

type UnstagedChangeKind string

const (
	UnstagedAdded       UnstagedChangeKind = "added"
	UnstagedModified    UnstagedChangeKind = "modified"
	UnstagedDeleted     UnstagedChangeKind = "deleted"
	UnstagedTypeChanged UnstagedChangeKind = "type_changed"
)

const (
	modeTypeMask = 0o170000
	modeRegular  = 0o100644
	modeExec     = 0o100755
	modeSymlink  = 0o120000
	modeGitlink  = 0o160000
)

type UnstagedChange struct {
	Path         string
	Kind         UnstagedChangeKind
	IndexMode    uint32
	IndexOID     git.ObjectID
	WorktreeMode uint32
	WorktreeOID  git.ObjectID
}

// Reads the index and compares tracked paths with the working tree.
func ReadUnstagedChanges(info git.Info) ([]UnstagedChange, error) {
	// Bare repositories have no working tree to compare.
	if info.Bare {
		return nil, nil
	}

	index, err := git.ReadIndex(info.GitDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	return CompareWorkingTree(info.Root, index)
}

// Compares stage-0 index entries with files under root without modifying state.
func CompareWorkingTree(root string, index git.Index) ([]UnstagedChange, error) {
	var changes []UnstagedChange
	for _, entry := range index.Entries {
		// Unmerged entries are reported as conflicts, not ordinary unstaged changes.
		stage := (entry.Flags >> 12) & 0x3
		if stage != 0 {
			continue
		}
		// assume-unchanged and skip-worktree intentionally hide working-tree differences.
		if entry.AssumeUnchanged() || entry.SkipWorktree() {
			continue
		}

		path := filepath.Join(root, filepath.FromSlash(entry.Path))
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			changes = append(changes, UnstagedChange{
				Path:      entry.Path,
				Kind:      UnstagedDeleted,
				IndexMode: entry.Mode,
				IndexOID:  git.ObjectID(entry.SHA1),
			})
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", path, err)
		}

		// A directory at a non-gitlink index path means the tracked file is gone.
		if info.IsDir() {
			if entry.Mode == modeGitlink {
				// Submodule contents are out of scope for v0.
				continue
			}
			changes = append(changes, UnstagedChange{
				Path:      entry.Path,
				Kind:      UnstagedDeleted,
				IndexMode: entry.Mode,
				IndexOID:  git.ObjectID(entry.SHA1),
			})
			continue
		}

		worktreeMode := workingTreeMode(info.Mode())
		if worktreeMode == 0 {
			return nil, fmt.Errorf("unsupported working-tree file type for %s", path)
		}

		worktreeOID, err := hashWorkingTreeEntry(path, info)
		if err != nil {
			return nil, err
		}

		change := UnstagedChange{
			Path:         entry.Path,
			IndexMode:    entry.Mode,
			IndexOID:     git.ObjectID(entry.SHA1),
			WorktreeMode: worktreeMode,
			WorktreeOID:  worktreeOID,
		}
		if entry.IntentToAdd() {
			// Git reports intent-to-add paths as newly added in the worktree.
			change.Kind = UnstagedAdded
			changes = append(changes, change)
			continue
		}
		switch {
		case entry.Mode&modeTypeMask != worktreeMode&modeTypeMask:
			change.Kind = UnstagedTypeChanged
		case entry.Mode != worktreeMode || git.ObjectID(entry.SHA1) != worktreeOID:
			change.Kind = UnstagedModified
		default:
			continue
		}
		changes = append(changes, change)
	}

	sort.Slice(changes, func(i, j int) bool {
		return changes[i].Path < changes[j].Path
	})
	return changes, nil
}

// Converts file mode bits into a Git tree mode for working-tree files.
func workingTreeMode(mode os.FileMode) uint32 {
	switch {
	case mode&os.ModeSymlink != 0:
		return modeSymlink
	case mode.IsRegular():
		if mode.Perm()&0o100 != 0 {
			return modeExec
		}
		return modeRegular
	default:
		return 0
	}
}

// Computes the Git blob object ID for a file or symlink.
func hashWorkingTreeEntry(path string, info os.FileInfo) (git.ObjectID, error) {
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		if err != nil {
			return git.ObjectID{}, fmt.Errorf("readlink %s: %w", path, err)
		}
		return hashBlobBytes([]byte(target)), nil
	}

	file, err := os.Open(path)
	if err != nil {
		return git.ObjectID{}, fmt.Errorf("open %s: %w", path, err)
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		return git.ObjectID{}, fmt.Errorf("stat %s: %w", path, err)
	}

	hash := sha1.New()
	if _, err := fmt.Fprintf(hash, "blob %d\x00", stat.Size()); err != nil {
		return git.ObjectID{}, err
	}
	if _, err := io.Copy(hash, file); err != nil {
		return git.ObjectID{}, fmt.Errorf("read %s: %w", path, err)
	}
	var oid git.ObjectID
	copy(oid[:], hash.Sum(nil))
	return oid, nil
}

// Computes the Git blob object ID for an in-memory payload.
func hashBlobBytes(data []byte) git.ObjectID {
	hash := sha1.New()
	fmt.Fprintf(hash, "blob %d\x00", len(data))
	hash.Write(data)
	var oid git.ObjectID
	copy(oid[:], hash.Sum(nil))
	return oid
}
