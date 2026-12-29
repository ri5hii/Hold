/*
Package status combines repository metadata and working-tree scans into a
structured repository status without invoking the git binary.

This file aggregates staged changes, unstaged changes, untracked paths,
conflicts, and a dirty flag.
*/
package status

import "github.com/ri5hii/hold/internal/git"

type Status struct {
	Staged    []git.StagedChange
	Unstaged  []UnstagedChange
	Untracked []string
	Conflicts []git.Conflict
	Dirty     bool
}

// Reads staged, unstaged, untracked, and conflict state for a repository.
func Read(info git.Info) (Status, error) {
	staged, err := git.ReadStagedChanges(info)
	if err != nil {
		return Status{}, err
	}

	unstaged, err := ReadUnstagedChanges(info)
	if err != nil {
		return Status{}, err
	}

	untracked, err := ReadUntrackedPaths(info)
	if err != nil {
		return Status{}, err
	}

	return Status{
		Staged:    staged.Changes,
		Unstaged:  unstaged,
		Untracked: untracked,
		Conflicts: staged.Conflicts,
		Dirty: len(staged.Changes) > 0 ||
			len(unstaged) > 0 ||
			len(untracked) > 0 ||
			len(staged.Conflicts) > 0,
	}, nil
}
