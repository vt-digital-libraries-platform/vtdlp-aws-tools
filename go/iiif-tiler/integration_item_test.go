//go:build vips

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"vtdlp-aws-tools/iiif-tiler/internal/iiif"
)

const goldenRoot = "testdata/golden"

// TestGoldenItems runs the job on each ticket-02 sample item and compares the
// output with the Ruby job's (testdata/golden/README.md lists the intended
// differences). It needs the source images fetched by
// testdata/golden/fetch.sh.
func TestGoldenItems(t *testing.T) {
	src := filepath.Join(goldenRoot, "cache/src")
	if _, err := os.Stat(filepath.Join(src, "federated/glink/golden_metadata.csv")); err != nil {
		t.Skip("golden sources not fetched; run testdata/golden/fetch.sh --sources")
	}
	listing := readListing(t)
	for _, item := range []string{"glink002091", "glink002121", "glink002128"} {
		t.Run(item, func(t *testing.T) {
			out := t.TempDir()
			f := fixture{srcDir: src, outDir: out}
			if log, err := f.run(t, nil,
				"--collection-identifier", "glink", "--access-dir", "federated/glink/"+item+"/Access",
				"--dest-prefix", "federated", "--dest-url", "https://example.cloudfront.net",
				"--csv-path", "federated/glink", "--csv-name", "golden_metadata.csv"); err != nil {
				t.Fatalf("run failed: %v\n%s", err, log)
			}

			goldenItem := filepath.Join(goldenRoot, "ruby/federated/glink", item)
			want := walkFiles(t, goldenItem)
			got := walkFiles(t, filepath.Join(out, "federated/glink", item))
			if len(got) != len(want) {
				t.Errorf("wrote %d JSON files, golden has %d", len(got), len(want))
			}
			for rel, golden := range want {
				compareWithGolden(t, "federated/glink/"+item+"/"+rel, got[rel], golden)
			}

			wantJPEGs := map[string]string{}
			for path, size := range listing {
				if strings.HasPrefix(path, "federated/glink/tiles/"+item+"-") && !zeroSizeTile.MatchString(path) {
					wantJPEGs[path] = size
				}
			}
			infos, _ := filepath.Glob(filepath.Join(goldenRoot, "ruby/federated/glink/tiles", item+"-*", "info.json"))
			var gotJPEGs, edgeFits int
			for _, info := range infos {
				id, w, h := readInfo(t, info)
				base := "federated/glink/tiles/" + filepath.Base(filepath.Dir(info))
				// Every derivative and tile at its planned size, and info.json
				// with the golden @id and size in the D7 format.
				assertImageOutput(t, filepath.Join(out, base), id, w, h)
				// The golden listing has the same paths and sizes, except
				// that some edge tiles are ImageMagick's 1px-smaller fit (D8).
				fits := map[string]string{}
				for _, tl := range iiif.PlanTiles(w, h) {
					fits[tl.Path()] = imageMagickFit(tl)
				}
				for _, rel := range walkJPEGs(t, filepath.Join(out, base)) {
					gotJPEGs++
					path := base + "/" + rel
					golden, ok := wantJPEGs[path]
					if !ok {
						t.Errorf("wrote %s, which golden does not have", path)
						continue
					}
					if got := jpegSize(t, filepath.Join(out, path)); got != golden {
						if fit, isTile := fits[rel]; isTile && fit == golden {
							edgeFits++
						} else {
							t.Errorf("%s: wrote %s, golden is %s", path, got, golden)
						}
					}
				}
			}
			t.Logf("%d edge tiles 1px smaller in golden (D8)", edgeFits)
			if gotJPEGs != len(wantJPEGs) {
				t.Errorf("wrote %d JPEGs, golden has %d (minus zero-size tiles)", gotJPEGs, len(wantJPEGs))
			}
			if _, err := os.Stat(filepath.Join(out, "federated/glink/golden_metadata.csv")); err != nil {
				t.Errorf("CSV not copied: %v", err)
			}
			if _, err := os.Stat(filepath.Join(out, "federated/glink/collection")); !os.IsNotExist(err) {
				t.Errorf("collection/ written (D13): %v", err)
			}
		})
	}
}

func TestFailFastErrors(t *testing.T) {
	tests := []struct {
		name     string
		csv      string // replaces the fixture's CSV; "-" deletes it
		noImages bool
		want     string
	}{
		{name: "missing CSV", csv: "-", want: "read metadata CSV"},
		{name: "no identifier header", csv: "id,title\nitem001,T\n", want: "no identifier header"},
		{name: "no matching row", csv: "identifier,title\nitem002,T\n", want: `no row for the item: identifier "item001"`},
		{name: "empty Access folder", noImages: true, want: "no images found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			if !tt.noImages {
				writePNG(t, f.source("p1.png"), 300, 200)
			}
			if err := os.WriteFile(f.source(".hidden.png"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			switch tt.csv {
			case "":
			case "-":
				if err := os.Remove(filepath.Join(f.srcDir, "coll/meta.csv")); err != nil {
					t.Fatal(err)
				}
			default:
				f.writeCSV(t, tt.csv)
			}
			out, err := f.run(t, defaultEnv)
			if err == nil {
				t.Fatalf("expected non-zero exit, output:\n%s", out)
			}
			if !strings.Contains(out, tt.want) {
				t.Errorf("output lacks %q:\n%s", tt.want, out)
			}
			if _, err := os.Stat(filepath.Join(f.outDir, "federated/coll/tiles")); !os.IsNotExist(err) {
				t.Errorf("tiles written before the metadata check: %v", err)
			}
		})
	}
}

