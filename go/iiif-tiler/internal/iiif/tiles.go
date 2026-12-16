package iiif

import "fmt"

// TileWidth is the IIIF tile size, in source pixels at scale factor 1.
const TileWidth = 512

// ScaleFactors are always all generated, regardless of image size (D8).
var ScaleFactors = []int{1, 2, 4, 8}

// Tile is one planned tile: the source region (X, Y, W, H) and the output
// size (XSize, YSize) at scale factor Scale.
type Tile struct {
	Scale        int
	X, Y, W, H   int
	XSize, YSize int
}

// Path is the tile's path relative to the image base:
// {x},{y},{w},{h}/{xSize},/0/default.jpg.
func (t Tile) Path() string {
	return fmt.Sprintf("%d,%d,%d,%d/%d,/0/default.jpg", t.X, t.Y, t.W, t.H, t.XSize)
}

// PlanTiles lists every tile for a W×H image, ordered by scale, then row, then
// column, as the iiif_s3 gem does (D8). The gem's inclusive loop also emits
// zero-width or zero-height tiles when a side is an exact multiple of 512·s;
// those are dropped (D9).
func PlanTiles(width, height int) []Tile {
	var tiles []Tile
	for _, s := range ScaleFactors {
		span := TileWidth * s
		for y := 0; y < height; y += span {
			h, ySize := span, TileWidth
			if y+h > height {
				h = height - y
				ySize = ceilDiv(h, s)
			}
			for x := 0; x < width; x += span {
				w, xSize := span, TileWidth
				if x+w > width {
					w = width - x
					xSize = ceilDiv(w, s)
				}
				tiles = append(tiles, Tile{Scale: s, X: x, Y: y, W: w, H: h, XSize: xSize, YSize: ySize})
			}
		}
	}
	return tiles
}

func ceilDiv(a, b int) int { return (a + b - 1) / b }
