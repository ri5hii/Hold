/*
Package git tests cover in-progress operation detection for merge, rebase,
am, cherry-pick, revert, and bisect using real Git conflict fixtures.
*/
package git

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// Creates a repository with one committed file for operation fixtures.
func newOperationRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo")
	writeFile(t, filepath.Join(repo, "f.txt"), "base\n")
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	runGit(t, repo, "add", "f.txt")
	runGit(t, repo, "commit", "-q", "-m", "base")
	return repo
}

// Adds conflicting commits on main and a side branch, returning the side OID.
func addConflictBranches(t *testing.T, repo string) ObjectID {
	t.Helper()
	runGit(t, repo, "checkout", "-q", "-b", "side")
	writeFile(t, filepath.Join(repo, "f.txt"), "side\n")
	runGit(t, repo, "commit", "-q", "-am", "side")
	sideHex := strings.TrimSpace(string(runGit(t, repo, "rev-parse", "HEAD")))
	side, err := parseObjectID(sideHex)
	if err != nil {
		t.Fatal(err)
	}

	runGit(t, repo, "checkout", "-q", "main")
	writeFile(t, filepath.Join(repo, "f.txt"), "main\n")
	runGit(t, repo, "commit", "-q", "-am", "main")
	return side
}

// Reads an operation and fails if none is reported.
func requireOperation(t *testing.T, repo string) (*Operation, Info) {
	t.Helper()
	info, err := Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	op, err := ReadOperation(info)
	if err != nil {
		t.Fatalf("ReadOperation() error = %v", err)
	}
	if op == nil {
		t.Fatal("ReadOperation() = nil, want active operation")
	}
	return op, info
}

// Verifies clean repositories return no operation and malformed marker OIDs error.
func TestReadOperationNoneAndMalformed(t *testing.T) {
	requireGit(t)

	repo := newOperationRepo(t)
	info, err := Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	op, err := ReadOperation(info)
	if err != nil {
		t.Fatalf("ReadOperation() error = %v", err)
	}
	if op != nil {
		t.Fatalf("ReadOperation() = %+v, want nil", op)
	}

	t.Run("malformed merge head", func(t *testing.T) {
		badRepo := newOperationRepo(t)
		badInfo, err := Resolve(badRepo)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(badInfo.GitDir, "MERGE_HEAD"), "not-an-oid\n")
		if _, err := ReadOperation(badInfo); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("ReadOperation() error = %v, want ErrInvalidObject", err)
		}
	})
}

// Verifies merge conflict state and per-worktree marker isolation.
func TestReadOperationMerge(t *testing.T) {
	requireGit(t)

	repo := newOperationRepo(t)
	addConflictBranches(t, repo)
	if out, err := runGitMayFail(t, repo, "merge", "side"); err == nil {
		t.Fatalf("git merge succeeded unexpectedly:\n%s", out)
	}

	op, _ := requireOperation(t, repo)
	wantOID, err := parseObjectID(strings.TrimSpace(string(runGit(t, repo, "rev-parse", "MERGE_HEAD"))))
	if err != nil {
		t.Fatal(err)
	}
	if op.Kind != OperationMerge || op.Branch != "main" || op.OID != wantOID {
		t.Fatalf("merge operation = %+v, want kind merge branch main oid %s", op, graphTestHex(wantOID))
	}
	runGit(t, repo, "merge", "--abort")
	if op, err := ReadOperation(Info{Root: repo, GitDir: filepath.Join(repo, ".git"), CommonDir: filepath.Join(repo, ".git")}); err != nil || op != nil {
		t.Fatalf("ReadOperation() after abort = %+v, %v; want nil", op, err)
	}

	t.Run("linked worktree isolation", func(t *testing.T) {
		wt := filepath.Join(t.TempDir(), "wt")
		runGit(t, repo, "worktree", "add", "-q", wt, "-b", "wt-main", "main")
		runGit(t, wt, "checkout", "-q", "-b", "wt-other", "main~1")
		writeFile(t, filepath.Join(wt, "f.txt"), "wt-other\n")
		runGit(t, wt, "commit", "-q", "-am", "wt-other")
		runGit(t, wt, "checkout", "-q", "wt-main")
		writeFile(t, filepath.Join(wt, "f.txt"), "wt-main\n")
		runGit(t, wt, "commit", "-q", "-am", "wt-main")
		if out, err := runGitMayFail(t, wt, "merge", "wt-other"); err == nil {
			t.Fatalf("git merge in worktree succeeded unexpectedly:\n%s", out)
		}

		wtOp, _ := requireOperation(t, wt)
		if wtOp.Kind != OperationMerge || wtOp.Branch != "wt-main" {
			t.Fatalf("worktree merge operation = %+v", wtOp)
		}
		mainInfo, err := Resolve(repo)
		if err != nil {
			t.Fatal(err)
		}
		if op, err := ReadOperation(mainInfo); err != nil || op != nil {
			t.Fatalf("main worktree ReadOperation() = %+v, %v; want nil", op, err)
		}
		runGit(t, wt, "merge", "--abort")
	})
}

