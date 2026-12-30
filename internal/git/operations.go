/*
Package git reads in-progress operation markers directly from the gitdir.

This file detects merge, rebase, am, cherry-pick, revert, and bisect state,
exposing the original branch, current commit, rebase onto target, and progress.
*/
package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type OperationKind string

const (
	OperationMerge      OperationKind = "merge"
	OperationRebase     OperationKind = "rebase"
	OperationAm         OperationKind = "am"
	OperationCherryPick OperationKind = "cherry_pick"
	OperationRevert     OperationKind = "revert"
	OperationBisect     OperationKind = "bisect"
)

type Operation struct {
	Kind     OperationKind
	HeadName string
	Branch   string
	OID      ObjectID
	Onto     ObjectID
	Step     int
	Total    int
}

// Reads the active in-progress operation marker, or nil when none is present.
func ReadOperation(info Info) (*Operation, error) {
	// Rebase and am state take precedence because they can reuse merge helpers.
	if ok, err := pathIsDir(filepath.Join(info.GitDir, "rebase-merge")); err != nil {
		return nil, err
	} else if ok {
		return readRebaseMergeOperation(info)
	}

	rebaseApply := filepath.Join(info.GitDir, "rebase-apply")
	if ok, err := pathIsDir(rebaseApply); err != nil {
		return nil, err
	} else if ok {
		return readRebaseApplyOperation(info, rebaseApply)
	}

	cherryPickHead := filepath.Join(info.GitDir, "CHERRY_PICK_HEAD")
	if _, ok, err := readOperationOIDFile(cherryPickHead); err != nil {
		return nil, err
	} else if ok {
		return readHeadOperation(info, OperationCherryPick, cherryPickHead)
	}

	revertHead := filepath.Join(info.GitDir, "REVERT_HEAD")
	if _, ok, err := readOperationOIDFile(revertHead); err != nil {
		return nil, err
	} else if ok {
		return readHeadOperation(info, OperationRevert, revertHead)
	}

	sequencerTodo := filepath.Join(info.GitDir, "sequencer", "todo")
	if data, ok, err := readOperationTextFile(sequencerTodo); err != nil {
		return nil, err
	} else if ok {
		kind := OperationCherryPick
		if strings.HasPrefix(firstSequencerCommand(data), "revert") {
			kind = OperationRevert
		}
		branch, err := currentBranch(info)
		if err != nil {
			return nil, err
		}
		return &Operation{Kind: kind, Branch: branch}, nil
	}

	mergeHead := filepath.Join(info.GitDir, "MERGE_HEAD")
	if oid, ok, err := readMergeHead(mergeHead); err != nil {
		return nil, err
	} else if ok {
		branch, err := currentBranch(info)
		if err != nil {
			return nil, err
		}
		return &Operation{Kind: OperationMerge, Branch: branch, OID: oid}, nil
	}

	bisectStart := filepath.Join(info.GitDir, "BISECT_START")
	start, hasStart, err := readOperationTextFile(bisectStart)
	if err != nil {
		return nil, err
	}
	bisectLog := filepath.Join(info.GitDir, "BISECT_LOG")
	hasLog, err := pathExists(bisectLog)
	if err != nil {
		return nil, err
	}
	if hasStart || hasLog {
		op := &Operation{Kind: OperationBisect}
		if hasStart {
			start = strings.TrimSpace(start)
			op.HeadName = start
			if start != "" && start != "detached HEAD" {
				op.Branch = strings.TrimPrefix(start, "refs/heads/")
			}
		}
		if op.Branch == "" {
			branch, err := currentBranch(info)
			if err != nil {
				return nil, err
			}
			op.Branch = branch
		}
		return op, nil
	}

	return nil, nil
}

// Reads merge-backend rebase state from rebase-merge.
func readRebaseMergeOperation(info Info) (*Operation, error) {
	dir := filepath.Join(info.GitDir, "rebase-merge")
	op := &Operation{Kind: OperationRebase}
	if err := fillRebaseCommon(info, dir, op); err != nil {
		return nil, err
	}
	if oid, ok, err := readOperationOIDFile(filepath.Join(dir, "stopped-sha")); err != nil {
		return nil, err
	} else if ok {
		op.OID = oid
	}
	if op.Step == 0 {
		step, err := readOperationIntFile(filepath.Join(dir, "msgnum"))
		if err != nil {
			return nil, err
		}
		op.Step = step
	}
	if op.Total == 0 {
		total, err := readOperationIntFile(filepath.Join(dir, "end"))
		if err != nil {
			return nil, err
		}
		op.Total = total
	}
	return op, nil
}

