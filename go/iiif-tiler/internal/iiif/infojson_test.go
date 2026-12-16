package iiif

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestWriteInfoJSONMatchesCorrectedFormat(t *testing.T) {
	want, err := os.ReadFile("../../testdata/corrected_info.json")
	if err != nil {
		t.Fatal(err)
	}
	// corrected_info.json comes from the iiif-infoFile-modifier branch; only
	// its @id is a placeholder, so render with that same id.
	const id = "https://< something something >.cloudfront.net/federated/glink/tiles/glink002121-1"
	var got bytes.Buffer
	if err := WriteInfoJSON(&got, id, 4309, 2702); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Errorf("info.json mismatch\n got:\n%s\nwant:\n%s", got.Bytes(), want)
	}
}

func TestWriteInfoJSONDoesNotHTMLEscape(t *testing.T) {
	var got bytes.Buffer
	if err := WriteInfoJSON(&got, "https://h/a?x=1&y=<2>", 10, 10); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.String(), `"@id": "https://h/a?x=1&y=<2>",`) {
		t.Errorf("@id was escaped:\n%s", got.String())
	}
}
