/*
Package git tests cover commit history ordering, pagination, merge bases,
ahead/behind counts, and differential checks against git rev-list.
*/
package git

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Runs git with additional environment variables and returns combined output.
func runGitWithEnv(t *testing.T, dir string, extraEnv []string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
	)
	cmd.Env = append(cmd.Env, extraEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return out
}

// Runs git with additional environment variables and returns output and error.
func runGitWithEnvMayFail(t *testing.T, dir string, extraEnv []string, args ...string) ([]byte, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
	)
	cmd.Env = append(cmd.Env, extraEnv...)
	return cmd.CombinedOutput()
}

// Writes a synthetic commit object with fixed timestamps.
func writeGraphCommit(t *testing.T, objectsDir string, tree ObjectID, parents []ObjectID, timestamp int64, message string) ObjectID {
	t.Helper()
	var payload bytes.Buffer
	fmt.Fprintf(&payload, "tree %x\n", tree[:])
	for _, parent := range parents {
		fmt.Fprintf(&payload, "parent %x\n", parent[:])
	}
	fmt.Fprintf(&payload, "author Test <test@example.com> %d +0000\n", timestamp)
	fmt.Fprintf(&payload, "committer Test <test@example.com> %d +0000\n\n%s", timestamp, message)
	return writeTestObject(t, objectsDir, ObjectTypeCommit, payload.Bytes())
}

// Formats an object ID as lowercase hex.
func graphTestHex(oid ObjectID) string {
	return fmt.Sprintf("%x", oid[:])
}

// Compares history ordering, metadata, pagination, and graph errors on a synthetic DAG.
func TestCommitGraphSynthetic(t *testing.T) {
	commonDir := t.TempDir()
	objectsDir := filepath.Join(commonDir, "objects")
	store := NewObjectStore(commonDir)
	tree := ObjectID{0x01}

	c1 := writeGraphCommit(t, objectsDir, tree, nil, 100, "root\n")
	c2 := writeGraphCommit(t, objectsDir, tree, []ObjectID{c1}, 200, "two\n")
	c3 := writeGraphCommit(t, objectsDir, tree, []ObjectID{c2}, 300, "three\n")
	c4 := writeGraphCommit(t, objectsDir, tree, []ObjectID{c1}, 250, "four\n")
	c5 := writeGraphCommit(t, objectsDir, tree, []ObjectID{c3, c4}, 400, "merge\n")

	want := []ObjectID{c5, c3, c4, c2, c1}
	page, err := ReadCommitHistory(store, c5, 0, 10)
	if err != nil {
		t.Fatalf("ReadCommitHistory() error = %v", err)
	}
	if page.HasMore {
		t.Fatal("HasMore = true, want false")
	}
	if len(page.Entries) != len(want) {
		t.Fatalf("len(Entries) = %d, want %d", len(page.Entries), len(want))
	}
	for i := range want {
		if page.Entries[i].OID != want[i] {
			t.Fatalf("Entries[%d] = %s, want %s", i, graphTestHex(page.Entries[i].OID), graphTestHex(want[i]))
		}
	}
	if page.Entries[0].Subject != "merge" {
		t.Fatalf("Subject = %q, want merge", page.Entries[0].Subject)
	}

	t.Run("pagination", func(t *testing.T) {
		first, err := ReadCommitHistory(store, c5, 1, 2)
		if err != nil {
			t.Fatalf("ReadCommitHistory() error = %v", err)
		}
		if !first.HasMore || len(first.Entries) != 2 || first.Entries[0].OID != c3 || first.Entries[1].OID != c4 {
			t.Fatalf("first page = %+v", first)
		}
		second, err := ReadCommitHistory(store, c5, 3, 2)
		if err != nil {
			t.Fatalf("ReadCommitHistory() error = %v", err)
		}
		if second.HasMore || len(second.Entries) != 2 || second.Entries[0].OID != c2 || second.Entries[1].OID != c1 {
			t.Fatalf("second page = %+v", second)
		}
		beyond, err := ReadCommitHistory(store, c5, 10, 2)
		if err != nil {
			t.Fatalf("ReadCommitHistory(beyond) error = %v", err)
		}
		if beyond.HasMore || len(beyond.Entries) != 0 {
			t.Fatalf("beyond page = %+v", beyond)
		}
		zero, err := ReadCommitHistory(store, c5, 0, 0)
		if err != nil {
			t.Fatalf("ReadCommitHistory(limit=0) error = %v", err)
		}
		if zero.HasMore || len(zero.Entries) != 0 {
			t.Fatalf("limit=0 page = %+v", zero)
		}
	})

	t.Run("invalid pagination", func(t *testing.T) {
		if _, err := ReadCommitHistory(store, c5, -1, 1); err == nil {
			t.Fatal("negative skip error = nil")
		}
		if _, err := ReadCommitHistory(store, c5, 0, -1); err == nil {
			t.Fatal("negative limit error = nil")
		}
	})

	t.Run("missing tip", func(t *testing.T) {
		missing := ObjectID{0xaa}
		if _, err := ReadCommitHistory(store, missing, 0, 1); !errors.Is(err, ErrObjectNotFound) {
			t.Fatalf("error = %v, want ErrObjectNotFound", err)
		}
	})

	t.Run("non-commit tip", func(t *testing.T) {
		blob := writeTestObject(t, objectsDir, ObjectTypeBlob, []byte("not a commit"))
		if _, err := ReadCommitHistory(store, blob, 0, 1); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("error = %v, want ErrInvalidObject", err)
		}
		if _, err := ReadCommit(store, blob); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("ReadCommit() error = %v, want ErrInvalidObject", err)
		}
	})

	t.Run("ahead behind synthetic", func(t *testing.T) {
		ahead, behind, err := CountAheadBehind(store, c5, c3)
		if err != nil {
			t.Fatalf("CountAheadBehind() error = %v", err)
		}
		// c5 adds c4 and the merge commit over c3.
		if ahead != 2 || behind != 0 {
			t.Fatalf("ahead/behind = %d/%d, want 2/0", ahead, behind)
		}
		ahead, behind, err = CountAheadBehind(store, c3, c4)
		if err != nil {
			t.Fatalf("CountAheadBehind() error = %v", err)
		}
		// c3 adds c3,c2; c4 adds c4.
		if ahead != 2 || behind != 1 {
			t.Fatalf("ahead/behind = %d/%d, want 2/1", ahead, behind)
		}
	})
}