// Verifies cherry-pick, revert, and sequencer todo detection.
func TestReadOperationCherryPickRevertSequencer(t *testing.T) {
	requireGit(t)

	t.Run("cherry-pick", func(t *testing.T) {
		repo := newOperationRepo(t)
		addConflictBranches(t, repo)
		sideHex := strings.TrimSpace(string(runGit(t, repo, "rev-parse", "side")))
		if out, err := runGitMayFail(t, repo, "cherry-pick", sideHex); err == nil {
			t.Fatalf("git cherry-pick succeeded unexpectedly:\n%s", out)
		}
		op, _ := requireOperation(t, repo)
		wantOID, err := parseObjectID(strings.TrimSpace(string(runGit(t, repo, "rev-parse", "CHERRY_PICK_HEAD"))))
		if err != nil {
			t.Fatal(err)
		}
		if op.Kind != OperationCherryPick || op.Branch != "main" || op.OID != wantOID {
			t.Fatalf("cherry-pick operation = %+v, want branch main oid %s", op, graphTestHex(wantOID))
		}
		runGit(t, repo, "cherry-pick", "--abort")
	})

	t.Run("revert", func(t *testing.T) {
		repo := newOperationRepo(t)
		writeFile(t, filepath.Join(repo, "f.txt"), "one\n")
		runGit(t, repo, "commit", "-q", "-am", "one")
		writeFile(t, filepath.Join(repo, "f.txt"), "two\n")
		runGit(t, repo, "commit", "-q", "-am", "two")
		if out, err := runGitMayFail(t, repo, "revert", "--no-edit", "HEAD~1"); err == nil {
			t.Fatalf("git revert succeeded unexpectedly:\n%s", out)
		}
		op, _ := requireOperation(t, repo)
		wantOID, err := parseObjectID(strings.TrimSpace(string(runGit(t, repo, "rev-parse", "REVERT_HEAD"))))
		if err != nil {
			t.Fatal(err)
		}
		if op.Kind != OperationRevert || op.Branch != "main" || op.OID != wantOID {
			t.Fatalf("revert operation = %+v, want branch main oid %s", op, graphTestHex(wantOID))
		}
		runGit(t, repo, "revert", "--abort")
	})

	t.Run("sequencer todo", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "HEAD"), "ref: refs/heads/topic\n")
		writeFile(t, filepath.Join(dir, "sequencer", "todo"), "# comment\nrevert 1234567 topic\n")
		op, err := ReadOperation(Info{GitDir: dir, CommonDir: dir})
		if err != nil {
			t.Fatalf("ReadOperation() error = %v", err)
		}
		if op == nil || op.Kind != OperationRevert || op.Branch != "topic" {
			t.Fatalf("sequencer operation = %+v, want revert on topic", op)
		}
	})
}

