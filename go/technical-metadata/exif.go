package main

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"technical-metadata/internal/tiff"
	"technical-metadata/internal/xmp"
)

// Tags read for the capture-device columns. IFD0 holds Make, Model,
// Software and DateTime; the EXIF IFD holds the exposure and lens tags.
// i2s scanners also write TIFF-style tags into the EXIF IFD that describe
// the original capture (ImageWidth, XResolution, Software, ...) and the
// DNG camera tags 50708/50709/50735.
const (
	tagMake                  = 271
	tagModel                 = 272
	tagSoftware              = 305
	tagDateTime              = 306
	tagXMP                   = 700
	tagExposureTime          = 33434
	tagFNumber               = 33437
	tagExposureProgram       = 34850
	tagISO                   = 34855
	tagDateTimeOriginal      = 36867
	tagColorSpace            = 40961
	tagOffsetTime            = 36880
	tagOffsetTimeOriginal    = 36881
	tagExposureBias          = 37380
	tagMeteringMode          = 37383
	tagLightSource           = 37384
	tagFocalLength           = 37386
	tagImageNumber           = 37393
	tagFocalPlaneXResolution = 41486
	tagFocalPlaneResUnit     = 41488
	tagWhiteBalance          = 41987
	tagImageUniqueID         = 42016
	tagBodySerialNumber      = 42033
	tagLensSpecification     = 42034
	tagLensModel             = 42036
	tagLensSerialNumber      = 42037
	tagUniqueCameraModel     = 50708
	tagLocalizedCameraModel  = 50709
	tagCameraSerialNumber    = 50735
)

// extractCapture fills the capture-device columns from IFD0, the EXIF IFD
// and the XMP aux: properties. Absent tags leave their columns blank.
func extractCapture(r *Record, f *tiff.File) {
	ifd0, ex := f.IFDs[0], f.Exif
	packet := ifd0.Bytes(tagXMP)

	setIf(r, "make", ifd0.String(tagMake))
	setIf(r, "model", cleanModel(ifd0.String(tagModel)))
	head := ex.String(tagUniqueCameraModel)
	setIf(r, "camera_head_sensor_unit", head)
	setIf(r, "body_camera_serial_number", serialNumber(ex, head))
	setIf(r, "firmware", firmware(xmp.Get(packet, "aux:Firmware")))
	if v := ex.String(tagLocalizedCameraModel); v != "" {
		r.Extra["localized_camera_model"] = v
	}

	setIf(r, "lens_model", ex.String(tagLensModel))
	setIf(r, "lens_serial_number", ex.String(tagLensSerialNumber))
	setIf(r, "lens_specification", lensSpecification(ex.Rationals(tagLensSpecification)))
	if fl, ok := positive(ex, tagFocalLength); ok {
		r.set("focal_length_mm", fmtFloat(round(fl, 1)))
	}
	if et, ok := positive(ex, tagExposureTime); ok {
		r.set("exposure_time", exposureTime(et))
	}
	if fn, ok := positive(ex, tagFNumber); ok {
		r.set("aperture", "f/"+fmtFloat(round(fn, 1)))
	}
	if iso, ok := ex.Uint(tagISO); ok {
		r.set("iso", strconv.FormatUint(iso, 10))
	}
	if v, ok := ex.Uint(tagExposureProgram); ok {
		r.set("exposure_program", labelled(v, exposurePrograms))
	}
	if b, ok := ex.Rational(tagExposureBias); ok && b.Den != 0 {
		r.set("exposure_bias", fmtFloat(round(b.Float(), 2))+" EV")
	}
	if v, ok := ex.Uint(tagMeteringMode); ok {
		r.set("metering_mode", labelled(v, meteringModes))
	}
	if v, ok := ex.Uint(tagLightSource); ok {
		r.set("light_source", labelled(v, lightSources))
	}
	if v, ok := ex.Uint(tagWhiteBalance); ok {
		r.set("white_balance", labelled(v, whiteBalances))
	}

	if pitch, ok := pixelPitchMicrons(ex); ok {
		r.set("sensor_pixel_pitch_um", fmtFloat(round(pitch, 1)))
		if ppi, ok := pixelsPerInch(ifd0); ok {
			// Magnification = image-plane pixel size / object-plane pixel size.
			m := pitch / 1000 * ppi / 25.4
			r.set("reproduction_ratio", fmt.Sprintf("%.3fx (about 1:%d)", m, int64(math.Round(1/m))))
		}
	}

	if n, ok := ex.Uint(tagImageNumber); ok {
		r.set("camera_image_number", strconv.FormatUint(n, 10))
	} else {
		setIf(r, "camera_image_number", xmp.Get(packet, "aux:ImageNumber"))
	}
	setIf(r, "image_unique_id", ex.String(tagImageUniqueID))

	software(r, ifd0, ex)
	captureDimensions(r, ex)

	setIf(r, "capture_date_time", exifDateTime(ex.String(tagDateTimeOriginal), ex.String(tagOffsetTimeOriginal)))
	setIf(r, "last_modified_date_time", exifDateTime(ifd0.String(tagDateTime), ex.String(tagOffsetTime)))
}

