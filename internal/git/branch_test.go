/*
Package git tests cover branch listing, upstream tracking, ahead/behind counts,
worktree HEAD state, packed refs, and differential checks against Git.
*/
package git

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// Reads a git config value, reporting whether it exists.
func gitConfigTestValue(t *testing.T, repo, key string) (string, bool) {
	t.Helper()
	out, err := runGitWithEnvMayFail(t, repo, nil, "config", "--get", key)
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

// Parses %(upstream:track,nobracket) into existence and divergence counts.
func parseUpstreamTrack(t *testing.T, track string) (exists bool, ahead, behind int) {
	t.Helper()
	track = strings.TrimSpace(track)
	if track == "" {
		return true, 0, 0
	}
	if track == "gone" {
		return false, 0, 0
	}
	exists = true
	for _, part := range strings.Split(track, ",") {
		part = strings.TrimSpace(part)
		switch {
		case strings.HasPrefix(part, "ahead "):
			n, err := strconv.Atoi(strings.TrimPrefix(part, "ahead "))
			if err != nil {
				t.Fatalf("invalid track %q: %v", track, err)
			}
			ahead = n
		case strings.HasPrefix(part, "behind "):
			n, err := strconv.Atoi(strings.TrimPrefix(part, "behind "))
			if err != nil {
				t.Fatalf("invalid track %q: %v", track, err)
			}
			behind = n
		default:
			t.Fatalf("unexpected upstream track %q", track)
		}
	}
	return exists, ahead, behind
}

// Asserts ReadBranches matches git for-each-ref and HEAD state for repo.
func assertBranchesMatchGit(t *testing.T, repo string, info Info) BranchList {
	t.Helper()
	got, err := ReadBranches(info)
	if err != nil {
		t.Fatalf("ReadBranches() error = %v", err)
	}

	var wantHead HeadState
	symOut, symErr := runGitWithEnvMayFail(t, repo, nil, "symbolic-ref", "-q", "HEAD")
	if symErr == nil {
		ref := strings.TrimSpace(string(symOut))
		wantHead.Ref = ref
		if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			wantHead.Branch = branch
		}
		headOut, headErr := runGitWithEnvMayFail(t, repo, nil, "rev-parse", "--verify", "-q", "HEAD")
		if headErr != nil {
			wantHead.Unborn = true
		} else {
			oid, err := parseObjectID(strings.TrimSpace(string(headOut)))
			if err != nil {
				t.Fatal(err)
			}
			wantHead.OID = oid
		}
	} else {
		headOut, headErr := runGitWithEnvMayFail(t, repo, nil, "rev-parse", "--verify", "-q", "HEAD")
		if headErr != nil {
			t.Fatalf("HEAD is neither symbolic nor resolvable: %v", headErr)
		}
		oid, err := parseObjectID(strings.TrimSpace(string(headOut)))
		if err != nil {
			t.Fatal(err)
		}
		wantHead = HeadState{OID: oid, Detached: true}
	}
	if !reflect.DeepEqual(got.Head, wantHead) {
		t.Fatalf("Head = %+v, want %+v", got.Head, wantHead)
	}

	format := "%(refname)%00%(objectname)%00%(HEAD)%00%(upstream)%00%(upstream:track,nobracket)%00%(symref)"
	raw := string(runGit(t, repo, "for-each-ref", "--format="+format, "refs/heads", "refs/remotes"))

	var wantLocal, wantRemote []Branch
	for _, line := range strings.Split(raw, "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\x00")
		if len(fields) != 6 {
			t.Fatalf("malformed for-each-ref line %q (%d fields)", line, len(fields))
		}
		refName := fields[0]
		oid, err := parseObjectID(fields[1])
		if err != nil {
			t.Fatal(err)
		}
		upstreamRef := fields[3]
		if strings.HasPrefix(refName, "refs/heads/") {
			name := strings.TrimPrefix(refName, "refs/heads/")
			branch := Branch{
				Name:    name,
				RefName: refName,
				OID:     oid,
				Symref:  fields[5],
				Current: fields[2] == "*",
			}
			if upstreamRef != "" {
				exists, ahead, behind := parseUpstreamTrack(t, fields[4])
				remote, _ := gitConfigTestValue(t, repo, "branch."+name+".remote")
				merge, _ := gitConfigTestValue(t, repo, "branch."+name+".merge")
				upstream := &Upstream{
					Remote:  remote,
					Merge:   merge,
					RefName: upstreamRef,
					Exists:  exists,
				}
				if exists {
					upOut := strings.TrimSpace(string(runGit(t, repo, "rev-parse", "--verify", upstreamRef)))
					upOID, err := parseObjectID(upOut)
					if err != nil {
						t.Fatal(err)
					}
					upstream.OID = upOID
					branch.Ahead = ahead
					branch.Behind = behind
				}
				branch.Upstream = upstream
			}
			wantLocal = append(wantLocal, branch)
		} else if strings.HasPrefix(refName, "refs/remotes/") {
			wantRemote = append(wantRemote, Branch{
				Name:    strings.TrimPrefix(refName, "refs/remotes/"),
				RefName: refName,
				OID:     oid,
				Symref:  fields[5],
			})
		}
	}

	if len(got.Local) != len(wantLocal) || !reflect.DeepEqual(got.Local, wantLocal) {
		t.Fatalf("Local branches = %+v, want %+v", got.Local, wantLocal)
	}
	if len(got.Remote) != len(wantRemote) || !reflect.DeepEqual(got.Remote, wantRemote) {
		t.Fatalf("Remote branches = %+v, want %+v", got.Remote, wantRemote)
	}
	return got
}

