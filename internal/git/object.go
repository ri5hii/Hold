/*
Package git reads Git objects without invoking the git binary.

This file reads loose and packed objects, validating their type/size headers
and returning raw payloads for higher-level commit and tree decoding.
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
	"sync"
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

	packOnce    sync.Once
	packIndexes []*packIndex
	packErr     error
}

// Creates an object store backed by <commonDir>/objects.
func NewObjectStore(commonDir string) *ObjectStore {
	return &ObjectStore{objectsDir: filepath.Join(commonDir, "objects")}
}

// Reads and validates an object by its SHA-1 object ID from loose storage or packs.
func (s *ObjectStore) ReadObject(oid ObjectID) (ObjectType, []byte, error) {
	return s.readObjectDepth(oid, 0)
}

// Reads a loose object or falls back to packed objects with a delta depth limit.
func (s *ObjectStore) readObjectDepth(oid ObjectID, depth int) (ObjectType, []byte, error) {
	if depth > maxDeltaDepth {
		return "", nil, fmt.Errorf("%w: object %s: delta chain exceeds depth %d", ErrInvalidObject, fmt.Sprintf("%x", oid[:]), maxDeltaDepth)
	}

	objectType, payload, err := s.readLooseObject(oid)
	if err == nil {
		return objectType, payload, nil
	}
	if !errors.Is(err, ErrObjectNotFound) {
		return "", nil, err
	}

	looseErr := err
	indexes, packErr := s.loadPacks()
	if packErr != nil {
		return "", nil, packErr
	}
	packPath, offset, ok := findPackOffset(indexes, oid)
	if !ok {
		return "", nil, looseErr
	}
	return readPackObjectAt(s, packPath, offset, depth)
}

// Reads and validates a loose object by its SHA-1 object ID.
func (s *ObjectStore) readLooseObject(oid ObjectID) (ObjectType, []byte, error) {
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

// Lazily loads and caches pack indexes for the object store.
func (s *ObjectStore) loadPacks() ([]*packIndex, error) {
	s.packOnce.Do(func() {
		s.packIndexes, s.packErr = loadPackIndexes(s.objectsDir)
	})
	return s.packIndexes, s.packErr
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