// Verifies merge-base computation across ancestor, criss-cross, and unrelated graphs.
func TestMergeBasesSynthetic(t *testing.T) {
	commonDir := t.TempDir()
	objectsDir := filepath.Join(commonDir, "objects")
	store := NewObjectStore(commonDir)
	tree := ObjectID{0x02}

	root := writeGraphCommit(t, objectsDir, tree, nil, 1, "root\n")
	left := writeGraphCommit(t, objectsDir, tree, []ObjectID{root}, 2, "left\n")
	right := writeGraphCommit(t, objectsDir, tree, []ObjectID{root}, 3, "right\n")
	leftChild := writeGraphCommit(t, objectsDir, tree, []ObjectID{left}, 4, "left child\n")
	rightChild := writeGraphCommit(t, objectsDir, tree, []ObjectID{right}, 5, "right child\n")
	merge1 := writeGraphCommit(t, objectsDir, tree, []ObjectID{leftChild, rightChild}, 6, "merge one\n")
	merge2 := writeGraphCommit(t, objectsDir, tree, []ObjectID{rightChild, leftChild}, 7, "merge two\n")
	unrelated := writeGraphCommit(t, objectsDir, tree, nil, 8, "unrelated\n")

	compareBases := func(name string, got []ObjectID, want ...ObjectID) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: MergeBases() = %v, want %v", name, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: MergeBases()[%d] = %s, want %s", name, i, graphTestHex(got[i]), graphTestHex(want[i]))
			}
		}
	}

	got, err := MergeBases(store, merge1, merge2)
	if err != nil {
		t.Fatalf("MergeBases() error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("criss-cross MergeBases() = %v, want two bases", got)
	}
	for _, want := range []ObjectID{leftChild, rightChild} {
		found := false
		for _, oid := range got {
			if oid == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("criss-cross MergeBases() = %v, missing %s", got, graphTestHex(want))
		}
	}

	got, err = MergeBases(store, leftChild, root)
	if err != nil {
		t.Fatalf("MergeBases() error = %v", err)
	}
	compareBases("ancestor", got, root)

	got, err = MergeBases(store, merge1, merge1)
	if err != nil {
		t.Fatalf("MergeBases() error = %v", err)
	}
	compareBases("same", got, merge1)

	got, err = MergeBases(store, merge1, unrelated)
	if err != nil {
		t.Fatalf("MergeBases() error = %v", err)
	}
	compareBases("unrelated", got)
}

