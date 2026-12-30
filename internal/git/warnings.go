/*
Package git reports repository features outside the supported v0 scope.

This file detects shallow clones, SHA-256 object formats, split indexes, sparse
checkouts, and replace refs so callers can surface warnings instead of silently
misreading repository state.
*/
package git

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type WarningKind string

const (
	WarningShallow        WarningKind = "shallow"
	WarningSHA256         WarningKind = "sha256"
	WarningSplitIndex     WarningKind = "split_index"
	WarningSparseCheckout WarningKind = "sparse_checkout"
	WarningReplaceRefs    WarningKind = "replace_refs"
)

type Warning struct {
	Kind    WarningKind
	Message string
}

// Detects unsupported repository features without parsing affected objects.
func ReadWarnings(info Info) ([]Warning, error) {
	cfg, err := ReadConfigFor(info)
	if err != nil {
		return nil, err
	}

	var warnings []Warning
	add := func(kind WarningKind, message string) {
		warnings = append(warnings, Warning{Kind: kind, Message: message})
	}

	shallowPath := filepath.Join(info.CommonDir, "shallow")
	if ok, err := pathExists(shallowPath); err != nil {
		return nil, err
	} else if ok {
		add(WarningShallow, "shallow repository: commit history may be incomplete")
	}

	sha256 := false
	if format, ok := cfg.Get("extensions", "", "objectFormat"); ok && format != "" && !strings.EqualFold(format, "sha1") {
		sha256 = true
		add(WarningSHA256, fmt.Sprintf("object format %q is not supported; only SHA-1 is parsed", format))
	}

	// Split-index files are still SHA-1 indexes but expose a mandatory link extension.
	if !sha256 {
		hasLink, err := indexHasExtension(info.GitDir, "link")
		if err != nil {
			return nil, err
		}
		if hasLink {
			add(WarningSplitIndex, "split index (link extension) is not supported")
		}
	}

	sparse := false
	if value, ok := cfg.Get("core", "", "sparseCheckout"); ok {
		// An explicit false disables sparse checkout even if an old pattern file remains.
		sparse = configBool(value)
	} else if value, ok := cfg.Get("core", "", "sparseCheckoutCone"); ok {
		sparse = configBool(value)
	} else if ok, err := pathExists(filepath.Join(info.GitDir, "info", "sparse-checkout")); err != nil {
		return nil, err
	} else {
		sparse = ok
	}
	if sparse {
		add(WarningSparseCheckout, "sparse checkout is not supported; hidden files are not tracked")
	}

	hasReplace, err := hasReplaceRefs(info.CommonDir)
	if err != nil {
		return nil, err
	}
	if hasReplace {
		add(WarningReplaceRefs, "replace refs are not resolved")
	}

	sort.Slice(warnings, func(i, j int) bool {
		return warnings[i].Kind < warnings[j].Kind
	})
	return warnings, nil
}

// Reports whether a config value is a Git-style true boolean.
func configBool(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "yes", "on", "1":
		return true
	default:
		return false
	}
}

// Scans index extension headers for signature without rejecting mandatory extensions.
func indexHasExtension(gitDir, signature string) (bool, error) {
	indexPath := filepath.Join(gitDir, "index")
	data, err := os.ReadFile(indexPath)
	if errors.Is(err, os.ErrNotExist) || gitDir == "" {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", indexPath, err)
	}

	version, entryCount, err := parseHeader(data)
	if err != nil {
		return false, fmt.Errorf("%s: %w", indexPath, err)
	}
	if len(data) < indexHeaderSize+indexChecksumSize {
		return false, fmt.Errorf("%s: %w: truncated checksum", indexPath, ErrInvalidIndex)
	}
	offset, err := skipEntriesForExtensions(data, version, entryCount)
	if err != nil {
		return false, fmt.Errorf("%s: %w", indexPath, err)
	}

	// Split-index sentinel entries have empty paths, so warning scans skip entries leniently.
	limit := len(data) - indexChecksumSize
	for offset+8 <= limit {
		extSig := string(data[offset : offset+4])
		if extSig == signature {
			return true, nil
		}
		first := extSig[0]
		if !((first >= 'A' && first <= 'Z') || (first >= 'a' && first <= 'z')) {
			break
		}
		size := binary.BigEndian.Uint32(data[offset+4 : offset+8])
		if uint64(size) > uint64(limit-offset-8) {
			break
		}
		offset += 8 + int(size)
	}
	return false, nil
}

