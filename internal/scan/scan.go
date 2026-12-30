/*
Package scan canonicalizes user-supplied paths and resolves them to Git
repository metadata.

It supports strict repository resolution and walking up parent directories to
find the nearest enclosing repository.
*/
package scan

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ri5hii/hold/internal/git"
)

// Makes a path absolute and resolves all symlinks, including intermediate components.
func Canonical(path string) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}

	// Resolve symlinks after making the path absolute so every component is canonical.
	resolvedPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}

	return resolvedPath, nil
}

// Resolves a path that must itself be the root of a Git repository.
func Resolve(path string) (git.Info, error) {
	canonical, err := Canonical(path)
	if err != nil {
		return git.Info{}, err
	}

	meta, err := os.Stat(canonical)
	if err != nil {
		return git.Info{}, fmt.Errorf("stat %s: %w", canonical, err)
	}
	// Reject non-directories before asking git to inspect a repository root.
	if !meta.IsDir() {
		return git.Info{}, fmt.Errorf("%w: %s is not a directory", git.ErrNotRepository, canonical)
	}

	info, err := git.Resolve(canonical)

	return info, err
}

// Walks upward from a directory or file path to find the nearest Git repository.
func Nearest(start string) (git.Info, error) {
	dir, err := Canonical(start)
	if err != nil {
		return git.Info{}, err
	}

	meta, err := os.Stat(dir)
	if err != nil {
		return git.Info{}, fmt.Errorf("stat %s: %w", dir, err)
	}
	// A file input starts the search from its containing directory.
	if !meta.IsDir() {
		dir = filepath.Dir(dir)
	}

	// Walk upward until a repository root is found or the filesystem root is reached.
	for {
		info, err := git.Resolve(dir)
		if err == nil {
			return info, nil
		}
		// A broken nested repo is an error, not a reason to keep walking.
		if !errors.Is(err, git.ErrNotRepository) {
			return git.Info{}, err
		}

		// Stop once the filesystem root has been reached.
		parent := filepath.Dir(dir)
		if parent == dir {
			return git.Info{}, fmt.Errorf("%w: %s", git.ErrNotRepository, start)
		}
		dir = parent
	}
}