func TestWorkersGiveIdenticalJSON(t *testing.T) {
	f := newFixture(t)
	for i, size := range [][2]int{{300, 200}, {200, 300}, {1300, 700}, {640, 640}, {800, 1250}} {
		writePNG(t, f.source("p"+string(rune('a'+i))+".png"), size[0], size[1])
	}
	outputs := map[string]map[string][]byte{}
	for _, workers := range []string{"1", "8"} {
		g := f
		g.outDir = filepath.Join(t.TempDir(), "out")
		if out, err := g.run(t, append(defaultEnv, "WORKERS="+workers)); err != nil {
			t.Fatalf("WORKERS=%s: %v\n%s", workers, err, out)
		}
		outputs[workers] = walkFiles(t, g.outDir)
	}
	one, eight := outputs["1"], outputs["8"]
	if len(one) != 5+2+5*2 || len(one) != len(eight) {
		t.Fatalf("JSON file counts: WORKERS=1 %d, WORKERS=8 %d, want 17", len(one), len(eight))
	}
	for path, data := range one {
		if !bytes.Equal(data, eight[path]) {
			t.Errorf("%s differs between WORKERS=1 and WORKERS=8", path)
		}
	}
	if !bytes.Contains(one["federated/coll/item001/canvas/p5.json"], []byte(`"label": "Page 5"`)) {
		t.Error("canvas p5 is not page 5")
	}
}

func TestCorruptImageWritesNoManifest(t *testing.T) {
	f := newFixture(t)
	writePNG(t, f.source("p1.png"), 300, 200)
	if err := os.WriteFile(f.source("p2.jpg"), []byte("not a jpeg"), 0o644); err != nil {
		t.Fatal(err)
	}
	writePNG(t, f.source("p3.png"), 300, 200)
	out, err := f.run(t, append(defaultEnv, "WORKERS=2"))
	if err == nil {
		t.Fatalf("expected non-zero exit, output:\n%s", out)
	}
	if !strings.Contains(out, "image p2.jpg") {
		t.Errorf("unclear error:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(f.outDir, "federated/coll/item001")); !os.IsNotExist(err) {
		t.Errorf("manifest folder exists after a failed image: %v", err)
	}
}

func TestBadWorkersSetting(t *testing.T) {
	f := newFixture(t)
	out, err := f.run(t, append(defaultEnv, "WORKERS=zero"))
	if err == nil || !strings.Contains(out, "WORKERS") {
		t.Errorf("want a WORKERS error, got err=%v:\n%s", err, out)
	}
}

func writePNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := gradient(t, w, h)
	defer img.Close()
	if err := img.Pngsave(path, nil); err != nil {
		t.Fatal(err)
	}
}

// zeroSizeTile matches the gem's degenerate tile paths (D9).
var zeroSizeTile = regexp.MustCompile(`/\d+,\d+,(0,\d+|\d+,0)/`)

func readListing(t *testing.T) map[string]string {
	t.Helper()
	f, err := os.Open(filepath.Join(goldenRoot, "ruby/jpegs.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	listing := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		path, dims, _ := strings.Cut(sc.Text(), " ")
		listing[path] = dims
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return listing
}

// readInfo returns a golden info.json's @id and size.
func readInfo(t *testing.T, path string) (string, int, int) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var info struct {
		ID            string `json:"@id"`
		Width, Height int
	}
	if err := json.NewDecoder(f).Decode(&info); err != nil {
		t.Fatal(err)
	}
	return info.ID, info.Width, info.Height
}

func jpegSize(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg, err := jpeg.DecodeConfig(f)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return fmt.Sprintf("%dx%d", cfg.Width, cfg.Height)
}

// imageMagickFit is the size `-resize {xSize}x{ySize}` gives a tile's
// W×H region: the largest aspect-preserving fit, rounded as -resize does. It
// mirrors the helper in internal/iiif/golden_test.go.
func imageMagickFit(tl iiif.Tile) string {
	scale := math.Min(float64(tl.XSize)/float64(tl.W), float64(tl.YSize)/float64(tl.H))
	fit := func(d int) int { return max(1, int(math.Floor(float64(d)*scale+0.5))) }
	return fmt.Sprintf("%dx%d", fit(tl.W), fit(tl.H))
}

// walkFiles returns every .json file under root, keyed by slash path
// relative to root.
func walkFiles(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".json" {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		data, err := os.ReadFile(path)
		out[filepath.ToSlash(rel)] = data
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func walkJPEGs(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".jpg" {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// compareWithGolden requires got to equal the golden file byte for byte,
// except where D11 fixes the gem's canvas thumbnail height: in glink002121,
// page 2's thumbnail is 160 high where the gem wrote page 1's 157, once in
// each of canvas/p2.json, sequence/default.json and manifest.json. It mirrors
// the helper in internal/iiif/manifest_test.go.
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
