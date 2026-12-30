/*
Package git reads HEAD and ref metadata from loose files and packed-refs.

This file distinguishes symbolic and detached HEADs, parses packed-refs, and
resolves loose or packed references, following symbolic ref chains safely.
*/
package git

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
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

// Ref is a resolved reference and its immediate symbolic target, if any.
type Ref struct {
	Name   string
	OID    ObjectID
	Symref string
}

// HeadState resolves HEAD to a branch, detached commit, or unborn branch.
type HeadState struct {
	Ref      string
	Branch   string
	OID      ObjectID
	Detached bool
	Unborn   bool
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

// Resolves HEAD into symbolic or detached state, including unborn branches.
func ReadHeadState(info Info) (HeadState, error) {
	head, err := ReadHead(info.GitDir)
	if err != nil {
		return HeadState{}, err
	}
	if head.Detached {
		oid, err := parseObjectID(head.Hash)
		if err != nil {
			return HeadState{}, fmt.Errorf("%w: HEAD %q: %v", ErrInvalidObject, head.Hash, err)
		}
		return HeadState{OID: oid, Detached: true}, nil
	}

	state := HeadState{Ref: head.Ref}
	if branch, ok := strings.CutPrefix(head.Ref, "refs/heads/"); ok {
		state.Branch = branch
	}
	resolved, err := ResolveRef(info.CommonDir, head.Ref)
	if errors.Is(err, ErrRefNotFound) {
		state.Unborn = true
		return state, nil
	}
	if err != nil {
		return HeadState{}, err
	}
	oid, err := parseObjectID(resolved)
	if err != nil {
		return HeadState{}, fmt.Errorf("%w: HEAD %s: %v", ErrInvalidObject, head.Ref, err)
	}
	state.OID = oid
	return state, nil
}

// Lists resolved refs whose names start with prefix, sorted by ref name.
func ListRefs(commonDir, prefix string) ([]Ref, error) {
	resolver := newRefResolver(commonDir)
	packed, err := resolver.loadPacked()
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(packed))
	for name := range packed {
		names[name] = true
	}

	refsDir := filepath.Join(commonDir, "refs")
	err = filepath.WalkDir(refsDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if path == refsDir && errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(commonDir, path)
		if err != nil {
			return err
		}
		names[filepath.ToSlash(rel)] = true
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read refs: %w", err)
	}

	sortedNames := make([]string, 0, len(names))
	for name := range names {
		if strings.HasPrefix(name, prefix) {
			sortedNames = append(sortedNames, name)
		}
	}
	sort.Strings(sortedNames)

	refs := make([]Ref, 0, len(sortedNames))
	for _, name := range sortedNames {
		hash, symref, err := resolver.resolve(name, 0)
		if err != nil {
			return nil, err
		}
		oid, err := parseObjectID(hash)
		if err != nil {
			return nil, fmt.Errorf("%w: ref %s: %v", ErrInvalidObject, name, err)
		}
		refs = append(refs, Ref{Name: name, OID: oid, Symref: symref})
	}
	return refs, nil
}

const maxSymrefDepth = 8

type refResolver struct {
	commonDir    string
	packed       map[string]string
	packedLoaded bool
}

// Creates a resolver that caches packed-refs across lookups.
func newRefResolver(commonDir string) *refResolver {
	return &refResolver{commonDir: commonDir}
}

// Loads packed-refs once for repeated resolutions.
func (r *refResolver) loadPacked() (map[string]string, error) {
	if !r.packedLoaded {
		packed, err := ReadPackedRefs(r.commonDir)
		if err != nil {
			return nil, err
		}
		r.packed = packed
		r.packedLoaded = true
	}
	return r.packed, nil
}

// Resolves a ref to a hash, following symbolic refs and falling back to packed-refs.
func ResolveRef(commonDir string, ref string) (string, error) {
	hash, _, err := newRefResolver(commonDir).resolve(ref, 0)
	return hash, err
}

// Resolves a ref and reports the immediate symbolic target when the top entry is symbolic.
func (r *refResolver) resolve(ref string, depth int) (string, string, error) {
	// Stop runaway symbolic ref chains before reading another file.
	if depth > maxSymrefDepth {
		return "", "", fmt.Errorf("%w: %s: symbolic ref cycle or depth exceeded", ErrInvalidGitDir, ref)
	}

	// Loose refs take precedence over packed-refs.
	refPath := filepath.Join(r.commonDir, filepath.FromSlash(ref))
	data, err := os.ReadFile(refPath)
	if err == nil {
		line, _, _ := strings.Cut(string(data), "\n")
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			return "", "", fmt.Errorf("%w: %s: empty ref", ErrInvalidGitDir, refPath)
		}

		// A symbolic loose ref points at another ref name.
		target, ok := strings.CutPrefix(line, "ref: ")
		if ok {
			if target == "" {
				return "", "", fmt.Errorf("%w: %s: empty symbolic ref target", ErrInvalidGitDir, refPath)
			}
			hash, _, err := r.resolve(target, depth+1)
			return hash, target, err
		}

		return line, "", nil
	}
	// Only a missing loose file falls back to packed-refs.
	if !errors.Is(err, os.ErrNotExist) {
		return "", "", fmt.Errorf("read %s: %w", refPath, err)
	}

	packed, err := r.loadPacked()
	if err != nil {
		return "", "", err
	}

	// An absent entry in both stores is a normal lookup miss.
	hash, ok := packed[ref]
	if !ok {
		return "", "", fmt.Errorf("%w: %s: missing from loose refs and packed-refs", ErrRefNotFound, ref)
	}

	return hash, "", nil
}
