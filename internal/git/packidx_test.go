/*
Package git tests cover version 2 pack index parsing, validation, discovery,
lookup, large offsets, and differential checks against git show-index.
*/
package git

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

type packIndexTestEntry struct {
	oid    ObjectID
	crc    uint32
	offset uint64
	large  bool
}

// Parses a hex object ID for pack index tests.
func mustPackTestOID(t *testing.T, hexID string) ObjectID {
	t.Helper()
	oid, err := parseObjectID(hexID)
	if err != nil {
		t.Fatalf("parseObjectID(%q) error = %v", hexID, err)
	}
	return oid
}

// Builds a valid version 2 pack index from entries, sorting by object ID.
func buildTestPackIndex(t *testing.T, entries []packIndexTestEntry) []byte {
	t.Helper()
	sorted := append([]packIndexTestEntry(nil), entries...)
	sort.Slice(sorted, func(i, j int) bool {
		return bytes.Compare(sorted[i].oid[:], sorted[j].oid[:]) < 0
	})

	var buf bytes.Buffer
	buf.Write(packIndexMagic)
	binary.Write(&buf, binary.BigEndian, uint32(2))

	var fanout [256]uint32
	for _, entry := range sorted {
		fanout[entry.oid[0]]++
	}
	var cumulative uint32
	for i := range fanout {
		cumulative += fanout[i]
		binary.Write(&buf, binary.BigEndian, cumulative)
	}

	for _, entry := range sorted {
		buf.Write(entry.oid[:])
	}
	for _, entry := range sorted {
		binary.Write(&buf, binary.BigEndian, entry.crc)
	}

	var largeOffsets []uint64
	for _, entry := range sorted {
		if entry.large {
			index := uint32(len(largeOffsets))
			binary.Write(&buf, binary.BigEndian, 0x80000000|index)
			largeOffsets = append(largeOffsets, entry.offset)
			continue
		}
		binary.Write(&buf, binary.BigEndian, uint32(entry.offset))
	}
	for _, offset := range largeOffsets {
		binary.Write(&buf, binary.BigEndian, offset)
	}

	packChecksum := sha1.Sum([]byte("test pack"))
	buf.Write(packChecksum[:])
	buf.Write(make([]byte, packIndexChecksumSize))
	return sealPackIndex(buf.Bytes())
}

// Appends or refreshes the trailing SHA-1 checksum of a pack index fixture.
func sealPackIndex(data []byte) []byte {
	out := append([]byte(nil), data...)
	sum := sha1.Sum(out[:len(out)-packIndexChecksumSize])
	copy(out[len(out)-packIndexChecksumSize:], sum[:])
	return out
}

// Verifies parsing, fanout lookup, and large offsets in a synthetic index.
func TestParsePackIndex(t *testing.T) {
	entries := []packIndexTestEntry{
		{oid: mustPackTestOID(t, "0000000000000000000000000000000000000001"), crc: 0x11, offset: 12},
		{oid: mustPackTestOID(t, "0100000000000000000000000000000000000002"), crc: 0x22, offset: 100},
		{oid: mustPackTestOID(t, "7f00000000000000000000000000000000000003"), crc: 0x33, offset: 250},
		{oid: mustPackTestOID(t, "8000000000000000000000000000000000000004"), crc: 0x44, offset: 1 << 40, large: true},
		{oid: mustPackTestOID(t, "ff00000000000000000000000000000000000005"), crc: 0x55, offset: 0x123456789, large: true},
	}
	data := buildTestPackIndex(t, entries)

	idx, err := parsePackIndex(data, "/repo/objects/pack/pack-test.pack")
	if err != nil {
		t.Fatalf("parsePackIndex() error = %v", err)
	}
	if len(idx.oids) != len(entries) || len(idx.offsets) != len(entries) {
		t.Fatalf("parsed %d oids and %d offsets, want %d", len(idx.oids), len(idx.offsets), len(entries))
	}
	if idx.fanout[0] != 1 || idx.fanout[0x7f] != 3 || idx.fanout[0x80] != 4 || idx.fanout[0xff] != 5 {
		t.Fatalf("unexpected fanout: [0]=%d [0x7f]=%d [0x80]=%d [0xff]=%d", idx.fanout[0], idx.fanout[0x7f], idx.fanout[0x80], idx.fanout[0xff])
	}
	for _, entry := range entries {
		got, ok := idx.lookup(entry.oid)
		if !ok {
			t.Fatalf("lookup(%s) not found", entry.oid)
		}
		if got != int64(entry.offset) {
			t.Fatalf("lookup(%s) = %d, want %d", entry.oid, got, entry.offset)
		}
	}
	if _, ok := idx.lookup(mustPackTestOID(t, "4000000000000000000000000000000000000000")); ok {
		t.Fatal("lookup of missing object succeeded")
	}
}

