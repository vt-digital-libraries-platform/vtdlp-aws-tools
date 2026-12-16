//go:build vips && s3

package main

// These tests run the binary in S3 mode against a local S3-compatible
// server. scripts/test-s3.sh starts one (SeaweedFS) and sets:
//
//	S3_TEST_ENDPOINT                                  e.g. http://seaweedfs:8333
//	S3_TEST_ACCESS_KEY, S3_TEST_SECRET_KEY            may create buckets and write
//	S3_TEST_READONLY_ACCESS_KEY, S3_TEST_READONLY_SECRET_KEY  may only list and read

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type s3Server struct {
	t                  *testing.T
	client             *s3.Client
	endpoint           string
	accessKey, secret  string
	roAccess, roSecret string
}

func newS3Server(t *testing.T) s3Server {
	t.Helper()
	s := s3Server{
		t:         t,
		endpoint:  os.Getenv("S3_TEST_ENDPOINT"),
		accessKey: os.Getenv("S3_TEST_ACCESS_KEY"),
		secret:    os.Getenv("S3_TEST_SECRET_KEY"),
		roAccess:  os.Getenv("S3_TEST_READONLY_ACCESS_KEY"),
		roSecret:  os.Getenv("S3_TEST_READONLY_SECRET_KEY"),
	}
	if s.endpoint == "" || s.accessKey == "" || s.secret == "" || s.roAccess == "" || s.roSecret == "" {
		t.Fatal("S3_TEST_* not set; run scripts/test-s3.sh")
	}
	s.client = s3.New(s3.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(s.endpoint),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider(s.accessKey, s.secret, ""),
	})
	return s
}

// bucket creates a bucket named prefix plus a random suffix, or exactly name
// when exact is set, and returns its name.
func (s s3Server) bucket(name string, exact bool) string {
	s.t.Helper()
	if !exact {
		b := make([]byte, 4)
		rand.Read(b)
		name += "-" + hex.EncodeToString(b)
	}
	_, err := s.client.CreateBucket(context.Background(), &s3.CreateBucketInput{Bucket: aws.String(name)})
	var owned *types.BucketAlreadyOwnedByYou
	if err != nil && !errors.As(err, &owned) {
		s.t.Fatalf("create bucket %s: %v", name, err)
	}
	return name
}

func (s s3Server) put(bucket, key string, data []byte) {
	s.t.Helper()
	if _, err := s.client.PutObject(context.Background(), &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(key), Body: bytes.NewReader(data),
	}); err != nil {
		s.t.Fatalf("put s3://%s/%s: %v", bucket, key, err)
	}
}

// seed uploads every file under root to bucket, keyed by its slash path
// relative to root.
func (s s3Server) seed(bucket, root string) {
	s.t.Helper()
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		s.put(bucket, filepath.ToSlash(rel), data)
		return nil
	})
	if err != nil {
		s.t.Fatal(err)
	}
}

type s3Object struct {
	contentType string
	data        []byte // only for .json and .csv keys
}

// objects returns every object in bucket by key.
func (s s3Server) objects(bucket string) map[string]s3Object {
	s.t.Helper()
	ctx := context.Background()
	out := map[string]s3Object{}
	p := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{Bucket: aws.String(bucket)})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			s.t.Fatalf("list s3://%s: %v", bucket, err)
		}
		for _, o := range page.Contents {
			key := aws.ToString(o.Key)
			get, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: o.Key})
			if err != nil {
				s.t.Fatalf("get s3://%s/%s: %v", bucket, key, err)
			}
			obj := s3Object{contentType: aws.ToString(get.ContentType)}
			if ext := filepath.Ext(key); ext == ".json" || ext == ".csv" {
				obj.data, err = io.ReadAll(get.Body)
			}
			get.Body.Close()
			if err != nil {
				s.t.Fatal(err)
			}
			out[key] = obj
		}
	}
	return out
}

// run runs the binary in S3 mode with the server's read-write credentials,
// or its read-only ones when readOnly is set. PATH starts with a folder
// holding a fake `aws` that leaves a marker if anything runs it; run fails
// the test if it was, or if the job leaves anything in TMPDIR.
func (s s3Server) run(env []string, readOnly bool, args ...string) (string, error) {
	s.t.Helper()
	ak, sk := s.accessKey, s.secret
	if readOnly {
		ak, sk = s.roAccess, s.roSecret
	}
	fakeBin := s.t.TempDir()
	marker := filepath.Join(fakeBin, "aws-was-run")
	script := "#!/bin/sh\ntouch " + marker + "\nexit 1\n"
	if err := os.WriteFile(filepath.Join(fakeBin, "aws"), []byte(script), 0o755); err != nil {
		s.t.Fatal(err)
	}
	tmp := s.t.TempDir()
	cmd := exec.Command(binPath, args...)
	cmd.Env = append([]string{
		"PATH=" + fakeBin + ":" + os.Getenv("PATH"),
		"HOME=" + s.t.TempDir(),
		"TMPDIR=" + tmp,
		"AWS_ACCESS_KEY_ID=" + ak,
		"AWS_SECRET_ACCESS_KEY=" + sk,
		"AWS_ENDPOINT_URL_S3=" + s.endpoint,
		"AWS_EC2_METADATA_DISABLED=true",
	}, env...)
	out, err := cmd.CombinedOutput()
	if _, statErr := os.Stat(marker); statErr == nil {
		s.t.Error("the job ran the aws CLI")
	}
	if left, _ := os.ReadDir(tmp); len(left) > 0 {
		s.t.Errorf("the job left %d entries in TMPDIR, e.g. %s", len(left), left[0].Name())
	}
	return string(out), err
}