// Reads apply-backend rebase or am state from rebase-apply.
func readRebaseApplyOperation(info Info, dir string) (*Operation, error) {
	applying, err := pathExists(filepath.Join(dir, "applying"))
	if err != nil {
		return nil, err
	}
	kind := OperationRebase
	if applying {
		kind = OperationAm
	}
	op := &Operation{Kind: kind}
	if err := fillRebaseCommon(info, dir, op); err != nil {
		return nil, err
	}
	if op.Step == 0 {
		step, err := readOperationIntFile(filepath.Join(dir, "next"))
		if err != nil {
			return nil, err
		}
		op.Step = step
	}
	if op.Total == 0 {
		total, err := readOperationIntFile(filepath.Join(dir, "last"))
		if err != nil {
			return nil, err
		}
		op.Total = total
	}
	if op.OID == (ObjectID{}) {
		for _, name := range []string{"stopped-sha", "original-commit"} {
			oid, ok, err := readOperationOIDFile(filepath.Join(dir, name))
			if err != nil {
				return nil, err
			}
			if ok {
				op.OID = oid
				break
			}
		}
	}
	return op, nil
}

// Fills head-name, branch, onto, and stopped-sha fields shared by both rebase backends.
func fillRebaseCommon(info Info, dir string, op *Operation) error {
	headName, _, err := readOperationTextFile(filepath.Join(dir, "head-name"))
	if err != nil {
		return err
	}
	headName = strings.TrimSpace(headName)
	op.HeadName = headName
	if branch, ok := strings.CutPrefix(headName, "refs/heads/"); ok {
		op.Branch = branch
	}
	if op.Branch == "" && headName == "" {
		branch, err := currentBranch(info)
		if err != nil {
			return err
		}
		op.Branch = branch
	}
	if oid, ok, err := readOperationOIDFile(filepath.Join(dir, "onto")); err != nil {
		return err
	} else if ok {
		op.Onto = oid
	}
	// Apply-backend rebases may not have stopped-sha on disk until a later step.
	if oid, ok, err := readOperationOIDFile(filepath.Join(dir, "stopped-sha")); err != nil {
		return err
	} else if ok {
		op.OID = oid
	}
	return nil
}

// Builds an operation for single-commit cherry-pick or revert markers.
func readHeadOperation(info Info, kind OperationKind, oidPath string) (*Operation, error) {
	oid, ok, err := readOperationOIDFile(oidPath)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	branch, err := currentBranch(info)
	if err != nil {
		return nil, err
	}
	return &Operation{Kind: kind, Branch: branch, OID: oid}, nil
}

// Reads the first commit listed in MERGE_HEAD, validating every listed OID.
func readMergeHead(path string) (ObjectID, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ObjectID{}, false, nil
	}
	if err != nil {
		return ObjectID{}, false, fmt.Errorf("read %s: %w", path, err)
	}

	var first ObjectID
	found := false
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		oid, err := parseObjectID(line)
		if err != nil {
			return ObjectID{}, false, fmt.Errorf("%w: %s: line %d: %v", ErrInvalidObject, path, i+1, err)
		}
		if !found {
			first = oid
			found = true
		}
	}
	if !found {
		return ObjectID{}, false, fmt.Errorf("%w: %s: empty MERGE_HEAD", ErrInvalidGitDir, path)
	}
	return first, true, nil
}

// Reads a one-line OID marker, returning ok=false when the file is absent.
func readOperationOIDFile(path string) (ObjectID, bool, error) {
	text, ok, err := readOperationTextFile(path)
	if err != nil || !ok {
		return ObjectID{}, ok, err
	}
	line := strings.TrimSpace(text)
	oid, err := parseObjectID(line)
	if err != nil {
		return ObjectID{}, false, fmt.Errorf("%w: %s: %v", ErrInvalidObject, path, err)
	}
	return oid, true, nil
}

// Reads a marker file and returns ok=false when it does not exist.
func readOperationTextFile(path string) (string, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read %s: %w", path, err)
	}
	return string(data), true, nil
}

// Reads an integer marker file, defaulting to zero when absent.
func readOperationIntFile(path string) (int, error) {
	text, ok, err := readOperationTextFile(path)
	if err != nil || !ok {
		return 0, err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: %s: invalid progress %q", ErrInvalidGitDir, path, text)
	}
	return n, nil
}

// Returns the first non-comment command line from a sequencer todo file.
func firstSequencerCommand(data string) string {
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return line
	}
	return ""
}

// Reads the current branch name from HEAD without resolving the ref.
func currentBranch(info Info) (string, error) {
	head, err := ReadHead(info.GitDir)
	if err != nil {
		return "", err
	}
	branch, _ := strings.CutPrefix(head.Ref, "refs/heads/")
	return branch, nil
}

// Reports whether path exists as a directory.
func pathIsDir(path string) (bool, error) {
	meta, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat %s: %w", path, err)
	}
	return meta.IsDir(), nil
}

// Reports whether any filesystem entry exists at path.
func pathExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat %s: %w", path, err)
	}
	return true, nil
}
