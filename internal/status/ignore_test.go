/*
Package status tests cover ignore-pattern parsing, layered matching semantics,
and differential checks against git check-ignore.
*/
package status

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Verifies basic basename, anchored, directory-only, wildcard, and negation rules.
func TestIgnoreMatcherBasics(t *testing.T) {
	matcher := NewIgnoreMatcher()
	matcher.AddPatterns("", []byte(strings.Join([]string{
		"# comment",
		"",
		"*.log",
		"!important.log",
		"build/",
		"/root-only.txt",
		"docs/*.tmp",
		"**/deep.txt",
		"file?.txt",
		"[ab].txt",
		`literal\[x\].txt`,
		`space\ file.txt`,
		"plain-space   ",
	}, "\n")))

	tests := []struct {
		path    string
		isDir   bool
		ignored bool
	}{
		{"app.log", false, true},
		{"dir/app.log", false, true},
		{"important.log", false, false},
		{"dir/important.log", false, false},
		{"build", true, true},
		{"build/keep.txt", false, true},
		{"nested/build", true, true},
		{"root-only.txt", false, true},
		{"sub/root-only.txt", false, false},
		{"docs/a.tmp", false, true},
		{"nested/docs/a.tmp", false, false},
		{"deep.txt", false, true},
		{"a/deep.txt", false, true},
		{"a/b/deep.txt", false, true},
		{"file1.txt", false, true},
		{"file10.txt", false, false},
		{"a.txt", false, true},
		{"b.txt", false, true},
		{"c.txt", false, false},
		{"literal[x].txt", false, true},
		{"space file.txt", false, true},
		{"plain-space", false, true},
	}
	for _, tc := range tests {
		if got := matcher.IsIgnored(tc.path, tc.isDir); got != tc.ignored {
			t.Errorf("IsIgnored(%q, %v) = %v, want %v", tc.path, tc.isDir, got, tc.ignored)
		}
	}
}

// Verifies nested layers override parent layers and parent ignores block reinclusion.
func TestIgnoreMatcherLayers(t *testing.T) {
	matcher := NewIgnoreMatcher()
	// Lowest precedence: repository excludes.
	matcher.AddPatterns("", []byte("excluded.txt\n*.excluded\n"))
	matcher.AddPatterns("", []byte(strings.Join([]string{
		"*.log",
		"build/",
		"!excluded.txt",
		"cache/**/data.bin",
		"temp/**",
	}, "\n")))
	matcher.AddPatterns("sub", []byte(strings.Join([]string{
		"*.log",
		"!keep.log",
		"sub-ignore.txt",
		"/reanchored.txt",
	}, "\n")))
	// Negation inside an ignored parent directory must not re-include children.
	matcher.AddPatterns("build", []byte("!keep.txt\n"))

	tests := []struct {
		path    string
		isDir   bool
		ignored bool
	}{
		{"excluded.txt", false, false},
		{"other.excluded", false, true},
		{"sub/excluded.txt", false, false},
		{"a.log", false, true},
		{"sub/a.log", false, true},
		{"sub/keep.log", false, false},
		{"sub/other/keep.log", false, false},
		{"sub/sub-ignore.txt", false, true},
		{"sub/deep/sub-ignore.txt", false, true},
		{"sub/reanchored.txt", false, true},
		{"sub/deep/reanchored.txt", false, false},
		{"build", true, true},
		{"build/keep.txt", false, true},
		{"cache/data.bin", false, true},
		{"cache/a/b/data.bin", false, true},
		{"cache", true, false},
		{"temp", true, false},
		{"temp/file", false, true},
		{"upper/KEEP.LOG", false, false},
	}
	for _, tc := range tests {
		if got := matcher.IsIgnored(tc.path, tc.isDir); got != tc.ignored {
			t.Errorf("IsIgnored(%q, %v) = %v, want %v", tc.path, tc.isDir, got, tc.ignored)
		}
	}
}

// Verifies escaped leading characters, trailing spaces, and malformed patterns.
func TestIgnoreMatcherParsingEdgeCases(t *testing.T) {
	matcher := NewIgnoreMatcher()
	matcher.AddPatterns("", []byte(strings.Join([]string{
		`\#hash.txt`,
		`\!bang.txt`,
		`trailing\ `,
		"unclosed[",
		"!",
		"/",
		"[]",
	}, "\n")))

	tests := []struct {
		path    string
		ignored bool
	}{
		{"#hash.txt", true},
		{"!bang.txt", true},
		{"trailing ", true},
		{"unclosed[", false},
		{"", false},
	}
	for _, tc := range tests {
		if got := matcher.IsIgnored(tc.path, false); got != tc.ignored {
			t.Errorf("IsIgnored(%q) = %v, want %v", tc.path, got, tc.ignored)
		}
	}
}

