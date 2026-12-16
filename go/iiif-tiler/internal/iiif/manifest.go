package iiif

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

const (
	PresentationContext = "http://iiif.io/api/presentation/2/context.json"
	// minCanvasSize: a canvas with a side under this is doubled (D12).
	minCanvasSize = 1200
)

// Page is what the manifest needs to know about one tiled image.
type Page struct {
	Width, Height           int
	ThumbWidth, ThumbHeight int
}

// NewPage describes a width×height image, with the thumbnail size
// PlanDerivatives gives it.
func NewPage(width, height int) Page {
	p := Page{Width: width, Height: height}
	for _, d := range PlanDerivatives(width, height) {
		if d.Name == "thumbnail" {
			p.ThumbWidth, p.ThumbHeight = d.Width, d.Height
		}
	}
	return p
}

// ManifestInput is everything the manifest is built from. Pages[i] is page
// i+1.
type ManifestInput struct {
	BaseURL  string // DEST_URL
	Paths    ItemPaths
	Metadata Metadata
	Pages    []Page
}

// JSONFile is one rendered JSON document.
type JSONFile struct {
	// Path is relative to the output root, e.g.
	// "federated/glink/glink002121/canvas/p1.json". It comes from the escaped
	// @id, so it is escaped too (D15).
	Path string
	Data []byte
}

// ManifestFiles renders the item's manifest.json, sequence/default.json and
// each page's canvas/p{n}.json and annotation/p{n}.json, in the layout of the
// gem with ManifestOverride (ruby-reference.md §5), with D11, D12 and D14
// applied. No collection/top.json is made (D13).
func ManifestFiles(in ManifestInput) ([]JSONFile, error) {
	b := builder{in: in}
	m := b.manifest()

	var files []JSONFile
	add := func(id string, v any) error {
		data, err := marshalRubyJSON(v)
		if err != nil {
			return err
		}
		files = append(files, JSONFile{Path: b.path(id), Data: data})
		return nil
	}
	if err := add(m.ID, m); err != nil {
		return nil, err
	}
	// Satellite files repeat their object with @context as the last key;
	// nested objects carry none (D14).
	seq := m.Sequences[0]
	seq.Context = PresentationContext
	if err := add(seq.ID, seq); err != nil {
		return nil, err
	}
	for _, c := range seq.Canvases {
		c.Context = PresentationContext
		if err := add(c.ID, c); err != nil {
			return nil, err
		}
		a := c.Images[0]
		a.Context = PresentationContext
		if err := add(a.ID, a); err != nil {
			return nil, err
		}
	}
	return files, nil
}

type builder struct{ in ManifestInput }

// id is the gem's generate_id: the whole URL, .json added, URI-escaped (D15).
func (b builder) id(path string) string {
	return RubyURIEscape(b.in.BaseURL + b.in.Paths.Prefix + "/" + b.in.Paths.ItemID + "/" + path + ".json")
}

// path maps an escaped @id to its file path under the output root: the gem
// swaps DEST_URL for the output directory.
func (b builder) path(id string) string {
	return strings.TrimPrefix(strings.TrimPrefix(id, RubyURIEscape(b.in.BaseURL)), "/")
}

// image is the unescaped image base URI for page n (D15).
func (b builder) image(n int) string {
	return b.in.BaseURL + b.in.Paths.Prefix + "/tiles/" + b.in.Paths.ItemID + "-" + strconv.Itoa(n)
}

func (b builder) service(n int) service {
	return service{Context: ImageContext, ID: b.image(n), Profile: Level0}
}

func (b builder) thumbnail(n int, p Page) thumbnail {
	return thumbnail{
		ID:      b.image(n) + "/full/" + strconv.Itoa(p.ThumbWidth) + ",/0/default.jpg",
		Type:    "dctypes:Image",
		Width:   p.ThumbWidth,
		Height:  p.ThumbHeight, // the canvas's own height (D11)
		Service: b.service(n),
	}
}

