//go:build vips

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cshum/vipsgen/vips816"

	"vtdlp-aws-tools/iiif-tiler/internal/iiif"
)

var binPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "iiif-tiler-bin")
	if err != nil {
		panic(err)
	}
	binPath = filepath.Join(dir, "iiif-tiler")
	if out, err := exec.Command("go", "build", "-o", binPath, ".").CombinedOutput(); err != nil {
		panic("go build: " + err.Error() + "\n" + string(out))
	}
	vips.Startup(nil)
	code := m.Run()
	vips.Shutdown()
	os.RemoveAll(dir)
	os.Exit(code)
}

// gradient builds a w×h 8-bit sRGB image with varying content.
func gradient(t *testing.T, w, h int) *vips.Image {
	t.Helper()
	buf := make([]byte, w*h*3)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 3
			buf[i], buf[i+1], buf[i+2] = byte(x), byte(y), byte(x+y)
		}
	}
	img, err := vips.NewImageFromMemory(buf, w, h, 3)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

type fixture struct {
	srcDir, outDir string
	accessDir      string
}

// newFixture lays out <src>/coll/item001/Access/ and returns the paths.
func newFixture(t *testing.T) fixture {
	t.Helper()
	root := t.TempDir()
	f := fixture{srcDir: filepath.Join(root, "src"), outDir: filepath.Join(root, "out"), accessDir: "coll/item001/Access/"}
	if err := os.MkdirAll(filepath.Join(f.srcDir, f.accessDir), 0o755); err != nil {
		t.Fatal(err)
	}
	f.writeCSV(t, "identifier,title,description\nitem001,Item one,\n")
	return f
}

func (f fixture) writeCSV(t *testing.T, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.srcDir, "coll/meta.csv"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) source(name string) string { return filepath.Join(f.srcDir, f.accessDir, name) }

