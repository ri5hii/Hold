package config_test

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ri5hii/hold/internal/config"
	"github.com/ri5hii/hold/internal/registry"
)

func TestConfigPath(t *testing.T) {
	t.Run("HOLD_CONFIG wins", func(t *testing.T) {
		t.Setenv("HOLD_CONFIG", "/custom/hold.json")
		t.Setenv("XDG_CONFIG_HOME", "/xdg")

		got, err := config.ConfigPath()
		if err != nil {
			t.Fatalf("ConfigPath() error = %v", err)
		}
		if got != "/custom/hold.json" {
			t.Fatalf("ConfigPath() = %q, want %q", got, "/custom/hold.json")
		}
	})

	t.Run("falls back to UserConfigDir", func(t *testing.T) {
		t.Setenv("HOLD_CONFIG", "")
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())

		base, err := os.UserConfigDir()
		if err != nil {
			t.Fatalf("UserConfigDir() error = %v", err)
		}
		want := filepath.Join(base, "hold", "config.json")

		got, err := config.ConfigPath()
		if err != nil {
			t.Fatalf("ConfigPath() error = %v", err)
		}
		if got != want {
			t.Fatalf("ConfigPath() = %q, want %q", got, want)
		}
	})
}

func TestLoadMissingFileReturnsDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("HOLD_CONFIG", path)

	got, err := config.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if got.Address != config.Default().Address {
		t.Fatalf("Address = %q, want default %q", got.Address, config.Default().Address)
	}
	if len(got.Registry.Repos) != 0 {
		t.Fatalf("Registry.Repos = %v, want empty", got.Registry.Repos)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("LoadConfig() must not create the file, Stat error = %v", err)
	}
}

func TestLoadFillsDefaultAddress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("HOLD_CONFIG", path)

	if err := os.WriteFile(path, []byte(`{"registry":{"repos":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := config.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if got.Address != config.Default().Address {
		t.Fatalf("Address = %q, want default %q", got.Address, config.Default().Address)
	}
}

func TestLoadInvalidJSONKeepsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("HOLD_CONFIG", path)

	content := []byte(`{"address": `)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := config.LoadConfig()
	if err == nil {
		t.Fatal("LoadConfig() error = nil, want parse error")
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error %q does not mention config path %q", err, path)
	}

	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("LoadConfig() modified the file: got %q, want %q", got, content)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "hold", "config.json")
	t.Setenv("HOLD_CONFIG", path)

	want := &config.Config{
		Address: "127.0.0.1:9999",
		Registry: registry.Registry{Repos: []registry.Repo{{
			ID:      "abcd1234",
			Name:    "Hold",
			Path:    "/data/Projects/Odin/Hold",
			AddedAt: time.Date(2026, 12, 14, 9, 30, 0, 0, time.UTC),
		}}},
	}

	if err := config.SaveConfig(want); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	got, err := config.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip mismatch:\ngot  %#v\nwant %#v", got, want)
	}
}

func TestSaveOverwritesExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("HOLD_CONFIG", path)

	first := &config.Config{Address: "127.0.0.1:1111"}
	second := &config.Config{Address: "127.0.0.1:2222"}

	if err := config.SaveConfig(first); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveConfig(second); err != nil {
		t.Fatal(err)
	}

	got, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got.Address != second.Address {
		t.Fatalf("Address = %q, want %q", got.Address, second.Address)
	}
}

func TestSavePermissionsAndNoTempFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not meaningful on Windows")
	}

	// Nested so SaveConfig creates the directory itself; MkdirAll cannot
	// change the mode of an existing one.
	dir := filepath.Join(t.TempDir(), "hold")
	path := filepath.Join(dir, "config.json")
	t.Setenv("HOLD_CONFIG", path)

	if err := config.SaveConfig(config.Default()); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("file mode = %o, want 600", perm)
	}

	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := dirInfo.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("dir mode = %o, want no group/other permissions", perm)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.json" {
		t.Fatalf("leftover files in config dir: %v", entries)
	}
}
