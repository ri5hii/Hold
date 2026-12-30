/*
Package git reads Git index metadata directly from the index file without
invoking the git binary.

This file decodes versions 2, 3, and 4 of the index format: the DIRC header,
entries (including v3 entry extended flags and v4 path prefix compression),
optional index extensions, and the trailing SHA-1 checksum.
*/
package git

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	indexHeaderSize     = 12
	indexChecksumSize   = 20
	indexFixedEntrySize = 62
	indexMinEntrySize   = 64
	minIndexVersion     = 2
	maxIndexVersion     = 4
)

const (
	entryFlagAssumeUnchanged = 0x8000
	entryFlagExtended        = 0x4000
	entryFlagNameLenMask     = 0x0fff

	entryExtFlagIntentToAdd  = 0x2000
	entryExtFlagSkipWorktree = 0x4000
	entryExtFlagKnown        = entryExtFlagIntentToAdd | entryExtFlagSkipWorktree
)

var ErrInvalidIndex = errors.New("invalid index")

type Index struct {
	Version    uint32
	Entries    []IndexEntry
	Extensions []IndexExtension
	Checksum   [20]byte
}

type IndexEntry struct {
	CTimeSec      uint32
	CTimeNano     uint32
	MTimeSec      uint32
	MTimeNano     uint32
	Dev           uint32
	Ino           uint32
	Mode          uint32
	UID           uint32
	GID           uint32
	Size          uint32
	SHA1          [20]byte
	Flags         uint16
	ExtendedFlags uint16
	Path          string
}

type IndexExtension struct {
	Signature string
	Data      []byte
}

// Reports whether the entry carries the assume-unchanged flag.
func (e IndexEntry) AssumeUnchanged() bool {
	return e.Flags&entryFlagAssumeUnchanged != 0
}

// Reports whether the entry is an intent-to-add placeholder.
func (e IndexEntry) IntentToAdd() bool {
	return e.ExtendedFlags&entryExtFlagIntentToAdd != 0
}

// Reports whether the entry is marked skip-worktree.
func (e IndexEntry) SkipWorktree() bool {
	return e.ExtendedFlags&entryExtFlagSkipWorktree != 0
}

// ReadIndex loads and parses <gitDir>/index. Missing files return os.ErrNotExist.
func ReadIndex(gitDir string) (Index, error) {
	// The index is per-worktree and lives directly in the resolved gitdir.
	indexPath := filepath.Join(gitDir, "index")
	data, err := os.ReadFile(indexPath)
	if err != nil {
		return Index{}, fmt.Errorf("read %s: %w", indexPath, err)
	}

	// Attach the index path to decoding errors for easier diagnosis.
	index, err := ParseIndex(data)
	if err != nil {
		return Index{}, fmt.Errorf("%s: %w", indexPath, err)
	}
	return index, nil
}

// ParseIndex decodes and validates a complete Git index file, including its checksum.
func ParseIndex(data []byte) (Index, error) {
	// Validate the header before deriving any offsets from the input.
	version, entryCount, err := parseHeader(data)
	if err != nil {
		return Index{}, err
	}

	// The trailing checksum covers header, entries, and extensions together.
	if len(data) < indexHeaderSize+indexChecksumSize {
		return Index{}, fmt.Errorf("%w: truncated checksum: got %d bytes", ErrInvalidIndex, len(data))
	}

	bodyEnd := len(data) - indexChecksumSize
	expected := sha1.Sum(data[:bodyEnd])
	var checksum [20]byte
	copy(checksum[:], data[bodyEnd:])
	if expected != checksum {
		return Index{}, fmt.Errorf("%w: checksum mismatch", ErrInvalidIndex)
	}

	// Bound the declared count before allocating or parsing any entry data.
	body := data[indexHeaderSize:bodyEnd]
	if uint64(entryCount) > uint64(len(body)/indexMinEntrySize) {
		return Index{}, fmt.Errorf("%w: entry count %d exceeds body length %d", ErrInvalidIndex, entryCount, len(body))
	}

	// Entries occupy the start of the body; extensions fill the remainder.
	entries, consumed, err := parseEntries(body, version, entryCount)
	if err != nil {
		return Index{}, err
	}

	extensions, err := parseExtensions(body[consumed:])
	if err != nil {
		return Index{}, err
	}

	return Index{
		Version:    version,
		Entries:    entries,
		Extensions: extensions,
		Checksum:   checksum,
	}, nil
}

