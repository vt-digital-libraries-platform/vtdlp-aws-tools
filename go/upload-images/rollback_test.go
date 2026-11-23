package main

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// writeReportLines streams lines into a report, as a run that was killed
// would leave it, and returns its path.
func writeReportLines(t *testing.T, dir string, dryRun bool, lines ...Result) string {
	t.Helper()
	rep, err := openReport(dir, dryRun, testNow)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines {
		rep.record(l)
	}
	if err := rep.close(); err != nil {
		t.Fatal(err)
	}
	return rep.path
}

func TestReadReportLastLineWins(t *testing.T) {
	cfg := validConfig()
	first := Result{LocalPath: "a.png", Bucket: "pres", Key: "k", Action: ActionRenameVariant, BackupKey: "K_backup", ReplacedKey: "K", BackupCreated: true, Steps: []Step{StepBackup}}
	second := first
	second.Steps = []Step{StepBackup, StepUpload}
	other := Result{LocalPath: "a.png", Bucket: "acc", Key: "k2", Action: ActionUpload, Steps: []Step{StepUpload, StepDDB}, DDBTable: "Archive", DDBRecordID: "rec1", DDBAction: DDBUpdate, OldThumbnailState: ThumbNull}
	path := writeReportLines(t, t.TempDir(), false, first, other, second)

	rows, err := readReport(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	if !slices.Equal(rows[0].Steps, []Step{StepBackup, StepUpload}) || !rows[0].BackupCreated || rows[0].ReplacedKey != "K" {
		t.Errorf("pres row = %+v", rows[0])
	}
	if rows[1].DDBRecordID != "rec1" || rows[1].OldThumbnailState != ThumbNull || rows[1].DDBAction != DDBUpdate {
		t.Errorf("acc row = %+v", rows[1])
	}
}

func TestReadReportRefuses(t *testing.T) {
	cfg := validConfig()
	for _, tc := range []struct {
		name string
		path func(t *testing.T) string
		want string
	}{
		{"old format", func(t *testing.T) string {
			p := filepath.Join(t.TempDir(), "upload_20261122T150405.csv")
			os.WriteFile(p, []byte("local_path,bucket,key,action,backup_key,ddb_action,old_thumbnail_path,new_thumbnail_path,error\n"), 0o644)
			return p
		}, "old-format"},
		{"dry run", func(t *testing.T) string {
			return writeReportLines(t, t.TempDir(), true)
		}, "dry-run"},
		{"other bucket", func(t *testing.T) string {
			return writeReportLines(t, t.TempDir(), false, Result{LocalPath: "a", Bucket: "elsewhere", Action: ActionUpload})
		}, "elsewhere"},
		{"other table", func(t *testing.T) string {
			return writeReportLines(t, t.TempDir(), false, Result{LocalPath: "a", Bucket: "acc", Action: ActionUpload, DDBTable: "Other"})
		}, "Other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readReport(tc.path(t), cfg)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// snapshot is the state of both buckets and the table.
type snapshot struct {
	pres, acc map[string]string // key -> bytes
	items     map[string]map[string]types.AttributeValue
}

func (p *pipeline) snapshot() snapshot {
	objs := func(f *fakeS3) map[string]string {
		m := map[string]string{}
		for _, k := range f.keys() {
			b, _ := f.get(k)
			m[k] = string(b)
		}
		return m
	}
	items := map[string]map[string]types.AttributeValue{}
	for id, it := range p.ddb.items {
		items[id] = maps.Clone(it)
	}
	return snapshot{objs(p.pres), objs(p.acc), items}
}

func (p *pipeline) wantState(t *testing.T, want snapshot) {
	t.Helper()
	got := p.snapshot()
	if !maps.Equal(got.pres, want.pres) {
		t.Errorf("preservation = %v, want %v", got.pres, want.pres)
	}
	if !maps.Equal(got.acc, want.acc) {
		t.Errorf("access = %v, want %v", got.acc, want.acc)
	}
	if !reflect.DeepEqual(got.items, want.items) {
		t.Errorf("records = %v, want %v", got.items, want.items)
	}
}

func (p *pipeline) rollbacker() *rollbacker {
	return &rollbacker{preservation: p.u.preservation, access: p.u.access, records: p.u.records}
}

// rollback rolls back the forward rows pres and acc.
func (p *pipeline) rollback(t *testing.T, pres, acc Result, dryRun bool) (RollbackResult, RollbackResult) {
	t.Helper()
	return p.rollbacker().rollbackFile(context.Background(), &pres, &acc, dryRun)
}

// withRecord adds rec1 for ident with thumbnail and an updatedAt.
func withRecord(p *pipeline, thumbnail any) {
	p.ddb.add("rec1", ident, thumbnail)
	p.ddb.items["rec1"]["updatedAt"] = &types.AttributeValueMemberS{Value: "2026-01-02T03:04:05.000Z"}
}

func TestRollbackRestoresEachForwardAction(t *testing.T) {
	variantB := strings.Replace(keyB, "thumbnail", "Thumbnail", 1)
	for _, tc := range []struct {
		name      string
		setup     func(p *pipeline)
		wantPres  Action
		wantAcc   Action
		thumbnail any
	}{
		{"upload, thumbnail missing", func(p *pipeline) {}, ActionUpload, ActionUpload, nil},
		{"upload, thumbnail null", func(p *pipeline) {}, ActionUpload, ActionUpload, &types.AttributeValueMemberNULL{Value: true}},
		{"replace, backup created", func(p *pipeline) {
			p.pres.put(keyA, []byte("old-a"))
			p.acc.put(keyB, []byte("old-b"))
		}, ActionBackupAndReplace, ActionBackupAndReplace, "https://cdn.example.net/old"},
		{"replace, backup reused", func(p *pipeline) {
			p.pres.put(keyA, []byte("old-a"))
			p.pres.put(strings.TrimSuffix(keyA, ".png")+"_backup.png", []byte("old-a"))
		}, ActionBackupAndReplace, ActionUpload, nil},
		{"rename variant", func(p *pipeline) {
			p.acc.put(variantB, []byte("old-b"))
		}, ActionUpload, ActionRenameVariant, "https://cdn.example.net/" + variantB},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPipeline(t, []byte("img"))
			tc.setup(p)
			withRecord(p, tc.thumbnail)
			before := p.snapshot()
			pres, acc := p.run(t, false)
			if pres.Action != tc.wantPres || acc.Action != tc.wantAcc || pres.Err != nil || acc.Err != nil {
				t.Fatalf("forward: %s %v / %s %v", pres.Action, pres.Err, acc.Action, acc.Err)
			}

			rp, ra := p.rollback(t, pres, acc, false)
			if rp.S3 != RollbackRevert || ra.S3 != RollbackRevert || ra.DDB != RollbackRevert || rp.Err != nil || ra.Err != nil {
				t.Fatalf("rollback = %+v / %+v", rp, ra)
			}
			p.wantState(t, before)

			// Rolling back again finds everything already reverted.
			rp, ra = p.rollback(t, pres, acc, false)
			if rp.S3 != RollbackAlreadyReverted || ra.S3 != RollbackAlreadyReverted || ra.DDB != RollbackAlreadyReverted || rp.Err != nil || ra.Err != nil {
				t.Fatalf("second rollback = %+v / %+v", rp, ra)
			}
			p.wantState(t, before)
		})
	}
}

func TestRollbackAccessDriftCancelsPreservation(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	withRecord(p, "https://cdn.example.net/old")
	pres, acc := p.run(t, false)
	p.acc.put(keyB, []byte("a later run")) // drift
	rp, ra := p.rollback(t, pres, acc, false)
	if ra.DDB != RollbackRevert || ra.S3 != RollbackFail || !errors.Is(ra.Err, errDrift) || rp.S3 != RollbackCancelled {
		t.Fatalf("rollback = %+v / %+v", rp, ra)
	}
	wantObject(t, p.acc, keyB, []byte("a later run"))
	wantObject(t, p.pres, keyA, []byte("img"))
}

func TestRollbackRecordDriftCancelsBoth(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	withRecord(p, "https://cdn.example.net/old")
	pres, acc := p.run(t, false)
	p.ddb.items["rec1"]["thumbnail_path"] = &types.AttributeValueMemberS{Value: "someone else"}
	writes := p.acc.writes + p.pres.writes
	rp, ra := p.rollback(t, pres, acc, false)
	if ra.DDB != RollbackFail || !errors.Is(ra.Err, errDrift) || ra.S3 != RollbackCancelled || rp.S3 != RollbackCancelled {
		t.Fatalf("rollback = %+v / %+v", rp, ra)
	}
	if p.acc.writes+p.pres.writes != writes {
		t.Errorf("S3 was written")
	}
	if got, _ := p.ddb.attr("rec1", "thumbnail_path"); got != "someone else" {
		t.Errorf("thumbnail_path = %q", got)
	}
}

func TestRollbackUndoesOnlyCompletedSteps(t *testing.T) {
	// The upload over the variant failed after the backup was made.
	p := newPipeline(t, []byte("img"))
	variant := strings.Replace(keyA, "thumbnail", "Thumbnail", 1)
	p.pres.put(variant, []byte("old"))
	p.pres.failPut[keyA] = true
	withRecord(p, nil)
	before := p.snapshot()
	pres, acc := p.run(t, false)
	if pres.Action != ActionRenameVariant || pres.Err == nil || !slices.Equal(pres.Steps, []Step{StepBackup}) || acc.Action != ActionCancelled {
		t.Fatalf("forward = %+v / %+v", pres, acc)
	}
	rp, ra := p.rollback(t, pres, acc, false)
	if rp.S3 != RollbackRevert || !slices.Equal(rp.S3Writes, []string{"delete backup"}) || ra.S3 != RollbackNothing || ra.DDB != "" {
		t.Fatalf("rollback = %+v / %+v", rp, ra)
	}
	p.wantState(t, before)
}

func TestRollbackDryRunWritesNothing(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	p.acc.put(keyB, []byte("old-b"))
	withRecord(p, "https://cdn.example.net/old")
	pres, acc := p.run(t, false)
	after := p.snapshot()
	sw, du := p.pres.writes+p.acc.writes, p.ddb.updates
	rp, ra := p.rollback(t, pres, acc, true)
	if rp.S3 != RollbackRevert || ra.S3 != RollbackRevert || ra.DDB != RollbackRevert ||
		!slices.Equal(ra.S3Writes, []string{"restore key from backup", "delete backup"}) {
		t.Fatalf("rollback = %+v / %+v", rp, ra)
	}
	if p.pres.writes+p.acc.writes != sw || p.ddb.updates != du {
		t.Errorf("dry run wrote")
	}
	p.wantState(t, after)
}

func TestRollbackRevertsUpdateWhoseResponseWasLost(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	withRecord(p, "https://cdn.example.net/old")
	before := p.snapshot()
	p.ddb.failAfterUpdate = true
	pres, acc := p.run(t, false)
	p.ddb.failAfterUpdate = false
	if acc.DDBAction != DDBFail || slices.Contains(acc.Steps, StepDDB) {
		t.Fatalf("forward = %+v", acc)
	}
	rp, ra := p.rollback(t, pres, acc, false)
	if ra.DDB != RollbackRevert || ra.S3 != RollbackRevert || rp.S3 != RollbackRevert {
		t.Fatalf("rollback = %+v / %+v", rp, ra)
	}
	p.wantState(t, before)
}

func TestRollbackUpdateThatNeverLandedIsDrift(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	withRecord(p, "https://cdn.example.net/old")
	p.ddb.beforeUpdate = func(items map[string]map[string]types.AttributeValue) {
		items["rec1"]["thumbnail_path"] = &types.AttributeValueMemberS{Value: "someone else"}
	}
	pres, acc := p.run(t, false)
	p.ddb.beforeUpdate = nil
	rp, ra := p.rollback(t, pres, acc, false)
	if ra.DDB != RollbackFail || !errors.Is(ra.Err, errDrift) || ra.S3 != RollbackCancelled || rp.S3 != RollbackCancelled {
		t.Fatalf("rollback = %+v / %+v", rp, ra)
	}
	if got, _ := p.ddb.attr("rec1", "thumbnail_path"); got != "someone else" {
		t.Errorf("thumbnail_path = %q", got)
	}
}

func TestRollbackUpdateThatNeverLandedHoldingOldValuesIsNothing(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	withRecord(p, "https://cdn.example.net/old")
	before := p.snapshot()
	p.ddb.beforeUpdate = func(items map[string]map[string]types.AttributeValue) { delete(items, "rec1") }
	pres, acc := p.run(t, false)
	p.ddb.beforeUpdate = nil
	p.ddb.items = before.items // the record is back, unchanged
	rp, ra := p.rollback(t, pres, acc, false)
	if ra.DDB != RollbackNothing || ra.S3 != RollbackRevert || rp.S3 != RollbackRevert || ra.Err != nil {
		t.Fatalf("rollback = %+v / %+v", rp, ra)
	}
}

// TestRollbackUndoesUnrecordedWrites covers a write that landed but whose
// step line was lost (a crash, or an error after the write landed): the
// report's last line is the one before it.
func TestRollbackUndoesUnrecordedWrites(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(p *pipeline)
		// trim returns the rows as the report's last lines would hold them.
		trim func(pres, acc Result) (Result, Result)
	}{
		{"upload before its first step line", func(p *pipeline) {}, func(pres, acc Result) (Result, Result) {
			pres.Steps, acc.Steps = nil, nil
			acc.DDBAction = DDBUpdate
			return pres, acc
		}},
		{"replace: upload after backup", func(p *pipeline) {
			p.pres.put(keyA, []byte("old-a"))
		}, func(pres, acc Result) (Result, Result) {
			pres.Steps = []Step{StepBackup}
			return pres, acc
		}},
		{"rename: variant delete after upload", func(p *pipeline) {
			p.pres.put(strings.Replace(keyA, "thumbnail", "Thumbnail", 1), []byte("old-a"))
		}, func(pres, acc Result) (Result, Result) {
			pres.Steps = []Step{StepBackup, StepUpload}
			return pres, acc
		}},
		{"record update before its step line", func(p *pipeline) {}, func(pres, acc Result) (Result, Result) {
			acc.Steps = []Step{StepUpload}
			return pres, acc
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPipeline(t, []byte("img"))
			tc.setup(p)
			withRecord(p, "https://cdn.example.net/old")
			before := p.snapshot()
			var mu sync.Mutex
			last := map[string]Result{}
			p.u.onStep = func(r Result) { mu.Lock(); last[r.Bucket] = r; mu.Unlock() }
			pres, acc := p.run(t, false)
			if pres.Err != nil || acc.Err != nil {
				t.Fatalf("forward: %v / %v", pres.Err, acc.Err)
			}
			pres, acc = tc.trim(pres, acc)
			rp, ra := p.rollback(t, pres, acc, false)
			if rp.Err != nil || ra.Err != nil || rp.S3 != RollbackRevert || ra.DDB != RollbackRevert {
				t.Fatalf("rollback = %+v / %+v", rp, ra)
			}
			p.wantState(t, before)
		})
	}
}

func TestRollbackKeepsBackupWhenOriginalIsGone(t *testing.T) {
	// Someone deleted the key after the run: the backup is the only copy
	// of the original, so it must not be deleted.
	p := newPipeline(t, []byte("img"))
	p.pres.put(keyA, []byte("old-a"))
	withRecord(p, nil)
	pres, acc := p.run(t, false)
	backup := strings.TrimSuffix(keyA, ".png") + "_backup.png"
	delete(p.pres.objects, keyA)
	rp, _ := p.rollback(t, pres, acc, false)
	if rp.S3 != RollbackFail || !errors.Is(rp.Err, errDrift) {
		t.Fatalf("rollback = %+v", rp)
	}
	wantObject(t, p.pres, backup, []byte("old-a"))
}

func TestRollbackFromReportRoundTrip(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	writeFile(t, p.cfg.SourceDir, "VTEC000000001_thumbnail.png", []byte("two"))
	writeFile(t, p.cfg.SourceDir, "notes.md", []byte("x"))
	p.acc.put(keyB, []byte("old-b"))
	withRecord(p, "https://cdn.example.net/old")
	p.ddb.add("rec2", "VTEC000000001", nil)
	before := p.snapshot()

	rep, err := openReport(p.cfg.OutputDir, false, testNow)
	if err != nil {
		t.Fatal(err)
	}
	p.u.onStep = rep.record
	results, err := run(context.Background(), p.cfg, p.u, false)
	if err != nil || failures(results) != 0 {
		t.Fatalf("forward: %v, %d failures", err, failures(results))
	}
	path, err := rep.finish(results)
	if err != nil {
		t.Fatal(err)
	}

	rows, err := readReport(path, p.cfg)
	if err != nil {
		t.Fatal(err)
	}
	out := runRollback(context.Background(), p.cfg, p.rollbacker(), rows, false)
	if len(out) != 5 {
		t.Fatalf("rollback rows = %+v", out)
	}
	n, d := summarizeRollback(out)
	if n[RollbackRevert] != 4 || n[RollbackNothing] != 1 || d[RollbackRevert] != 2 || rollbackFailures(out) != 0 {
		t.Fatalf("counts = %v, %v; rows = %+v", n, d, out)
	}
	p.wantState(t, before)

	out = runRollback(context.Background(), p.cfg, p.rollbacker(), rows, false)
	n, d = summarizeRollback(out)
	if n[RollbackAlreadyReverted] != 4 || d[RollbackAlreadyReverted] != 2 {
		t.Fatalf("second rollback counts = %v, %v", n, d)
	}

	rpath, err := saveRollbackReport(p.cfg.OutputDir, out, false, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(rpath) != "rollback_20261123T150405.csv" {
		t.Errorf("report name = %s", filepath.Base(rpath))
	}
	got := readCSV(t, rpath)
	if want := []string{"local_path", "bucket", "key", "forward_action", "s3_rollback", "s3_writes", "ddb_rollback", "error"}; !slices.Equal(got[0], want) || len(got) != 6 {
		t.Errorf("rollback report = %v", got)
	}
}

func TestReadReportRefusesSharedBucket(t *testing.T) {
	cfg := validConfig()
	cfg.Access.Bucket = cfg.Preservation.Bucket
	path := writeReportLines(t, t.TempDir(), false, Result{LocalPath: "a", Bucket: "pres", Action: ActionUpload})
	if _, err := readReport(path, cfg); err == nil || !strings.Contains(err.Error(), "same bucket") {
		t.Fatalf("err = %v", err)
	}
}

func TestReadReportIgnoresTornLastLine(t *testing.T) {
	path := writeReportLines(t, t.TempDir(), false,
		Result{LocalPath: "a.png", Bucket: "pres", Key: "k", Action: ActionUpload, UploadedMD5: "m", Steps: []Step{StepUpload}})
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`b.png,acc,"k2,upl`) // killed mid-write
	f.Close()
	rows, err := readReport(path, validConfig())
	if err != nil || len(rows) != 1 || rows[0].LocalPath != "a.png" {
		t.Fatalf("rows = %+v, err = %v", rows, err)
	}
}

func TestRollbackDryRunRefusesWhatLiveWould(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	withRecord(p, "https://cdn.example.net/old")
	pres, acc := p.run(t, false)
	acc.OldThumbnailState = "garbled"
	_, ra := p.rollback(t, pres, acc, true)
	if ra.DDB != RollbackFail {
		t.Fatalf("dry-run rollback = %+v", ra)
	}
}

func TestMainRollbackDeclinedWritesNothing(t *testing.T) {
	p := newPipeline(t, []byte("img"))
	withRecord(p, "https://cdn.example.net/old")
	rep, _ := openReport(p.cfg.OutputDir, false, testNow)
	p.u.onStep = rep.record
	results, _ := run(context.Background(), p.cfg, p.u, false)
	path, _ := rep.finish(results)
	after := p.snapshot()
	var out strings.Builder
	err := mainRollback(context.Background(), p.cfg, p.rollbacker(), path, false, false, strings.NewReader("n\n"), &out)
	if err != nil || !strings.Contains(out.String(), "Not rolled back") || !strings.Contains(out.String(), "revert") {
		t.Fatalf("err = %v, output:\n%s", err, out.String())
	}
	p.wantState(t, after)
}
