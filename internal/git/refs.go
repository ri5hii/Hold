/*
Package git reads HEAD and ref metadata from loose files and packed-refs.

This file distinguishes symbolic and detached HEADs, parses packed-refs, and
resolves loose or packed references, following symbolic ref chains safely.
*/
package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var (
	ErrInvalidGitDir = errors.New("invalid .git component")
	ErrRefNotFound   = errors.New("ref not found")
)

type Head struct {
	Ref      string
	Hash     string
	Detached bool
}

// Reads HEAD from the per-worktree gitdir and reports symbolic or detached state.
func ReadHead(gitDir string) (Head, error) {
	headPath := filepath.Join(gitDir, "HEAD")
	data, err := os.ReadFile(headPath)
	if err != nil {
		return Head{}, fmt.Errorf("read %s: %w", headPath, err)
	}

	// HEAD is a single line: either a symbolic ref or a detached hash.
	line, _, _ := strings.Cut(string(data), "\n")
	line = strings.TrimSuffix(line, "\r")
	if line == "" {
		return Head{}, fmt.Errorf("%w: %s: empty HEAD", ErrInvalidGitDir, headPath)
	}

	refName, ok := strings.CutPrefix(line, "ref: ")
	if !ok {
		return Head{
			Ref:      "",
			Hash:     line,
			Detached: true,
		}, nil
	}
	if refName == "" {
		return Head{}, fmt.Errorf("%w: %s: empty HEAD ref", ErrInvalidGitDir, headPath)
	}

	return Head{
		Ref:      refName,
		Hash:     "",
		Detached: false,
	}, nil
}

// Parses packed-refs into a ref-to-hash map, ignoring comments and peeled tags.
func ReadPackedRefs(commonDir string) (map[string]string, error) {
	packedPath := filepath.Join(commonDir, "packed-refs")
	// A missing packed-refs file simply means there are no packed refs.
	data, err := os.ReadFile(packedPath)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", packedPath, err)
	}

	refs := make(map[string]string)
	// Skip comments, peeled lines, and blank lines.
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "^") {
			continue
		}

		fields := strings.Fields(line)
		// Valid entries are a hash followed by the ref name.
		if len(fields) != 2 {
			return nil, fmt.Errorf("%w: %s: malformed line %d", ErrInvalidGitDir, packedPath, i+1)
		}

		refs[fields[1]] = fields[0]
	}

	return refs, nil
}

const maxSymrefDepth = 8

// Resolves a ref to a hash, following symbolic refs and falling back to packed-refs.
func ResolveRef(commonDir string, ref string) (string, error) {
	return resolveRef(commonDir, ref, 0)
}

// Implements ResolveRef with a depth limit to catch symbolic ref cycles.
func resolveRef(commonDir string, ref string, depth int) (string, error) {
	// Stop runaway symbolic ref chains before reading another file.
	if depth > maxSymrefDepth {
		return "", fmt.Errorf("%w: %s: symbolic ref cycle or depth exceeded", ErrInvalidGitDir, ref)
	}

	// Loose refs take precedence over packed-refs.
	refPath := filepath.Join(commonDir, ref)
	data, err := os.ReadFile(refPath)
	if err == nil {
		line, _, _ := strings.Cut(string(data), "\n")
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			return "", fmt.Errorf("%w: %s: empty ref", ErrInvalidGitDir, refPath)
		}

		// A symbolic loose ref points at another ref name.
		target, ok := strings.CutPrefix(line, "ref: ")
		if ok {
			if target == "" {
				return "", fmt.Errorf("%w: %s: empty symbolic ref target", ErrInvalidGitDir, refPath)
			}
			return resolveRef(commonDir, target, depth+1)
		}

		return line, nil
	}
	// Only a missing loose file falls back to packed-refs.
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read %s: %w", refPath, err)
	}

	packed, err := ReadPackedRefs(commonDir)
	if err != nil {
		return "", err
	}

	// An absent entry in both stores is a normal lookup miss.
	hash, ok := packed[ref]
	if !ok {
		return "", fmt.Errorf("%w: %s: missing from loose refs and packed-refs", ErrRefNotFound, ref)
	}

	return hash, nil
}