// parseHeader validates the fixed 12-byte DIRC header.
func parseHeader(data []byte) (uint32, uint32, error) {
	// Reject truncated headers before accessing any field.
	if len(data) < indexHeaderSize {
		return 0, 0, fmt.Errorf("%w: truncated header: got %d bytes", ErrInvalidIndex, len(data))
	}

	// The first four bytes identify a Git directory cache.
	if !bytes.Equal(data[:4], []byte("DIRC")) {
		return 0, 0, fmt.Errorf("%w: invalid signature %q", ErrInvalidIndex, data[:4])
	}

	// Only index versions 2 through 4 are supported for v0.
	version := binary.BigEndian.Uint32(data[4:8])
	if version < minIndexVersion || version > maxIndexVersion {
		return 0, 0, fmt.Errorf("%w: unsupported version %d", ErrInvalidIndex, version)
	}

	count := binary.BigEndian.Uint32(data[8:12])
	return version, count, nil
}

// parseEntries decodes entryCount entries and returns the bytes consumed from body.
func parseEntries(body []byte, version, entryCount uint32) ([]IndexEntry, int, error) {
	// ParseIndex already bounded entryCount by the minimum possible entry size.
	entries := make([]IndexEntry, 0, int(entryCount))
	offset := 0
	previousPath := ""

	for i := uint32(0); i < entryCount; i++ {
		entry, consumed, err := parseEntry(body[offset:], version, previousPath)
		if err != nil {
			// Include the entry index so malformed input is easy to locate.
			return nil, 0, fmt.Errorf("entry %d: %w", i, err)
		}
		entries = append(entries, entry)
		offset += consumed
		// Version 4 decodes each pathname relative to the previous entry.
		previousPath = entry.Path
	}

	return entries, offset, nil
}

// parseEntry decodes one index entry and returns the number of bytes it occupies.
func parseEntry(data []byte, version uint32, previousPath string) (IndexEntry, int, error) {
	// The fixed portion is always present and uses big-endian fields.
	if len(data) < indexFixedEntrySize {
		return IndexEntry{}, 0, fmt.Errorf("%w: truncated fixed entry", ErrInvalidIndex)
	}

	var entry IndexEntry
	entry.CTimeSec = binary.BigEndian.Uint32(data[0:4])
	entry.CTimeNano = binary.BigEndian.Uint32(data[4:8])
	entry.MTimeSec = binary.BigEndian.Uint32(data[8:12])
	entry.MTimeNano = binary.BigEndian.Uint32(data[12:16])
	entry.Dev = binary.BigEndian.Uint32(data[16:20])
	entry.Ino = binary.BigEndian.Uint32(data[20:24])
	entry.Mode = binary.BigEndian.Uint32(data[24:28])
	entry.UID = binary.BigEndian.Uint32(data[28:32])
	entry.GID = binary.BigEndian.Uint32(data[32:36])
	entry.Size = binary.BigEndian.Uint32(data[36:40])
	copy(entry.SHA1[:], data[40:60])
	entry.Flags = binary.BigEndian.Uint16(data[60:62])

	// Version 3+ stores extended flags before the pathname when requested.
	offset := indexFixedEntrySize
	if entry.Flags&entryFlagExtended != 0 {
		if version < 3 {
			return IndexEntry{}, 0, fmt.Errorf("%w: extended entry flags in index version %d", ErrInvalidIndex, version)
		}
		if len(data)-offset < 2 {
			return IndexEntry{}, 0, fmt.Errorf("%w: truncated extended entry flags", ErrInvalidIndex)
		}
		entry.ExtendedFlags = binary.BigEndian.Uint16(data[offset : offset+2])
		offset += 2
		// Reject unknown bits so unsupported semantics are never silently ignored.
		if entry.ExtendedFlags&^uint16(entryExtFlagKnown) != 0 {
			return IndexEntry{}, 0, fmt.Errorf("%w: invalid extended entry flags 0x%04x", ErrInvalidIndex, entry.ExtendedFlags)
		}
	}

	// Pathname encoding and padding depend on the index version.
	var (
		path     string
		consumed int
		err      error
	)
	if version == 4 {
		path, consumed, err = parsePathV4(data, offset, previousPath, entry.Flags)
	} else {
		path, consumed, err = parsePathV23(data, offset, entry.Flags)
	}
	if err != nil {
		return IndexEntry{}, 0, err
	}

	entry.Path = path
	return entry, consumed, nil
}

