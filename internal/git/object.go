/*
Package git reads Git objects from the loose object store without invoking the
git binary.

This file inflates zlib-compressed loose objects, validates their type/size
headers, and returns raw payloads for higher-level commit and tree decoding.
*/
package git

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

var (
	ErrObjectNotFound = errors.New("object not found")
	ErrInvalidObject  = errors.New("invalid object")
)

type ObjectType string

const (
	ObjectTypeCommit ObjectType = "commit"
	ObjectTypeTree   ObjectType = "tree"
	ObjectTypeBlob   ObjectType = "blob"
	ObjectTypeTag    ObjectType = "tag"
)

type ObjectStore struct {
	objectsDir string
}

// Creates an object store backed by <commonDir>/objects.
func NewObjectStore(commonDir string) *ObjectStore {
	return &ObjectStore{objectsDir: filepath.Join(commonDir, "objects")}
}

// Reads and validates a loose object by its SHA-1 object ID.
func (s *ObjectStore) ReadObject(oid ObjectID) (ObjectType, []byte, error) {
	// Loose objects are stored under a two-character fanout directory.
	hexID := fmt.Sprintf("%x", oid[:])
	objectPath := filepath.Join(s.objectsDir, hexID[:2], hexID[2:])

	file, err := os.Open(objectPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil, fmt.Errorf("%w: %s", ErrObjectNotFound, hexID)
	}
	if err != nil {
		return "", nil, fmt.Errorf("open %s: %w", objectPath, err)
	}
	defer file.Close()

	// Inflate the loose object before parsing its textual header.
	reader, err := zlib.NewReader(file)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %s: %v", ErrInvalidObject, hexID, err)
	}
	data, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if readErr != nil {
		return "", nil, fmt.Errorf("%w: %s: %v", ErrInvalidObject, hexID, readErr)
	}
	if closeErr != nil {
		return "", nil, fmt.Errorf("%w: %s: %v", ErrInvalidObject, hexID, closeErr)
	}

	objectType, payload, err := parseLooseObject(data)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", hexID, err)
	}

	return objectType, payload, nil
}

// Parses an inflated loose object's "<type> <size>\0<payload>" representation.
func parseLooseObject(data []byte) (ObjectType, []byte, error) {
	nul := bytes.IndexByte(data, 0)
	if nul == -1 {
		return "", nil, fmt.Errorf("%w: missing header NUL terminator", ErrInvalidObject)
	}

	header := data[:nul]
	space := bytes.IndexByte(header, ' ')
	if space <= 0 || space == len(header)-1 {
		return "", nil, fmt.Errorf("%w: malformed header %q", ErrInvalidObject, header)
	}

	objectType := ObjectType(header[:space])
	if !validObjectType(objectType) {
		return "", nil, fmt.Errorf("%w: unknown object type %q", ErrInvalidObject, objectType)
	}

	sizeText := string(header[space+1:])
	size, err := strconv.ParseUint(sizeText, 10, 64)
	if err != nil {
		return "", nil, fmt.Errorf("%w: invalid object size %q", ErrInvalidObject, sizeText)
	}

	payload := data[nul+1:]
	if uint64(len(payload)) != size {
		return "", nil, fmt.Errorf("%w: header size %d does not match payload size %d", ErrInvalidObject, size, len(payload))
	}

	return objectType, payload, nil
}

// Reports whether t is one of the object types stored by Git.
func validObjectType(t ObjectType) bool {
	switch t {
	case ObjectTypeCommit, ObjectTypeTree, ObjectTypeBlob, ObjectTypeTag:
		return true
	default:
		return false
	}
}
