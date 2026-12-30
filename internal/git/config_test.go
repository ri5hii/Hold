/*
Package git tests cover parsing of .git/config and the typed branch upstream
accessor, including normalization, comments, quoting, duplicates, and errors.
*/
package git

import (
	"errors"
	"path/filepath"
	"testing"
)

// Verifies config parsing, case rules, comments, quoting, duplicate keys, and malformed input.
func TestReadConfig(t *testing.T) {
	t.Run("missing file returns empty config", func(t *testing.T) {
		cfg, err := ReadConfig(t.TempDir())
		if err != nil {
			t.Fatalf("ReadConfig() error = %v", err)
		}

		if got := cfg.GetAll("core", "", "bare"); len(got) != 0 {
			t.Fatalf("GetAll() = %v, want empty", got)
		}
		if _, ok := cfg.Get("core", "", "bare"); ok {
			t.Fatal("Get() ok = true, want false")
		}
	})

	t.Run("parses sections entries and quoted subsection", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "config"), `
[core]
	repositoryformatversion = 0
	bare = false

[remote "origin"]
	url = git@github.com:user/repo.git
	fetch = +refs/heads/*:refs/remotes/origin/*

[branch "main"]
	remote = origin
	merge = refs/heads/main
`)

		cfg, err := ReadConfig(commonDir)
		if err != nil {
			t.Fatalf("ReadConfig() error = %v", err)
		}

		if got, ok := cfg.Get("core", "", "bare"); !ok || got != "false" {
			t.Fatalf("core.bare = %q, %v", got, ok)
		}
		if got, ok := cfg.Get("remote", "origin", "url"); !ok || got != "git@github.com:user/repo.git" {
			t.Fatalf("remote.origin.url = %q, %v", got, ok)
		}
		if got, ok := cfg.Get("branch", "main", "merge"); !ok || got != "refs/heads/main" {
			t.Fatalf("branch.main.merge = %q, %v", got, ok)
		}
	})

	t.Run("normalizes section and key but preserves subsection case", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "config"), "[Branch \"Feature/X\"]\n\tRemote = OriginName\n")

		cfg, err := ReadConfig(commonDir)
		if err != nil {
			t.Fatalf("ReadConfig() error = %v", err)
		}

		if got, ok := cfg.Get("branch", "Feature/X", "remote"); !ok || got != "OriginName" {
			t.Fatalf("Get() = %q, %v, want OriginName", got, ok)
		}
		if _, ok := cfg.Get("branch", "feature/x", "remote"); ok {
			t.Fatal("subsection lookup should be case-sensitive")
		}
	})

	t.Run("comments whitespace crlf bare key and duplicates", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "config"),
			"# comment\r\n"+
				"; comment\r\n"+
				"[core]\r\n"+
				"\tfilemode = true\r\n"+
				"\tbare\r\n"+
				"[remote \"origin\"]\r\n"+
				"\tfetch = +refs/heads/*:refs/remotes/origin/* # first\r\n"+
				"\tfetch = +refs/tags/*:refs/tags/* ; second\r\n")

		cfg, err := ReadConfig(commonDir)
		if err != nil {
			t.Fatalf("ReadConfig() error = %v", err)
		}

		if got, ok := cfg.Get("core", "", "bare"); !ok || got != "true" {
			t.Fatalf("core.bare = %q, %v, want true", got, ok)
		}

		all := cfg.GetAll("remote", "origin", "fetch")
		want := []string{
			"+refs/heads/*:refs/remotes/origin/*",
			"+refs/tags/*:refs/tags/*",
		}
		if len(all) != len(want) {
			t.Fatalf("GetAll() len = %d, want %d (%v)", len(all), len(want), all)
		}
		for i := range want {
			if all[i] != want[i] {
				t.Fatalf("GetAll()[%d] = %q, want %q", i, all[i], want[i])
			}
		}

		got, ok := cfg.Get("remote", "origin", "fetch")
		if !ok || got != want[1] {
			t.Fatalf("Get() = %q, %v, want last value %q", got, ok, want[1])
		}
	})

	t.Run("quoted values", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "config"), "[alias]\n\tname = \"hello world\"\n\tpath = \"C:\\\\tmp\"\n")

		cfg, err := ReadConfig(commonDir)
		if err != nil {
			t.Fatalf("ReadConfig() error = %v", err)
		}

		if got, ok := cfg.Get("alias", "", "name"); !ok || got != "hello world" {
			t.Fatalf("alias.name = %q, %v", got, ok)
		}
		if got, ok := cfg.Get("alias", "", "path"); !ok || got != `C:\tmp` {
			t.Fatalf("alias.path = %q, %v", got, ok)
		}
	})

	t.Run("malformed header", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "config"), "[core\n")

		_, err := ReadConfig(commonDir)
		if !errors.Is(err, ErrInvalidGitDir) {
			t.Fatalf("error = %v, want ErrInvalidGitDir", err)
		}
	})

	t.Run("entry outside section", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "config"), "key = value\n")

		_, err := ReadConfig(commonDir)
		if !errors.Is(err, ErrInvalidGitDir) {
			t.Fatalf("error = %v, want ErrInvalidGitDir", err)
		}
	})

	t.Run("missing read target is not a parse error", func(t *testing.T) {
		_, err := ReadConfig(filepath.Join(t.TempDir(), "missing"))
		if err != nil {
			t.Fatalf("ReadConfig() error = %v, want nil", err)
		}
	})
}

