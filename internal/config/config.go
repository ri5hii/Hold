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

func Default() *Config {
	return &Config{Address: defaultAddress}
}

func ConfigPath() (string, error) {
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

func LoadConfig() (*Config, error) {
	var config Config

	path, err := ConfigPath()
	if err != nil {
		return nil, fmt.Errorf("resolve config path: %w", err)
	}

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
	if config.Address == "" {
		config.Address = defaultAddress
	}
	return &config, nil
}

func SaveConfig(cfg *Config) error {
	path, err := ConfigPath()
	if err != nil {
		return fmt.Errorf("resolve config path: %w", err)
	}

	dir := filepath.Dir(path)
	err = os.MkdirAll(dir, 0o700)
	if err != nil {
		return fmt.Errorf("create config dir %s: %w", dir, err)
	}

	data, err := json.Marshal(cfg, jsontext.WithIndent("  "))
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	tmp, err := os.CreateTemp(dir, "config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpName := tmp.Name()
	// No-op once the rename below succeeds.
	defer os.Remove(tmpName)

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

	err = os.Rename(tmpName, path)
	if err != nil {
		return fmt.Errorf("replace config %s: %w", path, err)
	}

	return nil
}
