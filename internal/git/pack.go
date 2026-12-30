/*
Package git reads Git packfiles without invoking the git binary.

This file validates PACK headers, decodes packed object entries, and resolves
offset and reference delta chains.
*/
package git

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"math"
	"os"
)

const (
	packHeaderSize   = 12
	packTrailerSize  = 20
	packTypeCommit   = 1
	packTypeTree     = 2
	packTypeBlob     = 3
	packTypeTag      = 4
	packTypeOfsDelta = 6
	packTypeRefDelta = 7

	maxDeltaDepth = 64
)

type packEntry struct {
	typ        byte
	size       uint64
	data       []byte
	baseOffset int64
	baseOID    ObjectID
}

// Parses the fixed 12-byte PACK header.
func parsePackHeader(data []byte) (uint32, uint32, error) {
	if len(data) < packHeaderSize {
		return 0, 0, fmt.Errorf("%w: truncated pack header: got %d bytes", ErrInvalidObject, len(data))
	}
	if !bytes.Equal(data[:4], []byte("PACK")) {
		return 0, 0, fmt.Errorf("%w: invalid pack signature %q", ErrInvalidObject, data[:4])
	}
	version := uint32(data[4])<<24 | uint32(data[5])<<16 | uint32(data[6])<<8 | uint32(data[7])
	if version != 2 && version != 3 {
		return 0, 0, fmt.Errorf("%w: unsupported pack version %d", ErrInvalidObject, version)
	}
	count := uint32(data[8])<<24 | uint32(data[9])<<16 | uint32(data[10])<<8 | uint32(data[11])
	return version, count, nil
}

// Parses one variable-width pack entry header from r.
func readPackEntryHeader(r *bufio.Reader) (byte, uint64, error) {
	first, err := r.ReadByte()
	if err != nil {
		return 0, 0, fmt.Errorf("%w: truncated pack entry header", ErrInvalidObject)
	}
	typ := (first >> 4) & 0x7
	size := uint64(first & 0x0f)
	shift := uint(4)
	current := first
	for current&0x80 != 0 {
		next, err := r.ReadByte()
		if err != nil {
			return 0, 0, fmt.Errorf("%w: truncated pack entry size", ErrInvalidObject)
		}
		if shift >= 64 || uint64(next&0x7f) > math.MaxUint64>>shift {
			return 0, 0, fmt.Errorf("%w: pack entry size overflow", ErrInvalidObject)
		}
		size |= uint64(next&0x7f) << shift
		shift += 7
		current = next
	}
	return typ, size, nil
}

// Parses an OFS_DELTA relative base offset from r.
func readPackOfsDeltaOffset(r *bufio.Reader) (uint64, error) {
	b, err := r.ReadByte()
	if err != nil {
		return 0, fmt.Errorf("%w: truncated delta base offset", ErrInvalidObject)
	}
	offset := uint64(b & 0x7f)
	for b&0x80 != 0 {
		b, err = r.ReadByte()
		if err != nil {
			return 0, fmt.Errorf("%w: truncated delta base offset", ErrInvalidObject)
		}
		if offset >= math.MaxUint64>>7 {
			return 0, fmt.Errorf("%w: delta base offset overflow", ErrInvalidObject)
		}
		offset = ((offset + 1) << 7) | uint64(b&0x7f)
	}
	return offset, nil
}

