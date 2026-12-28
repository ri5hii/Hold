/*
Package registry tests cover stable ID generation and the in-memory operations
used to add, remove, find, and deduplicate tracked repositories.
*/
package registry

import (
	"testing"
	"time"
)

// Checks ID length, stability for the same path, and uniqueness for different paths.
func TestNewID(t *testing.T) {
	id1 := NewID("/data/projects/alpha")
	id2 := NewID("/data/projects/alpha")
	id3 := NewID("/data/projects/beta")

	if len(id1) != 8 {
		t.Fatalf("len(NewID(...)) = %d, want 8", len(id1))
	}
	if id1 != id2 {
		t.Fatalf("NewID is not stable: %q != %q", id1, id2)
	}
	if id1 == id3 {
		t.Fatalf("NewID collided for different paths: %q", id1)
	}
}

// Verifies adding a new repo populates its fields and duplicate paths return the existing entry.
func TestAdd(t *testing.T) {
	t.Run("new repo", func(t *testing.T) {
		var r Registry
		before := time.Now().UTC()

		repo, alreadyTracked, err := r.Add("/data/projects/alpha")
		if err != nil {
			t.Fatalf("Add() error = %v", err)
		}
		if alreadyTracked {
			t.Fatal("alreadyTracked = true, want false")
		}
		if repo.Name != "alpha" {
			t.Fatalf("Name = %q, want %q", repo.Name, "alpha")
		}
		if repo.Path != "/data/projects/alpha" {
			t.Fatalf("Path = %q, want %q", repo.Path, "/data/projects/alpha")
		}
		if want := NewID("/data/projects/alpha"); repo.ID != want {
			t.Fatalf("ID = %q, want %q", repo.ID, want)
		}
		if repo.AddedAt.Before(before) || repo.AddedAt.After(time.Now().UTC().Add(time.Second)) {
			t.Fatalf("AddedAt out of expected range: %v", repo.AddedAt)
		}
		if len(r.Repos) != 1 {
			t.Fatalf("len(Repos) = %d, want 1", len(r.Repos))
		}
	})

	t.Run("duplicate path", func(t *testing.T) {
		var r Registry
		first, _, err := r.Add("/data/projects/alpha")
		if err != nil {
			t.Fatal(err)
		}

		second, alreadyTracked, err := r.Add("/data/projects/alpha")
		if err != nil {
			t.Fatalf("Add() duplicate error = %v", err)
		}
		if !alreadyTracked {
			t.Fatal("alreadyTracked = false, want true")
		}
		if second != first {
			t.Fatalf("duplicate Add() = %+v, want existing %+v", second, first)
		}
		if len(r.Repos) != 1 {
			t.Fatalf("len(Repos) = %d, want 1", len(r.Repos))
		}
	})
}

// Covers removal by ID, removal by path, and a missing identifier.
func TestRemove(t *testing.T) {
	t.Run("by id", func(t *testing.T) {
		var r Registry
		repo, _, err := r.Add("/data/projects/alpha")
		if err != nil {
			t.Fatal(err)
		}

		removed, found := r.Remove(repo.ID)
		if !found {
			t.Fatal("found = false, want true")
		}
		if removed != repo {
			t.Fatalf("removed = %+v, want %+v", removed, repo)
		}
		if len(r.Repos) != 0 {
			t.Fatalf("len(Repos) = %d, want 0", len(r.Repos))
		}
	})

	t.Run("by path", func(t *testing.T) {
		var r Registry
		repo, _, err := r.Add("/data/projects/alpha")
		if err != nil {
			t.Fatal(err)
		}

		removed, found := r.Remove(repo.Path)
		if !found {
			t.Fatal("found = false, want true")
		}
		if removed.ID != repo.ID {
			t.Fatalf("removed.ID = %q, want %q", removed.ID, repo.ID)
		}
	})

	t.Run("missing", func(t *testing.T) {
		var r Registry
		if _, _, err := r.Add("/data/projects/alpha"); err != nil {
			t.Fatal(err)
		}

		// A failed removal must leave the registry unchanged.
		_, found := r.Remove("nope")
		if found {
			t.Fatal("found = true, want false")
		}
		if len(r.Repos) != 1 {
			t.Fatalf("len(Repos) = %d, want 1", len(r.Repos))
		}
	})
}

// Ensures name lookup returns all matches in insertion order and handles no matches.
func TestFindByName(t *testing.T) {
	var r Registry
	_, _, err := r.Add("/data/one/alpha")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = r.Add("/data/two/alpha")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = r.Add("/data/one/beta")
	if err != nil {
		t.Fatal(err)
	}

	matches := r.FindByName("alpha")
	if len(matches) != 2 {
		t.Fatalf("len(matches) = %d, want 2", len(matches))
	}
	if matches[0].Path != "/data/one/alpha" || matches[1].Path != "/data/two/alpha" {
		t.Fatalf("matches = %+v, want both alpha repos in order", matches)
	}

	// A missing name should return no entries.
	none := r.FindByName("missing")
	if len(none) != 0 {
		t.Fatalf("len(none) = %d, want 0", len(none))
	}
}

// Checks exact ID lookup for both a present and missing repo.
func TestFindByID(t *testing.T) {
	var r Registry
	repo, _, err := r.Add("/data/projects/alpha")
	if err != nil {
		t.Fatal(err)
	}

	got, found := r.FindByID(repo.ID)
	if !found {
		t.Fatal("found = false, want true")
	}
	if got != repo {
		t.Fatalf("FindByID() = %+v, want %+v", got, repo)
	}

	_, found = r.FindByID("missing")
	if found {
		t.Fatal("found = true, want false")
	}
}
