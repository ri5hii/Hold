/*
Package status combines repository metadata and working-tree scans into a
structured repository status without invoking the git binary.

This file aggregates staged changes, unstaged changes, untracked paths,
conflicts, unsupported-feature warnings, and a dirty flag.
*/
package status

import (
	"errors"
	"fmt"
	"os"

	"github.com/ri5hii/hold/internal/git"
)

type Status struct {
	Staged    []git.StagedChange
	Unstaged  []UnstagedChange
	Untracked []string
	Conflicts []git.Conflict
	Warnings  []git.Warning
	Dirty     bool
}

// Reads staged, unstaged, untracked, and conflict state for a repository.
func Read(info git.Info) (Status, error) {
	// Gather feature warnings first so unsupported formats explain later parse errors.
	warnings, err := git.ReadWarnings(info)
	if err != nil {
		return Status{}, err
	}
	fail := func(err error) (Status, error) {
		if warning := blockingWarning(warnings); warning != nil {
			return Status{Warnings: warnings}, fmt.Errorf("%s: %w", warning.Message, err)
		}
		return Status{}, err
	}

	// Parse the index once and share it across staged, unstaged, and untracked scans.
	index, err := git.ReadIndex(info.GitDir)
	if errors.Is(err, os.ErrNotExist) {
		index = git.Index{}
	} else if err != nil {
		return fail(err)
	}

	staged, err := git.ReadStagedChangesFromIndex(info, index)
	if err != nil {
		return fail(err)
	}

	var unstaged []UnstagedChange
	if !info.Bare {
		unstaged, err = CompareWorkingTree(info.Root, index)
		if err != nil {
			return fail(err)
		}
	}

	var untracked []string
	if !info.Bare {
		untracked, err = findUntrackedFor(info, index)
		if err != nil {
			return fail(err)
		}
	}

	return Status{
		Staged:    staged.Changes,
		Unstaged:  unstaged,
		Untracked: untracked,
		Conflicts: staged.Conflicts,
		Warnings:  warnings,
		Dirty: len(staged.Changes) > 0 ||
			len(unstaged) > 0 ||
			len(untracked) > 0 ||
			len(staged.Conflicts) > 0,
	}, nil
}

// Returns the warning for a repo feature that prevents status parsing.
func blockingWarning(warnings []git.Warning) *git.Warning {
	for i := range warnings {
		if warnings[i].Kind == git.WarningSHA256 || warnings[i].Kind == git.WarningSplitIndex {
			return &warnings[i]
		}
	}
	return nil
}