// Rejects malformed pack indexes with ErrInvalidObject.
func TestParsePackIndexMalformed(t *testing.T) {
	baseEntries := []packIndexTestEntry{
		{oid: mustPackTestOID(t, "0000000000000000000000000000000000000001"), offset: 12},
		{oid: mustPackTestOID(t, "1000000000000000000000000000000000000002"), offset: 100},
		{oid: mustPackTestOID(t, "2000000000000000000000000000000000000003"), offset: 200},
		{oid: mustPackTestOID(t, "3000000000000000000000000000000000000004"), offset: 300},
		{oid: mustPackTestOID(t, "4000000000000000000000000000000000000005"), offset: 400},
	}
	base := buildTestPackIndex(t, baseEntries)
	largeBase := buildTestPackIndex(t, []packIndexTestEntry{
		{oid: mustPackTestOID(t, "aa00000000000000000000000000000000000001"), offset: 12},
		{oid: mustPackTestOID(t, "bb00000000000000000000000000000000000002"), offset: 1 << 40, large: true},
	})

	oidTableStart := packIndexHeaderSize + packIndexFanoutSize
	offsetTableStart := oidTableStart + len(baseEntries)*20 + len(baseEntries)*4

	tests := []struct {
		name string
		data []byte
	}{
		{
			name: "truncated header",
			data: base[:packIndexHeaderSize+4],
		},
		{
			name: "bad magic",
			data: func() []byte {
				data := append([]byte(nil), base...)
				data[0] = 0
				return sealPackIndex(data)
			}(),
		},
		{
			name: "unsupported version",
			data: func() []byte {
				data := append([]byte(nil), base...)
				binary.BigEndian.PutUint32(data[4:8], 1)
				return sealPackIndex(data)
			}(),
		},
		{
			name: "bad checksum",
			data: func() []byte {
				data := append([]byte(nil), base...)
				data[len(data)-1] ^= 0xff
				return data
			}(),
		},
		{
			name: "non-monotonic fanout",
			data: func() []byte {
				data := append([]byte(nil), base...)
				binary.BigEndian.PutUint32(data[packIndexHeaderSize+254*4:], 6)
				return sealPackIndex(data)
			}(),
		},
		{
			name: "fanout mismatch",
			data: func() []byte {
				data := append([]byte(nil), base...)
				binary.BigEndian.PutUint32(data[packIndexHeaderSize:], 0)
				return sealPackIndex(data)
			}(),
		},
		{
			name: "object count exceeds file",
			data: func() []byte {
				data := append([]byte(nil), base...)
				binary.BigEndian.PutUint32(data[packIndexHeaderSize+255*4:], 0xffffffff)
				return sealPackIndex(data)
			}(),
		},
		{
			name: "unsorted object IDs",
			data: func() []byte {
				data := append([]byte(nil), base...)
				first := append([]byte(nil), data[oidTableStart:oidTableStart+20]...)
				copy(data[oidTableStart:oidTableStart+20], data[oidTableStart+20:oidTableStart+40])
				copy(data[oidTableStart+20:oidTableStart+40], first)
				return sealPackIndex(data)
			}(),
		},
		{
			name: "large offset index out of range",
			data: func() []byte {
				data := append([]byte(nil), base...)
				binary.BigEndian.PutUint32(data[offsetTableStart:], 0x80000000)
				return sealPackIndex(data)
			}(),
		},
		{
			name: "malformed large offset table",
			data: func() []byte {
				data := append([]byte(nil), largeBase...)
				cuts := len(data) - 2*packIndexChecksumSize - 4
				short := append([]byte(nil), data[:cuts]...)
				short = append(short, data[len(data)-2*packIndexChecksumSize:]...)
				return sealPackIndex(short)
			}(),
		},
		{
			name: "large offset exceeds int64",
			data: buildTestPackIndex(t, []packIndexTestEntry{
				{oid: mustPackTestOID(t, "cc00000000000000000000000000000000000003"), offset: 1 << 63, large: true},
			}),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parsePackIndex(tc.data, "test.pack"); !errors.Is(err, ErrInvalidObject) {
				t.Fatalf("parsePackIndex() error = %v, want ErrInvalidObject", err)
			}
		})
	}
}

