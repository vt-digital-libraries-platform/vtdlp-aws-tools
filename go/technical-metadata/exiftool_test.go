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
	var str func(v any) (string, bool)
	str = func(v any) (string, bool) {
		switch v := v.(type) {
		case string:
			return strings.TrimSpace(v), true
		case json.Number:
			return v.String(), true
		case []any: // list-valued XMP (e.g. HistoryAction): items joined by "\n"
			parts := make([]string, 0, len(v))
			for _, x := range v {
				s, ok := str(x)
				if !ok {
					return "", false
				}
				parts = append(parts, s)
			}
			return strings.Join(parts, "\n"), true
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

// exifToolXMPDate is ExifTool's form of an XMP date, "2026:03:28
// 06:59:30-04:00", back in XMP form: "2026-03-28T06:59:30-04:00".
func exifToolXMPDate(s string) string {
	if len(s) < 19 {
		return s
	}
	return exifToISO(s) + s[19:]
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

// TestExifToolAgreesOnProfileFields cross-checks the XMP, Photoshop
// image-resource and ICC profile fields (#7) for the fixtures against
// ExifTool.
func TestExifToolAgreesOnProfileFields(t *testing.T) {
	if _, err := exec.LookPath("exiftool"); err != nil {
		t.Skip("exiftool not installed")
	}
	needFixtures(t)
	for _, path := range []string{phaseOneTIFF, i2sTIFF} {
		name := filepath.Base(path)
		t.Run(name, func(t *testing.T) {
			in, err := parseInput(path)
			if err != nil {
				t.Fatal(err)
			}
			r, et := processOne(t, in, RunOptions{Workers: 1}), exiftoolTags(t, path)
			check := func(what, got, want string) {
				t.Helper()
				if got != want {
					t.Errorf("%s = %q, exiftool %q", what, got, want)
				}
			}

			check("icc_profile", r.Values["icc_profile"], et["ICC_Profile:ProfileDescription"])
			check("icc_profile_copyright_string", r.Values["icc_profile_copyright_string"], et["ICC_Profile:ProfileCopyright"])
			icc, err := exec.Command("exiftool", "-b", "-ICC_Profile", path).Output()
			if err != nil {
				t.Fatal(err)
			}
			check("icc_profile_size_bytes", r.Extra["icc_profile_size_bytes"], strconv.Itoa(len(icc)))

			cs, _, _ := strings.Cut(r.Values["exif_color_space"], " ")
			if r.Values["exif_color_space"] == "(not set)" {
				cs = ""
			}
			check("exif_color_space code", cs, et["ExifIFD:ColorSpace"])
			mode, _, _ := strings.Cut(r.Values["photoshop_color_mode"], " ")
			check("photoshop_color_mode code", mode, et["XMP-photoshop:ColorMode"])
			check("photoshop_document_id", r.Values["photoshop_document_id"], et["XMP-xmpMM:DocumentID"])
			check("xmp_modify_date", r.Extra["xmp_modify_date"], exifToolXMPDate(et["XMP-xmp:ModifyDate"]))
			check("creator_tool", r.Extra["creator_tool"], et["XMP-xmp:CreatorTool"])
			check("xmp_derived_from", r.Extra["xmp_derived_from"], et["XMP-xmpMM:DerivedFromDocumentID"])

			// The slice name is the capture name unless it is the file's own.
			slice := et["Photoshop:SlicesGroupName"]
			if slice == strings.TrimSuffix(name, filepath.Ext(name)) {
				slice = ""
			}
			check("original_capture_file_name", r.Values["original_capture_file_name"], slice)

			var events []string
			actions := strings.Split(et["XMP-xmpMM:HistoryAction"], "\n")
			whens := strings.Split(et["XMP-xmpMM:HistoryWhen"], "\n")
			agents := strings.Split(et["XMP-xmpMM:HistorySoftwareAgent"], "\n")
			if len(whens) != len(actions) || len(agents) != len(actions) {
				t.Fatalf("exiftool history lists differ in length: %d actions, %d whens, %d agents", len(actions), len(whens), len(agents))
			}
			for i, a := range actions {
				if a == "" {
					continue
				}
				events = append(events, a+" "+exifToolXMPDate(whens[i])+" "+agents[i])
			}
			check("xmp_history", r.Extra["xmp_history"], strings.Join(events, "; "))
		})
	}
}
