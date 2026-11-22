package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	tmplA = "federated/{collection}/{identifier}/3D/GLB/{filename}"
	tmplB = "federated/{collection}/{identifier}/3d/{basename}.{ext}"
	keyA  = "federated/vtec/VTEC000004385/3D/GLB/VTEC000004385_thumbnail.png"
	keyB  = "federated/vtec/VTEC000004385/3d/VTEC000004385_thumbnail.png"
	thumb = "VTEC000004385_thumbnail.png"
)

// testConfig is a config for dir with one target per template.
func testConfig(t *testing.T, dir string, templates ...string) *Config {
	t.Helper()
	c := &Config{
		SourceDir:         dir,
		Collection:        "vtec",
		IdentifierPattern: `^(.+)_thumbnail$`,
		Concurrency:       4,
		OutputDir:         filepath.Join(t.TempDir(), "output"),
	}
	for _, tm := range templates {
		c.Targets = append(c.Targets, Target{Bucket: "bucket", KeyTemplate: tm})
	}
	if err := c.resolve(); err != nil {
		t.Fatal(err)
	}
	return c
}

func writeFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// processOne runs process for dir/thumb against a single target on fake.
func processOne(t *testing.T, fake *fakeS3, data []byte, dryRun bool) Result {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, thumb, data)
	cfg := testConfig(t, dir, tmplA)
	files, _, err := scan(cfg)
	if err != nil || len(files) != 1 {
		t.Fatalf("scan: %v, %d files", err, len(files))
	}
	return newTarget(cfg.Targets[0], fake, cfg).process(context.Background(), files[0], dryRun)
}

func wantObject(t *testing.T, fake *fakeS3, key string, want []byte) {
	t.Helper()
	got, ok := fake.get(key)
	if !ok {
		t.Fatalf("%s missing; have %v", key, fake.keys())
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", key, got, want)
	}
}

func wantKeys(t *testing.T, fake *fakeS3, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := fake.keys(); !slices.Equal(got, want) {
		t.Fatalf("keys = %v, want %v", got, want)
	}
}

func TestUploadNew(t *testing.T) {
	fake := newFakeS3()
	r := processOne(t, fake, []byte("new"), false)
	if r.Action != ActionUpload || r.Err != nil || r.Key != keyA {
		t.Fatalf("result = %+v", r)
	}
	wantObject(t, fake, keyA, []byte("new"))
	if ct := fake.objects[keyA].contentType; ct != "image/png" {
		t.Errorf("content type = %q", ct)
	}
}

func TestLeavesOtherExtensionAlone(t *testing.T) {
	fake := newFakeS3()
	jpg := strings.TrimSuffix(keyA, ".png") + ".jpg"
	fake.put(jpg, []byte("jpeg"))
	r := processOne(t, fake, []byte("new"), false)
	if r.Action != ActionUpload || r.Err != nil {
		t.Fatalf("result = %+v", r)
	}
	wantObject(t, fake, jpg, []byte("jpeg"))
	wantObject(t, fake, keyA, []byte("new"))
}

func TestSkipIdentical(t *testing.T) {
	fake := newFakeS3()
	fake.put(keyA, []byte("same"))
	r := processOne(t, fake, []byte("same"), false)
	if r.Action != ActionSkipIdentical || r.Err != nil {
		t.Fatalf("result = %+v", r)
	}
	if fake.writes != 0 || fake.gets != 0 {
		t.Errorf("writes = %d, gets = %d, want none", fake.writes, fake.gets)
	}
}

func TestSkipIdenticalMultipartETag(t *testing.T) {
	fake := newFakeS3()
	fake.put(keyA, []byte("same"))
	fake.objects[keyA] = fakeObject{data: []byte("same"), etag: "0123456789abcdef0123456789abcdef-2"}
	r := processOne(t, fake, []byte("same"), false)
	if r.Action != ActionSkipIdentical || r.Err != nil {
		t.Fatalf("result = %+v", r)
	}
	if fake.gets != 1 {
		t.Errorf("gets = %d, want 1 download to hash the object", fake.gets)
	}
}

func TestBackupAndReplace(t *testing.T) {
	fake := newFakeS3()
	fake.put(keyA, []byte("old"))
	r := processOne(t, fake, []byte("new"), false)
	backup := strings.TrimSuffix(keyA, ".png") + "_backup.png"
	if r.Action != ActionBackupAndReplace || r.Err != nil || r.BackupKey != backup {
		t.Fatalf("result = %+v", r)
	}
	wantObject(t, fake, keyA, []byte("new"))
	wantObject(t, fake, backup, []byte("old"))
}