// Builds a repository with varied local branches, upstream divergences, and remote refs.
func buildBranchTestRepo(t *testing.T) (repo string) {
	t.Helper()
	repo = t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")

	writeFile(t, filepath.Join(repo, "base.txt"), "base\n")
	runGit(t, repo, "add", "base.txt")
	runGit(t, repo, "commit", "-q", "-m", "base")
	runGit(t, repo, "branch", "-M", "main")

	remote := filepath.Join(t.TempDir(), "origin.git")
	runGit(t, filepath.Dir(remote), "init", "-q", "--bare", remote)
	runGit(t, repo, "remote", "add", "origin", remote)
	runGit(t, repo, "push", "-q", "-u", "origin", "main")

	writeFile(t, filepath.Join(repo, "main2.txt"), "main two\n")
	runGit(t, repo, "add", "main2.txt")
	runGit(t, repo, "commit", "-q", "-m", "main two")
	runGit(t, repo, "push", "-q", "origin", "main")
	runGit(t, repo, "fetch", "-q", "origin")

	// ahead: one commit past origin/main.
	runGit(t, repo, "branch", "ahead")
	runGit(t, repo, "checkout", "-q", "ahead")
	writeFile(t, filepath.Join(repo, "ahead.txt"), "ahead\n")
	runGit(t, repo, "add", "ahead.txt")
	runGit(t, repo, "commit", "-q", "-m", "ahead commit")
	runGit(t, repo, "branch", "--set-upstream-to=origin/main", "ahead")
	runGit(t, repo, "checkout", "-q", "main")

	// main is now one commit ahead of origin/main again.
	writeFile(t, filepath.Join(repo, "main3.txt"), "main three\n")
	runGit(t, repo, "add", "main3.txt")
	runGit(t, repo, "commit", "-q", "-m", "main three")

	// behind: at the base commit, one behind origin/main.
	runGit(t, repo, "branch", "behind", "main~2")
	runGit(t, repo, "branch", "--set-upstream-to=origin/main", "behind")

	// diverged: one ahead and one behind origin/main.
	runGit(t, repo, "branch", "diverged", "main~2")
	runGit(t, repo, "checkout", "-q", "diverged")
	writeFile(t, filepath.Join(repo, "diverged.txt"), "diverged\n")
	runGit(t, repo, "add", "diverged.txt")
	runGit(t, repo, "commit", "-q", "-m", "diverged commit")
	runGit(t, repo, "branch", "--set-upstream-to=origin/main", "diverged")
	runGit(t, repo, "checkout", "-q", "main")

	// feature/x: local branch with no upstream.
	runGit(t, repo, "branch", "feature/x", "main~1")
	runGit(t, repo, "checkout", "-q", "feature/x")
	writeFile(t, filepath.Join(repo, "feature.txt"), "feature\n")
	runGit(t, repo, "add", "feature.txt")
	runGit(t, repo, "commit", "-q", "-m", "feature commit")
	runGit(t, repo, "checkout", "-q", "main")

	// local-up: upstream is another local branch via remote ".".
	runGit(t, repo, "branch", "local-up", "main~2")
	runGit(t, repo, "config", "branch.local-up.remote", ".")
	runGit(t, repo, "config", "branch.local-up.merge", "refs/heads/main")

	// gone: configured upstream maps to a missing remote-tracking ref.
	runGit(t, repo, "branch", "gone", "main~2")
	runGit(t, repo, "config", "branch.gone.remote", "origin")
	runGit(t, repo, "config", "branch.gone.merge", "refs/heads/gone")

	// Remote topic branch and symbolic remote HEAD.
	runGit(t, repo, "push", "-q", "origin", "main~2:refs/heads/topic")
	runGit(t, repo, "fetch", "-q", "origin")
	runGit(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	return repo
}

// Compares ReadBranches against git across branches, worktrees, packed refs, and detached HEAD.
func TestReadBranchesDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := buildBranchTestRepo(t)
	info, err := Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	branches := assertBranchesMatchGit(t, repo, info)
	if branches.Head.Branch != "main" {
		t.Fatalf("Head.Branch = %q, want main", branches.Head.Branch)
	}

	findLocal := func(list []Branch, name string) *Branch {
		t.Helper()
		for i := range list {
			if list[i].Name == name {
				return &list[i]
			}
		}
		t.Fatalf("branch %q not found in %+v", name, list)
		return nil
	}

	mainBranch := findLocal(branches.Local, "main")
	if mainBranch.Upstream == nil || mainBranch.Upstream.RefName != "refs/remotes/origin/main" || mainBranch.Ahead != 1 || mainBranch.Behind != 0 {
		t.Fatalf("main branch = %+v", mainBranch)
	}
	gone := findLocal(branches.Local, "gone")
	if gone.Upstream == nil || gone.Upstream.Exists || gone.Ahead != 0 || gone.Behind != 0 {
		t.Fatalf("gone branch = %+v", gone)
	}
	diverged := findLocal(branches.Local, "diverged")
	if diverged.Upstream == nil || diverged.Ahead != 1 || diverged.Behind != 1 {
		t.Fatalf("diverged branch = %+v", diverged)
	}
	feature := findLocal(branches.Local, "feature/x")
	if feature.Upstream != nil || feature.Current {
		t.Fatalf("feature/x branch = %+v", feature)
	}
	localUp := findLocal(branches.Local, "local-up")
	if localUp.Upstream == nil || localUp.Upstream.RefName != "refs/heads/main" || localUp.Ahead != 0 || localUp.Behind != 2 {
		t.Fatalf("local-up branch = %+v", localUp)
	}

	t.Run("linked worktree", func(t *testing.T) {
		worktree := filepath.Join(t.TempDir(), "wt")
		runGit(t, repo, "worktree", "add", "-q", worktree, "feature/x")
		wtInfo, err := Resolve(worktree)
		if err != nil {
			t.Fatalf("Resolve(worktree) error = %v", err)
		}
		wtBranches := assertBranchesMatchGit(t, worktree, wtInfo)
		if wtBranches.Head.Ref != "refs/heads/feature/x" || wtBranches.Head.Unborn {
			t.Fatalf("worktree HEAD = %+v", wtBranches.Head)
		}
		if wtInfo.GitDir == wtInfo.CommonDir {
			t.Fatalf("expected per-worktree GitDir, got common dir")
		}
	})

	t.Run("packed refs and objects", func(t *testing.T) {
		runGit(t, repo, "pack-refs", "--all", "--prune")
		runGit(t, repo, "repack", "-adfq", "--window=10", "--depth=50")
		runGit(t, repo, "prune-packed", "-q")
		assertBranchesMatchGit(t, repo, info)
	})

	t.Run("detached HEAD", func(t *testing.T) {
		runGit(t, repo, "checkout", "-q", "--detach", "main")
		detached := assertBranchesMatchGit(t, repo, info)
		if !detached.Head.Detached || detached.Head.OID == (ObjectID{}) {
			t.Fatalf("detached HEAD = %+v", detached.Head)
		}
		for _, branch := range detached.Local {
			if branch.Current {
				t.Fatalf("detached HEAD marked %q current", branch.Name)
			}
		}
	})
}