// Verifies matching of double-star patterns across directory depths.
func TestIgnorePatternTranslations(t *testing.T) {
	tests := []struct {
		pattern string
		path    string
		isDir   bool
		want    bool
	}{
		{"abc/**", "abc", true, false},
		{"abc/**", "abc/file", false, true},
		{"abc/**", "abc/a/file", false, true},
		{"a/**/b", "a/b", false, true},
		{"a/**/b", "a/x/b", false, true},
		{"a/**/b", "a/x/y/b", false, true},
		{"**/foo", "foo", false, true},
		{"**/foo", "a/foo", false, true},
		{"**/foo", "a/b/foo", false, true},
		{"a/**/", "a", true, false},
		{"a/**/", "a/b", true, true},
		{"a/**/", "a/b/c", true, true},
		{"foo[!ab]", "fooc", false, true},
		{"foo[!ab]", "fooa", false, false},
		{"foo[^ab]", "fooc", false, true},
		{"foo[!ab]", "foo/", false, false},
	}
	for _, tc := range tests {
		matcher := NewIgnoreMatcher()
		matcher.AddPatterns("", []byte(tc.pattern+"\n"))
		if got := matcher.IsIgnored(tc.path, tc.isDir); got != tc.want {
			t.Errorf("pattern %q IsIgnored(%q, %v) = %v, want %v", tc.pattern, tc.path, tc.isDir, got, tc.want)
		}
	}
}

// Compares IgnoreMatcher decisions with git check-ignore on a real repository.
func TestIgnoreMatcherDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")

	rootIgnore := strings.Join([]string{
		"# root ignore rules",
		"*.log",
		"!important.log",
		"!excluded.txt",
		"build/",
		"/root-only.txt",
		"docs/*.tmp",
		"**/deep.txt",
		"cache/**/data.bin",
		"temp/**",
		"file?.txt",
		"[ab].txt",
		`literal\[x\].txt`,
		`space\ file.txt`,
		"plain-space   ",
	}, "\n") + "\n"
	writeStatusFile(t, filepath.Join(repo, ".gitignore"), rootIgnore)

	nestedIgnore := strings.Join([]string{
		"*.log",
		"!keep.log",
		"sub-ignore.txt",
		"/reanchored.txt",
	}, "\n") + "\n"
	writeStatusFile(t, filepath.Join(repo, "sub", ".gitignore"), nestedIgnore)
	writeStatusFile(t, filepath.Join(repo, "build", ".gitignore"), "!keep.txt\n")
	writeStatusFile(t, filepath.Join(repo, ".git", "info", "exclude"), "excluded.txt\n*.excluded\n")

	paths := []string{
		"app.log",
		"important.log",
		"excluded.txt",
		"other.excluded",
		"build",
		"build/keep.txt",
		"root-only.txt",
		"sub/root-only.txt",
		"docs/a.tmp",
		"nested/docs/a.tmp",
		"deep.txt",
		"a/b/deep.txt",
		"cache/data.bin",
		"cache/a/b/data.bin",
		"temp",
		"temp/file",
		"file1.txt",
		"file10.txt",
		"a.txt",
		"c.txt",
		"literal[x].txt",
		"space file.txt",
		"plain-space",
		"sub/app.log",
		"sub/keep.log",
		"sub/sub-ignore.txt",
		"sub/deep/sub-ignore.txt",
		"sub/reanchored.txt",
		"sub/deep/reanchored.txt",
	}
	directories := map[string]bool{"build": true, "temp": true}
	for _, path := range paths {
		if directories[path] {
			if err := os.MkdirAll(filepath.Join(repo, filepath.FromSlash(path)), 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		writeStatusFile(t, filepath.Join(repo, filepath.FromSlash(path)), "x\n")
	}

	matcher := loadTestIgnoreMatcher(t, repo)
	for _, path := range paths {
		info, err := os.Stat(filepath.Join(repo, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		isDir := info.IsDir()
		got := matcher.IsIgnored(path, isDir)
		want := gitCheckIgnore(t, repo, path)
		if got != want {
			t.Errorf("IsIgnored(%q, isDir=%v) = %v, git check-ignore says %v", path, isDir, got, want)
		}
	}
}

// Loads all .gitignore files and info/exclude from a repository fixture.
func loadTestIgnoreMatcher(t *testing.T, repo string) *IgnoreMatcher {
	t.Helper()
	matcher := NewIgnoreMatcher()
	exclude, err := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	matcher.AddPatterns("", exclude)

	err = filepath.WalkDir(repo, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() != ".gitignore" {
			return nil
		}
		rel, err := filepath.Rel(repo, filepath.Dir(path))
		if err != nil {
			return err
		}
		base := ""
		if rel != "." {
			base = filepath.ToSlash(rel)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		matcher.AddPatterns(base, data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return matcher
}

// Writes a fixture file, creating parent directories as needed.
func writeStatusFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Skips the test when git is unavailable.
func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
}

// Runs a git command in dir and fails the test on error.
func runGit(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	out, err := runGitMayFail(t, dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return out
}

// Runs a git command with isolated config without failing on non-zero exit.
func runGitMayFail(t *testing.T, dir string, args ...string) ([]byte, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
	)
	return cmd.CombinedOutput()
}

// Returns whether git check-ignore considers path ignored.
func gitCheckIgnore(t *testing.T, repo, path string) bool {
	t.Helper()
	_, err := runGitMayFail(t, repo, "check-ignore", "--no-index", "-q", "--", path)
	if err == nil {
		return true
	}
	if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
		return false
	}
	t.Fatalf("git check-ignore %q: %v", path, err)
	return false
}
