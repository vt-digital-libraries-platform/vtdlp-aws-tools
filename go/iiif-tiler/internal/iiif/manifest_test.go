package iiif

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const goldenBaseURL = "https://example.cloudfront.net"

// TestManifestFilesMatchGolden renders each sample item's manifest and
// satellite JSON from the golden info.json sizes and metadata CSV, and
// compares them with the Ruby job's files byte for byte. The only allowed
// difference is the canvas thumbnail height fix (D11).
func TestManifestFilesMatchGolden(t *testing.T) {
	items, err := filepath.Glob(filepath.Join(goldenDir, "federated/glink/glink*"))
	if err != nil || len(items) == 0 {
		t.Fatalf("no golden items (err %v)", err)
	}
	for _, itemDir := range items {
		item := filepath.Base(itemDir)
		t.Run(item, func(t *testing.T) {
			f, err := os.Open(filepath.Join(goldenDir, "golden_metadata.csv"))
			if err != nil {
				t.Fatal(err)
			}
			md, err := ReadMetadata(f, item)
			f.Close()
			if err != nil {
				t.Fatal(err)
			}
			in := ManifestInput{
				BaseURL:  goldenBaseURL,
				Paths:    ItemPaths{Prefix: "/federated/glink", ItemID: item},
				Metadata: md,
			}
			for n := 1; ; n++ {
				raw, err := os.ReadFile(filepath.Join(goldenDir, "federated/glink/tiles", item+"-"+strconv.Itoa(n), "info.json"))
				if os.IsNotExist(err) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				var info struct{ Width, Height int }
				if err := json.Unmarshal(raw, &info); err != nil {
					t.Fatal(err)
				}
				in.Pages = append(in.Pages, NewPage(info.Width, info.Height))
			}

			files, err := ManifestFiles(in)
			if err != nil {
				t.Fatal(err)
			}
			want := goldenJSONFiles(t, itemDir)
			if len(files) != len(want) {
				t.Errorf("got %d files, golden has %d", len(files), len(want))
			}
			for _, f := range files {
				golden, ok := want[f.Path]
				if !ok {
					t.Errorf("unexpected file %s", f.Path)
					continue
				}
				compareWithGolden(t, f.Path, f.Data, golden)
			}
		})
	}
}

