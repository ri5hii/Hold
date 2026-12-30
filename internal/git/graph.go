/*
Package git traverses commit graphs without invoking the git binary.

This file loads commit objects through the object store, orders history pages,
computes ancestor differences for ahead/behind counts, and finds merge bases.
*/
package git

import (
	"bytes"
	"container/heap"
	"fmt"
	"sort"
)

// CommitEntry pairs a commit object ID with its decoded contents.
type CommitEntry struct {
	OID ObjectID
	Commit
}

// CommitPage is one slice of ordered commit history and whether more follows.
type CommitPage struct {
	Entries []CommitEntry
	HasMore bool
}

type commitGraph struct {
	store   *ObjectStore
	commits map[ObjectID]Commit
}

type commitHeap []CommitEntry

func (h commitHeap) Len() int { return len(h) }
func (h commitHeap) Less(i, j int) bool {
	left := h[i].Committer.When.Unix()
	right := h[j].Committer.When.Unix()
	if left != right {
		return left > right
	}
	return bytes.Compare(h[i].OID[:], h[j].OID[:]) < 0
}
func (h commitHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *commitHeap) Push(x any)   { *h = append(*h, x.(CommitEntry)) }
func (h *commitHeap) Pop() any {
	old := *h
	last := len(old) - 1
	item := old[last]
	*h = old[:last]
	return item
}

// Reads and validates one commit object from store.
func ReadCommit(store *ObjectStore, oid ObjectID) (Commit, error) {
	return newCommitGraph(store).load(oid)
}

// Creates a commit loader with a per-graph object cache.
func newCommitGraph(store *ObjectStore) *commitGraph {
	return &commitGraph{store: store, commits: make(map[ObjectID]Commit)}
}

// Loads a commit into the graph cache, rejecting non-commit objects.
func (g *commitGraph) load(oid ObjectID) (Commit, error) {
	if commit, ok := g.commits[oid]; ok {
		return commit, nil
	}
	objectType, data, err := g.store.ReadObject(oid)
	if err != nil {
		return Commit{}, err
	}
	if objectType != ObjectTypeCommit {
		return Commit{}, fmt.Errorf("%w: object %x is %s, want commit", ErrInvalidObject, oid[:], objectType)
	}
	commit, err := parseCommit(data)
	if err != nil {
		return Commit{}, fmt.Errorf("commit %x: %w", oid[:], err)
	}
	g.commits[oid] = commit
	return commit, nil
}

// Loads every commit reachable from tips.
func (g *commitGraph) reachable(tips []ObjectID) (map[ObjectID]Commit, error) {
	seen := make(map[ObjectID]Commit)
	stack := append([]ObjectID(nil), tips...)
	for len(stack) > 0 {
		last := len(stack) - 1
		oid := stack[last]
		stack = stack[:last]
		if _, ok := seen[oid]; ok {
			continue
		}
		commit, err := g.load(oid)
		if err != nil {
			return nil, err
		}
		seen[oid] = commit
		for _, parent := range commit.Parents {
			if _, ok := seen[parent]; !ok {
				stack = append(stack, parent)
			}
		}
	}
	return seen, nil
}

