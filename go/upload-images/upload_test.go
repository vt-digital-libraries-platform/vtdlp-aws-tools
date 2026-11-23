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

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const (
	tmplA = "federated/{collection}/{identifier}/3D/GLB/{filename}"
	tmplB = "federated/{collection}/{identifier}/3d/{basename}.{ext}"
	keyA  = "federated/vtec/VTEC000004385/3D/GLB/VTEC000004385_thumbnail.png"
	keyB  = "federated/vtec/VTEC000004385/3d/VTEC000004385_thumbnail.png"
	thumb = "VTEC000004385_thumbnail.png"
	ident = "VTEC000004385"

	urlTmpl = "https://cdn.example.net/{key}"
	wantURL = "https://cdn.example.net/" + keyB
)

// testConfig is a config for dir with tmplA as the preservation key and
// tmplB as the access key.
func testConfig(t *testing.T, dir string) *Config {
	t.Helper()
	c := validConfig()
	c.SourceDir = dir
	c.Concurrency = 4
	c.OutputDir = filepath.Join(t.TempDir(), "output")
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
	cfg := testConfig(t, dir)
	files, _, err := scan(cfg)
	if err != nil || len(files) != 1 {
		t.Fatalf("scan: %v, %d files", err, len(files))
	}
	return newTarget(cfg.Preservation, fake, cfg).process(context.Background(), files[0], dryRun)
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
	cfg := testConfig(t, dir)
	cfg.PartSizeMB, cfg.MultipartThresholdMB = 1, 1
	files, _, _ := scan(cfg)
	tg := newTarget(cfg.Preservation, fake, cfg)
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
	files, skipped, err := scan(testConfig(t, dir))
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

// validConfig is a minimal config that passes resolve.
func validConfig() *Config {
	return &Config{
		SourceDir:         "x",
		Collection:        "vtec",
		IdentifierPattern: `^(.+)_thumbnail$`,
		Preservation:      Target{Bucket: "pres", KeyTemplate: tmplA},
		Access:            AccessTarget{Target: Target{Bucket: "acc", KeyTemplate: tmplB}, ThumbnailURLTemplate: urlTmpl},
		DynamoDB:          DynamoDBConfig{Table: "Archive"},
	}
}

var testNow = time.Date(2026, 11, 23, 15, 4, 5, 123_000_000, time.UTC)

// pipeline is a source dir with thumb in it, fake buckets and a fake table.
type pipeline struct {
	cfg       *Config
	pres, acc *fakeS3
	ddb       *fakeDDB
	u         *uploader
}

func newPipeline(t *testing.T, data []byte) *pipeline {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, thumb, data)
	p := &pipeline{cfg: testConfig(t, dir), pres: newFakeS3(), acc: newFakeS3(), ddb: newFakeDDB()}
	p.u = &uploader{
		preservation: newTarget(p.cfg.Preservation, p.pres, p.cfg),
		access:       newTarget(p.cfg.Access.Target, p.acc, p.cfg),
		urlTemplate:  p.cfg.Access.ThumbnailURLTemplate,
		records:      &records{client: p.ddb, table: "Archive", index: "Identifier", now: func() time.Time { return testNow }},
	}
	return p
}

// run runs the pipeline and returns the preservation and access rows for
// thumb.
func (p *pipeline) run(t *testing.T, dryRun bool) (pres, acc Result) {
	t.Helper()
	results, err := run(context.Background(), p.cfg, p.u, dryRun)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0].Bucket != "pres" || results[1].Bucket != "acc" {
		t.Fatalf("results = %+v, want preservation then access", results)
	}
	return results[0], results[1]
}

