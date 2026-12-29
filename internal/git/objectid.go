/*
Package git represents Git object IDs as fixed-size raw SHA-1 hashes and
converts them to and from hexadecimal text.
*/
package git

import (
	"encoding/hex"
	"errors"
	"fmt"
)

var ErrInvalidObjectID = errors.New("invalid object id")

type ObjectID [20]byte

// Parses a 40-character hexadecimal SHA-1 object ID.
func parseObjectID(s string) (ObjectID, error) {
	// Object IDs are always exactly 40 hex characters.
	if len(s) != 40 {
		return ObjectID{}, fmt.Errorf("%w: expected 40 hex characters, got %d", ErrInvalidObjectID, len(s))
	}

	var id ObjectID
	_, err := hex.Decode(id[:], []byte(s))
	if err != nil {
		// Do not leak a partially decoded ID on failure.
		return ObjectID{}, fmt.Errorf("%w: %q: %v", ErrInvalidObjectID, s, err)
	}

	return id, nil
}
