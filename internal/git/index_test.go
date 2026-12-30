/*
Package git tests cover index parsing for versions 2, 3, and 4, extensions,
checksum validation, malformed inputs, and differential checks against Git.
*/
package git

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type indexTestEntry struct {
	path          string
	flags         uint16
	extended      bool
	extendedFlags uint16
	mode          uint32
	sha1          [20]byte
	ctimeSec      uint32
	ctimeNano     uint32
	mtimeSec      uint32
	mtimeNano     uint32
	dev           uint32
	ino           uint32
	uid           uint32
	gid           uint32
	size          uint32
}

// Creates a default index entry fixture for the given path.
func testEntry(path string) indexTestEntry {
	return indexTestEntry{
		path: path,
		mode: 0o100644,
		sha1: sha1.Sum([]byte(path)),
	}
}

type indexTestExtension struct {
	signature string
	data      []byte
}

// Appends a valid SHA-1 checksum to an index body.
func sealTestIndex(body []byte) []byte {
	out := make([]byte, len(body)+indexChecksumSize)
	copy(out, body)
	sum := sha1.Sum(body)
	copy(out[len(body):], sum[:])
	return out
}

// Wraps a body in a synthetic index header and checksum.
func rawTestIndex(version, count uint32, body []byte) []byte {
	header := make([]byte, indexHeaderSize)
	copy(header[:4], "DIRC")
	binary.BigEndian.PutUint32(header[4:8], version)
	binary.BigEndian.PutUint32(header[8:12], count)
	return sealTestIndex(append(header, body...))
}

// Builds a complete synthetic index for the given version and contents.
func buildTestIndex(version uint32, entries []indexTestEntry, extensions []indexTestExtension) []byte {
	body := make([]byte, 0, 128)
	previousPath := ""
	for _, entry := range entries {
		body = append(body, encodeTestEntry(version, entry, previousPath)...)
		previousPath = entry.path
	}
	for _, ext := range extensions {
		if len(ext.signature) != 4 {
			panic("test extension signature must be 4 bytes")
		}
		header := make([]byte, 8)
		copy(header[:4], ext.signature)
		binary.BigEndian.PutUint32(header[4:8], uint32(len(ext.data)))
		body = append(body, header...)
		body = append(body, ext.data...)
	}
	return rawTestIndex(version, uint32(len(entries)), body)
}

// Encodes one test entry, including v4 prefix compression and v2/v3 padding.
func encodeTestEntry(version uint32, entry indexTestEntry, previousPath string) []byte {
	buf := make([]byte, indexFixedEntrySize)
	binary.BigEndian.PutUint32(buf[0:4], entry.ctimeSec)
	binary.BigEndian.PutUint32(buf[4:8], entry.ctimeNano)
	binary.BigEndian.PutUint32(buf[8:12], entry.mtimeSec)
	binary.BigEndian.PutUint32(buf[12:16], entry.mtimeNano)
	binary.BigEndian.PutUint32(buf[16:20], entry.dev)
	binary.BigEndian.PutUint32(buf[20:24], entry.ino)
	binary.BigEndian.PutUint32(buf[24:28], entry.mode)
	binary.BigEndian.PutUint32(buf[28:32], entry.uid)
	binary.BigEndian.PutUint32(buf[32:36], entry.gid)
	binary.BigEndian.PutUint32(buf[36:40], entry.size)
	copy(buf[40:60], entry.sha1[:])

	flags := entry.flags
	if entry.extended {
		flags |= entryFlagExtended
	}
	nameLen := len(entry.path)
	if nameLen > int(entryFlagNameLenMask) {
		nameLen = int(entryFlagNameLenMask)
	}
	flags |= uint16(nameLen)
	binary.BigEndian.PutUint16(buf[60:62], flags)

	if entry.extended {
		extended := make([]byte, 2)
		binary.BigEndian.PutUint16(extended, entry.extendedFlags)
		buf = append(buf, extended...)
	}

	if version == 4 {
		common := commonPrefixLen(previousPath, entry.path)
		remove := len(previousPath) - common
		buf = append(buf, encodeTestVarint(uint64(remove))...)
		buf = append(buf, entry.path[common:]...)
		buf = append(buf, 0)
		return buf
	}

	buf = append(buf, entry.path...)
	buf = append(buf, 0)
	for len(buf)%8 != 0 {
		buf = append(buf, 0)
	}
	return buf
}