func TestRunUploadsBothAndUpdatesRecord(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	writeFile(t, p.cfg.SourceDir, "fetch.log", []byte("log"))
	p.acc.put(keyB, []byte("older"))
	old := "https://cdn.example.net/federated/vtec/VTEC000004385/3d/VTEC000004385_thumbnail.jpg"
	p.ddb.add("rec1", ident, old)

	results, err := run(context.Background(), p.cfg, p.u, false)
	if err != nil {
		t.Fatal(err)
	}
	wantObject(t, p.pres, keyA, []byte("img"))
	wantObject(t, p.acc, keyB, []byte("img"))
	wantObject(t, p.acc, strings.TrimSuffix(keyB, ".png")+"_backup.png", []byte("older"))
	if got, _ := p.ddb.attr("rec1", "thumbnail_path"); got != wantURL {
		t.Errorf("thumbnail_path = %q, want %q", got, wantURL)
	}
	if got, _ := p.ddb.attr("rec1", "updatedAt"); got != "2026-11-23T15:04:05.123Z" {
		t.Errorf("updatedAt = %q", got)
	}
	if n := failures(results); n != 0 {
		t.Errorf("failures = %d", n)
	}

	path, err := saveReport(p.cfg.OutputDir, results, false, time.Date(2026, 11, 22, 15, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "upload_20261122T150405.csv" {
		t.Errorf("report name = %s", filepath.Base(path))
	}
	f, _ := os.Open(path)
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"local_path", "bucket", "key", "action", "backup_key", "ddb_action", "old_thumbnail_path", "new_thumbnail_path", "error"}; !slices.Equal(rows[0], want) {
		t.Errorf("header = %v", rows[0])
	}
	var got []string
	for _, row := range rows[1:] {
		got = append(got, strings.Join(append([]string{filepath.Base(row[0])}, row[1:]...), "|"))
	}
	backup := strings.TrimSuffix(keyB, ".png") + "_backup.png"
	want := []string{
		"VTEC000004385_thumbnail.png|pres|" + keyA + "|upload|||||",
		"VTEC000004385_thumbnail.png|acc|" + keyB + "|backup-and-replace|" + backup + "|update|" + old + "|" + wantURL + "|",
		"fetch.log|||skip-no-match|||||",
	}
	if !slices.Equal(got, want) {
		t.Errorf("report rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestRunSkipsCurrentRecord(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	p.ddb.add("rec1", ident, wantURL)
	_, acc := p.run(t, false)
	if acc.Action != ActionUpload || acc.DDBAction != DDBSkipCurrent || acc.Err != nil || acc.OldThumbnailPath != wantURL {
		t.Fatalf("access = %+v", acc)
	}
	if p.ddb.updates != 0 {
		t.Errorf("updates = %d, want 0", p.ddb.updates)
	}
}

func TestRunSetsMissingThumbnail(t *testing.T) {
	for name, thumbnail := range map[string]any{
		"absent": nil,
		"null":   &types.AttributeValueMemberNULL{Value: true},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPipeline(t, []byte("img"))
			p.ddb.add("rec1", ident, thumbnail)
			_, acc := p.run(t, false)
			if acc.DDBAction != DDBUpdate || acc.Err != nil || acc.OldThumbnailPath != "" {
				t.Fatalf("access = %+v", acc)
			}
			if got, _ := p.ddb.attr("rec1", "thumbnail_path"); got != wantURL {
				t.Errorf("thumbnail_path = %q", got)
			}
		})
	}
}

func TestRunPreservationFailureCancelsAccess(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	p.ddb.add("rec1", ident, "old")
	p.pres.failPut[keyA] = true
	pres, acc := p.run(t, false)
	if pres.Action != ActionFail {
		t.Fatalf("preservation = %+v", pres)
	}
	if acc.Action != ActionCancelled || acc.Key != keyB || acc.Err == nil || acc.DDBAction != "" {
		t.Fatalf("access = %+v", acc)
	}
	if p.acc.writes != 0 || len(p.acc.keys()) != 0 {
		t.Errorf("access bucket written: writes = %d, keys = %v", p.acc.writes, p.acc.keys())
	}
	if p.ddb.queries != 0 || p.ddb.updates != 0 {
		t.Errorf("DynamoDB touched: queries = %d, updates = %d", p.ddb.queries, p.ddb.updates)
	}
	if n := failures([]Result{pres, acc}); n != 2 {
		t.Errorf("failures = %d, want 2", n)
	}
}

func TestRunAccessFailureLeavesRecord(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	p.ddb.add("rec1", ident, "old")
	p.acc.failPut[keyB] = true
	pres, acc := p.run(t, false)
	if pres.Action != ActionUpload || pres.Err != nil {
		t.Fatalf("preservation = %+v", pres)
	}
	if acc.Action != ActionFail || acc.DDBAction != "" {
		t.Fatalf("access = %+v", acc)
	}
	if p.ddb.queries != 0 {
		t.Errorf("queries = %d, want 0", p.ddb.queries)
	}
}

func TestRerunRepairsStaleRecord(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	p.pres.put(keyA, []byte("img"))
	p.acc.put(keyB, []byte("img"))
	p.ddb.add("rec1", ident, "stale")
	pres, acc := p.run(t, false)
	if pres.Action != ActionSkipIdentical || acc.Action != ActionSkipIdentical {
		t.Fatalf("actions = %s, %s", pres.Action, acc.Action)
	}
	if acc.DDBAction != DDBUpdate || acc.Err != nil {
		t.Fatalf("access = %+v", acc)
	}
	if got, _ := p.ddb.attr("rec1", "thumbnail_path"); got != wantURL {
		t.Errorf("thumbnail_path = %q", got)
	}
}

func TestRunRecordLookupFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		add  func(*fakeDDB)
		want string
	}{
		{"not found", func(*fakeDDB) {}, "no record"},
		{"several", func(d *fakeDDB) { d.add("rec1", ident, "a"); d.add("rec2", ident, "b") }, "2 records"},
		{"not a string", func(d *fakeDDB) { d.add("rec1", ident, &types.AttributeValueMemberN{Value: "1"}) }, "not a string"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPipeline(t, []byte("img"))
			tc.add(p.ddb)
			_, acc := p.run(t, false)
			if acc.Action != ActionUpload || acc.DDBAction != DDBFail || acc.Err == nil || !strings.Contains(acc.Err.Error(), tc.want) {
				t.Fatalf("access = %+v, want error containing %q", acc, tc.want)
			}
			if p.ddb.updates != 0 {
				t.Errorf("updates = %d, want 0", p.ddb.updates)
			}
			wantObject(t, p.acc, keyB, []byte("img"))
		})
	}
}