func (f fixture) run(t *testing.T, env []string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(binPath, append([]string{"--src-dir", f.srcDir, "--out-dir", f.outDir}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

var defaultEnv = []string{
	"COLLECTION_IDENTIFIER=coll",
	"ACCESS_DIR=coll/item001/Access/",
	"DEST_PREFIX=federated",
	"DEST_URL=https://iiif.example.org",
	"CSV_PATH=coll",
	"CSV_NAME=meta.csv",
}

func TestLocalModeJPEG(t *testing.T) {
	f := newFixture(t)
	img := gradient(t, 2400, 1600)
	defer img.Close()
	// EXIF orientation 6 (rotate 90°) must be ignored: output stays 2400×1600.
	if err := img.SetOrientation(6); err != nil {
		t.Fatal(err)
	}
	if err := img.Jpegsave(f.source("page.jpg"), &vips.JpegsaveOptions{Q: 85, Keep: vips.KeepAll}); err != nil {
		t.Fatal(err)
	}
	if out, err := f.run(t, defaultEnv); err != nil {
		t.Fatalf("run failed: %v\n%s", err, out)
	}
	assertImageOutput(t, filepath.Join(f.outDir, "federated/coll/tiles/item001-1"), "https://iiif.example.org/federated/coll/tiles/item001-1", 2400, 1600)
}

func TestLocalModeCMYKTIFF(t *testing.T) {
	f := newFixture(t)
	img := gradient(t, 1300, 900)
	defer img.Close()
	if err := img.IccTransform("cmyk", &vips.IccTransformOptions{InputProfile: "srgb", Intent: vips.IntentRelative, Depth: 8}); err != nil {
		t.Fatal(err)
	}
	if img.Interpretation() != vips.InterpretationCmyk || !img.HasICCProfile() {
		t.Fatalf("fixture is not CMYK with a profile: interpretation=%v icc=%v", img.Interpretation(), img.HasICCProfile())
	}
	if err := img.Tiffsave(f.source("page.tif"), nil); err != nil {
		t.Fatal(err)
	}
	if out, err := f.run(t, defaultEnv); err != nil {
		t.Fatalf("run failed: %v\n%s", err, out)
	}
	imageDir := filepath.Join(f.outDir, "federated/coll/tiles/item001-1")
	assertImageOutput(t, imageDir, "https://iiif.example.org/federated/coll/tiles/item001-1", 1300, 900)
	// Saturated gradient colours fall outside the CMYK gamut, so sample only
	// in-gamut points and allow for round-trip error.
	assertGradientColours(t, filepath.Join(imageDir, "full/full/0/default.jpg"), 12, [2]int{40, 30}, [2]int{30, 40}, [2]int{60, 60}, [2]int{20, 90})
}

func TestLocalMode16BitTIFF(t *testing.T) {
	f := newFixture(t)
	img := gradient(t, 1030, 515)
	defer img.Close()
	if err := img.Colourspace(vips.InterpretationRgb16, nil); err != nil {
		t.Fatal(err)
	}
	if img.BandFormat() != vips.BandFormatUshort {
		t.Fatalf("fixture is not 16-bit: %v", img.BandFormat())
	}
	if err := img.Tiffsave(f.source("Page.TIFF"), nil); err != nil {
		t.Fatal(err)
	}
	if out, err := f.run(t, defaultEnv); err != nil {
		t.Fatalf("run failed: %v\n%s", err, out)
	}
	imageDir := filepath.Join(f.outDir, "federated/coll/tiles/item001-1")
	assertImageOutput(t, imageDir, "https://iiif.example.org/federated/coll/tiles/item001-1", 1030, 515)
	assertGradientColours(t, filepath.Join(imageDir, "full/full/0/default.jpg"), 4, [2]int{40, 30}, [2]int{100, 50}, [2]int{200, 20}, [2]int{130, 110})
}

func TestFlagsOverrideEnvAndIDIsEscaped(t *testing.T) {
	f := newFixture(t)
	img := gradient(t, 300, 200)
	defer img.Close()
	if err := img.Pngsave(f.source("p.png"), nil); err != nil {
		t.Fatal(err)
	}
	out, err := f.run(t, defaultEnv, "--dest-url", "https://iiif.example.org/a b", "--dest-prefix", "other")
	if err != nil {
		t.Fatalf("run failed: %v\n%s", err, out)
	}
	assertImageOutput(t, filepath.Join(f.outDir, "other/coll/tiles/item001-1"), "https://iiif.example.org/a%20b/other/coll/tiles/item001-1", 300, 200)
}

func TestVersionFlag(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "iiif-tiler")
	build := exec.Command("go", "build", "-ldflags", "-X main.version=9.8.7", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "--version")
	cmd.Env = []string{} // no settings at all: --version needs none
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("--version failed: %v\n%s", err, out)
	}
	if string(out) != "iiif-tiler 9.8.7\n" {
		t.Errorf("--version printed %q, want %q", out, "iiif-tiler 9.8.7\n")
	}
}

// The image has no ImageMagick, so BMP is not an input type (D4): a .bmp
// in the Access folder is ignored, like any other non-image file.
func TestBMPIsNotAnImage(t *testing.T) {
	f := newFixture(t)
	img := gradient(t, 300, 200)
	defer img.Close()
	if err := img.Pngsave(f.source("a.png"), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.source("b.bmp"), []byte("BM not decoded"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := f.run(t, defaultEnv)
	if err != nil {
		t.Fatalf("run failed: %v\n%s", err, out)
	}
	assertImageOutput(t, filepath.Join(f.outDir, "federated/coll/tiles/item001-1"), "https://iiif.example.org/federated/coll/tiles/item001-1", 300, 200)
	if _, err := os.Stat(filepath.Join(f.outDir, "federated/coll/tiles/item001-2")); !os.IsNotExist(err) {
		t.Errorf("the .bmp became page 2 (stat err %v)", err)
	}
}

func TestMissingSourceFolderFails(t *testing.T) {
	f := newFixture(t)
	f.writeCSV(t, "identifier\nnope\n")
	out, err := f.run(t, defaultEnv, "--access-dir", "coll/nope/Access/")
	if err == nil {
		t.Fatalf("expected non-zero exit, output:\n%s", out)
	}
	if !strings.Contains(out, "read source folder") || !strings.Contains(out, "no such file or directory") {
		t.Errorf("unclear error message:\n%s", out)
	}
}

func TestUndecodableImageFails(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(f.source("broken.jpg"), []byte("this is not a jpeg"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := f.run(t, defaultEnv)
	if err == nil {
		t.Fatalf("expected non-zero exit, output:\n%s", out)
	}
	if !strings.Contains(out, "image broken.jpg") || !strings.Contains(out, "decode") {
		t.Errorf("unclear error message:\n%s", out)
	}
}

// assertGradientColours decodes a full-size output and checks sampled pixels
// against the sRGB gradient the fixture was built from, so a missing or wrong
// colour conversion shows up as shifted values.
func assertGradientColours(t *testing.T, path string, tolerance int, points ...[2]int) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := jpeg.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range points {
		x, y := p[0], p[1]
		r, g, b, _ := img.At(x, y).RGBA()
		got := [3]int{int(r >> 8), int(g >> 8), int(b >> 8)}
		want := [3]int{int(byte(x)), int(byte(y)), int(byte(x + y))}
		for c := range 3 {
			if d := got[c] - want[c]; d > tolerance || d < -tolerance {
				t.Errorf("%s pixel (%d,%d) = %v, want %v ±%d", path, x, y, got, want, tolerance)
				break
			}
		}
	}
}

func assertImageOutput(t *testing.T, imageDir, wantID string, w, h int) {
	t.Helper()
	for _, d := range iiif.PlanDerivatives(w, h) {
		assertJPEG(t, filepath.Join(imageDir, d.Path), d.Width, d.Height)
	}
	for _, tl := range iiif.PlanTiles(w, h) {
		assertJPEG(t, filepath.Join(imageDir, tl.Path()), tl.XSize, tl.YSize)
	}
	assertInfoJSON(t, filepath.Join(imageDir, "info.json"), wantID, w, h)
}

func assertInfoJSON(t *testing.T, path, wantID string, w, h int) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if keys := topLevelKeys(t, data); strings.Join(keys, ",") != "@context,@id,profile,protocol,tiles,width,height" {
		t.Errorf("info.json keys = %v", keys)
	}
	var info struct {
		ID      string            `json:"@id"`
		Profile []json.RawMessage `json:"profile"`
		Tiles   []json.RawMessage `json:"tiles"`
		Width   int               `json:"width"`
		Height  int               `json:"height"`
		Sizes   any               `json:"sizes"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		t.Fatal(err)
	}
	if info.ID != wantID || info.Width != w || info.Height != h || info.Sizes != nil {
		t.Errorf("info.json id=%q %dx%d sizes=%v; want id=%q %dx%d, no sizes", info.ID, info.Width, info.Height, info.Sizes, wantID, w, h)
	}
	var profile struct{ Formats []string }
	if len(info.Profile) != 2 || json.Unmarshal(info.Profile[1], &profile) != nil || strings.Join(profile.Formats, ",") != "jpg" {
		t.Errorf("info.json profile[1].formats = %v", profile.Formats)
	}
	if len(info.Tiles) != 1 || strings.Join(topLevelKeys(t, info.Tiles[0]), ",") != "scaleFactors,width" {
		t.Errorf("info.json tiles = %s", info.Tiles)
	}
}

func topLevelKeys(t *testing.T, data []byte) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		t.Fatalf("not a JSON object: %s", data)
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, tok.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return keys
}

// assertJPEG checks pixel size, and that the file is a baseline 3-component
// JPEG with 4:4:4 sampling and no EXIF or ICC segments.
func assertJPEG(t *testing.T, path string, w, h int) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
		return
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Errorf("%s: %v", path, err)
		return
	}
	if cfg.Width != w || cfg.Height != h {
		t.Errorf("%s: %dx%d, want %dx%d", path, cfg.Width, cfg.Height, w, h)
	}
	baseline := false
	for i := 2; i+4 <= len(data) && data[i] == 0xFF; {
		marker := data[i+1]
		if marker == 0xDA { // start of scan: headers are done
			break
		}
		n := int(binary.BigEndian.Uint16(data[i+2:]))
		seg := data[i+4 : i+2+n]
		switch {
		case marker == 0xC0:
			baseline = true
			if seg[5] != 3 {
				t.Errorf("%s: %d components, want 3", path, seg[5])
			}
			for c := 0; c < int(seg[5]); c++ {
				if s := seg[6+c*3+1]; s != 0x11 {
					t.Errorf("%s: component %d sampling %#x, want 0x11 (4:4:4)", path, c, s)
				}
			}
		case marker >= 0xC1 && marker <= 0xCF && marker != 0xC4 && marker != 0xC8 && marker != 0xCC:
			t.Errorf("%s: SOF marker %#x, want baseline (0xC0)", path, marker)
		case marker == 0xE1 && bytes.HasPrefix(seg, []byte("Exif")):
			t.Errorf("%s: has EXIF", path)
		case marker == 0xE2 && bytes.HasPrefix(seg, []byte("ICC_PROFILE")):
			t.Errorf("%s: has ICC profile", path)
		}
		i += 2 + n
	}
	if !baseline {
		t.Errorf("%s: no baseline SOF0 marker", path)
	}
}