// Reads one packed object entry at offset, returning its raw type and inflated data.
func readPackEntryAt(file *os.File, packSize, offset int64, packPath string) (packEntry, error) {
	if offset < packHeaderSize || offset >= packSize-packTrailerSize {
		return packEntry{}, fmt.Errorf("%w: pack %s: invalid object offset %d", ErrInvalidObject, packPath, offset)
	}

	section := io.NewSectionReader(file, offset, packSize-packTrailerSize-offset)
	reader := bufio.NewReader(section)
	typ, size, err := readPackEntryHeader(reader)
	if err != nil {
		return packEntry{}, fmt.Errorf("pack %s offset %d: %w", packPath, offset, err)
	}

	entry := packEntry{typ: typ, size: size}
	switch typ {
	case packTypeCommit, packTypeTree, packTypeBlob, packTypeTag:
	case packTypeOfsDelta:
		relative, err := readPackOfsDeltaOffset(reader)
		if err != nil {
			return packEntry{}, fmt.Errorf("pack %s offset %d: %w", packPath, offset, err)
		}
		if relative == 0 || relative > uint64(offset) {
			return packEntry{}, fmt.Errorf("%w: pack %s offset %d: invalid delta base offset", ErrInvalidObject, packPath, offset)
		}
		baseOffset := offset - int64(relative)
		if baseOffset < packHeaderSize || baseOffset >= offset {
			return packEntry{}, fmt.Errorf("%w: pack %s offset %d: invalid delta base offset", ErrInvalidObject, packPath, offset)
		}
		entry.baseOffset = baseOffset
	case packTypeRefDelta:
		if _, err := io.ReadFull(reader, entry.baseOID[:]); err != nil {
			return packEntry{}, fmt.Errorf("%w: pack %s offset %d: truncated delta base object ID", ErrInvalidObject, packPath, offset)
		}
	default:
		return packEntry{}, fmt.Errorf("%w: pack %s offset %d: unknown entry type %d", ErrInvalidObject, packPath, offset, typ)
	}

	if size > math.MaxInt64-1 {
		return packEntry{}, fmt.Errorf("%w: pack %s offset %d: declared size too large", ErrInvalidObject, packPath, offset)
	}

	zr, err := zlib.NewReader(reader)
	if err != nil {
		return packEntry{}, fmt.Errorf("%w: pack %s offset %d: %v", ErrInvalidObject, packPath, offset, err)
	}
	data, readErr := io.ReadAll(io.LimitReader(zr, int64(size)+1))
	closeErr := zr.Close()
	if readErr != nil {
		return packEntry{}, fmt.Errorf("%w: pack %s offset %d: %v", ErrInvalidObject, packPath, offset, readErr)
	}
	if closeErr != nil {
		return packEntry{}, fmt.Errorf("%w: pack %s offset %d: %v", ErrInvalidObject, packPath, offset, closeErr)
	}
	if uint64(len(data)) != size {
		return packEntry{}, fmt.Errorf("%w: pack %s offset %d: declared size %d does not match inflated size %d", ErrInvalidObject, packPath, offset, size, len(data))
	}
	entry.data = data

	return entry, nil
}

// Reads and resolves a packed object at offset, recursively applying deltas.
func readPackObjectAt(store *ObjectStore, packPath string, offset int64, depth int) (ObjectType, []byte, error) {
	if depth > maxDeltaDepth {
		return "", nil, fmt.Errorf("%w: pack %s offset %d: delta chain exceeds depth %d", ErrInvalidObject, packPath, offset, maxDeltaDepth)
	}

	file, err := os.Open(packPath)
	if err != nil {
		return "", nil, fmt.Errorf("open %s: %w", packPath, err)
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		return "", nil, fmt.Errorf("stat %s: %w", packPath, err)
	}
	if stat.Size() < packHeaderSize+packTrailerSize {
		return "", nil, fmt.Errorf("%w: pack %s: truncated file", ErrInvalidObject, packPath)
	}

	header := make([]byte, packHeaderSize)
	if _, err := file.ReadAt(header, 0); err != nil {
		return "", nil, fmt.Errorf("%w: pack %s: read header: %v", ErrInvalidObject, packPath, err)
	}
	if _, _, err := parsePackHeader(header); err != nil {
		return "", nil, fmt.Errorf("pack %s: %w", packPath, err)
	}

	entry, err := readPackEntryAt(file, stat.Size(), offset, packPath)
	if err != nil {
		return "", nil, err
	}

	switch entry.typ {
	case packTypeCommit:
		return ObjectTypeCommit, entry.data, nil
	case packTypeTree:
		return ObjectTypeTree, entry.data, nil
	case packTypeBlob:
		return ObjectTypeBlob, entry.data, nil
	case packTypeTag:
		return ObjectTypeTag, entry.data, nil
	}

	var baseType ObjectType
	var baseData []byte
	switch entry.typ {
	case packTypeOfsDelta:
		baseType, baseData, err = readPackObjectAt(store, packPath, entry.baseOffset, depth+1)
		if err != nil {
			return "", nil, err
		}
	case packTypeRefDelta:
		if store == nil {
			return "", nil, fmt.Errorf("%w: pack %s offset %d: no object store for reference delta", ErrInvalidObject, packPath, offset)
		}
		baseType, baseData, err = store.readObjectDepth(entry.baseOID, depth+1)
		if err != nil {
			return "", nil, err
		}
	default:
		return "", nil, fmt.Errorf("%w: pack %s offset %d: unsupported entry type %d", ErrInvalidObject, packPath, offset, entry.typ)
	}

	payload, err := applyDelta(baseData, entry.data)
	if err != nil {
		return "", nil, fmt.Errorf("pack %s offset %d: %w", packPath, offset, err)
	}
	return baseType, payload, nil
}

// Reads a packed object at offset, resolving offset and reference deltas.
func readPackObject(packPath string, offset int64) (ObjectType, []byte, error) {
	return readPackObjectAt(nil, packPath, offset, 0)
}