// Checks complete, missing, partial, and slash-containing branch upstream lookups.
func TestGitConfigUpstream(t *testing.T) {
	t.Run("returns upstream when remote and merge exist", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "config"), "[branch \"main\"]\n\tremote = origin\n\tmerge = refs/heads/main\n")

		cfg, err := ReadConfig(commonDir)
		if err != nil {
			t.Fatalf("ReadConfig() error = %v", err)
		}

		remote, merge, ok := cfg.Upstream("main")
		if !ok {
			t.Fatal("Upstream() ok = false, want true")
		}
		if remote != "origin" || merge != "refs/heads/main" {
			t.Fatalf("Upstream() = (%q, %q), want (%q, %q)", remote, merge, "origin", "refs/heads/main")
		}
	})

	t.Run("missing upstream", func(t *testing.T) {
		cfg, err := ReadConfig(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}

		_, _, ok := cfg.Upstream("main")
		if ok {
			t.Fatal("Upstream() ok = true, want false")
		}
	})

	t.Run("partial upstream is not found", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "config"), "[branch \"main\"]\n\tremote = origin\n")

		cfg, err := ReadConfig(commonDir)
		if err != nil {
			t.Fatalf("ReadConfig() error = %v", err)
		}

		_, _, ok := cfg.Upstream("main")
		if ok {
			t.Fatal("Upstream() ok = true, want false")
		}
	})

	t.Run("branch names with slash", func(t *testing.T) {
		commonDir := t.TempDir()
		writeFile(t, filepath.Join(commonDir, "config"), "[branch \"feature/x\"]\n\tremote = origin\n\tmerge = refs/heads/feature/x\n")

		cfg, err := ReadConfig(commonDir)
		if err != nil {
			t.Fatalf("ReadConfig() error = %v", err)
		}

		remote, merge, ok := cfg.Upstream("feature/x")
		if !ok || remote != "origin" || merge != "refs/heads/feature/x" {
			t.Fatalf("Upstream() = (%q, %q, %v)", remote, merge, ok)
		}
	})
}

// Checks fetch refspec mapping and upstream ref resolution.
func TestGitConfigFetchRefspec(t *testing.T) {
	commonDir := t.TempDir()
	writeFile(t, filepath.Join(commonDir, "config"), `
[remote "origin"]
	fetch = +refs/heads/*:refs/remotes/origin/*
[remote "exact"]
	fetch = refs/heads/main:refs/remotes/exact/trunk
	fetch = ^refs/heads/secret
[remote "broken"]
	fetch = refs/heads/*:refs/remotes/broken/main
	fetch = malformed
[branch "main"]
	remote = origin
	merge = refs/heads/main
[branch "feature/x"]
	remote = origin
	merge = refs/heads/feature/x
[branch "exact"]
	remote = exact
	merge = refs/heads/main
[branch "untracked"]
	remote = exact
	merge = refs/heads/other
[branch "local"]
	remote = .
	merge = refs/heads/main
[branch "nomap"]
	remote = broken
	merge = refs/heads/main
`)

	cfg, err := ReadConfig(commonDir)
	if err != nil {
		t.Fatalf("ReadConfig() error = %v", err)
	}

	tests := []struct {
		branch string
		want   string
		wantOK bool
	}{
		{branch: "main", want: "refs/remotes/origin/main", wantOK: true},
		{branch: "feature/x", want: "refs/remotes/origin/feature/x", wantOK: true},
		{branch: "exact", want: "refs/remotes/exact/trunk", wantOK: true},
		{branch: "untracked", wantOK: false},
		{branch: "local", want: "refs/heads/main", wantOK: true},
		{branch: "nomap", wantOK: false},
		{branch: "missing", wantOK: false},
	}
	for _, tc := range tests {
		t.Run(tc.branch, func(t *testing.T) {
			got, ok := cfg.UpstreamRef(tc.branch)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("UpstreamRef(%q) = (%q, %v), want (%q, %v)", tc.branch, got, ok, tc.want, tc.wantOK)
			}
		})
	}

	t.Run("map direct", func(t *testing.T) {
		tests := []struct {
			remote string
			src    string
			want   string
			ok     bool
		}{
			{remote: "origin", src: "refs/heads/a/b", want: "refs/remotes/origin/a/b", ok: true},
			{remote: "origin", src: "refs/tags/v1", ok: false},
			{remote: "exact", src: "refs/heads/main", want: "refs/remotes/exact/trunk", ok: true},
			{remote: "exact", src: "refs/tags/main", ok: false},
			{remote: "broken", src: "refs/heads/main", ok: false},
			{remote: "unknown", src: "refs/heads/main", ok: false},
		}
		for _, tc := range tests {
			got, ok := cfg.MapFetchRefspec(tc.remote, tc.src)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("MapFetchRefspec(%q, %q) = (%q, %v), want (%q, %v)", tc.remote, tc.src, got, ok, tc.want, tc.ok)
			}
		}
	})
}