// Returns the length of the common prefix shared by two pathnames.
func commonPrefixLen(a, b string) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	return i
}

// Encodes a value using Git's variable-width integer encoding.
func encodeTestVarint(value uint64) []byte {
	out := []byte{byte(value & 0x7f)}
	for value >>= 7; value > 0; value >>= 7 {
		value--
		out = append(out, byte(0x80|(value&0x7f)))
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// Applies a mutation to an index body and recomputes its checksum.
func mutateTestIndex(data []byte, mutate func(body []byte)) []byte {
	body := append([]byte(nil), data[:len(data)-indexChecksumSize]...)
	mutate(body)
	return sealTestIndex(body)
}

// Verifies varint decoding, round trips, truncation, and overflow handling.
func TestDecodeVarint(t *testing.T) {
	tests := []struct {
		name      string
		data      []byte
		wantValue uint64
		wantBytes int
	}{
		{name: "zero", data: []byte{0x00}, wantValue: 0, wantBytes: 1},
		{name: "max one byte", data: []byte{0x7f}, wantValue: 127, wantBytes: 1},
		{name: "128", data: []byte{0x80, 0x00}, wantValue: 128, wantBytes: 2},
		{name: "255", data: []byte{0x80, 0x7f}, wantValue: 255, wantBytes: 2},
		{name: "256", data: []byte{0x81, 0x00}, wantValue: 256, wantBytes: 2},
		{name: "16384", data: []byte{0xff, 0x00}, wantValue: 16384, wantBytes: 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			value, n, err := decodeVarint(tc.data)
			if err != nil {
				t.Fatalf("decodeVarint() error = %v", err)
			}
			if value != tc.wantValue || n != tc.wantBytes {
				t.Fatalf("decodeVarint() = %d, %d; want %d, %d", value, n, tc.wantValue, tc.wantBytes)
			}
		})
	}

	t.Run("round trips encoded values", func(t *testing.T) {
		values := []uint64{0, 1, 127, 128, 129, 255, 256, 16383, 16384, 1 << 20, 1 << 40}
		for _, want := range values {
			encoded := encodeTestVarint(want)
			got, n, err := decodeVarint(encoded)
			if err != nil {
				t.Fatalf("decodeVarint(%d) error = %v", want, err)
			}
			if got != want || n != len(encoded) {
				t.Fatalf("decodeVarint(%d) = %d, %d (len %d)", want, got, n, len(encoded))
			}
		}
	})

	errorCases := [][]byte{
		nil,
		{0x80},
		{0x80, 0x80},
		bytes.Repeat([]byte{0xff}, 12),
	}
	for _, data := range errorCases {
		if _, _, err := decodeVarint(data); !errors.Is(err, ErrInvalidIndex) {
			t.Fatalf("decodeVarint(%x) error = %v, want ErrInvalidIndex", data, err)
		}
	}
}

// Covers minimal valid indexes and malformed header/checksum inputs.
func TestParseIndexMinimalAndHeader(t *testing.T) {
	valid := rawTestIndex(2, 0, nil)
	got, err := ParseIndex(valid)
	if err != nil {
		t.Fatalf("ParseIndex() error = %v", err)
	}
	if got.Version != 2 || len(got.Entries) != 0 || len(got.Extensions) != 0 {
		t.Fatalf("ParseIndex() = %+v, want minimal version 2 index", got)
	}
	if got.Checksum != sha1.Sum(valid[:len(valid)-indexChecksumSize]) {
		t.Fatalf("Checksum = %x, want trailing SHA-1", got.Checksum)
	}

	tests := []struct {
		name string
		data []byte
	}{
		{name: "empty", data: nil},
		{name: "partial signature", data: []byte("DIR")},
		{name: "truncated header", data: valid[:11]},
		{
			name: "invalid signature",
			data: mutateTestIndex(valid, func(body []byte) {
				body[0] = 'X'
			}),
		},
		{
			name: "version 1",
			data: mutateTestIndex(valid, func(body []byte) {
				binary.BigEndian.PutUint32(body[4:8], 1)
			}),
		},
		{
			name: "version 5",
			data: mutateTestIndex(valid, func(body []byte) {
				binary.BigEndian.PutUint32(body[4:8], 5)
			}),
		},
		{name: "truncated checksum", data: valid[:len(valid)-1]},
		{name: "header without checksum", data: valid[:indexHeaderSize]},
		{
			name: "checksum mismatch",
			data: func() []byte {
				mutated := append([]byte(nil), valid...)
				mutated[len(mutated)-1] ^= 0xff
				return mutated
			}(),
		},
		{
			name: "unreasonable entry count",
			data: rawTestIndex(2, ^uint32(0), nil),
		},
		{
			name: "entry count exceeds body",
			data: rawTestIndex(2, 1, make([]byte, indexMinEntrySize-1)),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseIndex(tc.data); !errors.Is(err, ErrInvalidIndex) {
				t.Fatalf("ParseIndex() error = %v, want ErrInvalidIndex", err)
			}
		})
	}
}

