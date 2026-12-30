/*
Package git reads stash metadata directly from the shared git directory.

This file parses logs/refs/stash into newest-first stash entries, matching the
order exposed by git stash list without invoking the git binary.
*/
package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type StashEntry struct {
	Index   int
	OID     ObjectID
	Message string
}

// Reads stash entries newest-first from the shared stash reflog.
func ReadStashes(info Info) ([]StashEntry, error) {
	// Stashes live in the shared gitdir, not per-worktree metadata.
	commonDir := info.CommonDir
	if commonDir == "" {
		commonDir = info.GitDir
	}

	// A missing stash ref means there are no stashes even if a stale reflog exists.
	resolved, err := ResolveRef(commonDir, "refs/stash")
	if errors.Is(err, ErrRefNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := parseObjectID(resolved); err != nil {
		return nil, fmt.Errorf("%w: refs/stash: %v", ErrInvalidObject, err)
	}

	logPath := filepath.Join(commonDir, "logs", "refs", "stash")
	data, err := os.ReadFile(logPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", logPath, err)
	}

	var entries []StashEntry
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}

		header, message, found := strings.Cut(line, "\t")
		if !found {
			return nil, fmt.Errorf("%w: %s: malformed reflog line %d", ErrInvalidGitDir, logPath, i+1)
		}
		fields := strings.Fields(header)
		if len(fields) < 2 {
			return nil, fmt.Errorf("%w: %s: malformed reflog line %d", ErrInvalidGitDir, logPath, i+1)
		}
		if _, err := parseObjectID(fields[0]); err != nil {
			return nil, fmt.Errorf("%w: %s: line %d old OID: %v", ErrInvalidGitDir, logPath, i+1, err)
		}
		oid, err := parseObjectID(fields[1])
		if err != nil {
			return nil, fmt.Errorf("%w: %s: line %d new OID: %v", ErrInvalidGitDir, logPath, i+1, err)
		}
		entries = append(entries, StashEntry{OID: oid, Message: message})
	}

	// Reflog lines append oldest to newest, while stash@{0} is the newest entry.
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	for i := range entries {
		entries[i].Index = i
	}
	return entries, nil
}
