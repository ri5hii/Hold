/*
Package registry maintains the in-memory list of repositories tracked by Hold.

It assigns stable IDs, deduplicates repo paths, and supports lookup and removal
without performing any file I/O.
*/
package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"time"
)

type Repo struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	AddedAt time.Time `json:"added_at"`
}

type Registry struct {
	Repos []Repo `json:"repos"`
}

// Derives a short stable ID from the canonical repository path.
func NewID(path string) string {
	pathSHA := sha256.Sum256([]byte(path))
	pathHEX := hex.EncodeToString(pathSHA[:])

	return pathHEX[:8]
}

// Adds a repo unless its path is already tracked, returning the stored entry and whether it existed.
func (r *Registry) Add(root string) (Repo, bool, error) {
	// Return the existing entry when the path is already registered.
	for _, repo := range r.Repos {
		if repo.Path == root {
			return repo, true, nil
		}
	}

	id := NewID(root)
	repo := Repo{
		ID:      id,
		Name:    filepath.Base(root),
		Path:    root,
		AddedAt: time.Now().UTC(),
	}

	r.Repos = append(r.Repos, repo)

	return repo, false, nil
}

// Removes the repo matching an exact ID or path while preserving order.
func (r *Registry) Remove(identifier string) (Repo, bool) {
	// Accept either the generated ID or the canonical path.
	for i, repo := range r.Repos {
		if repo.ID == identifier || repo.Path == identifier {
			r.Repos = append(r.Repos[:i], r.Repos[i+1:]...)
			return repo, true
		}
	}

	return Repo{}, false
}

// Returns every repo with the given display name in insertion order.
func (r *Registry) FindByName(name string) []Repo {
	var repos []Repo
	for _, repo := range r.Repos {
		if repo.Name == name {
			repos = append(repos, repo)
		}
	}

	return repos
}

// Looks up a single repo by its exact ID.
func (r *Registry) FindByID(id string) (Repo, bool) {
	for _, repo := range r.Repos {
		if repo.ID == id {
			return repo, true
		}
	}

	return Repo{}, false
}