// Checks all fixed entry fields and flags parse correctly for version 2.
func TestParseIndexV2EntryFields(t *testing.T) {
	entry := indexTestEntry{
		path:      "dir/file.txt",
		flags:     0x8000 | 0x1000,
		mode:      0o100755,
		sha1:      [20]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20},
		ctimeSec:  100,
		ctimeNano: 101,
		mtimeSec:  102,
		mtimeNano: 103,
		dev:       104,
		ino:       105,
		uid:       106,
		gid:       107,
		size:      108,
	}
	data := buildTestIndex(2, []indexTestEntry{entry}, nil)

	got, err := ParseIndex(data)
	if err != nil {
		t.Fatalf("ParseIndex() error = %v", err)
	}
	if got.Version != 2 || len(got.Entries) != 1 {
		t.Fatalf("ParseIndex() = version %d, %d entries", got.Version, len(got.Entries))
	}
	want := IndexEntry{
		CTimeSec:      entry.ctimeSec,
		CTimeNano:     entry.ctimeNano,
		MTimeSec:      entry.mtimeSec,
		MTimeNano:     entry.mtimeNano,
		Dev:           entry.dev,
		Ino:           entry.ino,
		Mode:          entry.mode,
		UID:           entry.uid,
		GID:           entry.gid,
		Size:          entry.size,
		SHA1:          entry.sha1,
		Flags:         entry.flags | uint16(len(entry.path)),
		ExtendedFlags: 0,
		Path:          entry.path,
	}
	if got.Entries[0] != want {
		t.Fatalf("entry = %+v, want %+v", got.Entries[0], want)
	}
}

// Verifies multiple entries across every entry-padding length.
func TestParseIndexMultipleEntriesAndPadding(t *testing.T) {
	var entries []indexTestEntry
	for _, path := range []string{"a", "ab", "abc", "abcd", "abcde", "abcdef", "abcdefg", "abcdefgh", "dir/file.txt"} {
		entry := testEntry(path)
		entry.mode = 0o100755
		entries = append(entries, entry)
	}

	got, err := ParseIndex(buildTestIndex(2, entries, nil))
	if err != nil {
		t.Fatalf("ParseIndex() error = %v", err)
	}
	if len(got.Entries) != len(entries) {
		t.Fatalf("len(Entries) = %d, want %d", len(got.Entries), len(entries))
	}
	for i, want := range entries {
		if got.Entries[i].Path != want.path {
			t.Fatalf("entry %d path = %q, want %q", i, got.Entries[i].Path, want.path)
		}
		if got.Entries[i].SHA1 != want.sha1 || got.Entries[i].Mode != want.mode {
			t.Fatalf("entry %d metadata = %+v, want sha1/mode from %+v", i, got.Entries[i], want)
		}
	}
}

