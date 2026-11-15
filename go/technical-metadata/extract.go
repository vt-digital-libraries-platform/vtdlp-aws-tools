package main

import (
	"fmt"
	"strconv"
	"strings"

	"technical-metadata/internal/tiff"
)

// TIFF baseline tags.
const (
	tagImageWidth      = 256
	tagImageLength     = 257
	tagBitsPerSample   = 258
	tagCompression     = 259
	tagPhotometric     = 262
	tagOrientation     = 274
	tagSamplesPerPixel = 277
	tagXResolution     = 282
	tagYResolution     = 283
	tagPlanarConfig    = 284
	tagResolutionUnit  = 296
)

// extract fills r's columns from a parsed TIFF. Values the file does not
// record are left blank; extract never fails on a missing tag.
func extract(r *Record, f *tiff.File) {
	ifd0 := f.IFDs[0]

	order := "little-endian / Intel"
	if f.BigEndian {
		order = "big-endian / Motorola"
	}
	r.set("file_format", "TIFF (baseline, "+order+" byte order)")

	if c, ok := ifd0.Uint(tagCompression); ok {
		r.set("compression", lookup(compressionNames, c, strconv.FormatUint(c, 10)))
	}

	w, wok := ifd0.Uint(tagImageWidth)
	h, hok := ifd0.Uint(tagImageLength)
	if wok {
		r.set("pixel_width_px", strconv.FormatUint(w, 10))
	}
	if hok {
		r.set("pixel_height_px", strconv.FormatUint(h, 10))
	}
	if wok && hok {
		r.set("megapixels", fmtFloat(round(float64(w)*float64(h)/1e6, 2)))
	}

	if o, ok := ifd0.Uint(tagOrientation); ok {
		r.set("orientation", labelled(o, orientationNames))
	}

	photometric, pok := ifd0.Uint(tagPhotometric)
	if pok {
		r.set("photometric_interpretation", lookup(photometricNames, photometric, strconv.FormatUint(photometric, 10)))
	}
	if bps := ifd0.Uints(tagBitsPerSample); len(bps) > 0 {
		parts := make([]string, len(bps))
		var total uint64
		for i, b := range bps {
			parts[i] = strconv.FormatUint(b, 10)
			total += b
		}
		r.set("bits_per_sample", strings.Join(parts, ","))
		depth := fmt.Sprintf("%d-bit", total)
		if pok {
			if n, ok := photometricShort[photometric]; ok {
				depth += " " + n
			}
		}
		r.set("total_bit_depth", depth)
	}
	if spp, ok := ifd0.Uint(tagSamplesPerPixel); ok {
		r.set("samples_per_pixel", strconv.FormatUint(spp, 10))
	}
	if pc, ok := ifd0.Uint(tagPlanarConfig); ok {
		r.set("planar_configuration", lookup(planarNames, pc, strconv.FormatUint(pc, 10)))
	}

	if ppi, ok := pixelsPerInch(ifd0); ok {
		r.set("resolution_ppi", fmtFloat(round(ppi, 4)))
		if wok && hok {
			r.set("physical_size_of_image_area_in", fmt.Sprintf("%.2f x %.2f", float64(w)/ppi, float64(h)/ppi))
		}
	}

	extractCapture(r, f)
	extractProfile(r, f)
}

// pixelsPerInch converts XResolution to pixels per inch. ResolutionUnit
// defaults to inches (2) when absent, as the TIFF spec says.
func pixelsPerInch(ifd *tiff.IFD) (float64, bool) {
	x, ok := ifd.Rational(tagXResolution)
	if !ok || x.Den == 0 || x.Num == 0 {
		return 0, false
	}
	unit, ok := ifd.Uint(tagResolutionUnit)
	if !ok {
		unit = 2
	}
	switch unit {
	case 2:
		return x.Float(), true
	case 3:
		return x.Float() * 2.54, true
	}
	return 0, false // unit 1: no absolute unit
}

var compressionNames = map[uint64]string{
	1: "None (uncompressed)", 2: "CCITT RLE", 3: "CCITT Group 3", 4: "CCITT Group 4",
	5: "LZW", 6: "JPEG (old-style)", 7: "JPEG", 8: "Deflate (Adobe)", 32773: "PackBits",
	32946: "Deflate",
}

var orientationNames = map[uint64]string{
	1: "normal", 2: "mirrored horizontal", 3: "rotated 180", 4: "mirrored vertical",
	5: "mirrored horizontal, rotated 270 CW", 6: "rotated 90 CW",
	7: "mirrored horizontal, rotated 90 CW", 8: "rotated 270 CW",
}

var photometricNames = map[uint64]string{
	0: "WhiteIsZero", 1: "BlackIsZero", 2: "RGB", 3: "Palette color", 4: "Transparency mask",
	5: "CMYK", 6: "YCbCr", 8: "CIELab", 9: "ICCLab", 10: "ITULab",
}

// photometricShort names the color model in total_bit_depth.
var photometricShort = map[uint64]string{
	0: "grayscale", 1: "grayscale", 2: "RGB", 3: "palette", 5: "CMYK", 6: "YCbCr", 8: "Lab", 9: "Lab", 10: "Lab",
}

var planarNames = map[uint64]string{1: "Chunky (interleaved)", 2: "Planar"}

func lookup(m map[uint64]string, v uint64, def string) string {
	if s, ok := m[v]; ok {
		return s
	}
	return def
}

// labelled formats a coded value as "<code> (<name>)", or just the code.
func labelled(v uint64, names map[uint64]string) string {
	if n, ok := names[v]; ok {
		return fmt.Sprintf("%d (%s)", v, n)
	}
	return strconv.FormatUint(v, 10)
}

func round(v float64, places int) float64 {
	p := 1.0
	for range places {
		p *= 10
	}
	if v < 0 {
		return -float64(int64(-v*p+0.5)) / p
	}
	return float64(int64(v*p+0.5)) / p
}

// fmtFloat formats v in the shortest form that round-trips (425, 0.4, 13.18).
func fmtFloat(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