// parsePathV23 decodes a padded version 2/3 pathname and returns the padded entry size.
func parsePathV23(data []byte, pathOffset int, flags uint16) (string, int, error) {
	nameLenField := flags & entryFlagNameLenMask
	if nameLenField == 0 {
		return "", 0, fmt.Errorf("%w: empty pathname", ErrInvalidIndex)
	}

	// The name length saturates at 0xFFF, so longer paths require a NUL scan.
	var pathLen int
	if nameLenField == entryFlagNameLenMask {
		rel := bytes.IndexByte(data[pathOffset:], 0)
		if rel == -1 {
			return "", 0, fmt.Errorf("%w: missing NUL terminator for pathname", ErrInvalidIndex)
		}
		pathLen = rel
		// A saturated name length must still represent a path of at least 0xFFF bytes.
		if pathLen < int(entryFlagNameLenMask) {
			return "", 0, fmt.Errorf("%w: pathname length %d does not match saturated name length", ErrInvalidIndex, pathLen)
		}
	} else {
		// For non-saturated lengths, verify the expected NUL byte exactly.
		pathLen = int(nameLenField)
		if pathOffset+pathLen >= len(data) {
			return "", 0, fmt.Errorf("%w: truncated pathname", ErrInvalidIndex)
		}
		if data[pathOffset+pathLen] != 0 {
			return "", 0, fmt.Errorf("%w: missing NUL terminator for pathname", ErrInvalidIndex)
		}
		if bytes.IndexByte(data[pathOffset:pathOffset+pathLen], 0) != -1 {
			return "", 0, fmt.Errorf("%w: embedded NUL in pathname", ErrInvalidIndex)
		}
	}

	// Each v2/v3 entry is padded to an 8-byte boundary from its own start.
	unpaddedLen := pathOffset + pathLen + 1
	paddedLen := (unpaddedLen + 7) &^ 7
	if paddedLen > len(data) {
		return "", 0, fmt.Errorf("%w: truncated entry padding", ErrInvalidIndex)
	}
	// Padding bytes must be NUL so malformed entries cannot hide data there.
	for _, b := range data[unpaddedLen:paddedLen] {
		if b != 0 {
			return "", 0, fmt.Errorf("%w: non-zero entry padding", ErrInvalidIndex)
		}
	}

	return string(data[pathOffset : pathOffset+pathLen]), paddedLen, nil
}