// Ensures version 3 extended flags are decoded and preserved.
func TestParseIndexV3ExtendedFlags(t *testing.T) {
	entries := []indexTestEntry{
		func() indexTestEntry {
			e := testEntry("a")
			e.extended = true
			e.extendedFlags = entryExtFlagSkipWorktree
			e.flags = 0x8000
			return e
		}(),
		func() indexTestEntry {
			e := testEntry("dir/file.txt")
			e.extended = true
			e.extendedFlags = entryExtFlagSkipWorktree | entryExtFlagIntentToAdd
			return e
		}(),
		testEntry("z"),
	}

	got, err := ParseIndex(buildTestIndex(3, entries, nil))
	if err != nil {
		t.Fatalf("ParseIndex() error = %v", err)
	}
	if got.Version != 3 || len(got.Entries) != len(entries) {
		t.Fatalf("ParseIndex() = version %d, %d entries", got.Version, len(got.Entries))
	}
	for i, want := range entries {
		if got.Entries[i].Path != want.path {
			t.Fatalf("entry %d path = %q, want %q", i, got.Entries[i].Path, want.path)
		}
		if got.Entries[i].ExtendedFlags != want.extendedFlags {
			t.Fatalf("entry %d extended flags = 0x%04x, want 0x%04x", i, got.Entries[i].ExtendedFlags, want.extendedFlags)
		}
	}
}

// Verifies version 4 prefix-compressed path reconstruction and extended flags.
func TestParseIndexV4Paths(t *testing.T) {
	duplicate := testEntry("d/sub")
	duplicate.flags = 0x2000 // stage 2
	entries := []indexTestEntry{
		testEntry("a"),
		testEntry("ab"),
		testEntry("abc"),
		testEntry("b"),
		testEntry(strings.Repeat("c", 200) + "z"),
		testEntry("d"),
		testEntry("d/sub"),
		duplicate,
	}
	entries[2].extended = true
	entries[2].extendedFlags = entryExtFlagSkipWorktree

	data := buildTestIndex(4, entries, nil)
	got, err := ParseIndex(data)
	if err != nil {
		t.Fatalf("ParseIndex() error = %v", err)
	}
	if got.Version != 4 || len(got.Entries) != len(entries) {
		t.Fatalf("ParseIndex() = version %d, %d entries", got.Version, len(got.Entries))
	}
	for i, want := range entries {
		if got.Entries[i].Path != want.path {
			t.Fatalf("entry %d path = %q, want %q", i, got.Entries[i].Path, want.path)
		}
		if got.Entries[i].ExtendedFlags != want.extendedFlags {
			t.Fatalf("entry %d extended flags = 0x%04x, want 0x%04x", i, got.Entries[i].ExtendedFlags, want.extendedFlags)
		}
	}
}

// Rejects invalid version 4 prefix encodings and prefix lengths.
func TestParseIndexV4MalformedPrefixes(t *testing.T) {
	t.Run("first entry prefix exceeds empty previous path", func(t *testing.T) {
		valid := buildTestIndex(4, []indexTestEntry{testEntry("abc")}, nil)
		data := mutateTestIndex(valid, func(body []byte) {
			body[indexHeaderSize+indexFixedEntrySize] = 3
		})
		if _, err := ParseIndex(data); !errors.Is(err, ErrInvalidIndex) {
			t.Fatalf("ParseIndex() error = %v, want ErrInvalidIndex", err)
		}
	})

	t.Run("second entry prefix exceeds previous path", func(t *testing.T) {
		valid := buildTestIndex(4, []indexTestEntry{testEntry("a"), testEntry("b")}, nil)
		firstLen := indexFixedEntrySize + 1 + len("a") + 1
		secondStart := indexHeaderSize + firstLen
		data := mutateTestIndex(valid, func(body []byte) {
			body[secondStart+indexFixedEntrySize] = 2
		})
		if _, err := ParseIndex(data); !errors.Is(err, ErrInvalidIndex) {
			t.Fatalf("ParseIndex() error = %v, want ErrInvalidIndex", err)
		}
	})

	t.Run("truncated varint", func(t *testing.T) {
		body := make([]byte, indexMinEntrySize)
		body[indexFixedEntrySize] = 0x80
		body[indexFixedEntrySize+1] = 0x80
		if _, err := ParseIndex(rawTestIndex(4, 1, body)); !errors.Is(err, ErrInvalidIndex) {
			t.Fatalf("ParseIndex() error = %v, want ErrInvalidIndex", err)
		}
	})

	t.Run("overflowing varint", func(t *testing.T) {
		body := make([]byte, indexFixedEntrySize)
		body = append(body, bytes.Repeat([]byte{0xff}, 12)...)
		if _, err := ParseIndex(rawTestIndex(4, 1, body)); !errors.Is(err, ErrInvalidIndex) {
			t.Fatalf("ParseIndex() error = %v, want ErrInvalidIndex", err)
		}
	})

	t.Run("missing suffix terminator", func(t *testing.T) {
		valid := buildTestIndex(4, []indexTestEntry{testEntry("abc")}, nil)
		nulOffset := indexHeaderSize + indexFixedEntrySize + 1 + len("abc")
		data := mutateTestIndex(valid, func(body []byte) {
			body[nulOffset] = 'x'
		})
		if _, err := ParseIndex(data); !errors.Is(err, ErrInvalidIndex) {
			t.Fatalf("ParseIndex() error = %v, want ErrInvalidIndex", err)
		}
	})
}

