/*
Package git derives staged changes and conflicts without invoking the git
binary.

This file compares the flattened HEAD tree with the index's stage-0 entries,
groups unmerged stage 1/2/3 entries into conflicts, and resolves HEAD to its
tree through the object store.
*/
package git

import (
	"errors"
	"fmt"
	"os"
	"sort"
)

type StagedChangeKind string

const (
	StagedAdded       StagedChangeKind = "added"
	StagedModified    StagedChangeKind = "modified"
	StagedDeleted     StagedChangeKind = "deleted"
	StagedTypeChanged StagedChangeKind = "type_changed"
)

type StagedChange struct {
	Path      string
	Kind      StagedChangeKind
	HeadMode  uint32
	HeadOID   ObjectID
	IndexMode uint32
	IndexOID  ObjectID
}

type Conflict struct {
	Path   string
	Base   *IndexEntry
	Ours   *IndexEntry
	Theirs *IndexEntry
}

type StagedChanges struct {
	Changes   []StagedChange
	Conflicts []Conflict
}

// Compares a flattened HEAD tree with index entries into staged changes and conflicts.
func compareStaged(head []FlatTreeEntry, index Index) (StagedChanges, error) {
	// Group index entries by path, validating stage uniqueness as we go.
	staged := make(map[string][4]*IndexEntry)
	for i := range index.Entries {
		entry := index.Entries[i]
		// Intent-to-add entries are placeholders that Git omits from staged state.
		if entry.IntentToAdd() {
			continue
		}
		stage := (entry.Flags >> 12) & 0x3
		byStage, ok := staged[entry.Path]
		if !ok {
			byStage = [4]*IndexEntry{}
			staged[entry.Path] = byStage
		}
		if byStage[stage] != nil {
			return StagedChanges{}, fmt.Errorf("%w: duplicate stage %d entry for %q", ErrInvalidIndex, stage, entry.Path)
		}
		copied := entry
		byStage[stage] = &copied
		staged[entry.Path] = byStage
	}

	var result StagedChanges
	headByPath := make(map[string]FlatTreeEntry, len(head))
	for _, entry := range head {
		headByPath[entry.Path] = entry
	}

	conflictPaths := make(map[string]bool)
	for path, byStage := range staged {
		// Stage 0 cannot coexist with unmerged stages for the same path.
		if byStage[0] != nil && (byStage[1] != nil || byStage[2] != nil || byStage[3] != nil) {
			return StagedChanges{}, fmt.Errorf("%w: stage 0 mixed with unmerged stages for %q", ErrInvalidIndex, path)
		}
		if byStage[1] != nil || byStage[2] != nil || byStage[3] != nil {
			result.Conflicts = append(result.Conflicts, Conflict{
				Path:   path,
				Base:   byStage[1],
				Ours:   byStage[2],
				Theirs: byStage[3],
			})
			conflictPaths[path] = true
		}
	}

	paths := make([]string, 0, len(staged)+len(headByPath))
	seen := make(map[string]bool, len(staged)+len(headByPath))
	for path := range staged {
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	for path := range headByPath {
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)

	for _, path := range paths {
		if conflictPaths[path] {
			continue
		}
		headEntry, inHead := headByPath[path]
		byStage, inIndex := staged[path]
		var indexEntry *IndexEntry
		if inIndex {
			indexEntry = byStage[0]
		}

		switch {
		case inIndex && !inHead:
			result.Changes = append(result.Changes, StagedChange{
				Path:      path,
				Kind:      StagedAdded,
				IndexMode: indexEntry.Mode,
				IndexOID:  ObjectID(indexEntry.SHA1),
			})
		case !inIndex && inHead:
			result.Changes = append(result.Changes, StagedChange{
				Path:     path,
				Kind:     StagedDeleted,
				HeadMode: headEntry.Mode,
				HeadOID:  headEntry.OID,
			})
		default:
			headOID := headEntry.OID
			indexOID := ObjectID(indexEntry.SHA1)
			if headEntry.Mode == indexEntry.Mode && headOID == indexOID {
				continue
			}
			kind := StagedModified
			if headEntry.Mode&0o170000 != indexEntry.Mode&0o170000 {
				kind = StagedTypeChanged
			}
			result.Changes = append(result.Changes, StagedChange{
				Path:      path,
				Kind:      kind,
				HeadMode:  headEntry.Mode,
				HeadOID:   headOID,
				IndexMode: indexEntry.Mode,
				IndexOID:  indexOID,
			})
		}
	}

	sort.Slice(result.Conflicts, func(i, j int) bool {
		return result.Conflicts[i].Path < result.Conflicts[j].Path
	})

	return result, nil
}

// Reads the index and HEAD tree for info and derives staged changes and conflicts.
func ReadStagedChanges(info Info) (StagedChanges, error) {
	index, err := ReadIndex(info.GitDir)
	if errors.Is(err, os.ErrNotExist) {
		// A repository with no index file has no staged entries.
		index = Index{}
	} else if err != nil {
		return StagedChanges{}, err
	}
	return ReadStagedChangesFromIndex(info, index)
}

// Derives staged changes and conflicts from an already parsed index and HEAD tree.
func ReadStagedChangesFromIndex(info Info, index Index) (StagedChanges, error) {
	store := NewObjectStore(info.CommonDir)
	head, err := ReadHead(info.GitDir)
	if err != nil {
		return StagedChanges{}, err
	}

	hash := head.Hash
	if !head.Detached {
		resolved, err := ResolveRef(info.CommonDir, head.Ref)
		if errors.Is(err, ErrRefNotFound) {
			// An unborn HEAD has no tree, so every staged entry is an addition.
			return compareStaged(nil, index)
		}
		if err != nil {
			return StagedChanges{}, err
		}
		hash = resolved
	}

	commitOID, err := parseObjectID(hash)
	if err != nil {
		return StagedChanges{}, fmt.Errorf("%w: HEAD %q: %v", ErrInvalidObject, hash, err)
	}
	objectType, data, err := store.ReadObject(commitOID)
	if err != nil {
		return StagedChanges{}, err
	}
	if objectType != ObjectTypeCommit {
		return StagedChanges{}, fmt.Errorf("%w: HEAD object %s is %s, want commit", ErrInvalidObject, commitOID, objectType)
	}
	commit, err := parseCommit(data)
	if err != nil {
		return StagedChanges{}, err
	}
	headTree, err := FlattenTree(store, commit.Tree)
	if err != nil {
		return StagedChanges{}, err
	}

	return compareStaged(headTree, index)
}
