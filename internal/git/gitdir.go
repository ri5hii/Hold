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

func Resolve(root string) (Info, error) {
	gitDir, found, err := resolveDotGit(root)
	if err != nil {
		return Info{}, err
	}
	if !found {
		if isBareRepo(root) {
			return Info{
				Root:      root,
				GitDir:    root,
				CommonDir: root,
				Bare:      true,
			}, nil
		} else {
			return Info{}, fmt.Errorf("%w: %s", ErrNotRepository, root)
		}
	}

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

func resolveDotGit(root string) (string, bool, error) {
	path := filepath.Join(root, ".git")

	meta, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("stat %s: %w", path, err)
	}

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

func parseGitFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}

	content := strings.TrimSpace(string(data))
	if content == "" {
		return "", fmt.Errorf("%w: %s: empty .git file", ErrNotRepository, path)
	}

	line, _, _ := strings.Cut(content, "\n")
	target, found := strings.CutPrefix(strings.TrimSpace(line), "gitdir: ")
	if !found {
		return "", fmt.Errorf("%w: %s: missing `gitdir: ` prefix", ErrNotRepository, path)
	}

	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}

	return filepath.Clean(target), nil
}

func isBareRepo(root string) bool {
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

func validateGitDir(gitDir string) error {
	meta, err := os.Stat(gitDir)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrNotRepository, err)
	}

	meta, err = os.Stat(filepath.Join(gitDir, "HEAD"))
	if err != nil || !meta.Mode().IsRegular() {
		return fmt.Errorf("%w: no HEAD", ErrNotRepository)
	}

	return nil
}

func resolveCommonDir(gitDir string) (string, error) {
	path := filepath.Join(gitDir, "commondir")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return gitDir, nil
	}
	if err != nil {
		return "", fmt.Errorf("read commondir %s: %w", path, err)
	}

	line, _, _ := strings.Cut(string(data), "\n")
	target := strings.TrimSpace(line)
	if target == "" {
		return gitDir, nil
	}

	if !filepath.IsAbs(target) {
		target = filepath.Join(gitDir, target)
	}
	return filepath.Clean(target), nil
}