func goldenJSONFiles(t *testing.T, itemDir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(itemDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(goldenDir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		out[filepath.ToSlash(rel)] = data
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// compareWithGolden requires got to equal the golden file byte for byte,
// except where D11 fixes the gem's canvas thumbnail height: in glink002121,
// page 2's thumbnail is 160 high where the gem wrote page 1's 157, once in
// each of canvas/p2.json, sequence/default.json and manifest.json.
func compareWithGolden(t *testing.T, path string, got, golden []byte) {
	t.Helper()
	d11 := strings.HasPrefix(path, "federated/glink/glink002121/") &&
		(strings.HasSuffix(path, "/canvas/p2.json") || strings.HasSuffix(path, "/sequence/default.json") || strings.HasSuffix(path, "/manifest.json"))
	if !d11 {
		if !bytes.Equal(got, golden) {
			t.Errorf("%s differs from golden\n got:\n%s\nwant:\n%s", path, got, golden)
		}
		return
	}
	gotLines, goldenLines := strings.Split(string(got), "\n"), strings.Split(string(golden), "\n")
	if len(gotLines) != len(goldenLines) {
		t.Errorf("%s: %d lines, golden has %d\n got:\n%s", path, len(gotLines), len(goldenLines), got)
		return
	}
	var diffs int
	for i := range gotLines {
		if gotLines[i] == goldenLines[i] {
			continue
		}
		diffs++
		if strings.TrimSpace(goldenLines[i]) != `"height": 157,` || strings.Replace(goldenLines[i], "157", "160", 1) != gotLines[i] {
			t.Errorf("%s line %d: got %q, golden %q", path, i+1, gotLines[i], goldenLines[i])
		}
	}
	if diffs != 1 {
		t.Errorf("%s: %d differing lines, want exactly the one D11 thumbnail height", path, diffs)
	}
}

func TestManifestFilesEscapeIDsButNotImageURIs(t *testing.T) {
	files, err := ManifestFiles(ManifestInput{
		BaseURL: "https://h.example",
		Paths:   ItemPaths{Prefix: "/fed/coll", ItemID: "item 1"},
		Pages:   []Page{NewPage(2000, 1500)},
	})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	wantPaths := "fed/coll/item%201/manifest.json fed/coll/item%201/sequence/default.json fed/coll/item%201/canvas/p1.json fed/coll/item%201/annotation/p1.json"
	if got := strings.Join(paths, " "); got != wantPaths {
		t.Errorf("paths = %s\nwant %s", got, wantPaths)
	}
	m := string(files[0].Data)
	for _, want := range []string{
		`"@id": "https://h.example/fed/coll/item%201/manifest.json"`,
		`"@id": "https://h.example/fed/coll/item%201/sequence/default.json"`,
		`"@id": "https://h.example/fed/coll/item%201/canvas/p1.json"`,
		`"@id": "https://h.example/fed/coll/item%201/annotation/p1.json"`,
		`"on": "https://h.example/fed/coll/item%201/canvas/p1.json"`,
		`"@id": "https://h.example/fed/coll/tiles/item 1-1/full/250,/0/default.jpg"`,
		`"@id": "https://h.example/fed/coll/tiles/item 1-1/full/full/0/default.jpg"`,
		`"@id": "https://h.example/fed/coll/tiles/item 1-1"`,
	} {
		if !strings.Contains(m, want) {
			t.Errorf("manifest lacks %s\n%s", want, m)
		}
	}
}

func TestManifestLabelAndDescription(t *testing.T) {
	render := func(md Metadata) string {
		files, err := ManifestFiles(ManifestInput{BaseURL: "https://h", Paths: ItemPaths{Prefix: "/p", ItemID: "i"}, Metadata: md, Pages: []Page{NewPage(1300, 1300)}})
		if err != nil {
			t.Fatal(err)
		}
		return string(files[0].Data)
	}
	m := render(Metadata{})
	if !strings.Contains(m, `"label": "",`) || strings.Contains(m, `"description"`) {
		t.Errorf("want empty label and no description:\n%s", m)
	}
	m = render(Metadata{Title: " T", Description: " a\xe2\x80\xa8b <&>"})
	if !strings.Contains(m, "\"label\": \" T\",\n  \"description\": \" a\xe2\x80\xa8b <&>\",\n  \"thumbnail\"") {
		t.Errorf("label/description not kept raw:\n%s", m)
	}
}

func TestCanvasDoubledWhenEitherSideUnder1200(t *testing.T) {
	files, err := ManifestFiles(ManifestInput{BaseURL: "https://h", Paths: ItemPaths{Prefix: "/p", ItemID: "i"}, Pages: []Page{NewPage(1199, 3000), NewPage(1200, 1200)}})
	if err != nil {
		t.Fatal(err)
	}
	var c1, c2 struct {
		Width, Height int
		Thumbnail     struct{ Width, Height int }
		Images        []struct {
			Resource struct{ Width, Height int }
		}
	}
	if err := json.Unmarshal(files[2].Data, &c1); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(files[4].Data, &c2); err != nil {
		t.Fatal(err)
	}
	if c1.Width != 2398 || c1.Height != 6000 || c1.Images[0].Resource.Width != 1199 || c1.Images[0].Resource.Height != 3000 {
		t.Errorf("canvas 1 = %+v, want 2398x6000 with resource 1199x3000", c1)
	}
	if c1.Thumbnail.Width != 100 || c1.Thumbnail.Height != 250 {
		t.Errorf("canvas 1 thumbnail = %+v, want 100x250", c1.Thumbnail)
	}
	if c2.Width != 1200 || c2.Height != 1200 || c2.Thumbnail.Height != 250 {
		t.Errorf("canvas 2 = %+v, want 1200x1200, thumbnail height 250", c2)
	}
}

func TestUnescapeLineSeparatorsKeepsLiteralBackslash(t *testing.T) {
	got, err := marshalRubyJSON(`\u2028` + "\xe2\x80\xa9")
	if err != nil {
		t.Fatal(err)
	}
	if want := "\"\\\\u2028\xe2\x80\xa9\"\n"; string(got) != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