func (b builder) manifest() manifest {
	seq := sequence{ID: b.id("sequence/default"), Type: "sc:Sequence"}
	for i, p := range b.in.Pages {
		seq.Canvases = append(seq.Canvases, b.canvas(i+1, p))
	}
	m := manifest{
		Context:          PresentationContext,
		ID:               b.id("manifest"),
		Type:             "sc:Manifest",
		Label:            b.in.Metadata.Title,
		Description:      b.in.Metadata.Description,
		ViewingDirection: "left-to-right",
		ViewingHint:      "individuals",
		Sequences:        []sequence{seq},
	}
	if len(b.in.Pages) > 0 {
		m.Thumbnail = b.thumbnail(1, b.in.Pages[0])
	}
	return m
}

func (b builder) canvas(n int, p Page) canvas {
	cw, ch := p.Width, p.Height
	if cw < minCanvasSize || ch < minCanvasSize {
		cw, ch = cw*2, ch*2 // D12; the annotation resource keeps the real size
	}
	id := b.id("canvas/p" + strconv.Itoa(n))
	return canvas{
		Type:      "sc:Canvas",
		ID:        id,
		Label:     "Page " + strconv.Itoa(n),
		Width:     cw,
		Height:    ch,
		Thumbnail: b.thumbnail(n, p),
		Images: []annotation{{
			Type:       "oa:Annotation",
			ID:         b.id("annotation/p" + strconv.Itoa(n)),
			Motivation: "sc:painting",
			Resource: resource{
				ID:      b.image(n) + "/full/full/0/default.jpg",
				Type:    "dcterms:Image",
				Format:  "image/jpeg",
				Service: b.service(n),
				Width:   p.Width,
				Height:  p.Height,
			},
			On: id,
		}},
	}
}

// Field order is output key order.
type manifest struct {
	Context          string     `json:"@context"`
	ID               string     `json:"@id"`
	Type             string     `json:"@type"`
	Label            string     `json:"label"`
	Description      string     `json:"description,omitempty"`
	Thumbnail        thumbnail  `json:"thumbnail"`
	ViewingDirection string     `json:"viewingDirection"`
	ViewingHint      string     `json:"viewingHint"`
	Sequences        []sequence `json:"sequences"`
}

type sequence struct {
	ID       string   `json:"@id"`
	Type     string   `json:"@type"`
	Canvases []canvas `json:"canvases"`
	Context  string   `json:"@context,omitempty"`
}

type canvas struct {
	Type      string       `json:"@type"`
	ID        string       `json:"@id"`
	Label     string       `json:"label"`
	Width     int          `json:"width"`
	Height    int          `json:"height"`
	Thumbnail thumbnail    `json:"thumbnail"`
	Images    []annotation `json:"images"`
	Context   string       `json:"@context,omitempty"`
}

type annotation struct {
	Type       string   `json:"@type"`
	ID         string   `json:"@id"`
	Motivation string   `json:"motivation"`
	Resource   resource `json:"resource"`
	On         string   `json:"on"`
	Context    string   `json:"@context,omitempty"`
}

type resource struct {
	ID      string  `json:"@id"`
	Type    string  `json:"@type"`
	Format  string  `json:"format"`
	Service service `json:"service"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
}

type thumbnail struct {
	ID      string  `json:"@id"`
	Type    string  `json:"@type"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Service service `json:"service"`
}

type service struct {
	Context string `json:"@context"`
	ID      string `json:"@id"`
	Profile string `json:"profile"`
}

// marshalRubyJSON renders v as Ruby's JSON.pretty_generate plus a newline
// does: 2-space indent, no HTML escaping, and U+2028/U+2029 left raw, which
// Go's encoder always escapes.
func marshalRubyJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return unescapeLineSeparators(buf.Bytes()), nil
}

// unescapeLineSeparators turns the encoder's \u2028 and \u2029 escapes back
// into raw UTF-8. It steps over every other escape pair, so a literal
// backslash followed by "u2028" is left alone.
func unescapeLineSeparators(data []byte) []byte {
	if !bytes.Contains(data, []byte(`\u202`)) {
		return data
	}
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' || i+1 >= len(data) {
			out = append(out, data[i])
			continue
		}
		if rest := data[i:]; bytes.HasPrefix(rest, []byte(`\u2028`)) || bytes.HasPrefix(rest, []byte(`\u2029`)) {
			if rest[5] == '8' {
				out = append(out, "\xe2\x80\xa8"...) // U+2028
			} else {
				out = append(out, "\xe2\x80\xa9"...) // U+2029
			}
			i += 5
			continue
		}
		out = append(out, data[i], data[i+1])
		i++
	}
	return out
}