// parsePathV4 decodes a prefix-compressed version 4 pathname and returns the entry size.
func parsePathV4(data []byte, pathOffset int, previousPath string, flags uint16) (string, int, error) {
	// The varint stores how many bytes to strip from the previous path.
	remove, n, err := decodeVarint(data[pathOffset:])
	if err != nil {
		return "", 0, err
	}
	if remove > uint64(len(previousPath)) {
		return "", 0, fmt.Errorf("%w: prefix length %d exceeds previous pathname length %d", ErrInvalidIndex, remove, len(previousPath))
	}

	// Reconstruct the retained prefix and locate the NUL-terminated suffix.
	prefixLen := len(previousPath) - int(remove)
	prefix := previousPath[:prefixLen]
	suffixOffset := pathOffset + n
	nameLenField := flags & entryFlagNameLenMask

	// The name length field stores the full pathname length, saturated at 0xFFF.
	var suffixLen int
	if nameLenField == entryFlagNameLenMask {
		rel := bytes.IndexByte(data[suffixOffset:], 0)
		if rel == -1 {
			return "", 0, fmt.Errorf("%w: missing NUL terminator for pathname suffix", ErrInvalidIndex)
		}
		suffixLen = rel
		if prefixLen+suffixLen < int(entryFlagNameLenMask) {
			return "", 0, fmt.Errorf("%w: pathname length %d does not match saturated name length", ErrInvalidIndex, prefixLen+suffixLen)
		}
	} else {
		fullLen := int(nameLenField)
		if fullLen < prefixLen {
			return "", 0, fmt.Errorf("%w: prefix length exceeds pathname length %d", ErrInvalidIndex, fullLen)
		}
		suffixLen = fullLen - prefixLen
		if suffixOffset+suffixLen >= len(data) {
			return "", 0, fmt.Errorf("%w: truncated pathname suffix", ErrInvalidIndex)
		}
		if data[suffixOffset+suffixLen] != 0 {
			return "", 0, fmt.Errorf("%w: missing NUL terminator for pathname suffix", ErrInvalidIndex)
		}
		if bytes.IndexByte(data[suffixOffset:suffixOffset+suffixLen], 0) != -1 {
			return "", 0, fmt.Errorf("%w: embedded NUL in pathname suffix", ErrInvalidIndex)
		}
	}

	// Duplicate paths have an empty suffix, but the full pathname cannot be empty.
	path := prefix + string(data[suffixOffset:suffixOffset+suffixLen])
	if path == "" {
		return "", 0, fmt.Errorf("%w: empty pathname", ErrInvalidIndex)
	}

	// Version 4 uses prefix compression instead of 8-byte entry padding.
	return path, suffixOffset + suffixLen + 1, nil
}

// decodeVarint decodes Git's variable-width integer encoding used by index v4.
func decodeVarint(data []byte) (uint64, int, error) {
	if len(data) == 0 {
		return 0, 0, fmt.Errorf("%w: truncated pathname prefix varint", ErrInvalidIndex)
	}

	// The first byte carries seven payload bits without an offset.
	c := data[0]
	value := uint64(c & 0x7f)
	n := 1
	// Continuation bytes increment before shifting, matching Git's offset encoding.
	for c&0x80 != 0 {
		if n >= len(data) {
			return 0, 0, fmt.Errorf("%w: truncated pathname prefix varint", ErrInvalidIndex)
		}
		// Guard against wrapping while incrementing and shifting the accumulator.
		if value == maxUint64 {
			return 0, 0, fmt.Errorf("%w: pathname prefix varint overflow", ErrInvalidIndex)
		}
		value++
		if value > maxUint64>>7 {
			return 0, 0, fmt.Errorf("%w: pathname prefix varint overflow", ErrInvalidIndex)
		}
		c = data[n]
		n++
		value = (value << 7) | uint64(c&0x7f)
	}

	return value, n, nil
}

const maxUint64 = 1<<64 - 1

// parseExtensions decodes trailing index extensions, preserving optional payloads verbatim.
func parseExtensions(data []byte) ([]IndexExtension, error) {
	var extensions []IndexExtension
	offset := 0
	// Each extension is an 8-byte header followed by its payload.
	for offset < len(data) {
		if len(data)-offset < 8 {
			return nil, fmt.Errorf("%w: truncated extension header", ErrInvalidIndex)
		}

		signature := data[offset : offset+4]
		size := binary.BigEndian.Uint32(data[offset+4 : offset+8])
		offset += 8

		// Lowercase signatures mark mandatory extensions that v0 cannot skip.
		first := signature[0]
		if first >= 'a' && first <= 'z' {
			return nil, fmt.Errorf("%w: unsupported mandatory extension %q", ErrInvalidIndex, signature)
		}
		// Uppercase signatures mark optional extensions preserved for callers.
		if first < 'A' || first > 'Z' {
			return nil, fmt.Errorf("%w: invalid extension signature %q", ErrInvalidIndex, signature)
		}

		if uint64(size) > uint64(len(data)-offset) {
			return nil, fmt.Errorf("%w: extension %q size %d exceeds remaining data %d", ErrInvalidIndex, signature, size, len(data)-offset)
		}
		payload := data[offset : offset+int(size)]
		offset += int(size)

		// Copy payloads so callers cannot mutate the input buffer through results.
		extensions = append(extensions, IndexExtension{
			Signature: string(signature),
			Data:      append([]byte(nil), payload...),
		})
	}

	return extensions, nil
}
