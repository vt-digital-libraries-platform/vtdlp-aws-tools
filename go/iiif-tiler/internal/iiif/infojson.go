package iiif

import (
	"encoding/json"
	"io"
)

const (
	ImageContext  = "http://iiif.io/api/image/2/context.json"
	ImageProtocol = "http://iiif.io/api/image"
	Level0        = "http://iiif.io/api/image/2/level0.json"
)

// infoJSON is the compliant Image API 2 info.json (D7). Field order is the
// output key order.
type infoJSON struct {
	Context  string     `json:"@context"`
	ID       string     `json:"@id"`
	Profile  [2]any     `json:"profile"`
	Protocol string     `json:"protocol"`
	Tiles    []infoTile `json:"tiles"`
	Width    int        `json:"width"`
	Height   int        `json:"height"`
}

type infoProfile struct {
	Formats   []string `json:"formats"`
	Qualities []string `json:"qualities"`
	Supports  []string `json:"supports"`
}

type infoTile struct {
	ScaleFactors []int `json:"scaleFactors"`
	Width        int   `json:"width"`
}

// WriteInfoJSON writes info.json for a width×height image whose base @id is
// id (already escaped by the caller). Output has a 2-space indent, no HTML
// escaping and a single trailing newline, matching the
// iiif-infoFile-modifier tool's corrected format.
func WriteInfoJSON(w io.Writer, id string, width, height int) error {
	doc := infoJSON{
		Context: ImageContext,
		ID:      id,
		Profile: [2]any{Level0, infoProfile{
			Formats:   []string{"jpg"},
			Qualities: []string{"default"},
			Supports:  []string{"cors", "baseUriRedirect"},
		}},
		Protocol: ImageProtocol,
		Tiles:    []infoTile{{ScaleFactors: ScaleFactors, Width: TileWidth}},
		Width:    width,
		Height:   height,
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}