// Verifies graph traversal, ahead/behind, and merge bases against Git.
func TestCommitGraphDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")

	commitFile := func(name, content, date, message string) {
		t.Helper()
		writeFile(t, filepath.Join(repo, name), content)
		runGit(t, repo, "add", name)
		env := []string{
			"GIT_AUTHOR_DATE=" + date,
			"GIT_COMMITTER_DATE=" + date,
		}
		runGitWithEnv(t, repo, env, "commit", "-q", "-m", message)
	}

	commitFile("a.txt", "a\n", "2020-01-01T00:00:00+0000", "A")
	runGit(t, repo, "branch", "-M", "main")
	commitFile("b.txt", "b\n", "2020-01-10T00:00:00+0000", "B")
	runGit(t, repo, "checkout", "-q", "-b", "side")
	commitFile("side.txt", "side\n", "2020-01-04T00:00:00+0000", "S")
	runGit(t, repo, "checkout", "-q", "main")
	commitFile("c.txt", "c\n", "2020-01-03T00:00:00+0000", "C")
	runGitWithEnv(t, repo, []string{
		"GIT_AUTHOR_DATE=2020-01-05T00:00:00+0000",
		"GIT_COMMITTER_DATE=2020-01-05T00:00:00+0000",
	}, "merge", "--no-ff", "-q", "-m", "M", "side")

	info, err := Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	store := NewObjectStore(info.CommonDir)

	revParse := func(spec string) ObjectID {
		t.Helper()
		hexID := strings.TrimSpace(string(runGit(t, repo, "rev-parse", spec)))
		oid, err := parseObjectID(hexID)
		if err != nil {
			t.Fatalf("parseObjectID(%q) error = %v", hexID, err)
		}
		return oid
	}

	checkHistory := func(ref string) {
		t.Helper()
		tip := revParse(ref)
		wantFields := strings.Fields(string(runGit(t, repo, "rev-list", "--date-order", ref)))
		var got []string
		for skip := 0; ; skip += 2 {
			page, err := ReadCommitHistory(store, tip, skip, 2)
			if err != nil {
				t.Fatalf("ReadCommitHistory(%s, %d) error = %v", ref, skip, err)
			}
			for _, entry := range page.Entries {
				got = append(got, graphTestHex(entry.OID))
			}
			if !page.HasMore {
				break
			}
		}
		if strings.Join(got, ",") != strings.Join(wantFields, ",") {
			t.Fatalf("history(%s) = %v, git reports %v", ref, got, wantFields)
		}
	}
	checkHistory("main")
	checkHistory("side")

	checkAheadBehind := func(leftSpec, rightSpec string) {
		t.Helper()
		left := revParse(leftSpec)
		right := revParse(rightSpec)
		ahead, behind, err := CountAheadBehind(store, left, right)
		if err != nil {
			t.Fatalf("CountAheadBehind(%s, %s) error = %v", leftSpec, rightSpec, err)
		}
		out := strings.Fields(string(runGit(t, repo, "rev-list", "--left-right", "--count", leftSpec+"..."+rightSpec)))
		if len(out) != 2 {
			t.Fatalf("git rev-list count output = %q", out)
		}
		if fmt.Sprintf("%d", ahead) != out[0] || fmt.Sprintf("%d", behind) != out[1] {
			t.Fatalf("CountAheadBehind(%s, %s) = %d/%d, git reports %s/%s", leftSpec, rightSpec, ahead, behind, out[0], out[1])
		}
	}
	checkAheadBehind("main", "side")
	checkAheadBehind("main^1", "side")
	checkAheadBehind("side", "main^1")

	checkMergeBases := func(leftSpec, rightSpec string) {
		t.Helper()
		left := revParse(leftSpec)
		right := revParse(rightSpec)
		got, err := MergeBases(store, left, right)
		if err != nil {
			t.Fatalf("MergeBases(%s, %s) error = %v", leftSpec, rightSpec, err)
		}
		gotSet := make(map[string]bool, len(got))
		for _, oid := range got {
			gotSet[graphTestHex(oid)] = true
		}
		out, err := runGitWithEnvMayFail(t, repo, nil, "merge-base", "--all", leftSpec, rightSpec)
		if err != nil {
			t.Fatalf("git merge-base --all %s %s: %v\n%s", leftSpec, rightSpec, err, out)
		}
		wantSet := make(map[string]bool)
		for _, field := range strings.Fields(string(out)) {
			wantSet[field] = true
		}
		if len(gotSet) != len(wantSet) {
			t.Fatalf("MergeBases(%s, %s) = %v, git reports %v", leftSpec, rightSpec, got, wantSet)
		}
		for oid := range wantSet {
			if !gotSet[oid] {
				t.Fatalf("MergeBases(%s, %s) = %v, missing %s", leftSpec, rightSpec, got, oid)
			}
		}
	}
	checkMergeBases("main^1", "side")
	checkMergeBases("main", "side")
	checkMergeBases("main^1", "main^1")

	t.Run("packed objects", func(t *testing.T) {
		runGit(t, repo, "repack", "-adfq", "--window=10", "--depth=50")
		runGit(t, repo, "prune-packed", "-q")
		packedStore := NewObjectStore(info.CommonDir)
		tip := revParse("main")
		page, err := ReadCommitHistory(packedStore, tip, 0, 20)
		if err != nil {
			t.Fatalf("ReadCommitHistory() on packed repo error = %v", err)
		}
		want := strings.Fields(string(runGit(t, repo, "rev-list", "--date-order", "main")))
		if len(page.Entries) != len(want) {
			t.Fatalf("packed history len = %d, want %d", len(page.Entries), len(want))
		}
		for i, entry := range page.Entries {
			if graphTestHex(entry.OID) != want[i] {
				t.Fatalf("packed history[%d] = %s, want %s", i, graphTestHex(entry.OID), want[i])
			}
		}
		ahead, behind, err := CountAheadBehind(packedStore, revParse("main^1"), revParse("side"))
		if err != nil {
			t.Fatalf("CountAheadBehind() on packed repo error = %v", err)
		}
		if ahead != 1 || behind != 1 {
			t.Fatalf("packed ahead/behind = %d/%d, want 1/1", ahead, behind)
		}
	})
}

