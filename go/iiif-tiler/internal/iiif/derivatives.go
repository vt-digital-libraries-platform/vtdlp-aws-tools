package iiif

import (
	"math"
	"strconv"
)

// Derivative is one size variant of a source image.
type Derivative struct {
	Name          string
	Width, Height int
	// Path is relative to the image base, e.g. "full/600,/0/default.jpg".
	Path string
}

// derivativeBoxes are the bounding boxes for the resized variants, in the
// gem's order: thumbnail, then the configured variants reference and access.
var derivativeBoxes = []struct {
	name string
	size int
}{{"thumbnail", 250}, {"reference", 600}, {"access", 1200}}

// PlanDerivatives returns the full image plus the thumbnail, reference and
// access variants (D10). Each resized variant fits inside an S×S box with
// ImageMagick's -resize rounding, computed in float64; small images are
// upscaled, as in the gem.
func PlanDerivatives(width, height int) []Derivative {
	out := []Derivative{{Name: "full", Width: width, Height: height, Path: "full/full/0/default.jpg"}}
	for _, b := range derivativeBoxes {
		s := float64(b.size)
		scale := math.Min(s/float64(width), s/float64(height))
		w, h := fitDim(width, scale), fitDim(height, scale)
		out = append(out, Derivative{Name: b.name, Width: w, Height: h, Path: "full/" + strconv.Itoa(w) + ",/0/default.jpg"})
	}
	return out
}

func fitDim(dim int, scale float64) int {
	return max(1, int(math.Floor(float64(dim)*scale+0.5)))
}
