package scan

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ri5hii/hold/internal/git"
)

func Canonical(path string) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}

	resolvedPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}

	return resolvedPath, nil
}

func Resolve(path string) (git.Info, error) {
	canonical, err := Canonical(path)
	if err != nil {
		return git.Info{}, err
	}

	meta, err := os.Stat(canonical)
	if err != nil {
		return git.Info{}, fmt.Errorf("stat %s: %w", canonical, err)
	}
	if !meta.IsDir() {
		return git.Info{}, fmt.Errorf("%w: %s is not a directory", git.ErrNotRepository, canonical)
	}

	info, err := git.Resolve(canonical)

	return info, err
}

func Nearest(start string) (git.Info, error) {
	dir, err := Canonical(start)
	if err != nil {
		return git.Info{}, err
	}

	meta, err := os.Stat(dir)
	if err != nil {
		return git.Info{}, fmt.Errorf("stat %s: %w", dir, err)
	}
	if !meta.IsDir() {
		dir = filepath.Dir(dir)
	}

	for {
		info, err := git.Resolve(dir)
		if err == nil {
			return info, nil
		}
		if !errors.Is(err, git.ErrNotRepository) {
			return git.Info{}, err
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return git.Info{}, fmt.Errorf("%w: %s", git.ErrNotRepository, start)
		}
		dir = parent
	}
}
