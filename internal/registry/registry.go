package registry

import "time"

type Repo struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	AddedAt time.Time `json:"added_at"`
}

type Registry struct {
	Repos []Repo `json:"repos"`
}
