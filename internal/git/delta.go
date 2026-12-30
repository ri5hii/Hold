/*
Package git reads Git objects without invoking the git binary.

This file applies Git pack delta instructions to base object payloads.
*/
package git

import (
	"fmt"
	"math"
)

const maxDeltaPrealloc = 1 << 20

// Applies a Git delta buffer to a base payload and returns the reconstructed bytes.
func applyDelta(base, delta []byte) ([]byte, error) {
	pos := 0
	sourceSize, err := readDeltaSize(delta, &pos)
	if err != nil {
		return nil, fmt.Errorf("delta source size: %w", err)
	}
	if sourceSize != uint64(len(base)) {
		return nil, fmt.Errorf("%w: delta source size %d does not match base size %d", ErrInvalidObject, sourceSize, len(base))
	}

	targetSize, err := readDeltaSize(delta, &pos)
	if err != nil {
		return nil, fmt.Errorf("delta target size: %w", err)
	}
	maxInt := uint64(^uint(0) >> 1)
	if targetSize > maxInt {
		return nil, fmt.Errorf("%w: delta target size %d exceeds supported range", ErrInvalidObject, targetSize)
	}
	target := int(targetSize)
	initialCapacity := target
	if initialCapacity > maxDeltaPrealloc {
		initialCapacity = maxDeltaPrealloc
	}
	result := make([]byte, 0, initialCapacity)

	for len(result) < target {
		if pos >= len(delta) {
			return nil, fmt.Errorf("%w: truncated delta instructions", ErrInvalidObject)
		}
		command := delta[pos]
		pos++

		if command&0x80 != 0 {
			var copyOffset, copySize uint64
			if command&0x01 != 0 {
				if pos >= len(delta) {
					return nil, fmt.Errorf("%w: truncated delta copy offset", ErrInvalidObject)
				}
				copyOffset |= uint64(delta[pos])
				pos++
			}
			if command&0x02 != 0 {
				if pos >= len(delta) {
					return nil, fmt.Errorf("%w: truncated delta copy offset", ErrInvalidObject)
				}
				copyOffset |= uint64(delta[pos]) << 8
				pos++
			}
			if command&0x04 != 0 {
				if pos >= len(delta) {
					return nil, fmt.Errorf("%w: truncated delta copy offset", ErrInvalidObject)
				}
				copyOffset |= uint64(delta[pos]) << 16
				pos++
			}
			if command&0x08 != 0 {
				if pos >= len(delta) {
					return nil, fmt.Errorf("%w: truncated delta copy offset", ErrInvalidObject)
				}
				copyOffset |= uint64(delta[pos]) << 24
				pos++
			}
			if command&0x10 != 0 {
				if pos >= len(delta) {
					return nil, fmt.Errorf("%w: truncated delta copy size", ErrInvalidObject)
				}
				copySize |= uint64(delta[pos])
				pos++
			}
			if command&0x20 != 0 {
				if pos >= len(delta) {
					return nil, fmt.Errorf("%w: truncated delta copy size", ErrInvalidObject)
				}
				copySize |= uint64(delta[pos]) << 8
				pos++
			}
			if command&0x40 != 0 {
				if pos >= len(delta) {
					return nil, fmt.Errorf("%w: truncated delta copy size", ErrInvalidObject)
				}
				copySize |= uint64(delta[pos]) << 16
				pos++
			}
			if copySize == 0 {
				copySize = 0x10000
			}
			if copyOffset > uint64(len(base)) || copySize > uint64(len(base))-copyOffset {
				return nil, fmt.Errorf("%w: delta copy range [%d:%d] exceeds base size %d", ErrInvalidObject, copyOffset, copyOffset+copySize, len(base))
			}
			if copySize > uint64(target-len(result)) {
				return nil, fmt.Errorf("%w: delta copy exceeds target size %d", ErrInvalidObject, target)
			}
			result = append(result, base[copyOffset:copyOffset+copySize]...)
			continue
		}

		if command == 0 {
			return nil, fmt.Errorf("%w: reserved delta command 0", ErrInvalidObject)
		}
		literalSize := int(command)
		if pos+literalSize > len(delta) {
			return nil, fmt.Errorf("%w: truncated delta literal", ErrInvalidObject)
		}
		if literalSize > target-len(result) {
			return nil, fmt.Errorf("%w: delta literal exceeds target size %d", ErrInvalidObject, target)
		}
		result = append(result, delta[pos:pos+literalSize]...)
		pos += literalSize
	}

	if pos != len(delta) {
		return nil, fmt.Errorf("%w: trailing bytes after delta instructions", ErrInvalidObject)
	}
	return result, nil
}

// Reads one unsigned little-endian delta size varint.
func readDeltaSize(data []byte, pos *int) (uint64, error) {
	var size uint64
	var shift uint
	for {
		if *pos >= len(data) {
			return 0, fmt.Errorf("%w: truncated delta size", ErrInvalidObject)
		}
		b := data[*pos]
		*pos = *pos + 1
		if shift >= 64 || uint64(b&0x7f) > math.MaxUint64>>shift {
			return 0, fmt.Errorf("%w: delta size overflow", ErrInvalidObject)
		}
		size |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return size, nil
		}
		shift += 7
	}
}
