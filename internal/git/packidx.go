/*
Package git reads Git packfiles without invoking the git binary.

This file parses version 2 pack indexes, validates their checksum and lookup
tables, and resolves object IDs to pack offsets.
*/
package git

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	packIndexHeaderSize   = 8
	packIndexFanoutSize   = 256 * 4
	packIndexChecksumSize = 20
	packIndexMinSize      = packIndexHeaderSize + packIndexFanoutSize + 2*packIndexChecksumSize
)

var packIndexMagic = []byte{0xff, 't', 'O', 'c'}

type packIndex struct {
	packPath     string
	fanout       [256]uint32
	oids         []ObjectID
	offsets      []int64
	packChecksum [20]byte
}

// Loads all version 2 pack indexes from <objectsDir>/pack.
func loadPackIndexes(objectsDir string) ([]*packIndex, error) {
	packDir := filepath.Join(objectsDir, "pack")
	entries, err := os.ReadDir(packDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", packDir, err)
	}

	var indexes []*packIndex
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".idx") {
			continue
		}
		idxPath := filepath.Join(packDir, entry.Name())
		data, err := os.ReadFile(idxPath)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", idxPath, err)
		}
		packPath := strings.TrimSuffix(idxPath, ".idx") + ".pack"
		idx, err := parsePackIndex(data, packPath)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", idxPath, err)
		}
		indexes = append(indexes, idx)
	}

	return indexes, nil
}

// Parses and validates a complete version 2 pack index.
func parsePackIndex(data []byte, packPath string) (*packIndex, error) {
	if len(data) < packIndexMinSize {
		return nil, fmt.Errorf("%w: pack index %s: truncated file", ErrInvalidObject, packPath)
	}
	if !bytes.Equal(data[:4], packIndexMagic) {
		return nil, fmt.Errorf("%w: pack index %s: invalid magic %q", ErrInvalidObject, packPath, data[:4])
	}
	version := binary.BigEndian.Uint32(data[4:8])
	if version != 2 {
		return nil, fmt.Errorf("%w: pack index %s: unsupported version %d", ErrInvalidObject, packPath, version)
	}

	// The trailing index checksum covers every preceding byte.
	trailerStart := len(data) - 2*packIndexChecksumSize
	expected := sha1.Sum(data[:len(data)-packIndexChecksumSize])
	if !bytes.Equal(expected[:], data[len(data)-packIndexChecksumSize:]) {
		return nil, fmt.Errorf("%w: pack index %s: checksum mismatch", ErrInvalidObject, packPath)
	}

	idx := &packIndex{packPath: packPath}
	offset := packIndexHeaderSize
	for i := range idx.fanout {
		idx.fanout[i] = binary.BigEndian.Uint32(data[offset : offset+4])
		offset += 4
		if i > 0 && idx.fanout[i] < idx.fanout[i-1] {
			return nil, fmt.Errorf("%w: pack index %s: fanout table is not monotonic", ErrInvalidObject, packPath)
		}
	}

	count := uint64(idx.fanout[255])
	oidStart := uint64(offset)
	oidEnd := oidStart + count*20
	crcEnd := oidEnd + count*4
	offsetEnd := crcEnd + count*4
	if offsetEnd > uint64(trailerStart) {
		return nil, fmt.Errorf("%w: pack index %s: tables exceed file size", ErrInvalidObject, packPath)
	}

	largeData := data[offsetEnd:uint64(trailerStart)]
	if len(largeData)%8 != 0 {
		return nil, fmt.Errorf("%w: pack index %s: malformed large-offset table", ErrInvalidObject, packPath)
	}

	idx.oids = make([]ObjectID, int(count))
	idx.offsets = make([]int64, int(count))
	var bucketCounts [256]uint32
	for i := uint64(0); i < count; i++ {
		start := oidStart + i*20
		var oid ObjectID
		copy(oid[:], data[start:start+20])
		if i > 0 && bytes.Compare(idx.oids[i-1][:], oid[:]) >= 0 {
			return nil, fmt.Errorf("%w: pack index %s: object IDs are not strictly sorted", ErrInvalidObject, packPath)
		}
		idx.oids[i] = oid
		bucketCounts[oid[0]]++
	}

	var cumulative uint32
	for i := range idx.fanout {
		cumulative += bucketCounts[i]
		if cumulative != idx.fanout[i] {
			return nil, fmt.Errorf("%w: pack index %s: fanout table does not match object IDs", ErrInvalidObject, packPath)
		}
	}

	largeCount := uint64(len(largeData)) / 8
	for i := uint64(0); i < count; i++ {
		start := crcEnd + i*4
		value := binary.BigEndian.Uint32(data[start : start+4])
		var packOffset uint64
		if value&0x80000000 != 0 {
			largeIndex := uint64(value & 0x7fffffff)
			if largeIndex >= largeCount {
				return nil, fmt.Errorf("%w: pack index %s: large-offset index %d out of range", ErrInvalidObject, packPath, largeIndex)
			}
			largeStart := largeIndex * 8
			packOffset = binary.BigEndian.Uint64(largeData[largeStart : largeStart+8])
		} else {
			packOffset = uint64(value)
		}
		if packOffset > math.MaxInt64 {
			return nil, fmt.Errorf("%w: pack index %s: offset exceeds supported range", ErrInvalidObject, packPath)
		}
		idx.offsets[i] = int64(packOffset)
	}

	copy(idx.packChecksum[:], data[trailerStart:trailerStart+packIndexChecksumSize])
	return idx, nil
}

// Finds an object's offset within the index using the fanout and OID tables.
func (idx *packIndex) lookup(oid ObjectID) (int64, bool) {
	bucket := oid[0]
	start := uint32(0)
	if bucket > 0 {
		start = idx.fanout[bucket-1]
	}
	end := idx.fanout[bucket]
	if start >= end {
		return 0, false
	}

	position := sort.Search(int(end-start), func(i int) bool {
		return bytes.Compare(idx.oids[int(start)+i][:], oid[:]) >= 0
	})
	index := int(start) + position
	if index >= int(end) || idx.oids[index] != oid {
		return 0, false
	}
	return idx.offsets[index], true
}

// Searches loaded pack indexes and returns the pack path and offset for oid.
func findPackOffset(indexes []*packIndex, oid ObjectID) (string, int64, bool) {
	for _, idx := range indexes {
		if offset, ok := idx.lookup(oid); ok {
			return idx.packPath, offset, true
		}
	}
	return "", 0, false
}
