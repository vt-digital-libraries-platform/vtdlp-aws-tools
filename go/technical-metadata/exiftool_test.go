package main

import (
	"bytes"
	"encoding/json"
	"math"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// exiftoolTags runs `exiftool -j -n -G1 -D` on path and returns its tags
// as strings, keyed "Group:Tag" (e.g. "ExifIFD:ExposureTime") and also
// "Group:#<id>" (e.g. "ExifIFD:#42033"). The ID form is needed where
// ExifTool gives two tags one name: it calls both BodySerialNumber (42033)
// and Photoshop's 65001 "SerialNumber", and i2s files carry a
// "productSN()" placeholder in 65001.
func exiftoolTags(t *testing.T, path string) map[string]string {
	t.Helper()
	out, err := exec.Command("exiftool", "-j", "-n", "-G1", "-D", path).Output()
	if err != nil {
		t.Fatalf("exiftool %s: %v", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	var docs []map[string]any
	if err := dec.Decode(&docs); err != nil || len(docs) != 1 {
		t.Fatalf("exiftool JSON: %v (%d objects)", err, len(docs))
	}
	tags := map[string]string{}
	str := func(v any) (string, bool) {
		switch v := v.(type) {
		case string:
			return strings.TrimSpace(v), true
		case json.Number:
			return v.String(), true
		}
		return "", false
	}
	for k, v := range docs[0] {
		obj, ok := v.(map[string]any) // -D: {"id": N, "val": V}
		if !ok {
			continue
		}
		val, ok := str(obj["val"])
		if !ok {
			continue
		}
		tags[k] = val
		if id, ok := obj["id"].(json.Number); ok {
			group, _, _ := strings.Cut(k, ":")
			tags[group+":#"+id.String()] = val
		}
	}
	return tags
}

// leadingNumber parses "1/3 s", "f/8", "0.4 s" or "120" as a number.
func leadingNumber(s string) (float64, bool) {
	s = strings.TrimPrefix(s, "f/")
	s, _, _ = strings.Cut(s, " ")
	if n, d, ok := strings.Cut(s, "/"); ok {
		nf, err1 := strconv.ParseFloat(n, 64)
		df, err2 := strconv.ParseFloat(d, 64)
		if err1 != nil || err2 != nil || df == 0 {
			return 0, false
		}
		return nf / df, true
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil
}

// exifToISO is "2025:11:14 02:08:53" -> "2025-11-14T02:08:53".
func exifToISO(s string) string {
	if len(s) < 19 {
		return s
	}
	return strings.Replace(s[:10], ":", "-", 2) + "T" + s[11:19]
}

// TestExifToolAgreesOnCaptureDeviceColumns cross-checks the capture-device
// columns for the fixtures against ExifTool, an independent reader.
func TestExifToolAgreesOnCaptureDeviceColumns(t *testing.T) {
	if _, err := exec.LookPath("exiftool"); err != nil {
		t.Skip("exiftool not installed")
	}
	needFixtures(t)
	out := t.TempDir()
	if code, stderr := runTool(t, "run", "-o", out, phaseOneTIFF, i2sTIFF); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	rows := map[string]map[string]string{}
	for _, r := range readCSV(t, filepath.Join(out, "technical_metadata.csv")) {
		rows[r["file_name"]] = r
	}

	for _, path := range []string{phaseOneTIFF, i2sTIFF} {
		name := filepath.Base(path)
		t.Run(name, func(t *testing.T) {
			got, et := rows[name], exiftoolTags(t, path)

			// equal: our column equals ExifTool's tag, both blank when absent.
			equal := func(col, key string) {
				t.Helper()
				if got[col] != et[key] {
					t.Errorf("%s = %q, exiftool %s = %q", col, got[col], key, et[key])
				}
			}
			// number: our formatted value is numerically ExifTool's.
			number := func(col, key string) {
				t.Helper()
				want, has := et[key]
				if !has {
					if got[col] != "" {
						t.Errorf("%s = %q, exiftool has no %s", col, got[col], key)
					}
					return
				}
				w, _ := strconv.ParseFloat(want, 64)
				g, ok := leadingNumber(got[col])
				if !ok || math.Abs(g-w) > 1e-3*math.Max(1, math.Abs(w)) {
					t.Errorf("%s = %q, exiftool %s = %s", col, got[col], key, want)
				}
			}
			// prefix: ours starts with want (or both are blank).
			prefix := func(col, want, what string) {
				t.Helper()
				if (want == "") != (got[col] == "") || !strings.HasPrefix(got[col], want) {
					t.Errorf("%s = %q, want prefix %q (%s)", col, got[col], want, what)
				}
			}

			equal("make", "IFD0:Make")
			if m := et["IFD0:Model"]; got["model"] == "" || !strings.HasPrefix(m, got["model"]) {
				t.Errorf("model = %q, not a prefix of exiftool IFD0:Model %q", got["model"], m)
			}
			equal("camera_head_sensor_unit", "ExifIFD:UniqueCameraModel")
			serial := et["ExifIFD:#42033"] // BodySerialNumber, by ID (see exiftoolTags)
			if serial == "" {
				serial = et["ExifIFD:CameraSerialNumber"]
			}
			prefix("body_camera_serial_number", serial, "BodySerialNumber or CameraSerialNumber")
			// Our firmware leads with the version ExifTool's raw string holds.
			fw, ours := et["XMP-aux:Firmware"], strings.Fields(got["firmware"])
			switch {
			case fw == "" && len(ours) == 0:
			case fw == "" || len(ours) == 0 || !strings.Contains(fw, ours[0]):
				t.Errorf("firmware = %q, exiftool XMP-aux:Firmware = %q", got["firmware"], fw)
			}

			equal("lens_model", "ExifIFD:LensModel")
			equal("lens_serial_number", "ExifIFD:LensSerialNumber")
			if li := strings.Fields(et["ExifIFD:LensInfo"]); len(li) == 4 {
				prefix("lens_specification", li[0]+" mm", "LensInfo min focal length")
			} else if got["lens_specification"] != "" {
				t.Errorf("lens_specification = %q, exiftool has no LensInfo", got["lens_specification"])
			}
			number("focal_length_mm", "ExifIFD:FocalLength")
			number("exposure_time", "ExifIFD:ExposureTime")
			number("aperture", "ExifIFD:FNumber")
			equal("iso", "ExifIFD:ISO")
			// code: a labelled enum, "<code> (<label>)", has ExifTool's code.
			code := func(col, key string) {
				t.Helper()
				c, _, _ := strings.Cut(got[col], " ")
				if c != et[key] {
					t.Errorf("%s = %q, exiftool %s = %q", col, got[col], key, et[key])
				}
			}
			code("exposure_program", "ExifIFD:ExposureProgram")
			code("metering_mode", "ExifIFD:MeteringMode")
			code("light_source", "ExifIFD:LightSource")
			code("white_balance", "ExifIFD:WhiteBalance")
			equal("image_unique_id", "ExifIFD:ImageUniqueID")

			imageNumber := et["ExifIFD:ImageNumber"]
			if imageNumber == "" {
				imageNumber = et["XMP-aux:ImageNumber"]
			}
			if got["camera_image_number"] != imageNumber {
				t.Errorf("camera_image_number = %q, exiftool = %q", got["camera_image_number"], imageNumber)
			}

			prefix("capture_date_time", exifToISO(et["ExifIFD:DateTimeOriginal"]), "DateTimeOriginal")
			prefix("last_modified_date_time", exifToISO(et["IFD0:ModifyDate"]), "IFD0 ModifyDate")

			w, h := et["ExifIFD:ImageWidth"], et["ExifIFD:ImageHeight"]
			if w != "" && h != "" {
				prefix("original_capture_dimensions_px", w+" x "+h, "EXIF IFD ImageWidth x ImageHeight")
			} else if got["original_capture_dimensions_px"] != "" {
				t.Errorf("original_capture_dimensions_px = %q, exiftool has no EXIF IFD dimensions", got["original_capture_dimensions_px"])
			}

			if sw := et["ExifIFD:Software"]; sw != "" {
				if !strings.HasSuffix(got["capture_software"], sw) {
					t.Errorf("capture_software = %q, exiftool ExifIFD:Software = %q", got["capture_software"], sw)
				}
				equal("post_processing_software", "IFD0:Software")
			} else if g := strings.NewReplacer("(", "", ")", "").Replace(got["capture_software"]); g != et["IFD0:Software"] {
				t.Errorf("capture_software = %q, exiftool IFD0:Software = %q", got["capture_software"], et["IFD0:Software"])
			}
		})
	}
}
