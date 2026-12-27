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

func NewID(path string) string {
	pathSHA := sha256.Sum256([]byte(path))
	pathHEX := hex.EncodeToString(pathSHA[:])

	return pathHEX[:8]
}

func (r *Registry) Add(root string) (Repo, bool, error) {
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

func (r *Registry) Remove(identifier string) (Repo, bool) {
	for i, repo := range r.Repos {
		if repo.ID == identifier || repo.Path == identifier {
			r.Repos = append(r.Repos[:i], r.Repos[i+1:]...)
			return repo, true
		}
	}

	return Repo{}, false
}

func (r *Registry) FindByName(name string) []Repo {
	var repos []Repo
	for _, repo := range r.Repos {
		if repo.Name == name {
			repos = append(repos, repo)
		}
	}

	return repos
}

func (r *Registry) FindByID(id string) (Repo, bool) {
	for _, repo := range r.Repos {
		if repo.ID == id {
			return repo, true
		}
	}

	return Repo{}, false
}