// Verifies rebase backends expose branch, onto target, current commit, and progress.
func TestReadOperationRebase(t *testing.T) {
	requireGit(t)

	for _, backend := range []string{"merge", "apply"} {
		t.Run(backend, func(t *testing.T) {
			repo := newOperationRepo(t)
			side := addConflictBranches(t, repo)
			mainOID, err := parseObjectID(strings.TrimSpace(string(runGit(t, repo, "rev-parse", "HEAD"))))
			if err != nil {
				t.Fatal(err)
			}
			if out, err := runGitMayFail(t, repo, "-c", "rebase.backend="+backend, "rebase", "side"); err == nil {
				t.Fatalf("git rebase succeeded unexpectedly:\n%s", out)
			}

			op, _ := requireOperation(t, repo)
			if op.Kind != OperationRebase {
				t.Fatalf("operation kind = %q, want rebase", op.Kind)
			}
			if op.Branch != "main" || op.HeadName != "refs/heads/main" {
				t.Fatalf("branch/head-name = %q/%q, want main/refs/heads/main", op.Branch, op.HeadName)
			}
			if op.Onto != side {
				t.Fatalf("Onto = %s, want %s", graphTestHex(op.Onto), graphTestHex(side))
			}
			if op.OID != mainOID {
				t.Fatalf("OID = %s, want %s", graphTestHex(op.OID), graphTestHex(mainOID))
			}
			if op.Step != 1 || op.Total != 1 {
				t.Fatalf("progress = %d/%d, want 1/1", op.Step, op.Total)
			}
			runGit(t, repo, "rebase", "--abort")
		})
	}
}

// Verifies am is distinguished from apply-backend rebase by the applying marker.
func TestReadOperationAm(t *testing.T) {
	requireGit(t)

	repo := newOperationRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "side")
	writeFile(t, filepath.Join(repo, "f.txt"), "side patch\n")
	runGit(t, repo, "commit", "-q", "-am", "side patch")
	runGit(t, repo, "checkout", "-q", "main")
	writeFile(t, filepath.Join(repo, "f.txt"), "main change\n")
	runGit(t, repo, "commit", "-q", "-am", "main change")

	patchDir := t.TempDir()
	patchout := string(runGit(t, repo, "format-patch", "-1", "side", "-o", patchDir))
	patchPath := strings.TrimSpace(patchout)

	if out, err := runGitMayFail(t, repo, "am", patchPath); err == nil {
		t.Fatalf("git am succeeded unexpectedly:\n%s", out)
	}

	op, _ := requireOperation(t, repo)
	if op.Kind != OperationAm {
		t.Fatalf("operation kind = %q, want am", op.Kind)
	}
	if op.Branch != "main" {
		t.Fatalf("Branch = %q, want main", op.Branch)
	}
	if op.Step != 1 || op.Total != 1 {
		t.Fatalf("progress = %d/%d, want 1/1", op.Step, op.Total)
	}
	runGit(t, repo, "am", "--abort")
}

// Verifies bisect state detection and reset clearing.
func TestReadOperationBisect(t *testing.T) {
	requireGit(t)

	repo := newOperationRepo(t)
	for _, name := range []string{"one", "two"} {
		writeFile(t, filepath.Join(repo, name+".txt"), name+"\n")
		runGit(t, repo, "add", name+".txt")
		runGit(t, repo, "commit", "-q", "-m", name)
	}
	runGit(t, repo, "bisect", "start")
	runGit(t, repo, "bisect", "bad", "HEAD")
	runGit(t, repo, "bisect", "good", "HEAD~2")

	op, info := requireOperation(t, repo)
	if op.Kind != OperationBisect || op.Branch != "main" {
		t.Fatalf("bisect operation = %+v, want kind bisect branch main", op)
	}
	runGit(t, repo, "bisect", "reset")
	if op, err := ReadOperation(info); err != nil || op != nil {
		t.Fatalf("ReadOperation() after reset = %+v, %v; want nil", op, err)
	}
}
