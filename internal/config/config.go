/*
Package config owns Hold's user configuration file.

It resolves the config path, loads JSON settings without creating files, and
saves updates atomically with restrictive permissions.
*/
package config

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ri5hii/hold/internal/registry"
)

const defaultAddress = "127.0.0.1:4780"

type Config struct {
	Address  string            `json:"address"`
	Registry registry.Registry `json:"registry"`
}

// Default returns a configuration with the default local server address.
func Default() *Config {
	return &Config{Address: defaultAddress}
}

// ConfigPath resolves the config file from HOLD_CONFIG or the user config directory.
func ConfigPath() (string, error) {
	// HOLD_CONFIG is the explicit override and wins over platform defaults.
	path := os.Getenv("HOLD_CONFIG")
	if path != "" {
		return path, nil
	}

	basePath, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(basePath, "hold", "config.json"), nil
}

// LoadConfig reads the config file and falls back to defaults when it is missing.
func LoadConfig() (*Config, error) {
	var config Config

	path, err := ConfigPath()
	if err != nil {
		return nil, fmt.Errorf("resolve config path: %w", err)
	}

	// A missing file is normal and must not be created during a load.
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}

	err = json.Unmarshal(data, &config)
	if err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	// Older or partial files may omit the address.
	if config.Address == "" {
		config.Address = defaultAddress
	}
	return &config, nil
}

// SaveConfig writes the config atomically by replacing it from a temporary file.
func SaveConfig(cfg *Config) error {
	path, err := ConfigPath()
	if err != nil {
		return fmt.Errorf("resolve config path: %w", err)
	}

	// Ensure the parent directory exists with private permissions.
	dir := filepath.Dir(path)
	err = os.MkdirAll(dir, 0o700)
	if err != nil {
		return fmt.Errorf("create config dir %s: %w", dir, err)
	}

	data, err := json.Marshal(cfg, jsontext.WithIndent("  "))
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	// Create the temp file beside the config so the final rename stays on one filesystem.
	tmp, err := os.CreateTemp(dir, "config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpName := tmp.Name()
	// No-op once the rename below succeeds.
	defer os.Remove(tmpName)

	// Write and flush the temp file before swapping it into place.
	err = tmp.Chmod(0o600)
	if err != nil {
		tmp.Close()
		return fmt.Errorf("chmod temp config: %w", err)
	}
	_, err = tmp.Write(data)
	if err != nil {
		tmp.Close()
		return fmt.Errorf("write temp config: %w", err)
	}

	err = tmp.Sync()
	if err != nil {
		tmp.Close()
		return fmt.Errorf("sync temp config: %w", err)
	}

	err = tmp.Close()
	if err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}

	// Rename only after the new file is complete and durable.
	err = os.Rename(tmpName, path)
	if err != nil {
		return fmt.Errorf("replace config %s: %w", path, err)
	}

	return nil
}
