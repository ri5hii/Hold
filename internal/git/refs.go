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

func ReadHead(gitDir string) (Head, error) {
	headPath := filepath.Join(gitDir, "HEAD")
	data, err := os.ReadFile(headPath)
	if err != nil {
		return Head{}, fmt.Errorf("read %s: %w", headPath, err)
	}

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

func ReadPackedRefs(commonDir string) (map[string]string, error) {
	packedPath := filepath.Join(commonDir, "packed-refs")
	data, err := os.ReadFile(packedPath)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", packedPath, err)
	}

	refs := make(map[string]string)
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "^") {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("%w: %s: malformed line %d", ErrInvalidGitDir, packedPath, i+1)
		}

		refs[fields[1]] = fields[0]
	}

	return refs, nil
}

const maxSymrefDepth = 8

func ResolveRef(commonDir string, ref string) (string, error) {
	return resolveRef(commonDir, ref, 0)
}

func resolveRef(commonDir string, ref string, depth int) (string, error) {
	if depth > maxSymrefDepth {
		return "", fmt.Errorf("%w: %s: symbolic ref cycle or depth exceeded", ErrInvalidGitDir, ref)
	}

	refPath := filepath.Join(commonDir, ref)
	data, err := os.ReadFile(refPath)
	if err == nil {
		line, _, _ := strings.Cut(string(data), "\n")
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			return "", fmt.Errorf("%w: %s: empty ref", ErrInvalidGitDir, refPath)
		}

		target, ok := strings.CutPrefix(line, "ref: ")
		if ok {
			if target == "" {
				return "", fmt.Errorf("%w: %s: empty symbolic ref target", ErrInvalidGitDir, refPath)
			}
			return resolveRef(commonDir, target, depth+1)
		}

		return line, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read %s: %w", refPath, err)
	}

	packed, err := ReadPackedRefs(commonDir)
	if err != nil {
		return "", err
	}

	hash, ok := packed[ref]
	if !ok {
		return "", fmt.Errorf("%w: %s: missing from loose refs and packed-refs", ErrRefNotFound, ref)
	}

	return hash, nil
}