// Covers malformed entries, path lengths, padding, and extended flags.
func TestParseIndexInvalidEntries(t *testing.T) {
	validPath := buildTestIndex(2, []indexTestEntry{testEntry("ab")}, nil)
	pathOffset := indexHeaderSize + indexFixedEntrySize
	nulOffset := pathOffset + len("ab")
	paddingOffset := pathOffset + len("ab") + 1

	tests := []struct {
		name string
		data []byte
	}{
		{
			name: "missing NUL terminator",
			data: mutateTestIndex(validPath, func(body []byte) {
				body[nulOffset] = 'x'
			}),
		},
		{
			name: "non-zero padding",
			data: mutateTestIndex(validPath, func(body []byte) {
				body[paddingOffset] = 1
			}),
		},
		{
			name: "truncated pathname padding",
			data: rawTestIndex(2, 1, encodeTestEntry(2, testEntry("ab"), "")[:indexFixedEntrySize+3]),
		},
		{
			name: "truncated entry",
			data: rawTestIndex(2, 1, make([]byte, indexFixedEntrySize-1)),
		},
		{
			name: "empty pathname",
			data: rawTestIndex(2, 1, make([]byte, indexMinEntrySize)),
		},
		{
			name: "name length mismatch",
			data: mutateTestIndex(validPath, func(body []byte) {
				flags := binary.BigEndian.Uint16(body[indexHeaderSize+60 : indexHeaderSize+62])
				flags = (flags &^ entryFlagNameLenMask) | 3
				binary.BigEndian.PutUint16(body[indexHeaderSize+60:indexHeaderSize+62], flags)
			}),
		},
		{
			name: "extended flag in version 2",
			data: buildTestIndex(2, []indexTestEntry{
				func() indexTestEntry {
					e := testEntry("a")
					e.extended = true
					return e
				}(),
			}, nil),
		},
		{
			name: "invalid extended flags",
			data: buildTestIndex(3, []indexTestEntry{
				func() indexTestEntry {
					e := testEntry("a")
					e.extended = true
					e.extendedFlags = 0x0001
					return e
				}(),
			}, nil),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseIndex(tc.data); !errors.Is(err, ErrInvalidIndex) {
				t.Fatalf("ParseIndex() error = %v, want ErrInvalidIndex", err)
			}
		})
	}
}

// Verifies optional extensions are preserved and payloads are copied.
func TestParseIndexExtensions(t *testing.T) {
	extensions := []indexTestExtension{
		{signature: "TREE", data: []byte{1, 2, 3}},
		{signature: "ZZZZ", data: []byte("optional payload")},
		{signature: "EMPT", data: nil},
	}
	data := buildTestIndex(2, []indexTestEntry{testEntry("a")}, extensions)
	got, err := ParseIndex(data)
	if err != nil {
		t.Fatalf("ParseIndex() error = %v", err)
	}
	if len(got.Extensions) != len(extensions) {
		t.Fatalf("len(Extensions) = %d, want %d", len(got.Extensions), len(extensions))
	}
	for i, want := range extensions {
		if got.Extensions[i].Signature != want.signature {
			t.Fatalf("extension %d signature = %q, want %q", i, got.Extensions[i].Signature, want.signature)
		}
		if !bytes.Equal(got.Extensions[i].Data, want.data) {
			t.Fatalf("extension %d data = %x, want %x", i, got.Extensions[i].Data, want.data)
		}
	}

	// Parsed extension payloads must not alias the caller's buffer.
	firstPayloadOffset := indexHeaderSize + indexMinEntrySize + 8
	data[firstPayloadOffset] ^= 0xff
	if got.Extensions[0].Data[0] != 1 {
		t.Fatalf("extension data aliases input buffer: got %x", got.Extensions[0].Data)
	}
}

