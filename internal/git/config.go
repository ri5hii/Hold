/*
Package git parses the repository config file into a raw key/value store.

This file provides case-insensitive section/key lookup while preserving
subsection case, and exposes a small typed accessor for branch upstream data.
*/
package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type configKey struct {
	section    string
	subsection string
	key        string
}

type GitConfig struct {
	values map[configKey][]string
}

// Parses <commonDir>/config into a GitConfig, treating a missing file as empty.
func ReadConfig(commonDir string) (GitConfig, error) {
	configPath := filepath.Join(commonDir, "config")
	// A missing config file is valid and means all settings are defaults.
	data, err := os.ReadFile(configPath)
	if errors.Is(err, os.ErrNotExist) {
		return GitConfig{}, nil
	}
	if err != nil {
		return GitConfig{}, fmt.Errorf("read %s: %w", configPath, err)
	}

	cfg := GitConfig{values: make(map[configKey][]string)}
	// Track the current section while scanning lines.
	var (
		section    string
		subsection string
		hasSection bool
	)

	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		// Blank lines and full-line comments carry no settings.
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}

		// A section header changes the context for following entries.
		if strings.HasPrefix(trimmed, "[") {
			sec, subSec, err := parseConfigSection(trimmed)
			if err != nil {
				return GitConfig{}, fmt.Errorf("%w: %s: line %d: %s", ErrInvalidGitDir, configPath, i+1, err.Error())
			}
			section = sec
			subsection = subSec
			hasSection = true
			continue
		}

		// Entries outside any section are malformed.
		if !hasSection {
			return GitConfig{}, fmt.Errorf("%w: %s: line %d: entry outside section", ErrInvalidGitDir, configPath, i+1)
		}

		key, value, err := parseConfigEntry(trimmed)
		if err != nil {
			return GitConfig{}, fmt.Errorf("%w: %s: line %d: %s", ErrInvalidGitDir, configPath, i+1, err.Error())
		}

		k := configKey{
			section:    section,
			subsection: subsection,
			key:        key,
		}
		// Preserve repeated keys in file order for GetAll.
		cfg.values[k] = append(cfg.values[k], value)
	}

	return cfg, nil
}

// Parses a [section] or [section "subsection"] header into normalized names.
func parseConfigSection(line string) (string, string, error) {
	// The header must be wrapped in brackets.
	if !strings.HasSuffix(line, "]") {
		return "", "", fmt.Errorf("malformed section header")
	}

	body := strings.TrimSpace(line[1 : len(line)-1])
	if body == "" {
		return "", "", fmt.Errorf("empty section header")
	}

	// Git allows a double-quoted subsection after the section name.
	name, rest, hasSubsection := strings.Cut(body, " ")
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return "", "", fmt.Errorf("missing section name")
	}
	if !hasSubsection {
		return name, "", nil
	}

	rest = strings.TrimSpace(rest)
	if len(rest) < 2 || !strings.HasPrefix(rest, "\"") || !strings.HasSuffix(rest, "\"") {
		return "", "", fmt.Errorf("malformed subsection")
	}

	subsection := rest[1 : len(rest)-1]
	return name, subsection, nil
}

// Parses one key/value entry, treating a bare key as boolean true.
func parseConfigEntry(line string) (string, string, error) {
	keyPart, valuePart, hasValue := strings.Cut(line, "=")
	key := strings.ToLower(strings.TrimSpace(keyPart))
	if key == "" {
		return "", "", fmt.Errorf("missing key")
	}
	if strings.ContainsAny(key, " \t\n\r") {
		return "", "", fmt.Errorf("invalid key %q", key)
	}

	// A bare key is shorthand for true.
	if !hasValue {
		return key, "true", nil
	}

	// Trim leading value whitespace before parsing quotes and comments.
	value, err := parseConfigValue(strings.TrimLeft(valuePart, " \t"))
	if err != nil {
		return "", "", err
	}

	return key, value, nil
}

// Unquotes and unescapes a config value, stripping trailing comments outside quotes.
func parseConfigValue(raw string) (string, error) {
	var b strings.Builder
	inQuote := false
	escaped := false

	// Walk byte-by-byte so quotes and escapes are handled consistently.
	for i := 0; i < len(raw); i++ {
		ch := raw[i]

		if escaped {
			switch ch {
			case '"', '\\':
				b.WriteByte(ch)
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			default:
				return "", fmt.Errorf("invalid escape %q", ch)
			}
			escaped = false
			continue
		}

		if ch == '\\' {
			escaped = true
			continue
		}

		if ch == '"' {
			inQuote = !inQuote
			continue
		}

		// Outside quotes, a comment starts after whitespace.
		if !inQuote && (ch == '#' || ch == ';') {
			if i == 0 || raw[i-1] == ' ' || raw[i-1] == '\t' {
				break
			}
		}

		b.WriteByte(ch)
	}

	if escaped {
		return "", fmt.Errorf("unterminated escape")
	}
	if inQuote {
		return "", fmt.Errorf("unterminated quote")
	}

	// Unquoted values ignore trailing whitespace.
	value := b.String()
	if !strings.HasPrefix(strings.TrimLeft(raw, " \t"), "\"") {
		value = strings.TrimRight(value, " \t")
	}
	return value, nil
}

// Returns all values for a section/subsection/key in file order.
func (c GitConfig) GetAll(section, subsection, key string) []string {
	// Normalize only section and key; git subsection names are case-sensitive.
	k := configKey{
		section:    strings.ToLower(section),
		subsection: subsection,
		key:        strings.ToLower(key),
	}

	// Return a copy so callers cannot mutate stored config values.
	values := c.values[k]
	out := make([]string, len(values))
	copy(out, values)
	return out
}

// Returns the last value for a key and whether it exists.
func (c GitConfig) Get(section, subsection, key string) (string, bool) {
	values := c.GetAll(section, subsection, key)
	if len(values) == 0 {
		return "", false
	}

	return values[len(values)-1], true
}

// Looks up branch.<name>.remote and .merge and reports whether both are set.
func (c GitConfig) Upstream(branch string) (string, string, bool) {
	remote, ok := c.Get("branch", branch, "remote")
	if !ok || remote == "" {
		return "", "", false
	}

	// Both fields are required for a complete upstream.
	merge, ok := c.Get("branch", branch, "merge")
	if !ok || merge == "" {
		return "", "", false
	}

	return remote, merge, true
}
