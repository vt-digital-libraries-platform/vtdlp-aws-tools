// Package tiff reads the IFDs and tag values of a classic (non-Big) TIFF
// through an io.ReaderAt, touching only the bytes that hold IFDs and tag
// values. Image data is never read, so the reader can be a sparse or
// remote source (e.g. ranged S3 reads).
//
// IFDs may sit anywhere in the file: Phase One / Capture One files keep
// IFD0 and every tag blob near the end, after the image data.
package tiff

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Well-known tags this package follows.
const (
	TagExifIFD = 34665
)

// maxIFDs bounds the IFD chain walk, guarding against loops.
const maxIFDs = 16

// maxValueSize bounds a single tag value; larger values are skipped
// rather than read, so a corrupt count cannot make us fetch the image.
const maxValueSize = 16 << 20

// ErrNotTIFF is returned when the file has no TIFF header.
var ErrNotTIFF = errors.New("not a TIFF file (no II*/MM* header)")

// File is a parsed TIFF.
type File struct {
	BigEndian bool
	// IFDs is the main chain: IFD0 (the image), then IFD1 (often a
	// thumbnail), and so on.
	IFDs []*IFD
	// Exif is the EXIF sub-IFD linked from IFD0, or nil.
	Exif *IFD
}

// IFD is one image file directory.
type IFD struct {
	Offset  int64
	Entries map[uint16]Entry
}

// Entry is one tag. Value holds the raw value bytes (nil when the value
// was too large to read).
type Entry struct {
	Tag   uint16
	Type  uint16
	Count uint32
	Value []byte
	order binary.ByteOrder
}

// Rational is a TIFF RATIONAL or SRATIONAL.
type Rational struct{ Num, Den int64 }

// Float returns n/d, or 0 for a zero denominator.
func (r Rational) Float() float64 {
	if r.Den == 0 {
		return 0
	}
	return float64(r.Num) / float64(r.Den)
}

var typeSize = map[uint16]int{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 6: 1, 7: 1, 8: 2, 9: 4, 10: 8, 11: 4, 12: 8, 13: 4}

// Parse reads the TIFF header, the IFD chain, every tag value, and the
// EXIF sub-IFD. size is the total file size, used to reject offsets that
// point past the end.
func Parse(r io.ReaderAt, size int64) (*File, error) {
	p := parser{r: r, size: size}
	hdr, err := p.read(0, 8)
	if err != nil {
		return nil, ErrNotTIFF
	}
	f := &File{}
	switch {
	case hdr[0] == 'I' && hdr[1] == 'I':
		p.order = binary.LittleEndian
	case hdr[0] == 'M' && hdr[1] == 'M':
		p.order = binary.BigEndian
		f.BigEndian = true
	default:
		return nil, ErrNotTIFF
	}
	if magic := p.order.Uint16(hdr[2:]); magic != 42 {
		if magic == 43 {
			return nil, errors.New("BigTIFF is not supported")
		}
		return nil, ErrNotTIFF
	}
	off := int64(p.order.Uint32(hdr[4:]))
	seen := map[int64]bool{}
	for off != 0 && len(f.IFDs) < maxIFDs && !seen[off] {
		seen[off] = true
		ifd, next, err := p.ifd(off)
		if err != nil {
			if len(f.IFDs) == 0 {
				return nil, fmt.Errorf("IFD0: %w", err)
			}
			break // a broken later IFD does not spoil IFD0
		}
		f.IFDs = append(f.IFDs, ifd)
		off = next
	}
	if len(f.IFDs) == 0 {
		return nil, errors.New("no IFD0")
	}
	if e, ok := f.IFDs[0].Entries[TagExifIFD]; ok {
		if v, ok := e.Uint(); ok {
			exif, _, err := p.ifd(int64(v))
			if err != nil {
				return nil, fmt.Errorf("EXIF IFD: %w", err)
			}
			f.Exif = exif
		}
	}
	return f, nil
}

type parser struct {
	r     io.ReaderAt
	size  int64
	order binary.ByteOrder
}

func (p *parser) read(off, n int64) ([]byte, error) {
	if off < 0 || n < 0 || off+n > p.size {
		return nil, fmt.Errorf("offset %d+%d beyond end of file (%d bytes)", off, n, p.size)
	}
	b := make([]byte, n)
	if _, err := p.r.ReadAt(b, off); err != nil && !(errors.Is(err, io.EOF) && off+n == p.size) {
		return nil, err
	}
	return b, nil
}

