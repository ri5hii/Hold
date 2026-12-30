/*
Package git tests cover delta instruction application, OFS_DELTA and REF_DELTA
resolution, packed object store fallback, and differential checks against Git.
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
	"strings"
	"testing"
)

// Encodes an unsigned value using Git's delta-size varint format.
func encodeDeltaTestSize(value uint64) []byte {
	var out []byte
	for {
		b := byte(value & 0x7f)
		value >>= 7
		if value > 0 {
			b |= 0x80
		}
		out = append(out, b)
		if value == 0 {
			return out
		}
	}
}

// Builds delta instructions that replace the whole base with target (target must fit in one literal).
func literalDeltaTest(baseSize int, target []byte) []byte {
	if len(target) > 127 {
		panic("literal delta target too large")
	}
	out := append(encodeDeltaTestSize(uint64(baseSize)), encodeDeltaTestSize(uint64(len(target)))...)
	out = append(out, byte(len(target)))
	return append(out, target...)
}

// Builds a delta that copies "hello ", inserts "brave ", and copies "world\n".
func helloDeltaTest() []byte {
	out := []byte{12, 18}
	out = append(out, 0x90, 6)
	out = append(out, 6)
	out = append(out, []byte("brave ")...)
	out = append(out, 0x91, 6, 6)
	return out
}

// Encodes a positive OFS_DELTA relative base offset.
func encodeTestOfsDelta(distance uint64) []byte {
	out := []byte{byte(distance & 0x7f)}
	for distance >>= 7; distance > 0; distance >>= 7 {
		distance--
		out = append(out, byte(0x80|(distance&0x7f)))
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

type deltaPackTestSpec struct {
	typ       byte
	data      []byte
	baseIndex int
	baseOID   ObjectID
}

// Builds a synthetic pack containing normal and delta entries.
func buildDeltaPackTest(t *testing.T, specs []deltaPackTestSpec) ([]byte, []int64) {
	t.Helper()
	var pack bytes.Buffer
	pack.WriteString("PACK")
	binary.Write(&pack, binary.BigEndian, uint32(2))
	binary.Write(&pack, binary.BigEndian, uint32(len(specs)))

	offsets := make([]int64, len(specs))
	for i, spec := range specs {
		curOffset := int64(pack.Len())
		offsets[i] = curOffset
		pack.Write(encodePackTestEntryHeader(spec.typ, uint64(len(spec.data))))
		switch spec.typ {
		case packTypeOfsDelta:
			distance := uint64(curOffset - offsets[spec.baseIndex])
			pack.Write(encodeTestOfsDelta(distance))
		case packTypeRefDelta:
			pack.Write(spec.baseOID[:])
		}
		pack.Write(compressTestObject(t, spec.data))
	}
	sum := sha1.Sum(pack.Bytes())
	pack.Write(sum[:])
	return pack.Bytes(), offsets
}

// Verifies valid delta instruction application including copies and literals.
func TestApplyDelta(t *testing.T) {
	base := []byte("hello world\n")
	result, err := applyDelta(base, helloDeltaTest())
	if err != nil {
		t.Fatalf("applyDelta() error = %v", err)
	}
	if string(result) != "hello brave world\n" {
		t.Fatalf("applyDelta() = %q, want %q", result, "hello brave world\n")
	}

	t.Run("literal only", func(t *testing.T) {
		delta := literalDeltaTest(len(base), []byte("replacement"))
		got, err := applyDelta(base, delta)
		if err != nil {
			t.Fatalf("applyDelta() error = %v", err)
		}
		if string(got) != "replacement" {
			t.Fatalf("applyDelta() = %q, want replacement", got)
		}
	})

	t.Run("zero copy size means 65536", func(t *testing.T) {
		base := bytes.Repeat([]byte("A"), 70000)
		delta := append(encodeDeltaTestSize(uint64(len(base))), encodeDeltaTestSize(uint64(len(base)))...)
		// Copy 65536 bytes from offset 0 using the implicit zero size.
		delta = append(delta, 0x80)
		// Copy the remaining 4464 bytes from offset 65536: offset byte 2 = 1, size bytes 0x70,0x11.
		delta = append(delta, 0x80|0x04|0x10|0x20, 0x01, 0x70, 0x11)
		got, err := applyDelta(base, delta)
		if err != nil {
			t.Fatalf("applyDelta() error = %v", err)
		}
		if !bytes.Equal(got, base) {
			t.Fatalf("applyDelta() returned %d bytes, want %d", len(got), len(base))
		}
	})

	t.Run("empty target", func(t *testing.T) {
		delta := append(encodeDeltaTestSize(uint64(len(base))), encodeDeltaTestSize(0)...)
		got, err := applyDelta(base, delta)
		if err != nil {
			t.Fatalf("applyDelta() error = %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("applyDelta() = %q, want empty", got)
		}
	})
}

// Rejects malformed delta streams and invalid copy/literal instructions.
func TestApplyDeltaMalformed(t *testing.T) {
	base := []byte("hello world\n")
	header := func(source, target uint64) []byte {
		out := append(encodeDeltaTestSize(source), encodeDeltaTestSize(target)...)
		return out
	}
	tests := []struct {
		name  string
		delta []byte
	}{
		{name: "empty", delta: nil},
		{name: "truncated source size", delta: []byte{0x80}},
		{name: "source size mismatch", delta: append(encodeDeltaTestSize(3), encodeDeltaTestSize(0)...)},
		{name: "missing target size", delta: encodeDeltaTestSize(uint64(len(base)))},
		{name: "size varint overflow", delta: bytes.Repeat([]byte{0xff}, 11)},
		{name: "missing instruction", delta: header(uint64(len(base)), 1)},
		{name: "reserved command zero", delta: append(header(uint64(len(base)), 0), 0)},
		{name: "truncated literal", delta: append(header(uint64(len(base)), 3), 3, 'a')},
		{name: "literal exceeds target", delta: append(header(uint64(len(base)), 1), 2, 'a', 'b')},
		{name: "truncated copy offset", delta: append(header(uint64(len(base)), 1), 0x80|0x01)},
		{name: "truncated copy size", delta: append(header(uint64(len(base)), 1), 0x80|0x10)},
		{name: "copy exceeds base", delta: append(header(uint64(len(base)), 1), 0x80|0x01|0x10, 12, 1)},
		{name: "copy size exceeds base", delta: append(header(uint64(len(base)), 20), 0x80|0x10, 20)},
		{name: "copy exceeds target", delta: append(header(uint64(len(base)), 1), 0x80|0x10, 2)},
		{name: "trailing bytes", delta: append(header(uint64(len(base)), 0), 1, 'a')},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := applyDelta(base, tc.delta); !errors.Is(err, ErrInvalidObject) {
				t.Fatalf("applyDelta() error = %v, want ErrInvalidObject", err)
			}
		})
	}
}

// Verifies OFS_DELTA chains and REF_DELTA resolution from a loose base object.
func TestReadPackDeltaObjects(t *testing.T) {
	basePayload := []byte("hello world\n")
	targetPayload := []byte("hello brave world\n")
	finalPayload := []byte("HELLO brave world!\n")

	t.Run("ofs delta chain", func(t *testing.T) {
		specs := []deltaPackTestSpec{
			{typ: packTypeBlob, data: basePayload},
			{typ: packTypeOfsDelta, data: helloDeltaTest(), baseIndex: 0},
			{typ: packTypeOfsDelta, data: literalDeltaTest(len(targetPayload), finalPayload), baseIndex: 1},
		}
		packData, offsets := buildDeltaPackTest(t, specs)
		packPath := writePackTestFile(t, packData)

		gotType, gotData, err := readPackObjectAt(nil, packPath, offsets[0], 0)
		if err != nil || gotType != ObjectTypeBlob || !bytes.Equal(gotData, basePayload) {
			t.Fatalf("read base = %q, %q, %v", gotType, gotData, err)
		}
		gotType, gotData, err = readPackObjectAt(nil, packPath, offsets[1], 0)
		if err != nil || gotType != ObjectTypeBlob || !bytes.Equal(gotData, targetPayload) {
			t.Fatalf("read first delta = %q, %q, %v", gotType, gotData, err)
		}
		gotType, gotData, err = readPackObjectAt(nil, packPath, offsets[2], 0)
		if err != nil || gotType != ObjectTypeBlob || !bytes.Equal(gotData, finalPayload) {
			t.Fatalf("read second delta = %q, %q, %v", gotType, gotData, err)
		}
	})

	t.Run("ref delta from loose base", func(t *testing.T) {
		commonDir := t.TempDir()
		store := NewObjectStore(commonDir)
		baseOID := writeTestObject(t, filepath.Join(commonDir, "objects"), ObjectTypeBlob, basePayload)

		specs := []deltaPackTestSpec{
			{typ: packTypeRefDelta, data: helloDeltaTest(), baseOID: baseOID},
		}
		packData, offsets := buildDeltaPackTest(t, specs)
		packPath := writePackTestFile(t, packData)

		gotType, gotData, err := readPackObjectAt(store, packPath, offsets[0], 0)
		if err != nil {
			t.Fatalf("readPackObjectAt() error = %v", err)
		}
		if gotType != ObjectTypeBlob || !bytes.Equal(gotData, targetPayload) {
			t.Fatalf("readPackObjectAt() = %q, %q; want blob %q", gotType, gotData, targetPayload)
		}
	})

	t.Run("ref delta requires store", func(t *testing.T) {
		specs := []deltaPackTestSpec{
			{typ: packTypeRefDelta, data: helloDeltaTest(), baseOID: treeTestOID(0x55)},
		}
		packData, offsets := buildDeltaPackTest(t, specs)
		packPath := writePackTestFile(t, packData)
		if _, _, err := readPackObjectAt(nil, packPath, offsets[0], 0); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("readPackObjectAt() error = %v, want ErrInvalidObject", err)
		}
	})

	t.Run("ref delta missing base", func(t *testing.T) {
		commonDir := t.TempDir()
		store := NewObjectStore(commonDir)
		specs := []deltaPackTestSpec{
			{typ: packTypeRefDelta, data: helloDeltaTest(), baseOID: treeTestOID(0x66)},
		}
		packData, offsets := buildDeltaPackTest(t, specs)
		packPath := writePackTestFile(t, packData)
		if _, _, err := readPackObjectAt(store, packPath, offsets[0], 0); !errors.Is(err, ErrObjectNotFound) {
			t.Fatalf("readPackObjectAt() error = %v, want ErrObjectNotFound", err)
		}
	})
}

// Verifies delta chain depth limiting and malformed delta entry headers.
func TestReadPackDeltaErrors(t *testing.T) {
	t.Run("depth limit", func(t *testing.T) {
		delta := literalDeltaTest(1, []byte("x"))
		specs := []deltaPackTestSpec{{typ: packTypeBlob, data: []byte("x")}}
		for i := 0; i < maxDeltaDepth+1; i++ {
			specs = append(specs, deltaPackTestSpec{typ: packTypeOfsDelta, data: delta, baseIndex: len(specs) - 1})
		}
		packData, offsets := buildDeltaPackTest(t, specs)
		packPath := writePackTestFile(t, packData)

		if _, _, err := readPackObjectAt(nil, packPath, offsets[maxDeltaDepth], 0); err != nil {
			t.Fatalf("read at max depth error = %v", err)
		}
		if _, _, err := readPackObjectAt(nil, packPath, offsets[maxDeltaDepth+1], 0); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("read beyond max depth error = %v, want ErrInvalidObject", err)
		}
	})

	t.Run("malformed ofs delta base offset", func(t *testing.T) {
		header := encodePackTestEntryHeader(packTypeOfsDelta, 0)
		tests := [][]byte{
			header, // missing relative offset
			append(append([]byte(nil), header...), 0x00), // zero distance
			append(append([]byte(nil), header...), 0x80), // truncated relative offset
			append(append([]byte(nil), header...), 0x0c), // points before pack header
		}
		for i, content := range tests {
			path := writePackTestFile(t, buildRawPackTest(2, content))
			if _, _, err := readPackObjectAt(nil, path, packHeaderSize, 0); !errors.Is(err, ErrInvalidObject) {
				t.Fatalf("case %d error = %v, want ErrInvalidObject", i, err)
			}
		}
	})

	t.Run("truncated ref delta base oid", func(t *testing.T) {
		content := append(encodePackTestEntryHeader(packTypeRefDelta, 0), bytes.Repeat([]byte{0x11}, 19)...)
		path := writePackTestFile(t, buildRawPackTest(2, content))
		if _, _, err := readPackObjectAt(nil, path, packHeaderSize, 0); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("readPackObjectAt() error = %v, want ErrInvalidObject", err)
		}
	})

	t.Run("malformed delta payload", func(t *testing.T) {
		specs := []deltaPackTestSpec{
			{typ: packTypeBlob, data: []byte("base")},
			{typ: packTypeOfsDelta, data: []byte{99, 1, 1, 'x'}, baseIndex: 0},
		}
		packData, offsets := buildDeltaPackTest(t, specs)
		packPath := writePackTestFile(t, packData)
		if _, _, err := readPackObjectAt(nil, packPath, offsets[1], 0); !errors.Is(err, ErrInvalidObject) {
			t.Fatalf("readPackObjectAt() error = %v, want ErrInvalidObject", err)
		}
	})
}

// Builds a repository with enough similar history to produce pack deltas.
func buildDeltaGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "hold@example.com")
	runGit(t, repo, "config", "user.name", "Hold Test")

	for version := 0; version < 3; version++ {
		for file := 0; file < 6; file++ {
			var content strings.Builder
			for line := 0; line < 200; line++ {
				value := line
				if version > 0 && line == version*17 {
					value += version * 1000
				}
				fmt.Fprintf(&content, "file %d line %d common repeated payload %d\n", file, line, value)
			}
			writeFile(t, filepath.Join(repo, "dir", fmt.Sprintf("file-%d.txt", file)), content.String())
		}
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-q", "-m", fmt.Sprintf("version %d", version))
	}
	return repo
}

// Returns whether any pack entry in the loaded indexes has the given raw type.
func packHasEntryType(t *testing.T, indexes []*packIndex, want byte) bool {
	t.Helper()
	for _, idx := range indexes {
		file, err := os.Open(idx.packPath)
		if err != nil {
			t.Fatal(err)
		}
		stat, err := file.Stat()
		if err != nil {
			file.Close()
			t.Fatal(err)
		}
		for _, offset := range idx.offsets {
			entry, err := readPackEntryAt(file, stat.Size(), offset, idx.packPath)
			if err != nil {
				file.Close()
				t.Fatalf("readPackEntryAt(%s, %d) error = %v", idx.packPath, offset, err)
			}
			if entry.typ == want {
				file.Close()
				return true
			}
		}
		file.Close()
	}
	return false
}

// Verifies packed object loading and staged diff against git with delta packs.
func TestPackedObjectStoreDifferentialWithGit(t *testing.T) {
	requireGit(t)

	tests := []struct {
		name         string
		useRefDelta  bool
		wantPackType byte
	}{
		{name: "ofs delta", useRefDelta: false, wantPackType: packTypeOfsDelta},
		{name: "ref delta", useRefDelta: true, wantPackType: packTypeRefDelta},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := buildDeltaGitRepo(t)
			if tc.useRefDelta {
				runGit(t, repo, "config", "repack.useDeltaBaseOffset", "false")
			}
			runGit(t, repo, "repack", "-adfq", "--window=10", "--depth=50")
			runGit(t, repo, "prune-packed", "-q")

			info, err := Resolve(repo)
			if err != nil {
				t.Fatalf("Resolve() error = %v", err)
			}
			objectsDir := filepath.Join(info.CommonDir, "objects")
			indexes, err := loadPackIndexes(objectsDir)
			if err != nil {
				t.Fatalf("loadPackIndexes() error = %v", err)
			}
			if len(indexes) == 0 {
				t.Fatal("loadPackIndexes() found no packs")
			}
			if !packHasEntryType(t, indexes, tc.wantPackType) {
				t.Fatalf("pack has no raw entry type %d", tc.wantPackType)
			}

			store := NewObjectStore(info.CommonDir)
			for _, idx := range indexes {
				for _, oid := range idx.oids {
					hexID := fmt.Sprintf("%x", oid[:])
					loosePath := filepath.Join(objectsDir, hexID[:2], hexID[2:])
					if _, err := os.Stat(loosePath); err == nil {
						t.Fatalf("object %s is still loose; pack path was not exercised", hexID)
					}

					gotType, gotData, err := store.ReadObject(oid)
					if err != nil {
						t.Fatalf("ReadObject(%s) error = %v", hexID, err)
					}
					gitType := strings.TrimSpace(string(runGitOutput(t, repo, "cat-file", "-t", hexID)))
					if string(gotType) != gitType {
						t.Fatalf("ReadObject(%s) type = %q, git reports %q", hexID, gotType, gitType)
					}
					wantData := runGitOutput(t, repo, "cat-file", gitType, hexID)
					if !bytes.Equal(gotData, wantData) {
						t.Fatalf("ReadObject(%s) payload mismatch: got %d bytes, want %d", hexID, len(gotData), len(wantData))
					}
				}
			}

			// Confirm the staged diff layer resolves HEAD through packed objects.
			writeFile(t, filepath.Join(repo, "dir", "file-0.txt"), "changed\n")
			runGit(t, repo, "add", "dir/file-0.txt")
			staged, err := ReadStagedChanges(info)
			if err != nil {
				t.Fatalf("ReadStagedChanges() error = %v", err)
			}
			if len(staged.Changes) != 1 || staged.Changes[0].Path != "dir/file-0.txt" || staged.Changes[0].Kind != StagedModified {
				t.Fatalf("ReadStagedChanges() = %+v, want modified dir/file-0.txt", staged)
			}
		})
	}
}