// Advances past entries to the extension region, tolerating split-index empty paths.
func skipEntriesForExtensions(data []byte, version, entryCount uint32) (int, error) {
	offset := indexHeaderSize
	previousPath := ""
	for i := uint32(0); i < entryCount; i++ {
		if len(data)-offset < indexFixedEntrySize {
			return 0, fmt.Errorf("%w: truncated fixed entry", ErrInvalidIndex)
		}
		flags := binary.BigEndian.Uint16(data[offset+60 : offset+62])
		pos := offset + indexFixedEntrySize
		if flags&entryFlagExtended != 0 {
			if version < 3 || len(data)-pos < 2 {
				return 0, fmt.Errorf("%w: truncated extended entry flags", ErrInvalidIndex)
			}
			pos += 2
		}

		if version == 4 {
			remove, n, err := decodeVarint(data[pos:])
			if err != nil {
				return 0, err
			}
			if remove > uint64(len(previousPath)) {
				return 0, fmt.Errorf("%w: prefix length exceeds previous pathname", ErrInvalidIndex)
			}
			prefixLen := len(previousPath) - int(remove)
			prefix := previousPath[:prefixLen]
			suffixStart := pos + n
			nameLenField := flags & entryFlagNameLenMask
			var suffixLen int
			if nameLenField == entryFlagNameLenMask {
				rel := bytes.IndexByte(data[suffixStart:], 0)
				if rel < 0 {
					return 0, fmt.Errorf("%w: missing NUL terminator for pathname suffix", ErrInvalidIndex)
				}
				suffixLen = rel
			} else {
				fullLen := int(nameLenField)
				if fullLen < prefixLen || len(data)-suffixStart <= fullLen-prefixLen {
					return 0, fmt.Errorf("%w: truncated pathname suffix", ErrInvalidIndex)
				}
				suffixLen = fullLen - prefixLen
			}
			path := prefix + string(data[suffixStart:suffixStart+suffixLen])
			previousPath = path
			offset = suffixStart + suffixLen + 1
			continue
		}

		nameLenField := flags & entryFlagNameLenMask
		var pathLen int
		if nameLenField == entryFlagNameLenMask {
			rel := bytes.IndexByte(data[pos:], 0)
			if rel < 0 {
				return 0, fmt.Errorf("%w: missing NUL terminator for pathname", ErrInvalidIndex)
			}
			pathLen = rel
		} else {
			pathLen = int(nameLenField)
		}
		unpadded := (pos - offset) + pathLen + 1
		padded := (unpadded + 7) &^ 7
		if offset+padded > len(data) {
			return 0, fmt.Errorf("%w: truncated entry padding", ErrInvalidIndex)
		}
		previousPath = string(data[pos : pos+pathLen])
		offset += padded
	}
	return offset, nil
}

// Reports whether loose or packed replace refs exist.
func hasReplaceRefs(commonDir string) (bool, error) {
	refsDir := filepath.Join(commonDir, "refs", "replace")
	found := false
	err := filepath.WalkDir(refsDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if path == refsDir && errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if !entry.IsDir() {
			found = true
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("read replace refs: %w", err)
	}
	if found {
		return true, nil
	}

	packed, err := ReadPackedRefs(commonDir)
	if err != nil {
		return false, err
	}
	for name := range packed {
		if strings.HasPrefix(name, "refs/replace/") {
			return true, nil
		}
	}
	return false, nil
}
