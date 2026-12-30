/*
Package status derives working-tree state without invoking the git binary.

This file walks the working tree, applies repository and per-directory ignore
rules, and reports untracked paths while skipping tracked and gitlink entries.
*/
package status

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ri5hii/hold/internal/git"
)

// Reads the index and returns untracked working-tree paths sorted by name.
func ReadUntrackedPaths(info git.Info) ([]string, error) {
	// Bare repositories have no working tree to scan.
	if info.Bare {
		return nil, nil
	}

	index, err := git.ReadIndex(info.GitDir)
	if errors.Is(err, os.ErrNotExist) {
		index = git.Index{}
	} else if err != nil {
		return nil, err
	}

	return findUntrackedFor(info, index)
}

// Walks root with the given index and returns untracked paths.
func findUntracked(root, commonDir string, index git.Index) ([]string, error) {
	info := git.Info{Root: root, GitDir: commonDir, CommonDir: commonDir}
	return findUntrackedFor(info, index)
}

// Walks a non-bare repository with config and layered ignore files.
func findUntrackedFor(info git.Info, index git.Index) ([]string, error) {
	if info.Bare {
		return nil, nil
	}
	root := info.Root
	commonDir := info.CommonDir

	tracked := make(map[string]bool, len(index.Entries))
	gitlinks := make(map[string]bool)
	for _, entry := range index.Entries {
		tracked[entry.Path] = true
		if entry.Mode&modeTypeMask == modeGitlink {
			gitlinks[entry.Path] = true
		}
	}

	matcher := NewIgnoreMatcher()
	if commonDir != "" {
		cfg, err := git.ReadConfigFor(info)
		if err != nil {
			return nil, err
		}
		// core.excludesFile has the lowest precedence among ignore sources.
		if excludesFile, ok := cfg.Get("core", "", "excludesFile"); ok && excludesFile != "" {
			excludePath, err := resolveExcludesFile(excludesFile, root)
			if err != nil {
				return nil, err
			}
			data, err := os.ReadFile(excludePath)
			if err == nil {
				matcher.AddPatterns("", data)
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("read %s: %w", excludePath, err)
			}
		}

		excludePath := filepath.Join(commonDir, "info", "exclude")
		data, err := os.ReadFile(excludePath)
		if err == nil {
			matcher.AddPatterns("", data)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read %s: %w", excludePath, err)
		}
	}

	var untracked []string
	var walk func(absDir, relDir string) error
	walk = func(absDir, relDir string) error {
		// Load this directory's .gitignore before evaluating its entries.
		ignorePath := filepath.Join(absDir, ".gitignore")
		ignoreInfo, err := os.Stat(ignorePath)
		if err == nil && ignoreInfo.Mode().IsRegular() {
			data, err := os.ReadFile(ignorePath)
			if err != nil {
				return fmt.Errorf("read %s: %w", ignorePath, err)
			}
			matcher.AddPatterns(relDir, data)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("stat %s: %w", ignorePath, err)
		}

		entries, err := os.ReadDir(absDir)
		if err != nil {
			return fmt.Errorf("read dir %s: %w", absDir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if name == ".git" {
				continue
			}
			rel := name
			if relDir != "" {
				rel = relDir + "/" + name
			}
			absPath := filepath.Join(absDir, name)

			if entry.IsDir() {
				// Ignored directories are pruned along with all descendants.
				if matcher.IsIgnored(rel, true) {
					continue
				}
				// Tracked gitlinks are submodules and are not traversed.
				if gitlinks[rel] {
					continue
				}
				// A nested repository is reported as one untracked directory.
				if hasGitEntry(absPath) {
					untracked = append(untracked, rel+"/")
					continue
				}
				if err := walk(absPath, rel); err != nil {
					return err
				}
				continue
			}

			if matcher.IsIgnored(rel, false) || tracked[rel] {
				continue
			}
			untracked = append(untracked, rel)
		}
		return nil
	}

	if err := walk(root, ""); err != nil {
		return nil, err
	}
	sort.Strings(untracked)
	return untracked, nil
}

// Reports whether dir contains a .git directory or pointer file.
func hasGitEntry(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// Expands ~ and resolves a relative core.excludesFile path under root.
func resolveExcludesFile(value, root string) (string, error) {
	if value == "~" || strings.HasPrefix(value, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve %q: %w", value, err)
		}
		if value == "~" {
			return home, nil
		}
		return filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(value, "~/"))), nil
	}
	if !filepath.IsAbs(value) {
		return filepath.Join(root, value), nil
	}
	return value, nil
}