func TestRenameCaseVariant(t *testing.T) {
	fake := newFakeS3()
	variant := strings.TrimSuffix(keyA, "_thumbnail.png") + "_Thumbnail.PNG"
	fake.put(variant, []byte("old"))
	r := processOne(t, fake, []byte("old"), false) // same bytes still renamed
	variantBackup := strings.TrimSuffix(variant, ".PNG") + "_backup.PNG"
	if r.Action != ActionRenameVariant || r.Err != nil || r.BackupKey != variantBackup {
		t.Fatalf("result = %+v", r)
	}
	wantKeys(t, fake, keyA, variantBackup)
	wantObject(t, fake, variantBackup, []byte("old"))
}

func TestReusesBackupFromInterruptedRun(t *testing.T) {
	fake := newFakeS3()
	backup := strings.TrimSuffix(keyA, ".png") + "_BACKUP.png"
	fake.put(keyA, []byte("old"))
	fake.put(backup, []byte("old"))
	r := processOne(t, fake, []byte("new"), false)
	if r.Action != ActionBackupAndReplace || r.Err != nil || r.BackupKey != backup {
		t.Fatalf("result = %+v", r)
	}
	wantKeys(t, fake, keyA, backup)
	wantObject(t, fake, keyA, []byte("new"))
}

func TestFailsWhenBackupDiffers(t *testing.T) {
	fake := newFakeS3()
	backup := strings.TrimSuffix(keyA, ".png") + "_backup.png"
	fake.put(keyA, []byte("v2"))
	fake.put(backup, []byte("v1"))
	r := processOne(t, fake, []byte("v3"), false)
	if r.Action != ActionFail || r.Err == nil || !strings.Contains(r.Err.Error(), "already exists") {
		t.Fatalf("result = %+v", r)
	}
	wantObject(t, fake, keyA, []byte("v2"))
	wantObject(t, fake, backup, []byte("v1"))
}

func TestFailsOnSeveralCaseMatches(t *testing.T) {
	fake := newFakeS3()
	fake.put(keyA, []byte("a"))
	fake.put(strings.ToUpper(keyA[:9])+keyA[9:], []byte("b")) // FEDERATED/...
	fake.put(strings.Replace(keyA, "thumbnail", "THUMBNAIL", 1), []byte("c"))
	r := processOne(t, fake, []byte("new"), false)
	if r.Action != ActionFail || r.Err == nil {
		t.Fatalf("result = %+v", r)
	}
	if fake.writes != 0 {
		t.Errorf("writes = %d, want 0", fake.writes)
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing string
		want     Action
	}{
		{"new", "", ActionUpload},
		{"replace", keyA, ActionBackupAndReplace},
		{"variant", strings.Replace(keyA, "thumbnail", "Thumbnail", 1), ActionRenameVariant},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeS3()
			if tc.existing != "" {
				fake.put(tc.existing, []byte("old"))
			}
			r := processOne(t, fake, []byte("new"), true)
			if r.Action != tc.want || r.Err != nil {
				t.Fatalf("result = %+v", r)
			}
			if fake.writes != 0 {
				t.Errorf("writes = %d, want 0", fake.writes)
			}
		})
	}
}

func TestUploadFailure(t *testing.T) {
	fake := newFakeS3()
	fake.failPut[keyA] = true
	r := processOne(t, fake, []byte("new"), false)
	if r.Action != ActionFail || r.Err == nil {
		t.Fatalf("result = %+v", r)
	}
}

func TestMultipartUpload(t *testing.T) {
	fake := newFakeS3()
	dir := t.TempDir()
	data := bytes.Repeat([]byte("0123456789abcdef"), 3<<20/16+5) // just over 3 MiB
	writeFile(t, dir, thumb, data)
	cfg := testConfig(t, dir, tmplA)
	cfg.PartSizeMB, cfg.MultipartThresholdMB = 1, 1
	files, _, _ := scan(cfg)
	tg := newTarget(cfg.Targets[0], fake, cfg)
	if r := tg.process(context.Background(), files[0], false); r.Action != ActionUpload || r.Err != nil {
		t.Fatalf("result = %+v", r)
	}
	wantObject(t, fake, keyA, data)
	if etag := fake.objects[keyA].etag; !strings.HasSuffix(etag, "-4") {
		t.Fatalf("etag = %q, want a 4-part upload", etag)
	}
	// A re-run hashes the multipart object and skips it.
	if r := tg.process(context.Background(), files[0], false); r.Action != ActionSkipIdentical || r.Err != nil {
		t.Fatalf("re-run result = %+v", r)
	}
}

