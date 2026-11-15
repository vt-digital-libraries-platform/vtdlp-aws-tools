package main

import (
	"encoding/binary"
	"path/filepath"
	"testing"
)

// profileColumns are the columns filled from the XMP packet, the
// Photoshop image resources and the ICC profile (#7).
var profileColumns = []string{
	"original_capture_file_name", "icc_profile", "icc_profile_copyright_string",
	"exif_color_space", "photoshop_color_mode", "last_modified_date_time",
	"photoshop_document_id",
}

func TestRunFixturesProfileColumnsMatchReference(t *testing.T) {
	needFixtures(t)
	out := t.TempDir()
	if code, stderr := runTool(t, "run", "-o", out, phaseOneTIFF, i2sTIFF); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	ref := reference(t)
	for _, r := range readCSV(t, filepath.Join(out, "technical_metadata.csv")) {
		name := r["file_name"]
		want := map[string]string{"file_name": name}
		for _, c := range profileColumns {
			want[c] = ref[name][c]
		}
		assertColumns(t, r, want, profileColumns)
	}
}

func TestFixturesProfileJSONLFields(t *testing.T) {
	needFixtures(t)
	want := map[string]map[string]string{
		phaseOneTIFF: {
			"creator_tool":           "Capture One 22 Windows",
			"icc_profile_size_bytes": "560",
			"xmp_modify_date":        "",
			"xmp_derived_from":       "",
			"xmp_history":            "",
		},
		i2sTIFF: {
			"creator_tool":           "Adobe Photoshop 25.12 (Macintosh)",
			"icc_profile_size_bytes": "544",
			"xmp_modify_date":        "2026-03-28T06:59:30-04:00",
			"xmp_derived_from":       "",
			"xmp_history": "created 2025-11-07T12:36:39 Adobe Photoshop 25.12 (Macintosh); " +
				"saved 2026-03-28T06:59:30-04:00 Adobe Photoshop 25.12 (Macintosh)",
		},
	}
	for path, fields := range want {
		in, err := parseInput(path)
		if err != nil {
			t.Fatal(err)
		}
		r := processOne(t, in, RunOptions{Workers: 1})
		for k, v := range fields {
			if r.Extra[k] != v {
				t.Errorf("%s %s = %q, want %q", filepath.Base(path), k, r.Extra[k], v)
			}
		}
	}
}

func TestRunMissingOrBrokenProfileBlocksGiveBlankColumns(t *testing.T) {
	base := []tag{{256, []uint32{100}}, {257, []uint32{80}}}
	cases := []struct {
		name string
		ifd0 []tag
		exif []tag
		want map[string]string // columns not listed must be blank
	}{
		{"no XMP, Photoshop resources, ICC profile or EXIF IFD", nil, nil, nil},
		{"EXIF IFD without ColorSpace", nil, []tag{{34855, []uint16{100}}},
			map[string]string{"exif_color_space": "(not set)"}},
		{"not an ICC profile", []tag{{34675, []byte("not a profile")}}, nil, nil},
		{"truncated Photoshop resource", []tag{{34377, []byte("8BIM\x04\x1a\x00\x00\x00\x00\xff\xff")}}, nil, nil},
		{"XMP without the properties", []tag{{700, []byte(`<x:xmpmeta><rdf:Description tiff:Make="X"/></x:xmpmeta>`)}}, nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := runOne(t, buildTIFF(t, "x.tif", append(append([]tag(nil), base...), tc.ifd0...), tc.exif))
			for _, c := range profileColumns {
				if r[c] != tc.want[c] {
					t.Errorf("%s = %q, want %q", c, r[c], tc.want[c])
				}
			}
		})
	}
}

// psResource is one '8BIM' image resource with an empty name.
func psResource(id uint16, data []byte) []byte {
	b := binary.BigEndian.AppendUint16([]byte("8BIM"), id)
	b = binary.BigEndian.AppendUint32(append(b, 0, 0), uint32(len(data)))
	return append(b, data...)
}

// slicesResource is a version-6 slices resource (1050) named name.
func slicesResource(name string) []byte {
	be := binary.BigEndian
	b := append(be.AppendUint32(nil, 6), make([]byte, 16)...)
	b = be.AppendUint32(b, uint32(len(name)))
	for _, c := range name {
		b = be.AppendUint16(b, uint16(c))
	}
	return psResource(1050, b)
}

func TestRunFormatsProfileValues(t *testing.T) {
	base := []tag{{256, []uint32{100}}, {257, []uint32{80}}}
	cases := []struct {
		name string
		file string
		ifd0 []tag
		exif []tag
		want map[string]string
	}{
		{"zone-less XMP ModifyDate replaces TIFF DateTime", "a.tif", []tag{
			{306, "2026:03:28 06:59:30"},
			{700, []byte(`<rdf:Description xmp:ModifyDate="2026-03-28T06:59:30" photoshop:ColorMode="1"/>`)},
		}, []tag{{40961, []uint16{1}}}, map[string]string{
			"last_modified_date_time": "2026-03-28T06:59:30 (no time zone)",
			"photoshop_color_mode":    "1 (Grayscale)",
			"exif_color_space":        "1 (sRGB)",
		}},
		{"slice name differing from the file name is the capture name", "glink002096001.tif",
			[]tag{{34377, slicesResource("lgpst002096001")}}, nil,
			map[string]string{"original_capture_file_name": "lgpst002096001"}},
		{"slice name equal to the file name adds nothing", "glink002096001.tif",
			[]tag{{34377, slicesResource("glink002096001")}}, nil,
			map[string]string{"original_capture_file_name": ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := runOne(t, buildTIFF(t, tc.file, append(append([]tag(nil), base...), tc.ifd0...), tc.exif))
			for c, want := range tc.want {
				if r[c] != want {
					t.Errorf("%s = %q, want %q", c, r[c], want)
				}
			}
		})
	}
}