// Rejects malformed, oversized, and mandatory extensions.
func TestParseIndexInvalidExtensions(t *testing.T) {
	entryBytes := encodeTestEntry(2, testEntry("a"), "")
	withExtension := func(headerAndPayload []byte) []byte {
		body := append(append([]byte(nil), entryBytes...), headerAndPayload...)
		return rawTestIndex(2, 1, body)
	}
	extHeader := func(signature string, size uint32) []byte {
		header := make([]byte, 8)
		copy(header[:4], signature)
		binary.BigEndian.PutUint32(header[4:8], size)
		return header
	}

	tests := []struct {
		name string
		data []byte
	}{
		{
			name: "truncated extension header",
			data: func() []byte {
				body := append(append([]byte(nil), entryBytes...), []byte("TREE")...)
				return rawTestIndex(2, 1, body)
			}(),
		},
		{
			name: "extension size exceeds remaining data",
			data: withExtension(append(extHeader("TREE", 100), 1, 2, 3)),
		},
		{
			name: "unknown mandatory extension",
			data: withExtension(extHeader("abcd", 0)),
		},
		{
			name: "known mandatory extension",
			data: withExtension(extHeader("link", 0)),
		},
		{
			name: "invalid extension signature",
			data: withExtension(extHeader("1234", 0)),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseIndex(tc.data); !errors.Is(err, ErrInvalidIndex) {
				t.Fatalf("ParseIndex() error = %v, want ErrInvalidIndex", err)
			}
		})
	}
}