func TestScan(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, thumb, nil)
	writeFile(t, dir, "VTEC000000001_thumbnail.PNG", nil)
	writeFile(t, dir, "notes.md", nil)
	writeFile(t, dir, "VTEC000000002.png", nil) // no _thumbnail
	writeFile(t, dir, ".DS_Store", nil)
	if err := os.Mkdir(filepath.Join(dir, "sub_thumbnail.png"), 0o755); err != nil {
		t.Fatal(err)
	}
	files, skipped, err := scan(testConfig(t, dir, tmplA))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range files {
		got = append(got, f.vars["identifier"]+"|"+f.vars["basename"]+"|"+f.vars["ext"])
	}
	want := []string{"VTEC000000001|VTEC000000001_thumbnail|PNG", "VTEC000004385|VTEC000004385_thumbnail|png"}
	if !slices.Equal(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
	var skippedNames []string
	for _, r := range skipped {
		skippedNames = append(skippedNames, filepath.Base(r.LocalPath))
	}
	if want := []string{"VTEC000000002.png", "notes.md"}; !slices.Equal(skippedNames, want) {
		t.Errorf("skipped = %v, want %v", skippedNames, want)
	}
}

func TestRunTwoTargetsAndReport(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, thumb, []byte("img"))
	writeFile(t, dir, "fetch.log", []byte("log"))
	cfg := testConfig(t, dir, tmplA, tmplB)
	fakeA, fakeB := newFakeS3(), newFakeS3()
	fakeB.put(keyB, []byte("older"))
	targets := []*target{newTarget(cfg.Targets[0], fakeA, cfg), newTarget(cfg.Targets[1], fakeB, cfg)}

	results, err := run(context.Background(), cfg, targets, false)
	if err != nil {
		t.Fatal(err)
	}
	wantObject(t, fakeA, keyA, []byte("img"))
	wantObject(t, fakeB, keyB, []byte("img"))
	wantObject(t, fakeB, strings.TrimSuffix(keyB, ".png")+"_backup.png", []byte("older"))

	p, err := saveReport(cfg.OutputDir, results, false, time.Date(2026, 11, 22, 15, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p) != "upload_20261122T150405.csv" {
		t.Errorf("report name = %s", filepath.Base(p))
	}
	f, _ := os.Open(p)
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, row := range rows[1:] {
		actions = append(actions, filepath.Base(row[0])+":"+row[3])
	}
	want := []string{
		"VTEC000004385_thumbnail.png:upload",
		"VTEC000004385_thumbnail.png:backup-and-replace",
		"fetch.log:skip-no-match",
	}
	if !slices.Equal(actions, want) {
		t.Errorf("report actions = %v, want %v", actions, want)
	}
}

func TestConfigValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Config)
		want string
	}{
		{"unknown placeholder", func(c *Config) { c.Targets[0].KeyTemplate = "x/{nope}" }, "unknown placeholder"},
		{"no capture group", func(c *Config) { c.IdentifierPattern = "_thumbnail$" }, "capture group"},
		{"no targets", func(c *Config) { c.Targets = nil }, "target"},
		{"leading slash", func(c *Config) { c.Targets[0].KeyTemplate = "/x/{filename}" }, "must not start"},
		{"empty collection", func(c *Config) { c.Collection = "" }, "collection is empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{
				SourceDir:         "x",
				Collection:        "vtec",
				IdentifierPattern: `^(.+)_thumbnail$`,
				Targets:           []Target{{Bucket: "b", KeyTemplate: tmplA}},
			}
			tc.edit(c)
			err := c.resolve()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestRenderKey(t *testing.T) {
	vars := map[string]string{"collection": "vtec", "identifier": "VTEC000004385", "basename": "VTEC000004385_thumbnail", "filename": thumb, "ext": "png"}
	if got := renderKey(tmplB, vars); got != keyB {
		t.Errorf("renderKey = %q, want %q", got, keyB)
	}
}
