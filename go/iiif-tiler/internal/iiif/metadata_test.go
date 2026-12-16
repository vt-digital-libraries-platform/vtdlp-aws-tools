package iiif

import (
	"errors"
	"strings"
	"testing"
)

func TestReadMetadata(t *testing.T) {
	const csv = "\xEF\xBB\xBFidentifier,title,description\n" +
		"item000,Wrong,Wrong row\n" +
		"item001, Leading space title, Leading space desc\n" +
		"item001,Second match,Ignored\n" +
		"item002,No description,\n" +
		"item003\n" +
		" item004,Padded id,Must not match item004\n"

	tests := []struct {
		id   string
		want Metadata
	}{
		{"item001", Metadata{Title: " Leading space title", Description: " Leading space desc"}},
		{"item002", Metadata{Title: "No description", Description: ""}},
		{"item003", Metadata{Title: "", Description: ""}},
	}
	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			got, err := ReadMetadata(strings.NewReader(csv), tt.id)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestReadMetadataErrors(t *testing.T) {
	tests := []struct {
		name, csv, id string
		want          error
	}{
		{"no identifier header", "id,title\nitem001,T\n", "item001", ErrNoIdentifierHeader},
		{"empty file", "", "item001", ErrNoIdentifierHeader},
		{"no matching row", "identifier,title\nitem001,T\n", "item004", ErrNoMatchingRow},
		{"exact match only", "identifier,title\n item004 ,T\n", "item004", ErrNoMatchingRow},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ReadMetadata(strings.NewReader(tt.csv), tt.id)
			if !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestReadMetadataRejectsInvalidUTF8(t *testing.T) {
	_, err := ReadMetadata(strings.NewReader("identifier,title\nitem001,\xff\n"), "item001")
	if err == nil {
		t.Error("want an error for invalid UTF-8, as Ruby's JSON generator raises")
	}
}