// Covers index file loading, missing files, and invalid index paths.
func TestReadIndex(t *testing.T) {
	gitDir := t.TempDir()
	data := buildTestIndex(2, []indexTestEntry{testEntry("a")}, nil)
	if err := os.WriteFile(filepath.Join(gitDir, "index"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := ReadIndex(gitDir)
	if err != nil {
		t.Fatalf("ReadIndex() error = %v", err)
	}
	if got.Version != 2 || len(got.Entries) != 1 || got.Entries[0].Path != "a" {
		t.Fatalf("ReadIndex() = %+v", got)
	}

	t.Run("missing index", func(t *testing.T) {
		if _, err := ReadIndex(t.TempDir()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("ReadIndex() error = %v, want os.ErrNotExist", err)
		}
	})

	t.Run("invalid index", func(t *testing.T) {
		badDir := t.TempDir()
		bad := append([]byte(nil), data...)
		bad[len(bad)-1] ^= 0xff
		if err := os.WriteFile(filepath.Join(badDir, "index"), bad, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadIndex(badDir); !errors.Is(err, ErrInvalidIndex) {
			t.Fatalf("ReadIndex() error = %v, want ErrInvalidIndex", err)
		}
	})
}

// Skips the test when the git executable is unavailable.
func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
}

// Runs a git command in dir with isolated configuration and returns output.
func runGit(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return out
}

// Compares parsed indexes against Git for versions 2, 3, and 4.
func TestParseIndexDifferentialWithGit(t *testing.T) {
	requireGit(t)

	tests := []struct {
		name     string
		version  uint32
		extended bool
	}{
		{name: "version 2", version: 2},
		{name: "version 3", version: 3, extended: true},
		{name: "version 4", version: 4, extended: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			runGit(t, repo, "init", "-q")
			writeFile(t, filepath.Join(repo, "a"), "a\n")
			writeFile(t, filepath.Join(repo, "dir", "alpha.txt"), "alpha\n")
			writeFile(t, filepath.Join(repo, "dir", "alpine.txt"), "alpine\n")
			writeFile(t, filepath.Join(repo, "z-long-name.txt"), "z\n")
			runGit(t, repo, "add", ".")
			if tc.extended {
				runGit(t, repo, "update-index", "--skip-worktree", "a")
			}
			runGit(t, repo, "update-index", "--index-version", strconv.Itoa(int(tc.version)))
			runGit(t, repo, "write-tree")

			versionOutput := strings.TrimSpace(string(runGit(t, repo, "update-index", "--show-index-version")))
			if versionOutput != strconv.Itoa(int(tc.version)) {
				t.Fatalf("git reports index version %q, want %d", versionOutput, tc.version)
			}

			raw, err := os.ReadFile(filepath.Join(repo, ".git", "index"))
			if err != nil {
				t.Fatal(err)
			}
			got, err := ParseIndex(raw)
			if err != nil {
				t.Fatalf("ParseIndex() error = %v", err)
			}
			if got.Version != tc.version {
				t.Fatalf("Version = %d, want %d", got.Version, tc.version)
			}

			records := bytes.Split(runGit(t, repo, "ls-files", "--stage", "-z"), []byte{0})
			if len(records) > 0 && len(records[len(records)-1]) == 0 {
				records = records[:len(records)-1]
			}
			if len(records) != len(got.Entries) {
				t.Fatalf("entry count = %d, git reports %d", len(got.Entries), len(records))
			}

			for i, record := range records {
				parts := bytes.SplitN(record, []byte{'\t'}, 2)
				if len(parts) != 2 {
					t.Fatalf("git ls-files record %q missing tab", record)
				}
				fields := bytes.Fields(parts[0])
				if len(fields) != 3 {
					t.Fatalf("git ls-files record %q has %d fields", record, len(fields))
				}
				mode, err := strconv.ParseUint(string(fields[0]), 8, 32)
				if err != nil {
					t.Fatalf("parse mode %q: %v", fields[0], err)
				}
				stage, err := strconv.Atoi(string(fields[2]))
				if err != nil {
					t.Fatalf("parse stage %q: %v", fields[2], err)
				}

				entry := got.Entries[i]
				if entry.Path != string(parts[1]) {
					t.Fatalf("entry %d path = %q, git reports %q", i, entry.Path, parts[1])
				}
				if uint32(mode) != entry.Mode {
					t.Fatalf("entry %d mode = %o, git reports %o", i, entry.Mode, mode)
				}
				if hex.EncodeToString(entry.SHA1[:]) != string(fields[1]) {
					t.Fatalf("entry %d sha1 = %x, git reports %s", i, entry.SHA1, fields[1])
				}
				if gotStage := int((entry.Flags >> 12) & 0x3); gotStage != stage {
					t.Fatalf("entry %d stage = %d, git reports %d", i, gotStage, stage)
				}
				if tc.extended && entry.Path == "a" && entry.ExtendedFlags&entryExtFlagSkipWorktree == 0 {
					t.Fatalf("entry %d skip-worktree flag missing: 0x%04x", i, entry.ExtendedFlags)
				}
			}

			foundTree := false
			for _, ext := range got.Extensions {
				if ext.Signature == "TREE" && len(ext.Data) > 0 {
					foundTree = true
				}
			}
			if !foundTree {
				t.Fatalf("TREE extension not found in parsed extensions: %+v", got.Extensions)
			}
		})
	}
}

// Verifies ReadIndex loads the per-worktree index for linked worktrees.
func TestReadIndexFromWorktree(t *testing.T) {
	requireGit(t)

	main := filepath.Join(t.TempDir(), "main")
	if err := os.MkdirAll(main, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, main, "init", "-q")
	runGit(t, main, "config", "user.email", "hold@example.com")
	runGit(t, main, "config", "user.name", "Hold Test")
	writeFile(t, filepath.Join(main, "base.txt"), "base\n")
	runGit(t, main, "add", "base.txt")
	runGit(t, main, "commit", "-q", "-m", "base")

	wantWT := filepath.Join(t.TempDir(), "worktree")
	runGit(t, main, "worktree", "add", "-q", wantWT, "-b", "worktree-branch")
	writeFile(t, filepath.Join(wantWT, "only-wt.txt"), "wt\n")
	runGit(t, wantWT, "add", "only-wt.txt")

	info, err := Resolve(wantWT)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	got, err := ReadIndex(info.GitDir)
	if err != nil {
		t.Fatalf("ReadIndex() error = %v", err)
	}

	paths := make(map[string]bool, len(got.Entries))
	for _, entry := range got.Entries {
		paths[entry.Path] = true
	}
	if !paths["base.txt"] || !paths["only-wt.txt"] {
		t.Fatalf("worktree index paths = %v, want base.txt and only-wt.txt", paths)
	}
}
