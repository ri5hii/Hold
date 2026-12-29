/*
Package git decodes commit object headers without invoking the git binary.

This file extracts the tree and parent object IDs from commit payloads so the
status layer can resolve HEAD's tree.
*/
package git

import (
	"bytes"
	"fmt"
)

type Commit struct {
	Tree    ObjectID
	Parents []ObjectID
}

// Parses a raw commit object into its tree and parent object IDs.
func parseCommit(data []byte) (Commit, error) {
	// The first header line must identify the root tree.
	line, rest, found := bytes.Cut(data, []byte{'\n'})
	if !found {
		return Commit{}, fmt.Errorf("%w: truncated commit header", ErrInvalidObject)
	}
	if !bytes.HasPrefix(line, []byte("tree ")) {
		return Commit{}, fmt.Errorf("%w: commit missing tree header", ErrInvalidObject)
	}
	tree, err := parseObjectID(string(line[len("tree "):]))
	if err != nil {
		return Commit{}, fmt.Errorf("%w: invalid commit tree: %v", ErrInvalidObject, err)
	}

	commit := Commit{Tree: tree}
	headersEnded := false
	for len(rest) > 0 {
		line, next, found := bytes.Cut(rest, []byte{'\n'})
		if !found {
			return Commit{}, fmt.Errorf("%w: unterminated commit header", ErrInvalidObject)
		}
		rest = next

		// A blank line separates the headers from the commit message.
		if len(line) == 0 {
			headersEnded = true
			break
		}
		// Continuation lines belong to multi-line headers such as gpgsig.
		if line[0] == ' ' {
			continue
		}

		// Every remaining header must have the form "<key> <value>".
		space := bytes.IndexByte(line, ' ')
		if space <= 0 {
			return Commit{}, fmt.Errorf("%w: malformed commit header %q", ErrInvalidObject, line)
		}
		key := line[:space]
		value := line[space+1:]
		if !bytes.Equal(key, []byte("parent")) {
			continue
		}
		parent, err := parseObjectID(string(value))
		if err != nil {
			return Commit{}, fmt.Errorf("%w: invalid commit parent: %v", ErrInvalidObject, err)
		}
		commit.Parents = append(commit.Parents, parent)
	}

	if !headersEnded {
		return Commit{}, fmt.Errorf("%w: commit missing header terminator", ErrInvalidObject)
	}

	return commit, nil
}