func s3Env(src, dest string) []string {
	return append([]string{"AWS_REGION=us-east-1", "AWS_SRC_BUCKET=" + src, "AWS_DEST_BUCKET=" + dest}, defaultEnv...)
}

// TestS3MatchesLocalMode seeds the ticket-02 inputs, tiles each sample item
// in local mode and in S3 mode, and requires the same keys, byte-identical
// JSON and CSV, and the right Content-Types.
func TestS3MatchesLocalMode(t *testing.T) {
	srcRoot := filepath.Join(goldenRoot, "cache/src")
	if _, err := os.Stat(filepath.Join(srcRoot, "federated/glink/golden_metadata.csv")); err != nil {
		t.Skip("golden sources not fetched; run testdata/golden/fetch.sh --sources")
	}
	s := newS3Server(t)
	src, dest := s.bucket("golden-src", false), s.bucket("golden-dest", false)
	s.seed(src, srcRoot)
	local := fixture{srcDir: srcRoot, outDir: t.TempDir()}

	for _, item := range []string{"glink002091", "glink002121", "glink002128"} {
		args := []string{"--collection-identifier", "glink", "--access-dir", "federated/glink/" + item + "/Access",
			"--dest-prefix", "federated", "--dest-url", "https://example.cloudfront.net",
			"--csv-path", "federated/glink", "--csv-name", "golden_metadata.csv"}
		if out, err := local.run(t, nil, args...); err != nil {
			t.Fatalf("%s local mode: %v\n%s", item, err, out)
		}
		if out, err := s.run([]string{"AWS_REGION=us-east-1", "AWS_SRC_BUCKET=" + src, "AWS_DEST_BUCKET=" + dest}, false, args...); err != nil {
			t.Fatalf("%s S3 mode: %v\n%s", item, err, out)
		}
	}

	got := s.objects(dest)
	want := map[string]bool{}
	err := filepath.WalkDir(local.outDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(local.outDir, path)
		want[filepath.ToSlash(rel)] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// 620 JPEGs (jpegs.txt minus its 26 zero-size tiles, D9), 10 info.json,
	// 26 manifest and satellite JSON files and the CSV.
	if len(want) != 657 {
		t.Fatalf("local mode wrote %d files, want 657", len(want))
	}
	for key := range want {
		if _, ok := got[key]; !ok {
			t.Errorf("missing from S3: %s", key)
		}
	}
	wantTypes := map[string]string{".jpg": "image/jpeg", ".json": "application/json", ".csv": "text/csv"}
	for key, obj := range got {
		if !want[key] {
			t.Errorf("in S3 but not in local output: %s", key)
			continue
		}
		if ct := wantTypes[filepath.Ext(key)]; obj.contentType != ct {
			t.Errorf("%s: Content-Type %q, want %q", key, obj.contentType, ct)
		}
		if obj.data != nil {
			localData, err := os.ReadFile(filepath.Join(local.outDir, filepath.FromSlash(key)))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(obj.data, localData) {
				t.Errorf("%s differs from local mode", key)
			}
		}
	}
	t.Logf("%d objects", len(got))
}

// seedSmallItem puts a three-page item and its CSV in a new source bucket,
// laid out like newFixture.
func seedSmallItem(t *testing.T, s s3Server) string {
	t.Helper()
	f := newFixture(t)
	for _, name := range []string{"p1.png", "p2.png", "p3.png"} {
		writePNG(t, f.source(name), 700, 500)
	}
	// Only direct children of Access are pages.
	if err := os.MkdirAll(f.source("extra"), 0o755); err != nil {
		t.Fatal(err)
	}
	writePNG(t, f.source("extra/p4.png"), 300, 200)
	// "nope" has a row but no images, for the missing-prefix case.
	f.writeCSV(t, "identifier,title\nitem001,Item one\nnope,Nope\n")
	src := s.bucket("small-src", false)
	s.seed(src, f.srcDir)
	return src
}

func TestS3FailuresNameBucketAndKey(t *testing.T) {
	s := newS3Server(t)
	src := seedSmallItem(t, s)
	tests := []struct {
		name     string
		readOnly bool
		args     []string
		want     func(dest string) string
	}{
		{
			name: "missing source prefix",
			args: []string{"--access-dir", "coll/nope/Access/"},
			want: func(string) string { return "no images found in s3://" + src + "/coll/nope/Access/" },
		},
		{
			name: "missing CSV",
			args: []string{"--csv-name", "missing.csv"},
			want: func(string) string { return "s3://" + src + "/coll/missing.csv" },
		},
		{
			name:     "denied PutObject",
			readOnly: true,
			want:     func(dest string) string { return "s3://" + dest + "/federated/coll/tiles/item001-" },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dest := s.bucket("fail-dest", false)
			out, err := s.run(s3Env(src, dest), tt.readOnly, tt.args...)
			if err == nil {
				t.Fatalf("expected non-zero exit, output:\n%s", out)
			}
			if !strings.Contains(out, tt.want(dest)) {
				t.Errorf("output lacks %q:\n%s", tt.want(dest), out)
			}
		})
	}
}