func setIf(r *Record, col, v string) {
	if v != "" {
		r.set(col, v)
	}
}

// positive returns tag's first rational when it is a usable positive value.
func positive(d *tiff.IFD, tag uint16) (float64, bool) {
	v, ok := d.Rational(tag)
	if !ok || v.Den == 0 || v.Num <= 0 {
		return 0, false
	}
	return v.Float(), true
}

var serialSuffix = regexp.MustCompile(`\s*\[SN:[^\]]*\]`)

// cleanModel drops the serial-number brackets and the head description
// that i2s writes into Model ("SupraScan Quartz A0 [SN: ] - Quartz HD
// [SN: 400203]" -> "SupraScan Quartz A0"); those go in their own columns.
func cleanModel(m string) string {
	m = serialSuffix.ReplaceAllString(m, "")
	if i := strings.Index(m, " - "); i >= 0 {
		m = m[:i]
	}
	return strings.TrimSpace(m)
}

// serialNumber prefers the EXIF BodySerialNumber. Without it, the DNG
// CameraSerialNumber is used; on i2s scanners that is the serial of the
// camera head named by UniqueCameraModel, which the value says.
func serialNumber(ex *tiff.IFD, head string) string {
	if s := ex.String(tagBodySerialNumber); s != "" {
		return s
	}
	s := ex.String(tagCameraSerialNumber)
	if s != "" && head != "" {
		s += " (" + head + " head)"
	}
	return s
}

// firmware turns Phase One's "IQ3 100MP Trichr, Factory Firmware: 5.10.1"
// into "5.10.1 (Factory Firmware)". Other forms are kept as written.
func firmware(v string) string {
	last := v
	if i := strings.LastIndex(v, ", "); i >= 0 {
		last = v[i+2:]
	}
	if label, ver, ok := strings.Cut(last, ":"); ok && strings.TrimSpace(ver) != "" {
		return strings.TrimSpace(ver) + " (" + strings.TrimSpace(label) + ")"
	}
	return v
}

// lensSpecification formats EXIF LensSpecification (min focal, max focal,
// and two F-numbers). Prime lenses: "120 mm, max aperture f/4, min
// aperture f/32" (Phase One stores the smallest aperture in the third
// slot); zooms: "24-70 mm, f/2.8-4", the F-numbers at the two ends.
func lensSpecification(rs []tiff.Rational) string {
	if len(rs) != 4 {
		return ""
	}
	v := make([]float64, 4)
	for i, r := range rs {
		if r.Den == 0 {
			return "" // 0/0 means unknown
		}
		v[i] = round(r.Float(), 1)
	}
	if v[0] <= 0 {
		return ""
	}
	if v[0] != v[1] {
		s := fmtFloat(v[0]) + "-" + fmtFloat(v[1]) + " mm"
		if v[2] > 0 && v[3] > 0 {
			s += ", f/" + fmtFloat(v[2])
			if v[3] != v[2] {
				s += "-" + fmtFloat(v[3])
			}
		}
		return s
	}
	s := fmtFloat(v[0]) + " mm"
	lo, hi := math.Min(v[2], v[3]), math.Max(v[2], v[3])
	if lo <= 0 {
		lo = hi
	}
	if lo > 0 {
		s += ", max aperture f/" + fmtFloat(lo)
	}
	if hi > lo {
		s += ", min aperture f/" + fmtFloat(hi)
	}
	return s
}

// exposureTime gives "1/N s" for exact reciprocal fractions of a second
// and the decimal otherwise ("0.4 s", "2 s").
func exposureTime(t float64) string {
	if t < 1 {
		n := 1 / t
		if math.Round(n) >= 2 && math.Abs(n-math.Round(n)) < 0.01 {
			return fmt.Sprintf("1/%d s", int64(math.Round(n)))
		}
	}
	return fmtFloat(round(t, 4)) + " s"
}

// pixelPitchMicrons derives the sensor pixel pitch from
// FocalPlaneXResolution (pixels per FocalPlaneResolutionUnit).
func pixelPitchMicrons(ex *tiff.IFD) (float64, bool) {
	res, ok := positive(ex, tagFocalPlaneXResolution)
	if !ok {
		return 0, false
	}
	unit, ok := ex.Uint(tagFocalPlaneResUnit)
	if !ok {
		unit = 2
	}
	perUnit := map[uint64]float64{2: 25400, 3: 10000, 4: 1000, 5: 1}[unit] // µm per unit
	if perUnit == 0 {
		return 0, false
	}
	return perUnit / res, true
}