// Compares ReadCommit metadata with git log and raw object contents.
func TestReadCommitDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "config@example.com")
	runGit(t, repo, "config", "user.name", "Config User")
	writeFile(t, filepath.Join(repo, "file.txt"), "content\n")
	runGit(t, repo, "add", "file.txt")
	runGit(t, repo, "commit", "-q", "-m", "differential subject", "-m", "body line")

	info, err := Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	oidHex := strings.TrimSpace(string(runGit(t, repo, "rev-parse", "HEAD")))
	oid, err := parseObjectID(oidHex)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadCommit(NewObjectStore(info.CommonDir), oid)
	if err != nil {
		t.Fatalf("ReadCommit() error = %v", err)
	}

	meta := strings.TrimSuffix(string(runGit(t, repo, "log", "-1", "--format=%an%x00%ae%x00%at%x00%cn%x00%ce%x00%ct%x00%s", "HEAD")), "\n")
	fields := strings.Split(meta, "\x00")
	if len(fields) != 7 {
		t.Fatalf("git metadata fields = %d (%q)", len(fields), fields)
	}
	if got.Author.Name != fields[0] || got.Author.Email != fields[1] || fmt.Sprintf("%d", got.Author.When.Unix()) != fields[2] {
		t.Fatalf("Author = %+v, git reports %q %q %q", got.Author, fields[0], fields[1], fields[2])
	}
	if got.Committer.Name != fields[3] || got.Committer.Email != fields[4] || fmt.Sprintf("%d", got.Committer.When.Unix()) != fields[5] {
		t.Fatalf("Committer = %+v, git reports %q %q %q", got.Committer, fields[3], fields[4], fields[5])
	}
	if got.Subject != fields[6] || got.Subject != "differential subject" {
		t.Fatalf("Subject = %q, want %q", got.Subject, fields[6])
	}
	raw := string(runGit(t, repo, "cat-file", "commit", oidHex))
	parts := strings.SplitN(raw, "\n\n", 2)
	if len(parts) != 2 || got.Message != parts[1] {
		t.Fatalf("Message = %q, want %q", got.Message, parts[1])
	}
}