func (p *parser) ifd(off int64) (*IFD, int64, error) {
	cb, err := p.read(off, 2)
	if err != nil {
		return nil, 0, err
	}
	n := int64(p.order.Uint16(cb))
	body, err := p.read(off+2, 12*n+4)
	if err != nil {
		return nil, 0, err
	}
	ifd := &IFD{Offset: off, Entries: make(map[uint16]Entry, n)}
	for i := int64(0); i < n; i++ {
		e := body[12*i : 12*i+12]
		ent := Entry{
			Tag:   p.order.Uint16(e[0:]),
			Type:  p.order.Uint16(e[2:]),
			Count: p.order.Uint32(e[4:]),
			order: p.order,
		}
		sz := int64(typeSize[ent.Type]) * int64(ent.Count)
		switch {
		case typeSize[ent.Type] == 0:
			continue // unknown type: skip
		case sz <= 4:
			ent.Value = append([]byte(nil), e[8:8+sz]...)
		case sz <= maxValueSize:
			v, err := p.read(int64(p.order.Uint32(e[8:])), sz)
			if err != nil {
				return nil, 0, fmt.Errorf("tag %d: %w", ent.Tag, err)
			}
			ent.Value = v
		}
		ifd.Entries[ent.Tag] = ent
	}
	return ifd, int64(p.order.Uint32(body[12*n:])), nil
}

// Uints returns an integer-typed value (BYTE, SHORT, LONG, IFD and their
// signed forms) as a slice.
func (e Entry) Uints() []uint64 {
	sz := typeSize[e.Type]
	var out []uint64
	for i := 0; i+sz <= len(e.Value) && sz > 0; i += sz {
		b := e.Value[i:]
		switch e.Type {
		case 1, 7:
			out = append(out, uint64(b[0]))
		case 6:
			out = append(out, uint64(int8(b[0])))
		case 3:
			out = append(out, uint64(e.order.Uint16(b)))
		case 8:
			out = append(out, uint64(int16(e.order.Uint16(b))))
		case 4, 13:
			out = append(out, uint64(e.order.Uint32(b)))
		case 9:
			out = append(out, uint64(int32(e.order.Uint32(b))))
		default:
			return nil
		}
	}
	return out
}

// Uint returns the first integer value.
func (e Entry) Uint() (uint64, bool) {
	v := e.Uints()
	if len(v) == 0 {
		return 0, false
	}
	return v[0], true
}

// Rationals returns a RATIONAL or SRATIONAL value as a slice.
func (e Entry) Rationals() []Rational {
	if e.Type != 5 && e.Type != 10 {
		return nil
	}
	var out []Rational
	for i := 0; i+8 <= len(e.Value); i += 8 {
		n, d := e.order.Uint32(e.Value[i:]), e.order.Uint32(e.Value[i+4:])
		if e.Type == 10 {
			out = append(out, Rational{int64(int32(n)), int64(int32(d))})
		} else {
			out = append(out, Rational{int64(n), int64(d)})
		}
	}
	return out
}

// String returns an ASCII value with trailing NULs and spaces removed.
func (e Entry) String() string {
	return strings.TrimSpace(strings.TrimRight(string(e.Value), "\x00"))
}

// Uint returns the first integer value of tag.
func (d *IFD) Uint(tag uint16) (uint64, bool) {
	if d == nil {
		return 0, false
	}
	e, ok := d.Entries[tag]
	if !ok {
		return 0, false
	}
	return e.Uint()
}

// Uints returns every integer value of tag.
func (d *IFD) Uints(tag uint16) []uint64 {
	if d == nil {
		return nil
	}
	return d.Entries[tag].Uints()
}

// Rational returns the first rational value of tag.
func (d *IFD) Rational(tag uint16) (Rational, bool) {
	rs := d.Rationals(tag)
	if len(rs) == 0 {
		return Rational{}, false
	}
	return rs[0], true
}

// Rationals returns every rational value of tag.
func (d *IFD) Rationals(tag uint16) []Rational {
	if d == nil {
		return nil
	}
	return d.Entries[tag].Rationals()
}

// String returns tag's ASCII value, or "".
func (d *IFD) String(tag uint16) string {
	if d == nil {
		return ""
	}
	e, ok := d.Entries[tag]
	if !ok || e.Type != 2 {
		return ""
	}
	return e.String()
}

// Bytes returns tag's raw value bytes, or nil.
func (d *IFD) Bytes(tag uint16) []byte {
	if d == nil {
		return nil
	}
	return d.Entries[tag].Value
}
