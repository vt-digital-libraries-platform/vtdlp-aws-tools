package main

import (
	"context"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testBucket = "<dev-source-bucket>"

// s3Columns are fileColumns plus the columns only an S3 read fills.
var s3Columns = slices.Concat(fileColumns, []string{"s3_crc64nvme_checksum", "s3_uri"})

// s3Fixtures serves both LFS fixtures from a fake S3 at their glink keys,
// with the single-part ETags and CRC64NVMEs that real S3 reported.
func s3Fixtures(t *testing.T) (*fakeS3, map[string]string) {
	t.Helper()
	needFixtures(t)
	ref := reference(t)
	f := newFakeS3()
	uris := map[string]string{}
	for _, p := range []string{phaseOneTIFF, i2sTIFF} {
		name := filepath.Base(p)
		r := ref[name]
		key := r["s3_uri"][len("s3://"+testBucket+"/"):]
		f.putFile(t, testBucket, key, p, r["md5_checksum"], r["s3_crc64nvme_checksum"])
		uris[name] = r["s3_uri"]
	}
	return f, uris
}

func processOne(t *testing.T, in Input, opts RunOptions) *Record {
	t.Helper()
	res := processAll(context.Background(), []Input{in}, opts)
	if len(res.Errors) > 0 {
		t.Fatalf("errors: %v", res.Errors)
	}
	return res.Records[0]
}

func TestS3SinglePartUsesHeadAndRangedGetsOnly(t *testing.T) {
	ref := reference(t)
	// Phase One (79 MB) keeps its metadata in the last ~70 KB; i2s
	// (371 MB) in the first ~28 KB and the last ~1.2 KB.
	for _, name := range []string{"glink001001001.tif", "glink002096001.tif"} {
		f, uris := s3Fixtures(t)
		in, err := parseInput(uris[name])
		if err != nil {
			t.Fatal(err)
		}
		r := processOne(t, in, RunOptions{Workers: 1, S3: f})

		heads, ranged, full, served := f.stats()
		if heads != 1 || full != 0 || ranged == 0 {
			t.Fatalf("%s: heads=%d ranged=%d full=%d, want 1 HEAD and ranged GETs only", name, heads, ranged, full)
		}
		if served > 512<<10 {
			t.Fatalf("%s: fetched %d bytes, want < 512 KiB", name, served)
		}
		t.Logf("%s: %d ranged GETs, %d bytes of %s", name, ranged, served, r.Values["file_size_bytes"])
		assertColumns(t, r.Values, ref[name], s3Columns)
		if r.Location != uris[name] {
			t.Errorf("Location = %q", r.Location)
		}
	}
}

func TestS3MultipartETagStreamsMD5(t *testing.T) {
	needFixtures(t)
	ref := reference(t)
	name := "glink001001001.tif"
	f := newFakeS3()
	// A 5-part upload: the ETag is the MD5 of the part MD5s, not of the
	// object, and must not be used.
	f.putFile(t, testBucket, "x/"+name, phaseOneTIFF, "0123456789abcdef0123456789abcdef-5", "")
	in, _ := parseInput("s3://" + testBucket + "/x/" + name)
	r := processOne(t, in, RunOptions{Workers: 1, S3: f})

	if got, want := r.Values["md5_checksum"], ref[name]["md5_checksum"]; got != want {
		t.Fatalf("md5 = %q, want %q", got, want)
	}
	if _, _, full, _ := f.stats(); full != 1 {
		t.Fatalf("full GETs = %d, want 1 streaming read", full)
	}
	if r.Values["s3_crc64nvme_checksum"] != "" {
		t.Errorf("crc64nvme = %q, want blank when S3 has none", r.Values["s3_crc64nvme_checksum"])
	}
}

// Known-good SHA1s of the fixtures (shasum).
var fixtureSHA1 = map[string]string{
	"glink001001001.tif": "97ef907e5a71f808f12891e6b5b851aca40ceac8",
	"glink002096001.tif": "059da2279d3b53fe04c6225fd79b01ec0e44d60d",
}

func TestSHA1ForLocalAndS3Inputs(t *testing.T) {
	f, uris := s3Fixtures(t)
	ref := reference(t)
	for _, arg := range []string{phaseOneTIFF, i2sTIFF, uris["glink001001001.tif"], uris["glink002096001.tif"]} {
		in, err := parseInput(arg)
		if err != nil {
			t.Fatal(err)
		}
		r := processOne(t, in, RunOptions{Workers: 1, S3: f, SHA1: true})
		if got, want := r.Extra["sha1_checksum"], fixtureSHA1[in.Name]; got != want {
			t.Errorf("%s: sha1 = %q, want %q", arg, got, want)
		}
		if got, want := r.Values["md5_checksum"], ref[in.Name]["md5_checksum"]; got != want {
			t.Errorf("%s: md5 = %q, want %q", arg, got, want)
		}
		if len(r.Warnings) > 0 {
			t.Errorf("%s: warnings %v", arg, r.Warnings)
		}
	}
	if _, _, full, _ := f.stats(); full != 2 {
		t.Fatalf("full GETs = %d, want one per S3 object", full)
	}
}

func TestS3OutputMatchesLocalExceptS3Columns(t *testing.T) {
	f, uris := s3Fixtures(t)
	for _, p := range []string{phaseOneTIFF, i2sTIFF} {
		name := filepath.Base(p)
		local, _ := parseInput(p)
		remote, _ := parseInput(uris[name])
		lr := processOne(t, local, RunOptions{Workers: 1})
		sr := processOne(t, remote, RunOptions{Workers: 1, S3: f})
		for _, c := range Columns {
			if !slices.Contains(fileColumns, c) && slices.Contains(s3Columns, c) {
				if sr.Values[c] == "" {
					t.Errorf("%s: S3 %s is blank", name, c)
				}
				continue
			}
			if lr.Values[c] != sr.Values[c] {
				t.Errorf("%s %s: local %q, S3 %q", name, c, lr.Values[c], sr.Values[c])
			}
		}
	}
}

func TestRunCLIWithS3Input(t *testing.T) {
	f, uris := s3Fixtures(t)
	ref := reference(t)
	out := t.TempDir()
	var stderr strings.Builder
	openS3 := func(context.Context, string) (s3API, error) { return f, nil }
	code := runMain(context.Background(),
		[]string{"run", "-o", out, "-sha1", "-s3-concurrency", "2", "-hash-concurrency", "1", uris["glink002096001.tif"], phaseOneTIFF},
		io.Discard, &stderr, testEnv(nil), openS3)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	rows := readCSV(t, filepath.Join(out, "technical_metadata.csv"))
	if len(rows) != 2 {
		t.Fatalf("got %d rows", len(rows))
	}
	for _, r := range rows {
		cols := s3Columns
		if r["file_name"] == "glink001001001.tif" { // read locally
			cols = fileColumns
		}
		assertColumns(t, r, ref[r["file_name"]], cols)
	}
}