// software fills capture_software and post_processing_software. When the
// EXIF IFD has its own Software tag (i2s writes the capture application
// there), that is the capture software and IFD0 Software is the
// post-processor. Otherwise IFD0 Software wrote the file straight from
// capture (Capture One exports).
func software(r *Record, ifd0, ex *tiff.IFD) {
	top := ifd0.String(tagSoftware)
	if capture := ex.String(tagSoftware); capture != "" {
		if brand := makeBrand(ex.String(tagMake), ifd0.String(tagMake)); brand != "" && !strings.HasPrefix(capture, brand) {
			capture = brand + " " + capture
		}
		r.set("capture_software", capture)
		setIf(r, "post_processing_software", top)
		return
	}
	if top == "" {
		return
	}
	r.set("capture_software", osInParens(top))
	r.set("post_processing_software", "None recorded (exported directly from "+productName(top)+")")
}

// makeBrand is the first word of Make ("i2S, Corp." -> "i2S").
func makeBrand(makes ...string) string {
	for _, m := range makes {
		if f := strings.FieldsFunc(m, func(c rune) bool { return c == ' ' || c == ',' }); len(f) > 0 {
			return f[0]
		}
	}
	return ""
}

var trailingOS = regexp.MustCompile(`\s+(Windows|Macintosh|macOS|Mac|Linux)$`)

// osInParens: "Capture One 22 Windows" -> "Capture One 22 (Windows)".
func osInParens(s string) string { return trailingOS.ReplaceAllString(s, " ($1)") }

// productName is the software name before its version: "Capture One 22
// Windows" -> "Capture One".
func productName(s string) string {
	f := strings.Fields(s)
	for i, w := range f {
		if i > 0 && w[0] >= '0' && w[0] <= '9' {
			return strings.Join(f[:i], " ")
		}
	}
	return osInParens(s)
}

// captureDimensions fills original_capture_dimensions_px from the
// TIFF-style tags i2s writes into the EXIF IFD for the raw scan.
func captureDimensions(r *Record, ex *tiff.IFD) {
	w, wok := ex.Uint(tagImageWidth)
	h, hok := ex.Uint(tagImageLength)
	if !wok || !hok {
		return
	}
	s := fmt.Sprintf("%d x %d", w, h)
	if ppi, ok := pixelsPerInch(ex); ok {
		s += fmt.Sprintf(" at %s ppi (%.2f x %.2f in)", fmtFloat(round(ppi, 4)), float64(w)/ppi, float64(h)/ppi)
	}
	r.set("original_capture_dimensions_px", s)
}

// exifDateTime turns "2025:11:14 02:08:53" into "2025-11-14T02:08:53"
// plus the EXIF offset ("-05:00"), or " (no time zone)" when there is no
// offset. Values not in EXIF form are returned as written.
func exifDateTime(v, offset string) string {
	if len(v) != 19 || v[4] != ':' || v[7] != ':' || v[10] != ' ' {
		return v
	}
	s := v[:4] + "-" + v[5:7] + "-" + v[8:10] + "T" + v[11:]
	if offset = strings.TrimSpace(offset); offset != "" {
		return s + offset
	}
	return s + " (no time zone)"
}

var exposurePrograms = map[uint64]string{
	0: "Not defined", 1: "Manual", 2: "Program AE", 3: "Aperture-priority AE",
	4: "Shutter speed priority AE", 5: "Creative (slow speed)", 6: "Action (high speed)",
	7: "Portrait", 8: "Landscape",
}

var meteringModes = map[uint64]string{
	0: "Unknown", 1: "Average", 2: "Center-weighted", 3: "Spot", 4: "Multi-spot",
	5: "Multi-segment", 6: "Partial", 255: "Other",
}

var lightSources = map[uint64]string{
	0: "Unknown", 1: "Daylight", 2: "Fluorescent", 3: "Tungsten", 4: "Flash",
	9: "Fine weather", 10: "Cloudy", 11: "Shade", 17: "Standard light A",
	18: "Standard light B", 19: "Standard light C", 20: "D55", 21: "D65", 22: "D75",
	23: "D50", 24: "ISO studio tungsten", 255: "Other",
}

// White balance 0 is "Auto" in EXIF. The label adds "as tagged", as the
// glink reference CSV does: the tag records the camera setting only.
var whiteBalances = map[uint64]string{0: "Auto, as tagged", 1: "Manual"}