// Verifies unborn HEAD reporting in an empty repository.
func TestReadBranchesUnborn(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "symbolic-ref", "HEAD", "refs/heads/main")
	info, err := Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	branches := assertBranchesMatchGit(t, repo, info)
	if !branches.Head.Unborn || branches.Head.Branch != "main" || len(branches.Local) != 0 || len(branches.Remote) != 0 {
		t.Fatalf("unborn branches = %+v", branches)
	}
}

// Ensures missing upstream objects surface an error rather than silently counting zero.
func TestReadBranchesMissingObject(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "HEAD"), "ref: refs/heads/main\n")
	mainOID := "1111111111111111111111111111111111111111"
	writeFile(t, filepath.Join(dir, "refs", "heads", "main"), mainOID+"\n")
	writeFile(t, filepath.Join(dir, "packed-refs"), mainOID+" refs/remotes/origin/main\n")
	writeFile(t, filepath.Join(dir, "config"), fmt.Sprintf(
		"[remote \"origin\"]\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"+
			"[branch \"main\"]\n\tremote = origin\n\tmerge = refs/heads/main\n",
	))

	if _, err := ReadBranches(Info{Root: dir, GitDir: dir, CommonDir: dir}); err == nil {
		t.Fatal("ReadBranches() error = nil, want missing object error")
	}
}