func TestRunConditionalWriteFails(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(map[string]map[string]types.AttributeValue)
	}{
		{"changed", func(items map[string]map[string]types.AttributeValue) {
			items["rec1"]["thumbnail_path"] = &types.AttributeValueMemberS{Value: "someone else"}
		}},
		{"deleted", func(items map[string]map[string]types.AttributeValue) { delete(items, "rec1") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPipeline(t, []byte("img"))
			p.ddb.add("rec1", ident, "old")
			p.ddb.beforeUpdate = tc.change
			_, acc := p.run(t, false)
			if acc.DDBAction != DDBFail || acc.Err == nil || !strings.Contains(acc.Err.Error(), "changed or was deleted") {
				t.Fatalf("access = %+v", acc)
			}
			if tc.name == "changed" {
				if got, _ := p.ddb.attr("rec1", "thumbnail_path"); got != "someone else" {
					t.Errorf("thumbnail_path = %q, want the concurrent value kept", got)
				}
			} else if len(p.ddb.items) != 0 {
				t.Errorf("deleted record was recreated: %v", p.ddb.items)
			}
		})
	}
}

func TestRunDryRun(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	p.ddb.add("rec1", ident, "old")
	pres, acc := p.run(t, true)
	if pres.Action != ActionUpload || acc.Action != ActionUpload || acc.DDBAction != DDBUpdate || acc.NewThumbnailPath != wantURL || acc.Err != nil {
		t.Fatalf("rows = %+v, %+v", pres, acc)
	}
	if p.pres.writes != 0 || p.acc.writes != 0 || p.ddb.updates != 0 {
		t.Errorf("writes: pres %d, acc %d, ddb %d; want none", p.pres.writes, p.acc.writes, p.ddb.updates)
	}
	if got, _ := p.ddb.attr("rec1", "thumbnail_path"); got != "old" {
		t.Errorf("thumbnail_path = %q", got)
	}
}

func TestDryRunCancelsAccessWhenPreservationWouldFail(t *testing.T) {
	p := newPipeline(t, []byte("v3"))
	p.pres.put(keyA, []byte("v2"))
	p.pres.put(strings.TrimSuffix(keyA, ".png")+"_backup.png", []byte("v1"))
	p.ddb.add("rec1", ident, "old")
	pres, acc := p.run(t, true)
	if pres.Action != ActionFail || acc.Action != ActionCancelled {
		t.Fatalf("actions = %s, %s", pres.Action, acc.Action)
	}
	if p.ddb.queries != 0 {
		t.Errorf("queries = %d, want 0", p.ddb.queries)
	}
}

func TestURLTemplatePlaceholders(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	p.u.urlTemplate = "https://cdn/{collection}/{identifier}/{filename}"
	p.ddb.add("rec1", ident, nil)
	_, acc := p.run(t, false)
	if want := "https://cdn/vtec/VTEC000004385/" + thumb; acc.NewThumbnailPath != want {
		t.Errorf("url = %q, want %q", acc.NewThumbnailPath, want)
	}
}

func TestConfigValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Config)
		want string
	}{
		{"unknown placeholder", func(c *Config) { c.Preservation.KeyTemplate = "x/{nope}" }, "unknown placeholder"},
		{"key placeholder in key template", func(c *Config) { c.Access.KeyTemplate = "x/{key}" }, "unknown placeholder {key}"},
		{"no capture group", func(c *Config) { c.IdentifierPattern = "_thumbnail$" }, "capture group"},
		{"no preservation bucket", func(c *Config) { c.Preservation = Target{} }, "preservation_bucket"},
		{"no access bucket", func(c *Config) { c.Access.Bucket = "" }, "access_bucket.bucket"},
		{"leading slash", func(c *Config) { c.Access.KeyTemplate = "/x/{filename}" }, "must not start"},
		{"empty collection", func(c *Config) { c.Collection = "" }, "collection is empty"},
		{"no url template", func(c *Config) { c.Access.ThumbnailURLTemplate = "" }, "thumbnail_url_template is required"},
		{"bad url placeholder", func(c *Config) { c.Access.ThumbnailURLTemplate = "https://x/{nope}" }, "unknown placeholder"},
		{"no table", func(c *Config) { c.DynamoDB.Table = "" }, "dynamodb.table"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := validConfig()
			tc.edit(c)
			err := c.resolve()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	c := validConfig()
	if err := c.resolve(); err != nil || c.DynamoDB.Index != "Identifier" {
		t.Fatalf("valid config: err = %v, index = %q", err, c.DynamoDB.Index)
	}
}

func TestRenderKey(t *testing.T) {
	vars := map[string]string{"collection": "vtec", "identifier": "VTEC000004385", "basename": "VTEC000004385_thumbnail", "filename": thumb, "ext": "png"}
	if got := renderKey(tmplB, vars); got != keyB {
		t.Errorf("renderKey = %q, want %q", got, keyB)
	}
}
