package iiif

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const goldenDir = "../../testdata/golden/ruby"

// zeroSizeTile matches the gem's degenerate tile paths: a region 0 wide or 0
// high (D9).
var zeroSizeTile = regexp.MustCompile(`/\d+,\d+,(0,\d+|\d+,0)/`)

// TestGoldenListingMatchesPlans checks the Ruby job's JPEG listing against the
// tile and derivative plans for each reference image: same paths, and nothing
// extra besides the zero-size tiles Go drops (D9). Derivatives have the same
// pixel size. Tiles are xSize×ySize in Go, while the gem's -resize fits the
// region inside that box keeping its aspect ratio, so an edge tile can be 1px
// smaller in the golden output (D8); the golden size must be exactly that fit.
func TestGoldenListingMatchesPlans(t *testing.T) {
	listing := readGoldenListing(t)

	infos, err := filepath.Glob(filepath.Join(goldenDir, "federated/glink/tiles/*/info.json"))
	if err != nil || len(infos) == 0 {
		t.Fatalf("no golden info.json files (err %v)", err)
	}

	// planned maps each path to its size in Go and in the golden output.
	type sizes struct{ goSize, rubySize string }
	planned := map[string]sizes{}
	for _, path := range infos {
		var info struct{ Width, Height int }
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &info); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		base, err := filepath.Rel(goldenDir, filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range PlanDerivatives(info.Width, info.Height) {
			size := dims(d.Width, d.Height)
			planned[base+"/"+d.Path] = sizes{size, size}
		}
		for _, tile := range PlanTiles(info.Width, info.Height) {
			planned[base+"/"+tile.Path()] = sizes{dims(tile.XSize, tile.YSize), imageMagickFit(tile)}
		}
	}

	var zeroSize, fitDiffs int
	for path, got := range listing {
		want, ok := planned[path]
		switch {
		case !ok && zeroSizeTile.MatchString(path):
			zeroSize++
		case !ok:
			t.Errorf("golden has %s, which is not planned", path)
		case got != want.rubySize:
			t.Errorf("%s: golden is %s, ImageMagick fit of planned %s is %s", path, got, want.goSize, want.rubySize)
		case got != want.goSize:
			fitDiffs++
		}
	}
	var missing []string
	for path := range planned {
		if _, ok := listing[path]; !ok {
			missing = append(missing, path)
		}
	}
	sort.Strings(missing)
	for _, path := range missing {
		t.Errorf("planned %s, which is not in golden", path)
	}
	t.Logf("%d zero-size tiles dropped, %d tiles 1px smaller in golden", zeroSize, fitDiffs)
	if zeroSize == 0 {
		t.Error("golden has no zero-size tiles; the D9 quirk is not exercised")
	}
}

// imageMagickFit is the size `-resize {xSize}x{ySize}` gives a W×H region:
// the largest aspect-preserving fit, rounded as in PlanDerivatives.
func imageMagickFit(tile Tile) string {
	scale := math.Min(float64(tile.XSize)/float64(tile.W), float64(tile.YSize)/float64(tile.H))
	return dims(fitDim(tile.W, scale), fitDim(tile.H, scale))
}

func dims(w, h int) string { return fmt.Sprintf("%dx%d", w, h) }

func readGoldenListing(t *testing.T) map[string]string {
	t.Helper()
	f, err := os.Open(filepath.Join(goldenDir, "jpegs.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	listing := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		path, dims, ok := strings.Cut(sc.Text(), " ")
		if !ok {
			t.Fatalf("bad jpegs.txt line %q", sc.Text())
		}
		listing[path] = dims
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return listing
}
