package main

import (
	"path"
	"strconv"
	"strings"

	"technical-metadata/internal/icc"
	"technical-metadata/internal/psir"
	"technical-metadata/internal/tiff"
	"technical-metadata/internal/xmp"
)

const (
	tagPhotoshop  = 34377 // Photoshop image resources ('8BIM' blocks)
	tagICCProfile = 34675
)

// extractProfile fills the columns that come from the XMP packet, the
// Photoshop image resources and the ICC profile, plus the EXIF color
// space. A file without one of those blocks leaves its columns blank. It
// runs after extractCapture, so an XMP ModifyDate replaces the TIFF
// DateTime in last_modified_date_time.
func extractProfile(r *Record, f *tiff.File) {
	ifd0 := f.IFDs[0]
	packet := ifd0.Bytes(tagXMP)

	if p, ok := icc.Parse(ifd0.Bytes(tagICCProfile)); ok {
		setIf(r, "icc_profile", p.Description)
		setIf(r, "icc_profile_copyright_string", p.Copyright)
		r.Extra["icc_profile_size_bytes"] = strconv.Itoa(p.Size)
	}

	// The glink reference marks an EXIF IFD without ColorSpace "(not set)".
	if f.Exif != nil {
		if cs, ok := f.Exif.Uint(tagColorSpace); ok {
			r.set("exif_color_space", labelled(cs, colorSpaces))
		} else {
			r.set("exif_color_space", "(not set)")
		}
	}

	if m := xmp.Get(packet, "photoshop:ColorMode"); m != "" {
		if n, err := strconv.ParseUint(m, 10, 16); err == nil {
			m = labelled(n, colorModes)
		}
		r.set("photoshop_color_mode", m)
	}
	setIf(r, "photoshop_document_id", xmp.Get(packet, "xmpMM:DocumentID"))
	if d := xmp.Get(packet, "xmp:ModifyDate"); d != "" {
		r.Extra["xmp_modify_date"] = d
		r.set("last_modified_date_time", xmpDateTime(d))
	}
	setExtra(r, "creator_tool", xmp.Get(packet, "xmp:CreatorTool"))
	setExtra(r, "xmp_derived_from", xmp.Get(xmp.Struct(packet, "xmpMM:DerivedFrom"), "stRef:documentID"))
	setExtra(r, "xmp_history", history(xmp.History(packet)))

	// The slice name is the document name; a file renamed since capture
	// still carries the capture name there. Unchanged names add nothing.
	name := psir.SliceName(psir.Parse(ifd0.Bytes(tagPhotoshop)))
	if file := r.Values["file_name"]; name != "" && name != strings.TrimSuffix(file, path.Ext(file)) {
		r.set("original_capture_file_name", name)
	}
}

func setExtra(r *Record, key, v string) {
	if v != "" {
		r.Extra[key] = v
	}
}

// history formats XMP history events as "created <when> <agent>; saved
// <when> <agent>".
func history(evs []xmp.Event) string {
	parts := make([]string, 0, len(evs))
	for _, e := range evs {
		var f []string
		for _, s := range []string{e.Action, e.When, e.SoftwareAgent} {
			if s != "" {
				f = append(f, s)
			}
		}
		if len(f) > 0 {
			parts = append(parts, strings.Join(f, " "))
		}
	}
	return strings.Join(parts, "; ")
}

// xmpDateTime keeps an XMP date ("2026-03-28T06:59:30-04:00") as written,
// adding " (no time zone)" to a date-time that has none, as exifDateTime
// does for EXIF dates.
func xmpDateTime(d string) string {
	_, t, ok := strings.Cut(d, "T")
	if !ok || strings.HasSuffix(t, "Z") || strings.ContainsAny(t, "+-") {
		return d
	}
	return d + " (no time zone)"
}

var colorSpaces = map[uint64]string{1: "sRGB", 2: "Adobe RGB", 65533: "Wide Gamut RGB", 65534: "ICC Profile", 65535: "Uncalibrated"}

// colorModes are Photoshop's document color modes (photoshop:ColorMode).
var colorModes = map[uint64]string{
	0: "Bitmap", 1: "Grayscale", 2: "Indexed", 3: "RGB", 4: "CMYK",
	7: "Multichannel", 8: "Duotone", 9: "Lab",
}
