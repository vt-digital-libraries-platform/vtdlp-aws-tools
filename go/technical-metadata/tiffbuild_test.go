package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// tag is one entry for buildTIFF. Value is a string (ASCII), []uint16
// (SHORT), []uint32 (LONG), [][2]uint32 (RATIONAL) or []byte (UNDEFINED).
type tag struct {
	ID    uint16
	Value any
}

// buildTIFF writes a little-endian TIFF with IFD0 and, when exif is
// non-empty, an EXIF IFD linked from IFD0. It holds no image data: just
// enough structure for the metadata parser.
func buildTIFF(t *testing.T, name string, ifd0, exif []tag) string {
	t.Helper()
	le := binary.LittleEndian
	buf := []byte("II*\x00\x08\x00\x00\x00")

	// writeIFD appends an IFD (entries, next=0, then out-of-line values)
	// and returns its offset and the offset of its EXIF-pointer value (-1 if
	// none), which the caller patches once the EXIF IFD is written.
	writeIFD := func(tags []tag) (int, int) {
		sort.Slice(tags, func(i, j int) bool { return tags[i].ID < tags[j].ID })
		start := len(buf)
		dataAt := start + 2 + 12*len(tags) + 4
		var data []byte
		buf = le.AppendUint16(buf, uint16(len(tags)))
		exifPtr := -1
		for _, tg := range tags {
			var typ uint16
			var count uint32
			var val []byte
			switch v := tg.Value.(type) {
			case string:
				typ, count, val = 2, uint32(len(v)+1), append([]byte(v), 0)
			case []byte:
				typ, count, val = 7, uint32(len(v)), v
			case []uint16:
				typ, count = 3, uint32(len(v))
				for _, x := range v {
					val = le.AppendUint16(val, x)
				}
			case []uint32:
				typ, count = 4, uint32(len(v))
				for _, x := range v {
					val = le.AppendUint32(val, x)
				}
			case [][2]uint32:
				typ, count = 5, uint32(len(v))
				for _, x := range v {
					val = le.AppendUint32(le.AppendUint32(val, x[0]), x[1])
				}
			default:
				t.Fatalf("tag %d: unsupported value %T", tg.ID, v)
			}
			buf = le.AppendUint16(buf, tg.ID)
			buf = le.AppendUint16(buf, typ)
			buf = le.AppendUint32(buf, count)
			if tg.ID == 34665 {
				exifPtr = len(buf)
			}
			if len(val) <= 4 {
				buf = append(buf, append(val, make([]byte, 4-len(val))...)...)
			} else {
				buf = le.AppendUint32(buf, uint32(dataAt+len(data)))
				data = append(data, val...)
				if len(data)%2 == 1 {
					data = append(data, 0)
				}
			}
		}
		buf = le.AppendUint32(buf, 0)
		buf = append(buf, data...)
		return start, exifPtr
	}

	if len(exif) > 0 {
		ifd0 = append(ifd0, tag{34665, []uint32{0}})
	}
	_, ptr := writeIFD(ifd0)
	if len(exif) > 0 {
		at, _ := writeIFD(exif)
		le.PutUint32(buf[ptr:], uint32(at))
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// runOne runs the CLI on one file and returns its CSV row.
func runOne(t *testing.T, path string) map[string]string {
	t.Helper()
	out := t.TempDir()
	if code, stderr := runTool(t, "run", "-o", out, path); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	rows := readCSV(t, filepath.Join(out, "technical_metadata.csv"))
	if len(rows) != 1 {
		t.Fatalf("got %d rows", len(rows))
	}
	return rows[0]
}
