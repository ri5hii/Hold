/*
Package git merges shared repository config with per-worktree config.

This file reads config.worktree from the worktree gitdir on top of the common
config, matching Git's extensions.worktreeConfig behavior for status settings.
*/
package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Reads shared config and overlays per-worktree config.worktree when present.
func ReadConfigFor(info Info) (GitConfig, error) {
	cfg, err := ReadConfig(info.CommonDir)
	if err != nil {
		return GitConfig{}, err
	}
	if info.GitDir == "" {
		return cfg, nil
	}

	path := filepath.Join(info.GitDir, "config.worktree")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return GitConfig{}, fmt.Errorf("read %s: %w", path, err)
	}

	if cfg.values == nil {
		cfg.values = make(map[configKey][]string)
	}
	if err := parseConfigDataInto(&cfg, data, path); err != nil {
		return GitConfig{}, err
	}
	return cfg, nil
}

// Parses config file bytes and appends entries onto cfg in file order.
func parseConfigDataInto(cfg *GitConfig, data []byte, path string) error {
	var (
		section    string
		subsection string
		hasSection bool
	)

	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}

		if strings.HasPrefix(trimmed, "[") {
			sec, subSec, err := parseConfigSection(trimmed)
			if err != nil {
				return fmt.Errorf("%w: %s: line %d: %s", ErrInvalidGitDir, path, i+1, err.Error())
			}
			section = sec
			subsection = subSec
			hasSection = true
			continue
		}

		if !hasSection {
			return fmt.Errorf("%w: %s: line %d: entry outside section", ErrInvalidGitDir, path, i+1)
		}

		key, value, err := parseConfigEntry(trimmed)
		if err != nil {
			return fmt.Errorf("%w: %s: line %d: %s", ErrInvalidGitDir, path, i+1, err.Error())
		}

		k := configKey{section: section, subsection: subsection, key: key}
		cfg.values[k] = append(cfg.values[k], value)
	}
	return nil
}
