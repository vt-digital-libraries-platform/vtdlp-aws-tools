package iiif

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"unicode/utf8"
)

// Metadata is what the job takes from an item's row of the metadata CSV.
type Metadata struct {
	Title       string // manifest label
	Description string // manifest description, left out when empty
}

var (
	ErrNoIdentifierHeader = errors.New("metadata CSV has no identifier header")
	ErrNoMatchingRow      = errors.New("metadata CSV has no row for the item")
)

// ReadMetadata returns the title and description from the first row whose
// identifier equals itemID exactly (ruby-reference.md §0). A leading UTF-8
// BOM is stripped and values are kept as they are, leading spaces included.
// A missing identifier header or no matching row is an error (D5).
func ReadMetadata(r io.Reader, itemID string) (Metadata, error) {
	br := bufio.NewReader(r)
	if bom, err := br.Peek(3); err == nil && bytes.Equal(bom, []byte("\xEF\xBB\xBF")) {
		br.Discard(3)
	}
	cr := csv.NewReader(br)
	cr.FieldsPerRecord = -1
	header, err := cr.Read()
	if errors.Is(err, io.EOF) {
		return Metadata{}, ErrNoIdentifierHeader
	}
	if err != nil {
		return Metadata{}, fmt.Errorf("metadata CSV: %w", err)
	}
	idCol := slices.Index(header, "identifier")
	if idCol < 0 {
		return Metadata{}, ErrNoIdentifierHeader
	}
	titleCol, descCol := slices.Index(header, "title"), slices.Index(header, "description")
	field := func(row []string, col int) string {
		if col < 0 || col >= len(row) {
			return ""
		}
		return row[col]
	}
	for {
		row, err := cr.Read()
		if errors.Is(err, io.EOF) {
			return Metadata{}, fmt.Errorf("%w: identifier %q", ErrNoMatchingRow, itemID)
		}
		if err != nil {
			return Metadata{}, fmt.Errorf("metadata CSV: %w", err)
		}
		if field(row, idCol) != itemID {
			continue
		}
		m := Metadata{Title: field(row, titleCol), Description: field(row, descCol)}
		if !utf8.ValidString(m.Title) || !utf8.ValidString(m.Description) {
			return Metadata{}, fmt.Errorf("metadata CSV: row for %q is not valid UTF-8", itemID)
		}
		return m, nil
	}
}