// Verifies discovery of all indexes under objects/pack and cross-pack lookup.
func TestLoadPackIndexes(t *testing.T) {
	objectsDir := t.TempDir()

	indexes, err := loadPackIndexes(objectsDir)
	if err != nil {
		t.Fatalf("loadPackIndexes() with missing pack dir error = %v", err)
	}
	if len(indexes) != 0 {
		t.Fatalf("loadPackIndexes() = %d indexes, want none", len(indexes))
	}

	packDir := filepath.Join(objectsDir, "pack")
	if err := os.MkdirAll(packDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oidA := mustPackTestOID(t, "1100000000000000000000000000000000000001")
	oidB := mustPackTestOID(t, "2200000000000000000000000000000000000002")
	idxA := buildTestPackIndex(t, []packIndexTestEntry{{oid: oidA, offset: 123}})
	idxB := buildTestPackIndex(t, []packIndexTestEntry{{oid: oidB, offset: 456}})
	if err := os.WriteFile(filepath.Join(packDir, "pack-a.idx"), idxA, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "pack-b.idx"), idxB, 0o644); err != nil {
		t.Fatal(err)
	}

	indexes, err = loadPackIndexes(objectsDir)
	if err != nil {
		t.Fatalf("loadPackIndexes() error = %v", err)
	}
	if len(indexes) != 2 {
		t.Fatalf("loadPackIndexes() = %d indexes, want 2", len(indexes))
	}
	packPath, offset, ok := findPackOffset(indexes, oidA)
	if !ok || offset != 123 || filepath.Base(packPath) != "pack-a.pack" {
		t.Fatalf("findPackOffset(oidA) = %q, %d, %v; want pack-a.pack, 123, true", packPath, offset, ok)
	}
	packPath, offset, ok = findPackOffset(indexes, oidB)
	if !ok || offset != 456 || filepath.Base(packPath) != "pack-b.pack" {
		t.Fatalf("findPackOffset(oidB) = %q, %d, %v; want pack-b.pack, 456, true", packPath, offset, ok)
	}
	if _, _, ok := findPackOffset(indexes, mustPackTestOID(t, "3300000000000000000000000000000000000003")); ok {
		t.Fatal("findPackOffset() found missing object")
	}

	if err := os.WriteFile(filepath.Join(packDir, "pack-bad.idx"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPackIndexes(objectsDir); !errors.Is(err, ErrInvalidObject) {
		t.Fatalf("loadPackIndexes() with malformed index error = %v, want ErrInvalidObject", err)
	}
}

// Compares parsed index entries and offsets with git show-index on a real pack.
func TestParsePackIndexDifferentialWithGit(t *testing.T) {
	requireGit(t)

	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")
	for i := 0; i < 40; i++ {
		writeFile(t, filepath.Join(repo, "dir", fmt.Sprintf("file-%02d.txt", i)), "content\n")
	}
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "objects")
	runGit(t, repo, "repack", "-adq")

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
		idxPath := strings.TrimSuffix(idx.packPath, ".pack") + ".idx"
		data, err := os.ReadFile(idxPath)
		if err != nil {
			t.Fatal(err)
		}
		want := parseShowIndexOutput(t, repo, data)
		if len(idx.oids) != len(want) {
			t.Fatalf("%s: parsed %d entries, git show-index reports %d", idxPath, len(idx.oids), len(want))
		}
		totalEntries += len(idx.oids)
		for i, oid := range idx.oids {
			offset, ok := want[oid]
			if !ok {
				t.Fatalf("%s: git show-index missing %s", idxPath, oid)
			}
			if idx.offsets[i] != offset {
				t.Fatalf("%s: offset for %s = %d, git reports %d", idxPath, oid, idx.offsets[i], offset)
			}
			packPath, gotOffset, ok := findPackOffset(indexes, oid)
			if !ok || gotOffset != offset || packPath != idx.packPath {
				t.Fatalf("findPackOffset(%s) = %q, %d, %v; want %q, %d, true", oid, packPath, gotOffset, ok, idx.packPath, offset)
			}
		}
	}
	if totalEntries == 0 {
		t.Fatal("pack index contained no objects")
	}
}

// Parses git show-index output into an object ID to offset map.
func parseShowIndexOutput(t *testing.T, repo string, idxData []byte) map[ObjectID]int64 {
	t.Helper()
	cmd := exec.Command("git", "show-index")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
	)
	cmd.Stdin = bytes.NewReader(idxData)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git show-index: %v\n%s", err, out)
	}
	result := make(map[ObjectID]int64)
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			t.Fatalf("malformed git show-index line %q", line)
		}
		var offset int64
		if _, err := fmt.Sscanf(fields[0], "%d", &offset); err != nil {
			t.Fatalf("parse offset %q: %v", fields[0], err)
		}
		oid, err := parseObjectID(fields[1])
		if err != nil {
			t.Fatalf("parse oid %q: %v", fields[1], err)
		}
		result[oid] = offset
	}
	return result
}
