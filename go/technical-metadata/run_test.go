package main

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The two glink example originals (tracked with Git LFS): one Phase One /
// Capture One file, whose IFD0 sits at the end, and one i2s / Photoshop
// file, whose IFD0 is at offset 8.
const (
	phaseOneTIFF = "testdata/glink001001001.tif"
	i2sTIFF      = "testdata/glink002096001.tif"
)

// fileColumns are the columns filled from the file itself by the tracer
// bullet (#4).
var fileColumns = []string{
	"file_name", "file_size_bytes", "md5_checksum", "file_format", "compression",
	"pixel_width_px", "pixel_height_px", "megapixels", "orientation",
	"bits_per_sample", "total_bit_depth", "samples_per_pixel",
	"photometric_interpretation", "planar_configuration", "resolution_ppi",
	"physical_size_of_image_area_in",
}

// needFixtures skips the test when the LFS fixtures have not been fetched
// (a checkout without git-lfs leaves small pointer files instead).
func needFixtures(t *testing.T) {
	t.Helper()
	for _, p := range []string{phaseOneTIFF, i2sTIFF} {
		fi, err := os.Stat(p)
		if err != nil || fi.Size() < 1<<20 {
			t.Skipf("%s missing or an LFS pointer; run `git lfs pull`", p)
		}
	}
}

func readCSV(t *testing.T, path string) []map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]string
	for _, r := range rows[1:] {
		m := map[string]string{}
		for i, c := range rows[0] {
			m[c] = r[i]
		}
		out = append(out, m)
	}
	return out
}

func csvHeader(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h, err := csv.NewReader(f).Read()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func readJSONL(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		out = append(out, m)
	}
	return out
}

// reference returns the hand-built glink reference rows, keyed by file name.
func reference(t *testing.T) map[string]map[string]string {
	t.Helper()
	ref := map[string]map[string]string{}
	for _, r := range readCSV(t, "testdata/reference.csv") {
		ref[r["file_name"]] = r
	}
	return ref
}

// runTool runs the CLI and returns its exit code and stderr.
func runTool(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var stderr strings.Builder
	code := runMain(context.Background(), args, io.Discard, &stderr, testEnv(nil), noS3)
	return code, stderr.String()
}

// noS3 is an S3 opener for tests that have no S3 inputs.
func noS3(context.Context, string) (s3API, error) {
	return nil, errors.New("test has no S3")
}

// testEnv is an environment lookup that sees only vars, never the real
// process environment.
func testEnv(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func assertColumns(t *testing.T, got, want map[string]string, cols []string) {
	t.Helper()
	for _, c := range cols {
		if got[c] != want[c] {
			t.Errorf("%s %s = %q, want %q", want["file_name"], c, got[c], want[c])
		}
	}
}

func TestRunLocalFixturesMatchReference(t *testing.T) {
	needFixtures(t)
	out := t.TempDir()
	code, stderr := runTool(t, "run", "-o", out, phaseOneTIFF, i2sTIFF)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	csvPath := filepath.Join(out, "technical_metadata.csv")
	if h := csvHeader(t, csvPath); strings.Join(h, ",") != strings.Join(Columns, ",") || len(h) != 63 {
		t.Fatalf("header = %v", h)
	}
	rows := readCSV(t, csvPath)
	if len(rows) != 2 {
		t.Fatalf("got %d rows", len(rows))
	}
	ref := reference(t)
	for _, r := range rows {
		assertColumns(t, r, ref[r["file_name"]], fileColumns)
	}
}

func TestRunOutputOrderIndependentOfWorkers(t *testing.T) {
	needFixtures(t)
	var outputs []string
	for _, w := range []string{"1", "8"} {
		out := t.TempDir()
		// Inputs given in reverse order: output is still sorted.
		if code, stderr := runTool(t, "run", "-workers", w, "-o", out, i2sTIFF, phaseOneTIFF, i2sTIFF); code != 0 {
			t.Fatalf("workers=%s: exit %d: %s", w, code, stderr)
		}
		b, err := os.ReadFile(filepath.Join(out, "technical_metadata.csv"))
		if err != nil {
			t.Fatal(err)
		}
		outputs = append(outputs, string(b))
	}
	if outputs[0] != outputs[1] {
		t.Fatal("output differs between 1 and 8 workers")
	}
	rows := strings.Split(strings.TrimSpace(outputs[0]), "\n")
	if len(rows) != 3 || !strings.HasPrefix(rows[1], "glink001001001.tif,") || !strings.HasPrefix(rows[2], "glink002096001.tif,") {
		t.Fatalf("rows not deduplicated and sorted:\n%s", outputs[0])
	}
}

func TestRunBadInputGoesToErrorsAndExitsNonZero(t *testing.T) {
	needFixtures(t)
	dir := t.TempDir()
	notTIFF := filepath.Join(dir, "glink009999001.tif")
	if err := os.WriteFile(notTIFF, []byte("this is not a TIFF file"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A truncated TIFF: a valid header pointing at an IFD past the end.
	truncated := filepath.Join(dir, "glink009999002.tif")
	if err := os.WriteFile(truncated, []byte("II*\x00\xff\xff\x00\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	code, _ := runTool(t, "run", "-o", out, notTIFF, phaseOneTIFF, truncated)
	if code == 0 {
		t.Fatal("exit code 0, want non-zero")
	}
	rows := readCSV(t, filepath.Join(out, "technical_metadata.csv"))
	if len(rows) != 1 || rows[0]["file_name"] != "glink001001001.tif" {
		t.Fatalf("rows = %v", rows)
	}
	errs := readJSONL(t, filepath.Join(out, "errors.jsonl"))
	if len(errs) != 2 {
		t.Fatalf("errors.jsonl has %d lines, want 2: %v", len(errs), errs)
	}
	for _, e := range errs {
		if e["error"] == "" || e["file_name"] == nil {
			t.Errorf("error record lacks fields: %v", e)
		}
	}
}