func TestS3RerunOverwrites(t *testing.T) {
	s := newS3Server(t)
	src := seedSmallItem(t, s)
	dest := s.bucket("rerun-dest", false)
	if out, err := s.run(s3Env(src, dest), false); err != nil {
		t.Fatalf("first run: %v\n%s", err, out)
	}
	first := s.objects(dest)
	const (
		manifest = "federated/coll/item001/manifest.json"
		info     = "federated/coll/tiles/item001-1/info.json"
		tile     = "federated/coll/tiles/item001-1/full/full/0/default.jpg"
	)
	if first[manifest].data == nil || first[info].data == nil {
		t.Fatalf("no %s or %s after the first run", manifest, info)
	}
	for key := range first {
		if strings.HasPrefix(key, "federated/coll/tiles/item001-4/") {
			t.Fatalf("Access/extra/p4.png became page 4: %s", key)
		}
	}
	for _, key := range []string{manifest, info, tile} {
		s.put(dest, key, []byte("stale"))
	}
	if out, err := s.run(s3Env(src, dest), false); err != nil {
		t.Fatalf("second run: %v\n%s", err, out)
	}
	second := s.objects(dest)
	if len(second) != len(first) {
		t.Errorf("%d objects after the second run, %d after the first", len(second), len(first))
	}
	for _, key := range []string{manifest, info} {
		if !bytes.Equal(second[key].data, first[key].data) {
			t.Errorf("%s not overwritten: %q", key, second[key].data)
		}
	}
	if second[tile].contentType != "image/jpeg" {
		t.Errorf("%s not overwritten: Content-Type %q", tile, second[tile].contentType)
	}
}

// TestS3EnvListFile runs the job with nothing but the variables of an env
// file shaped like iiif_s3_docker's env.list.example, as `docker run
// --env-file` would pass them.
func TestS3EnvListFile(t *testing.T) {
	s := newS3Server(t)
	f, err := os.Open("testdata/s3/env.list")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	vars := map[string]string{}
	var env []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		vars[k] = v
		env = append(env, line)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}

	src := s.bucket(vars["AWS_SRC_BUCKET"], true)
	dest := s.bucket(vars["AWS_DEST_BUCKET"], true)
	root := t.TempDir()
	access := filepath.Join(root, filepath.FromSlash(vars["ACCESS_DIR"]))
	if err := os.MkdirAll(access, 0o755); err != nil {
		t.Fatal(err)
	}
	writePNG(t, filepath.Join(access, "page1.png"), 400, 300)
	csv := "identifier,title\niawa_collection_1_item_1,Item one\n"
	if err := os.WriteFile(filepath.Join(root, vars["CSV_PATH"], vars["CSV_NAME"]), []byte(csv), 0o644); err != nil {
		t.Fatal(err)
	}
	s.seed(src, root)

	if out, err := s.run(env, false); err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	got := s.objects(dest)
	for _, key := range []string{
		"iawa/iawa_collection_1/iawa_collection_1_item_1/manifest.json",
		"iawa/iawa_collection_1/tiles/iawa_collection_1_item_1-1/info.json",
		"iawa/iawa_collection_1/tiles/iawa_collection_1_item_1-1/full/full/0/default.jpg",
		"iawa/iawa_collection_1/iawa_collection_1_archive_metadata.csv",
	} {
		if _, ok := got[key]; !ok {
			t.Errorf("missing s3://%s/%s", dest, key)
		}
	}
	if !bytes.Contains(got["iawa/iawa_collection_1/iawa_collection_1_item_1/manifest.json"].data,
		[]byte(`"@id": "https://iiif.example.org/iawa/iawa_collection_1/iawa_collection_1_item_1/manifest.json"`)) {
		t.Error("manifest @id does not use DEST_URL and DEST_PREFIX")
	}
}
