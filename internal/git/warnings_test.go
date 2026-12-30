/*
Package git tests cover unsupported-feature warnings for shallow clones,
SHA-256 repositories, split indexes, sparse checkouts, and replace refs.
*/
package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Returns whether warnings include the requested kind.
func hasWarningKind(warnings []Warning, kind WarningKind) bool {
	for _, warning := range warnings {
		if warning.Kind == kind && warning.Message != "" {
			return true
		}
	}
	return false
}

// Verifies normal repositories and worktrees emit no unsupported-feature warnings.
func TestReadWarningsNone(t *testing.T) {
	requireGit(t)

	repo := newOperationRepo(t)
	info, err := Resolve(repo)
	if err != nil {
		t.Fatal(err)
	}
	warnings, err := ReadWarnings(info)
	if err != nil {
		t.Fatalf("ReadWarnings() error = %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("ReadWarnings() = %+v, want none", warnings)
	}

	wt := filepath.Join(t.TempDir(), "wt")
	runGit(t, repo, "worktree", "add", "-q", wt, "-b", "wt-branch")
	wtInfo, err := Resolve(wt)
	if err != nil {
		t.Fatal(err)
	}
	warnings, err = ReadWarnings(wtInfo)
	if err != nil {
		t.Fatalf("ReadWarnings(worktree) error = %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("ReadWarnings(worktree) = %+v, want none", warnings)
	}
}

// Compares warning detection against Git fixtures for each out-of-scope feature.
func TestReadWarningsFixtures(t *testing.T) {
	requireGit(t)

	t.Run("shallow clone", func(t *testing.T) {
		src := newOperationRepo(t)
		writeFile(t, filepath.Join(src, "second.txt"), "second\n")
		runGit(t, src, "add", "second.txt")
		runGit(t, src, "commit", "-q", "-m", "second")

		clone := filepath.Join(t.TempDir(), "shallow")
		if out, err := runGitMayFail(t, filepath.Dir(clone), "clone", "-q", "--depth=1", "file://"+src, clone); err != nil {
			t.Skipf("shallow clone unsupported: %v\n%s", err, out)
		}
		info, err := Resolve(clone)
		if err != nil {
			t.Fatal(err)
		}
		warnings, err := ReadWarnings(info)
		if err != nil {
			t.Fatalf("ReadWarnings() error = %v", err)
		}
		if !hasWarningKind(warnings, WarningShallow) {
			t.Fatalf("ReadWarnings() = %+v, want shallow warning", warnings)
		}
	})

	t.Run("sha256 object format", func(t *testing.T) {
		repo := filepath.Join(t.TempDir(), "sha256")
		if out, err := runGitMayFail(t, filepath.Dir(repo), "init", "-q", "-b", "main", "--object-format=sha256", repo); err != nil {
			t.Skipf("sha256 repositories unsupported: %v\n%s", err, out)
		}
		info, err := Resolve(repo)
		if err != nil {
			t.Fatal(err)
		}
		warnings, err := ReadWarnings(info)
		if err != nil {
			t.Fatalf("ReadWarnings() error = %v", err)
		}
		if !hasWarningKind(warnings, WarningSHA256) {
			t.Fatalf("ReadWarnings() = %+v, want sha256 warning", warnings)
		}
	})

	t.Run("split index", func(t *testing.T) {
		repo := newOperationRepo(t)
		runGit(t, repo, "update-index", "--split-index")
		info, err := Resolve(repo)
		if err != nil {
			t.Fatal(err)
		}
		if !hasWarningKind(mustReadWarnings(t, info), WarningSplitIndex) {
			t.Fatalf("ReadWarnings() = %+v, want split index warning", mustReadWarnings(t, info))
		}
	})

	t.Run("sparse checkout", func(t *testing.T) {
		repo := newOperationRepo(t)
		runGit(t, repo, "sparse-checkout", "init", "--cone")
		info, err := Resolve(repo)
		if err != nil {
			t.Fatal(err)
		}
		warnings := mustReadWarnings(t, info)
		if !hasWarningKind(warnings, WarningSparseCheckout) {
			t.Fatalf("ReadWarnings() = %+v, want sparse warning", warnings)
		}

		runGit(t, repo, "sparse-checkout", "disable")
		if warnings := mustReadWarnings(t, info); hasWarningKind(warnings, WarningSparseCheckout) {
			t.Fatalf("ReadWarnings() after disable = %+v, want no sparse warning", warnings)
		}
	})

	t.Run("replace ref loose and packed", func(t *testing.T) {
		repo := newOperationRepo(t)
		mainHex := strings.TrimSpace(string(runGit(t, repo, "rev-parse", "HEAD")))
		runGit(t, repo, "checkout", "-q", "--orphan", "other")
		runGit(t, repo, "rm", "-q", "-rf", ".")
		writeFile(t, filepath.Join(repo, "other.txt"), "other\n")
		runGit(t, repo, "add", "other.txt")
		runGit(t, repo, "commit", "-q", "-m", "other")
		otherHex := strings.TrimSpace(string(runGit(t, repo, "rev-parse", "HEAD")))
		runGit(t, repo, "update-ref", "refs/replace/"+mainHex, otherHex)
		runGit(t, repo, "checkout", "-q", "main")

		info, err := Resolve(repo)
		if err != nil {
			t.Fatal(err)
		}
		warnings := mustReadWarnings(t, info)
		if !hasWarningKind(warnings, WarningReplaceRefs) {
			t.Fatalf("ReadWarnings() = %+v, want replace refs warning", warnings)
		}

		// A packed replace ref should still be detected.
		if err := os.RemoveAll(filepath.Join(info.CommonDir, "refs", "replace")); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(info.CommonDir, "packed-refs"),
			otherHex+" refs/replace/"+mainHex+"\n")
		if !hasWarningKind(mustReadWarnings(t, info), WarningReplaceRefs) {
			t.Fatalf("ReadWarnings(packed) = %+v, want replace refs warning", mustReadWarnings(t, info))
		}
	})
}

// Reads warnings and fails the test on error.
func mustReadWarnings(t *testing.T, info Info) []Warning {
	t.Helper()
	warnings, err := ReadWarnings(info)
	if err != nil {
		t.Fatalf("ReadWarnings() error = %v", err)
	}
	return warnings
}
