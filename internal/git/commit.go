/*
Package git decodes commit object headers without invoking the git binary.

This file extracts tree, parent, author, committer, and message metadata from
commit payloads for graph traversal and status resolution.
*/
package git

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Signature identifies a commit author or committer and their timestamp.
type Signature struct {
	Name  string
	Email string
	When  time.Time
}

type Commit struct {
	Tree      ObjectID
	Parents   []ObjectID
	Author    Signature
	Committer Signature
	Message   string
	Subject   string
}

// Parses a raw commit object into its metadata and message.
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
		switch string(key) {
		case "parent":
			parent, err := parseObjectID(string(value))
			if err != nil {
				return Commit{}, fmt.Errorf("%w: invalid commit parent: %v", ErrInvalidObject, err)
			}
			commit.Parents = append(commit.Parents, parent)
		case "author":
			signature, err := parseCommitSignature(value)
			if err != nil {
				return Commit{}, fmt.Errorf("%w: invalid commit author: %v", ErrInvalidObject, err)
			}
			commit.Author = signature
		case "committer":
			signature, err := parseCommitSignature(value)
			if err != nil {
				return Commit{}, fmt.Errorf("%w: invalid commit committer: %v", ErrInvalidObject, err)
			}
			commit.Committer = signature
		}
	}

	if !headersEnded {
		return Commit{}, fmt.Errorf("%w: commit missing header terminator", ErrInvalidObject)
	}

	commit.Message = string(rest)
	commit.Subject = commitSubject(commit.Message)
	return commit, nil
}

// Parses "Name <email> <unix-seconds> <timezone>" into a commit signature.
func parseCommitSignature(value []byte) (Signature, error) {
	text := string(value)
	lastSpace := strings.LastIndexByte(text, ' ')
	if lastSpace < 0 {
		return Signature{}, fmt.Errorf("malformed signature %q", text)
	}
	timezone := text[lastSpace+1:]
	rest := text[:lastSpace]
	timeSpace := strings.LastIndexByte(rest, ' ')
	if timeSpace < 0 {
		return Signature{}, fmt.Errorf("malformed signature %q", text)
	}
	stampText := rest[timeSpace+1:]
	identity := rest[:timeSpace]

	seconds, err := strconv.ParseInt(stampText, 10, 64)
	if err != nil {
		return Signature{}, fmt.Errorf("invalid timestamp %q", stampText)
	}
	offset, err := parseTimezoneOffset(timezone)
	if err != nil {
		return Signature{}, err
	}

	closeEmail := strings.LastIndexByte(identity, '>')
	if closeEmail < 0 || closeEmail != len(identity)-1 {
		return Signature{}, fmt.Errorf("malformed identity %q", identity)
	}
	openEmail := strings.LastIndexByte(identity[:closeEmail], '<')
	if openEmail <= 0 || identity[openEmail-1] != ' ' {
		return Signature{}, fmt.Errorf("malformed identity %q", identity)
	}
	name := identity[:openEmail-1]
	email := identity[openEmail+1 : closeEmail]

	return Signature{
		Name:  name,
		Email: email,
		When:  time.Unix(seconds, 0).In(time.FixedZone(timezone, offset)),
	}, nil
}

// Parses a four-digit Git timezone offset such as +0530 or -0700.
func parseTimezoneOffset(timezone string) (int, error) {
	if len(timezone) != 5 || (timezone[0] != '+' && timezone[0] != '-') {
		return 0, fmt.Errorf("invalid timezone %q", timezone)
	}
	hours, err := strconv.Atoi(timezone[1:3])
	if err != nil || hours > 23 {
		return 0, fmt.Errorf("invalid timezone %q", timezone)
	}
	minutes, err := strconv.Atoi(timezone[3:5])
	if err != nil || minutes > 59 {
		return 0, fmt.Errorf("invalid timezone %q", timezone)
	}
	offset := hours*3600 + minutes*60
	if timezone[0] == '-' {
		offset = -offset
	}
	return offset, nil
}

// Extracts Git's subject summary: the first paragraph joined by single spaces.
func commitSubject(message string) string {
	lines := strings.Split(message, "\n")
	var subject string
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			if subject != "" {
				break
			}
			continue
		}
		if subject != "" {
			subject += " "
		}
		subject += line
	}
	return subject
}
