package main

import (
	"path/filepath"
	"testing"
)

// captureColumns are the capture-device columns filled from the EXIF IFD,
// IFD0 and the XMP aux: properties (#6).
var captureColumns = []string{
	"make", "model", "camera_head_sensor_unit", "body_camera_serial_number",
	"firmware", "sensor_type", "sensor_pixel_pitch_um", "native_sensor_resolution_px",
	"lens_model", "lens_serial_number", "lens_specification", "focal_length_mm",
	"reproduction_ratio", "exposure_time", "aperture", "iso", "exposure_program",
	"exposure_bias", "metering_mode", "light_source", "white_balance",
	"camera_image_number", "image_unique_id", "capture_software",
	"post_processing_software", "original_capture_dimensions_px",
	"capture_date_time", "last_modified_date_time",
}

// knownDifferences are reference.csv values the files themselves do not
// record: they came from the scanning guide or were written by hand. The
// tool leaves them blank (or, for last_modified_date_time, gives the TIFF
// DateTime without a zone) until the collection config (#10) and the XMP
// parser (#7) supply them. Each entry is file -> column -> what we emit.
var knownDifferences = map[string]map[string]string{
	"glink001001001.tif": {
		"model":                       "IQ3 100MP Trichr", // reference adds "(IQ3 100MP Trichromatic)" by hand
		"camera_head_sensor_unit":     "",                 // scanning guide
		"sensor_type":                 "",                 // "(CMOS)" is from the scanning guide
		"native_sensor_resolution_px": "",                 // scanning guide
	},
	"glink002096001.tif": {
		"firmware":                    "", // scanning guide: 0.02
		"sensor_type":                 "", // "Not recorded"
		"sensor_pixel_pitch_um":       "",
		"native_sensor_resolution_px": "",
		"lens_model":                  "", // scanning guide: 135 mm
		"lens_serial_number":          "",
		"focal_length_mm":             "", // scanning guide: 135
		"exposure_time":               "",
		"aperture":                    "",
		"iso":                         "",
		"exposure_program":            "",
		"exposure_bias":               "",
		"metering_mode":               "",
		"light_source":                "",
		"white_balance":               "",
		// The reference takes xmp:ModifyDate, which carries a zone (#7).
		"last_modified_date_time": "2026-03-28T06:59:30 (no time zone)",
	},
}

func TestRunMissingCaptureTagsGiveBlankColumns(t *testing.T) {
	base := []tag{{256, []uint32{100}}, {257, []uint32{80}}}
	cases := []struct {
		name string
		exif []tag
		want map[string]string // columns not listed must be blank
	}{
		{"no EXIF IFD", nil, nil},
		{"EXIF IFD with ISO only", []tag{{34855, []uint16{100}}}, map[string]string{"iso": "100"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := runOne(t, buildTIFF(t, "x.tif", append([]tag(nil), base...), tc.exif))
			for _, c := range captureColumns {
				if r[c] != tc.want[c] {
					t.Errorf("%s = %q, want %q", c, r[c], tc.want[c])
				}
			}
		})
	}
}

func TestRunFormatsExifValues(t *testing.T) {
	ifd0 := []tag{{256, []uint32{100}}, {257, []uint32{80}}}
	cases := []struct {
		name string
		exif []tag
		want map[string]string
	}{
		{"decimal exposure, prime lens with one f-number", []tag{
			{33434, [][2]uint32{{4, 10}}},
			{33437, [][2]uint32{{9, 1}}},
			{37386, [][2]uint32{{450, 10}}},
			{42034, [][2]uint32{{45, 1}, {45, 1}, {35, 10}, {35, 10}}},
		}, map[string]string{
			"exposure_time": "0.4 s", "aperture": "f/9", "focal_length_mm": "45",
			"lens_specification": "45 mm, max aperture f/3.5",
		}},
		{"reciprocal exposure, zoom lens", []tag{
			{33434, [][2]uint32{{1, 125}}},
			{33437, [][2]uint32{{56, 10}}},
			{42034, [][2]uint32{{24, 1}, {70, 1}, {28, 10}, {4, 1}}},
		}, map[string]string{
			"exposure_time": "1/125 s", "aperture": "f/5.6", "lens_specification": "24-70 mm, f/2.8-4",
		}},
		{"just under a second is not 1/1", []tag{
			{33434, [][2]uint32{{199, 200}}},
		}, map[string]string{"exposure_time": "0.995 s"}},
		{"long exposure, unknown lens spec, zoned date", []tag{
			{33434, [][2]uint32{{2, 1}}},
			{36867, "2025:11:14 02:08:53"},
			{36881, "-05:00"},
			{42034, [][2]uint32{{0, 0}, {0, 0}, {0, 0}, {0, 0}}},
		}, map[string]string{
			"exposure_time": "2 s", "capture_date_time": "2025-11-14T02:08:53-05:00", "lens_specification": "",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := runOne(t, buildTIFF(t, "x.tif", append([]tag(nil), ifd0...), tc.exif))
			for c, want := range tc.want {
				if r[c] != want {
					t.Errorf("%s = %q, want %q", c, r[c], want)
				}
			}
		})
	}
}

func TestRunFixturesCaptureDeviceColumnsMatchReference(t *testing.T) {
	needFixtures(t)
	out := t.TempDir()
	if code, stderr := runTool(t, "run", "-o", out, phaseOneTIFF, i2sTIFF); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	ref := reference(t)
	for _, r := range readCSV(t, filepath.Join(out, "technical_metadata.csv")) {
		name := r["file_name"]
		want := map[string]string{"file_name": name}
		for _, c := range captureColumns {
			want[c] = ref[name][c]
			if v, ok := knownDifferences[name][c]; ok {
				want[c] = v
			}
		}
		assertColumns(t, r, want, captureColumns)
	}
}
