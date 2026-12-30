/*
Package git tests cover object ID parsing and validation for hex-encoded SHA-1 IDs.
*/
package git

import (
	"errors"
	"testing"
)

// Verifies object ID parsing, including valid hex forms and malformed inputs.
func TestParseObjectID(t *testing.T) {
	lower := "0123456789abcdef0123456789abcdef01234567"
	want := ObjectID{
		0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef,
		0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef,
		0x01, 0x23, 0x45, 0x67,
	}

	tests := []struct {
		name    string
		input   string
		want    ObjectID
		wantErr bool
	}{
		{name: "lowercase", input: lower, want: want},
		{name: "uppercase", input: "0123456789ABCDEF0123456789ABCDEF01234567", want: want},
		{name: "all zeros", input: "0000000000000000000000000000000000000000", want: ObjectID{}},
		{name: "empty", input: "", wantErr: true},
		{name: "too short", input: "0123456789abcdef0123456789abcdef0123456", wantErr: true},
		{name: "too long", input: lower + "0", wantErr: true},
		{name: "invalid character", input: "0123456789abcdef0123456789abcdef0123456g", wantErr: true},
		{name: "0x prefix", input: "0x23456789abcdef0123456789abcdef01234567", wantErr: true},
		{name: "leading whitespace", input: " 123456789abcdef0123456789abcdef01234567", wantErr: true},
		{name: "trailing whitespace", input: "0123456789abcdef0123456789abcdef0123456 ", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseObjectID(tc.input)
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidObjectID) {
					t.Fatalf("parseObjectID(%q) error = %v, want ErrInvalidObjectID", tc.input, err)
				}
				if got != (ObjectID{}) {
					t.Fatalf("parseObjectID(%q) = %x, want zero ObjectID on error", tc.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseObjectID(%q) error = %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("parseObjectID(%q) = %x, want %x", tc.input, got, tc.want)
			}
		})
	}
}
