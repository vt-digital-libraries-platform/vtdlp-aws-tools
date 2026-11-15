// Package psir reads Photoshop image resources (the '8BIM' blocks of
// TIFF tag 34377).
package psir

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"
)

// Resource IDs this package interprets.
const (
	IDSlices = 1050
)

// Parse splits an image-resource block into resource ID -> data. It
// stops at the first malformed or truncated resource, keeping those
// before it.
func Parse(b []byte) map[uint16][]byte {
	res := map[uint16][]byte{}
	for i := 0; i+12 <= len(b) && string(b[i:i+4]) == "8BIM"; {
		id := binary.BigEndian.Uint16(b[i+4:])
		nameLen := int(b[i+6]) + 1 // Pascal string, padded to even length
		nameLen += nameLen % 2
		p := i + 6 + nameLen
		if p+4 > len(b) {
			break
		}
		size := int(binary.BigEndian.Uint32(b[p:]))
		p += 4
		if size < 0 || size > len(b)-p {
			break
		}
		res[id] = b[p : p+size]
		i = p + size + size%2
	}
	return res
}

// SliceName is the slices group name (resource 1050). Photoshop sets it
// to the document name, which for i2s scans is the original capture file
// name. Only the version-6 layout is read; other versions give "".
func SliceName(res map[uint16][]byte) string {
	b := res[IDSlices]
	// version (4), bounding rectangle (16), Unicode string: length (4), UTF-16BE.
	if len(b) < 24 || binary.BigEndian.Uint32(b) != 6 {
		return ""
	}
	n := int(binary.BigEndian.Uint32(b[20:]))
	if n < 0 || n > (len(b)-24)/2 {
		return ""
	}
	u := make([]uint16, n)
	for i := range u {
		u[i] = binary.BigEndian.Uint16(b[24+2*i:])
	}
	return strings.TrimSpace(strings.TrimRight(string(utf16.Decode(u)), "\x00"))
}
