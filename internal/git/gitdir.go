/*
Package git reads Git metadata directly from the .git directory without invoking
the git binary.

This file resolves repository roots, .git pointer files, linked worktrees, and
bare repositories into the per-worktree GitDir and shared CommonDir.
*/
package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Info struct {
	Root      string
	GitDir    string
	CommonDir string
	Bare      bool
}

var ErrNotRepository = errors.New("not a git repository")

// Resolves a repository root into its git directory and shared common directory.
func Resolve(root string) (Info, error) {
	gitDir, found, err := resolveDotGit(root)
	if err != nil {
		return Info{}, err
	}
	// Fall back to bare-repository detection when there is no .git entry.
	if !found {
		if isBareRepo(root) {
			return Info{
				Root:      root,
				GitDir:    root,
				CommonDir: root,
				Bare:      true,
			}, nil
		} else {
			return Info{}, fmt.Errorf("%w: %s: no .git directory", ErrNotRepository, root)
		}
	}

	// Validate the gitdir before resolving shared storage.
	if err := validateGitDir(gitDir); err != nil {
		return Info{}, err
	}

	commonDir, err := resolveCommonDir(gitDir)
	if err != nil {
		return Info{}, err
	}

	return Info{
		Root:      root,
		GitDir:    gitDir,
		CommonDir: commonDir,
	}, nil
}

// Finds whether root has a .git directory, .git file, or neither.
func resolveDotGit(root string) (string, bool, error) {
	path := filepath.Join(root, ".git")

	// A missing .git is normal so callers can try bare-repository detection.
	meta, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("stat %s: %w", path, err)
	}

	// A regular .git is a pointer file used by worktrees and submodules.
	if meta.Mode().IsRegular() {
		gitDir, err := parseGitFile(path)
		if err != nil {
			return "", false, err
		}
		return gitDir, true, nil
	} else {
		return path, true, nil
	}
}

// Reads a .git pointer file and returns the cleaned target gitdir path.
func parseGitFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}

	content := strings.TrimSpace(string(data))
	if content == "" {
		return "", fmt.Errorf("%w: %s: empty .git file", ErrInvalidGitDir, path)
	}

	// Only the first line is the gitdir directive.
	line, _, _ := strings.Cut(content, "\n")
	target, found := strings.CutPrefix(strings.TrimSpace(line), "gitdir: ")
	if !found {
		return "", fmt.Errorf("%w: %s: missing `gitdir: ` prefix", ErrInvalidGitDir, path)
	}

	// Relative pointers are resolved from the directory containing the .git file.
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}

	return filepath.Clean(target), nil
}

// Reports whether a directory has the minimum layout of a bare repository.
func isBareRepo(root string) bool {
	// A bare repo keeps HEAD, objects, and refs at the root.
	meta, err := os.Stat(filepath.Join(root, "HEAD"))
	if err != nil || !meta.Mode().IsRegular() {
		return false
	}

	meta, err = os.Stat(filepath.Join(root, "objects"))
	if err != nil || !meta.IsDir() {
		return false
	}

	meta, err = os.Stat(filepath.Join(root, "refs"))
	if err != nil || !meta.IsDir() {
		return false
	}

	return true
}

// Checks that a resolved gitdir exists and contains a regular HEAD file.
func validateGitDir(gitDir string) error {
	// Distinguish a missing gitdir from other stat failures.
	meta, err := os.Stat(gitDir)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %s: gitdir does not exist", ErrInvalidGitDir, gitDir)
	}
	if err != nil {
		return fmt.Errorf("stat %s: %w", gitDir, err)
	}
	if !meta.IsDir() {
		return fmt.Errorf("%w: %s: gitdir is not a directory", ErrInvalidGitDir, gitDir)
	}

	// HEAD must exist as a regular file for the gitdir to be usable.
	headPath := filepath.Join(gitDir, "HEAD")
	meta, err = os.Stat(headPath)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %s: missing HEAD", ErrInvalidGitDir, headPath)
	}
	if err != nil {
		return fmt.Errorf("stat %s: %w", headPath, err)
	}
	if !meta.Mode().IsRegular() {
		return fmt.Errorf("%w: %s: HEAD is not a regular file", ErrInvalidGitDir, headPath)
	}

	return nil
}

// Returns the shared gitdir from commondir, or gitDir when no commondir file exists.
func resolveCommonDir(gitDir string) (string, error) {
	path := filepath.Join(gitDir, "commondir")
	data, err := os.ReadFile(path)
	// No commondir means this is not a linked worktree.
	if errors.Is(err, os.ErrNotExist) {
		return gitDir, nil
	}
	if err != nil {
		return "", fmt.Errorf("read commondir %s: %w", path, err)
	}

	line, _, _ := strings.Cut(string(data), "\n")
	target := strings.TrimSpace(line)
	if target == "" {
		return "", fmt.Errorf("%w: %s: empty commondir", ErrInvalidGitDir, path)
	}

	// Relative common dirs are relative to the worktree gitdir.
	if !filepath.IsAbs(target) {
		target = filepath.Join(gitDir, target)
	}
	return filepath.Clean(target), nil
}
