/*
Package git tests cover pack header parsing, non-delta pack entry inflation,
malformed packs, and differential checks against git cat-file.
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
	"testing"
)

type packTestEntry struct {
	typ     byte
	payload []byte
}

// Encodes a pack entry's variable-width type and size header.
func encodePackTestEntryHeader(typ byte, size uint64) []byte {
	var out []byte
	first := typ<<4 | byte(size&0x0f)
	size >>= 4
	for size > 0 {
		out = append(out, first|0x80)
		first = byte(size & 0x7f)
		size >>= 7
	}
	out = append(out, first)
	return out
}

// Builds a synthetic version 2 pack and returns its bytes and entry offsets.
func buildPackTest(t *testing.T, entries []packTestEntry) ([]byte, []int64) {
	t.Helper()
	var body bytes.Buffer
	offsets := make([]int64, len(entries))
	for i, entry := range entries {
		offsets[i] = int64(packHeaderSize + body.Len())
		body.Write(encodePackTestEntryHeader(entry.typ, uint64(len(entry.payload))))
		body.Write(compressTestObject(t, entry.payload))
	}

	var pack bytes.Buffer
	pack.WriteString("PACK")
	binary.Write(&pack, binary.BigEndian, uint32(2))
	binary.Write(&pack, binary.BigEndian, uint32(len(entries)))
	pack.Write(body.Bytes())
	sum := sha1.Sum(pack.Bytes())
	pack.Write(sum[:])
	return pack.Bytes(), offsets
}

// Wraps raw entry bytes in a valid PACK header and trailing checksum.
func buildRawPackTest(version uint32, rawEntries []byte) []byte {
	var pack bytes.Buffer
	pack.WriteString("PACK")
	binary.Write(&pack, binary.BigEndian, version)
	binary.Write(&pack, binary.BigEndian, uint32(1))
	pack.Write(rawEntries)
	sum := sha1.Sum(pack.Bytes())
	pack.Write(sum[:])
	return pack.Bytes()
}

// Writes pack bytes to a temporary file and returns its path.
func writePackTestFile(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pack-test.pack")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// Verifies parsing of valid and malformed fixed PACK headers.
func TestParsePackHeader(t *testing.T) {
	valid := make([]byte, packHeaderSize)
	copy(valid, "PACK")
	binary.BigEndian.PutUint32(valid[4:8], 2)
	binary.BigEndian.PutUint32(valid[8:12], 7)
	version, count, err := parsePackHeader(valid)
	if err != nil || version != 2 || count != 7 {
		t.Fatalf("parsePackHeader(valid) = %d, %d, %v; want 2, 7, nil", version, count, err)
	}

	version3 := append([]byte(nil), valid...)
	binary.BigEndian.PutUint32(version3[4:8], 3)
	if _, _, err := parsePackHeader(version3); err != nil {
		t.Fatalf("parsePackHeader(version 3) error = %v", err)
	}

	tests := []struct {
		name string
		data []byte
	}{
		{name: "truncated", data: valid[:11]},
		{name: "bad magic", data: append([]byte("PAXK"), valid[4:]...)},
		{name: "version 1", data: func() []byte {
			data := append([]byte(nil), valid...)
			binary.BigEndian.PutUint32(data[4:8], 1)
			return data
		}()},
		{name: "version 4", data: func() []byte {
			data := append([]byte(nil), valid...)
			binary.BigEndian.PutUint32(data[4:8], 4)
			return data
		}()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := parsePackHeader(tc.data); !errors.Is(err, ErrInvalidObject) {
				t.Fatalf("parsePackHeader() error = %v, want ErrInvalidObject", err)
			}
		})
	}
}

// Verifies reading all non-delta object types from a synthetic pack.
func TestReadPackObject(t *testing.T) {
	treePayload := append([]byte("100644 a\x00"), bytes.Repeat([]byte{1, 2, 3}, 7)...)
	entries := []packTestEntry{
		{typ: packTypeCommit, payload: []byte("tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor A <a@example.com> 0 +0000\n\ninitial\n")},
		{typ: packTypeTree, payload: treePayload},
		{typ: packTypeBlob, payload: []byte("hello\n")},
		{typ: packTypeTag, payload: []byte("object 0123456789012345678901234567890123456789\ntype commit\ntag v1\n")},
		{typ: packTypeBlob, payload: nil},
		{typ: packTypeBlob, payload: bytes.Repeat([]byte("large payload "), 1000)},
	}
	packData, offsets := buildPackTest(t, entries)
	packPath := writePackTestFile(t, packData)

	wantTypes := []ObjectType{
		ObjectTypeCommit,
		ObjectTypeTree,
		ObjectTypeBlob,
		ObjectTypeTag,
		ObjectTypeBlob,
		ObjectTypeBlob,
	}
	for i, entry := range entries {
		gotType, gotData, err := readPackObject(packPath, offsets[i])
		if err != nil {
			t.Fatalf("readPackObject(entry %d) error = %v", i, err)
		}
		if gotType != wantTypes[i] {
			t.Fatalf("readPackObject(entry %d) type = %q, want %q", i, gotType, wantTypes[i])
		}
		if !bytes.Equal(gotData, entry.payload) {
			t.Fatalf("readPackObject(entry %d) payload mismatch: got %d bytes, want %d", i, len(gotData), len(entry.payload))
		}
	}
}

// Rejects malformed packs, offsets, entry headers, and compressed data.
func TestReadPackObjectMalformed(t *testing.T) {
	validData, _ := buildPackTest(t, []packTestEntry{
		{typ: packTypeBlob, payload: []byte("ok")},
	})
	validPath := writePackTestFile(t, validData)

	t.Run("missing file", func(t *testing.T) {
		if _, _, err := readPackObject(filepath.Join(t.TempDir(), "missing.pack"), 12); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("readPackObject() error = %v, want os.ErrNotExist", err)
		}
	})

	headerTests := []struct {
		name string
		data []byte
	}{
		{name: "truncated file", data: validData[:20]},
		{name: "bad magic", data: append([]byte("PAXK"), validData[4:]...)},
		{name: "unsupported version", data: func() []byte {
			data := append([]byte(nil), validData...)
			binary.BigEndian.PutUint32(data[4:8], 1)
			return data
		}()},
	}
	for _, tc := range headerTests {
		t.Run(tc.name, func(t *testing.T) {
			path := writePackTestFile(t, tc.data)
			if _, _, err := readPackObject(path, 12); !errors.Is(err, ErrInvalidObject) {
				t.Fatalf("readPackObject() error = %v, want ErrInvalidObject", err)
			}
		})
	}

	t.Run("invalid offsets", func(t *testing.T) {
		size := int64(len(validData))
		for _, offset := range []int64{-1, 0, packHeaderSize - 1, size - packTrailerSize, size, size + 5} {
			if _, _, err := readPackObject(validPath, offset); !errors.Is(err, ErrInvalidObject) {
				t.Fatalf("readPackObject(offset %d) error = %v, want ErrInvalidObject", offset, err)
			}
		}
	})

	t.Run("truncated entry header", func(t *testing.T) {
		path := writePackTestFile(t, buildRawPackTest(2, []byte{0xb0}))
		if _, _, err := readPackObject(path, packHeaderSize); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("readPackObject() error = %v, want ErrInvalidObject", err)
		}
	})

	t.Run("entry size overflow", func(t *testing.T) {
		content := []byte{0xb0, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}
		path := writePackTestFile(t, buildRawPackTest(2, content))
		if _, _, err := readPackObject(path, packHeaderSize); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("readPackObject() error = %v, want ErrInvalidObject", err)
		}
	})

	rawEntryTests := []struct {
		name    string
		content []byte
	}{
		{
			name:    "invalid zlib",
			content: append(encodePackTestEntryHeader(packTypeBlob, 5), []byte("not zlib")...),
		},
		{
			name:    "size too large",
			content: append(encodePackTestEntryHeader(packTypeBlob, 6), compressTestObject(t, []byte("hello"))...),
		},
		{
			name:    "size too small",
			content: append(encodePackTestEntryHeader(packTypeBlob, 4), compressTestObject(t, []byte("hello"))...),
		},
		{
			name:    "unknown type zero",
			content: append(encodePackTestEntryHeader(0, 0), compressTestObject(t, nil)...),
		},
		{
			name:    "unknown type five",
			content: append(encodePackTestEntryHeader(5, 0), compressTestObject(t, nil)...),
		},
		{
			name:    "ofs delta missing base offset",
			content: append(encodePackTestEntryHeader(packTypeOfsDelta, 0), compressTestObject(t, nil)...),
		},
		{
			name:    "ref delta missing base oid",
			content: append(encodePackTestEntryHeader(packTypeRefDelta, 0), compressTestObject(t, nil)...),
		},
	}
	for _, tc := range rawEntryTests {
		t.Run(tc.name, func(t *testing.T) {
			path := writePackTestFile(t, buildRawPackTest(2, tc.content))
			if _, _, err := readPackObject(path, packHeaderSize); !errors.Is(err, ErrInvalidObject) {
				t.Fatalf("readPackObject() error = %v, want ErrInvalidObject", err)
			}
		})
	}

	t.Run("truncated zlib", func(t *testing.T) {
		compressed := compressTestObject(t, []byte("hello"))
		content := append(encodePackTestEntryHeader(packTypeBlob, 5), compressed[:len(compressed)-3]...)
		path := writePackTestFile(t, buildRawPackTest(2, content))
		if _, _, err := readPackObject(path, packHeaderSize); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("readPackObject() error = %v, want ErrInvalidObject", err)
		}
	})
}

// Compares decoded pack objects and payloads with git cat-file.
func TestReadPackObjectDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	for i := 0; i < 12; i++ {
		writeFile(t, filepath.Join(repo, "dir", fmt.Sprintf("file-%02d.txt", i)), fmt.Sprintf("content %d\n", i))
	}
	writeFile(t, filepath.Join(repo, "root.txt"), "root\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "packed objects")
	runGit(t, repo, "tag", "-a", "v1", "-m", "tag")
	runGit(t, repo, "repack", "-adq", "--window=0", "--depth=0")

	info, err := Resolve(repo)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	indexes, err := loadPackIndexes(filepath.Join(info.CommonDir, "objects"))
	if err != nil {
		t.Fatalf("loadPackIndexes() error = %v", err)
	}
	if len(indexes) == 0 {
		t.Fatal("loadPackIndexes() found no indexes after git repack")
	}

	totalEntries := 0
	for _, idx := range indexes {
		for i, oid := range idx.oids {
			totalEntries++
			hexID := fmt.Sprintf("%x", oid[:])
			gotType, gotData, err := readPackObject(idx.packPath, idx.offsets[i])
			if err != nil {
				t.Fatalf("readPackObject(%s at %d) error = %v", hexID, idx.offsets[i], err)
			}

			gitType := string(runGitOutput(t, repo, "cat-file", "-t", hexID))
			gitType = string(bytes.TrimSpace([]byte(gitType)))
			if string(gotType) != gitType {
				t.Fatalf("readPackObject(%s) type = %q, git reports %q", hexID, gotType, gitType)
			}
			wantData := runGitOutput(t, repo, "cat-file", string(gotType), hexID)
			if !bytes.Equal(gotData, wantData) {
				t.Fatalf("readPackObject(%s) payload mismatch: got %d bytes, want %d", hexID, len(gotData), len(wantData))
			}
		}
	}
	if totalEntries == 0 {
		t.Fatal("pack contained no objects")
	}
}