// Returns commit history from tip in date order, with pagination and a more flag.
func ReadCommitHistory(store *ObjectStore, tip ObjectID, skip, limit int) (CommitPage, error) {
	if skip < 0 || limit < 0 {
		return CommitPage{}, fmt.Errorf("invalid pagination skip=%d limit=%d", skip, limit)
	}
	if limit == 0 {
		return CommitPage{}, nil
	}
	graph := newCommitGraph(store)
	commits, err := graph.reachable([]ObjectID{tip})
	if err != nil {
		return CommitPage{}, err
	}

	childCount := make(map[ObjectID]int, len(commits))
	for oid := range commits {
		childCount[oid] = 0
	}
	for _, commit := range commits {
		seenParent := make(map[ObjectID]bool)
		for _, parent := range commit.Parents {
			if seenParent[parent] {
				continue
			}
			seenParent[parent] = true
			if _, ok := commits[parent]; ok {
				childCount[parent]++
			}
		}
	}

	ready := &commitHeap{}
	heap.Init(ready)
	for oid, commit := range commits {
		if childCount[oid] == 0 {
			heap.Push(ready, CommitEntry{OID: oid, Commit: commit})
		}
	}

	ordered := make([]CommitEntry, 0, len(commits))
	for ready.Len() > 0 {
		entry := heap.Pop(ready).(CommitEntry)
		ordered = append(ordered, entry)
		seenParent := make(map[ObjectID]bool)
		for _, parent := range entry.Parents {
			if seenParent[parent] {
				continue
			}
			seenParent[parent] = true
			if _, ok := commits[parent]; !ok {
				continue
			}
			childCount[parent]--
			if childCount[parent] == 0 {
				heap.Push(ready, CommitEntry{OID: parent, Commit: commits[parent]})
			}
		}
	}
	if len(ordered) != len(commits) {
		return CommitPage{}, fmt.Errorf("%w: commit graph contains a cycle", ErrInvalidObject)
	}

	if skip >= len(ordered) {
		return CommitPage{}, nil
	}
	end := skip + limit
	hasMore := end < len(ordered)
	if end > len(ordered) {
		end = len(ordered)
	}
	entries := make([]CommitEntry, end-skip)
	copy(entries, ordered[skip:end])
	return CommitPage{Entries: entries, HasMore: hasMore}, nil
}

// Counts commits reachable from local but not upstream and vice versa.
func CountAheadBehind(store *ObjectStore, local, upstream ObjectID) (ahead, behind int, err error) {
	graph := newCommitGraph(store)
	left, err := graph.reachable([]ObjectID{local})
	if err != nil {
		return 0, 0, err
	}
	right, err := graph.reachable([]ObjectID{upstream})
	if err != nil {
		return 0, 0, err
	}
	for oid := range left {
		if _, ok := right[oid]; !ok {
			ahead++
		}
	}
	for oid := range right {
		if _, ok := left[oid]; !ok {
			behind++
		}
	}
	return ahead, behind, nil
}

// Finds all maximal common ancestors of a and b, sorted by object ID.
func MergeBases(store *ObjectStore, a, b ObjectID) ([]ObjectID, error) {
	graph := newCommitGraph(store)
	left, err := graph.reachable([]ObjectID{a})
	if err != nil {
		return nil, err
	}
	right, err := graph.reachable([]ObjectID{b})
	if err != nil {
		return nil, err
	}

	common := make(map[ObjectID]Commit)
	for oid, commit := range left {
		if _, ok := right[oid]; ok {
			common[oid] = commit
		}
	}
	if len(common) == 0 {
		return nil, nil
	}

	// Every proper ancestor of a common commit is also common and non-maximal.
	nonMaximal := make(map[ObjectID]bool)
	var stack []ObjectID
	for _, commit := range common {
		for _, parent := range commit.Parents {
			if _, ok := common[parent]; ok && !nonMaximal[parent] {
				nonMaximal[parent] = true
				stack = append(stack, parent)
			}
		}
	}
	for len(stack) > 0 {
		last := len(stack) - 1
		oid := stack[last]
		stack = stack[:last]
		for _, parent := range common[oid].Parents {
			if _, ok := common[parent]; ok && !nonMaximal[parent] {
				nonMaximal[parent] = true
				stack = append(stack, parent)
			}
		}
	}

	var bases []ObjectID
	for oid := range common {
		if !nonMaximal[oid] {
			bases = append(bases, oid)
		}
	}
	sort.Slice(bases, func(i, j int) bool {
		return bytes.Compare(bases[i][:], bases[j][:]) < 0
	})
	return bases, nil
}
