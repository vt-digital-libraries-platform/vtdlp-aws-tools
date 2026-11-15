// Package icc reads the description and copyright of an embedded ICC
// profile (TIFF tag 34675). It understands the v2 textDescriptionType
// ('desc') and textType ('text') tag types and the v4 multiLocalized
// UnicodeType ('mluc').
package icc

import (
	"bytes"
	"encoding/binary"
	"unicode/utf16"
)

// Profile is what we report about an ICC profile.
type Profile struct {
	Size        int    // bytes in the embedded profile
	Description string // 'desc' tag
	Copyright   string // 'cprt' tag
}

const headerSize = 128

// Parse reads profile b. ok is false when b is not an ICC profile (too
// short, or no 'acsp' signature). Tags that are missing, truncated or of
// an unknown type leave their fields blank.
func Parse(b []byte) (p Profile, ok bool) {
	if len(b) < headerSize+4 || string(b[36:40]) != "acsp" {
		return Profile{}, false
	}
	p.Size = len(b)
	n := int(binary.BigEndian.Uint32(b[headerSize:]))
	for i := 0; i < n; i++ {
		e := headerSize + 4 + 12*i
		if e+12 > len(b) {
			break
		}
		off := int(binary.BigEndian.Uint32(b[e+4:]))
		size := int(binary.BigEndian.Uint32(b[e+8:]))
		if off < 0 || size < 0 || off > len(b) || size > len(b)-off {
			continue
		}
		switch string(b[e : e+4]) {
		case "desc":
			p.Description = text(b[off : off+size])
		case "cprt":
			p.Copyright = text(b[off : off+size])
		}
	}
	return p, true
}

// text decodes a 'desc', 'text' or 'mluc' tag element.
func text(t []byte) string {
	if len(t) < 8 {
		return ""
	}
	switch string(t[:4]) {
	case "desc": // count (incl. NUL) then ASCII
		if len(t) < 12 {
			return ""
		}
		n := int(binary.BigEndian.Uint32(t[8:]))
		if n < 0 || n > len(t)-12 {
			n = len(t) - 12
		}
		return ascii(t[12 : 12+n])
	case "text":
		return ascii(t[8:])
	case "mluc":
		return mluc(t)
	}
	return ""
}

// mluc returns the en-US record of a multiLocalizedUnicodeType, else the
// first English record, else the first record.
func mluc(t []byte) string {
	if len(t) < 16 {
		return ""
	}
	n := int(binary.BigEndian.Uint32(t[8:]))
	recSize := int(binary.BigEndian.Uint32(t[12:]))
	if recSize < 12 {
		return ""
	}
	best, bestRank := "", 0
	for i := 0; i < n; i++ {
		rec := 16 + recSize*i
		if rec+12 > len(t) {
			break
		}
		lang, country := string(t[rec:rec+2]), string(t[rec+2:rec+4])
		ln := int(binary.BigEndian.Uint32(t[rec+4:]))
		off := int(binary.BigEndian.Uint32(t[rec+8:]))
		if off < 0 || ln < 0 || off > len(t) || ln > len(t)-off {
			continue
		}
		rank := 1
		if lang == "en" {
			rank = 2
			if country == "US" {
				rank = 3
			}
		}
		if rank > bestRank {
			best, bestRank = utf16BE(t[off:off+ln]), rank
		}
	}
	return best
}

func ascii(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(bytes.TrimSpace(b))
}

func utf16BE(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.BigEndian.Uint16(b[2*i:])
	}
	for len(u) > 0 && u[len(u)-1] == 0 {
		u = u[:len(u)-1]
	}
	return string(bytes.TrimSpace([]byte(string(utf16.Decode(u)))))
}
