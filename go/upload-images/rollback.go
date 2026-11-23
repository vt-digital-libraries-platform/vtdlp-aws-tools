package main

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

// readReport reads an upload report for rollback: the last line for each
// local path and bucket is that row's state, so a report left by a killed
// run reads the same as a finished one. Rows come back in the order they
// first appear.
//
// It refuses dry-run reports, reports written before the report recorded
// what rollback needs, and reports whose buckets or table aren't the
// config's.
func readReport(path string, cfg *Config) ([]Result, error) {
	if strings.HasPrefix(filepath.Base(path), "upload_dryrun_") {
		return nil, fmt.Errorf("%s is a dry-run report; a dry run changed nothing", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cr := csv.NewReader(f)
	header, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	col := map[string]int{}
	for i, h := range header {
		col[h] = i
	}
	var missing []string
	for _, h := range reportHeader {
		if _, ok := col[h]; !ok {
			missing = append(missing, h)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%s is an old-format report (no %s); it can't be rolled back", path, strings.Join(missing, ", "))
	}
	lines, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	type rowKey struct{ path, bucket string }
	index := map[rowKey]int{}
	var rows []Result
	for _, line := range lines {
		get := func(name string) string { return line[col[name]] }
		r := Result{
			LocalPath:         get("local_path"),
			Bucket:            get("bucket"),
			Key:               get("key"),
			Action:            Action(get("action")),
			BackupKey:         get("backup_key"),
			ReplacedKey:       get("replaced_key"),
			ReplacedMD5:       get("replaced_md5"),
			BackupCreated:     get("backup_created") == "true",
			UploadedMD5:       get("uploaded_md5"),
			DDBTable:          get("ddb_table"),
			DDBRecordID:       get("ddb_record_id"),
			DDBAction:         DDBAction(get("ddb_action")),
			OldThumbnailState: get("old_thumbnail_state"),
			OldThumbnailPath:  get("old_thumbnail_path"),
			OldUpdatedAt:      get("old_updated_at"),
			NewThumbnailPath:  get("new_thumbnail_path"),
			NewUpdatedAt:      get("new_updated_at"),
		}
		if s := get("steps_done"); s != "" {
			for _, step := range strings.Split(s, ";") {
				r.Steps = append(r.Steps, Step(step))
			}
		}
		if e := get("error"); e != "" {
			r.Err = errors.New(e)
		}
		switch r.Bucket {
		case "", cfg.Preservation.Bucket, cfg.Access.Bucket:
		default:
			return nil, fmt.Errorf("%s: row for %s is in bucket %s, which isn't the config's preservation or access bucket", path, r.LocalPath, r.Bucket)
		}
		if r.DDBTable != "" && r.DDBTable != cfg.DynamoDB.Table {
			return nil, fmt.Errorf("%s: row for %s is for table %s, but the config's table is %s", path, r.LocalPath, r.DDBTable, cfg.DynamoDB.Table)
		}
		k := rowKey{r.LocalPath, r.Bucket}
		if i, ok := index[k]; ok {
			rows[i] = r
		} else {
			index[k] = len(rows)
			rows = append(rows, r)
		}
	}
	return rows, nil
}

// RollbackAction is what rollback did (or, in a dry run, would do) to
// one row's S3 object or record.
type RollbackAction string

const (
	// RollbackRevert: the row's writes were undone.
	RollbackRevert RollbackAction = "revert"
	// RollbackAlreadyReverted: an earlier rollback already undid them.
	RollbackAlreadyReverted RollbackAction = "skip-already-reverted"
	// RollbackNothing: the forward run wrote nothing here.
	RollbackNothing RollbackAction = "nothing"
	// RollbackCancelled: not attempted, because an earlier step for the
	// file failed.
	RollbackCancelled RollbackAction = "cancelled"
	// RollbackFail: see the error. Drift (the object or record no longer
	// holds what the forward run left) is a failure, and nothing is
	// overwritten.
	RollbackFail RollbackAction = "fail"
)

// RollbackResult is one row of the rollback report.
type RollbackResult struct {
	LocalPath     string
	Bucket        string
	Key           string
	ForwardAction Action
	S3            RollbackAction
	// S3Writes are the writes done (or, in a dry run, planned).
	S3Writes []string
	// DDB is set on access rows whose record the forward run wrote.
	DDB RollbackAction
	Err error
}

// rollbacker undoes upload runs.
type rollbacker struct {
	preservation *target
	access       *target
	records      *records
}

// errDrift marks a failure because an object or record changed since the
// forward run.
var errDrift = errors.New("drift")

func drift(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errDrift}, a...)...)
}

// rollbackFile undoes one file's forward rows, in the reverse of forward
// order: the record, then the access object, then the preservation
// object. Once one fails, the rest are cancelled, so a record never
// points at a missing object. Either row may be nil.
func (rb *rollbacker) rollbackFile(ctx context.Context, pres, acc *Result, dryRun bool) (presOut, accOut RollbackResult) {
	presOut, accOut = newRollbackResult(pres), newRollbackResult(acc)
	failed := false
	if acc != nil && ddbToUndo(acc) {
		accOut.DDB, accOut.Err = rb.records.revert(ctx, acc, dryRun)
		failed = accOut.Err != nil
	}
	if acc != nil {
		if failed {
			accOut.S3 = RollbackCancelled
		} else {
			accOut.S3, accOut.S3Writes, accOut.Err = rb.access.revert(ctx, acc, dryRun)
			failed = accOut.Err != nil
		}
	}
	if pres != nil {
		if failed {
			presOut.S3 = RollbackCancelled
		} else {
			presOut.S3, presOut.S3Writes, presOut.Err = rb.preservation.revert(ctx, pres, dryRun)
		}
	}
	return presOut, accOut
}

func newRollbackResult(r *Result) RollbackResult {
	if r == nil {
		return RollbackResult{}
	}
	return RollbackResult{LocalPath: r.LocalPath, Bucket: r.Bucket, Key: r.Key, ForwardAction: r.Action}
}

// ddbToUndo reports whether the forward run wrote r's record, or may have:
// an UpdateItem that was sent but returned an error records new_updated_at.
func ddbToUndo(r *Result) bool {
	if r.DDBRecordID == "" {
		return false
	}
	return slices.Contains(r.Steps, StepDDB) || (r.DDBAction == DDBFail && r.NewUpdatedAt != "")
}

// head returns the object at key, and whether there is one.
func (t *target) head(ctx context.Context, key string) (object, bool, error) {
	out, err := t.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(t.Bucket), Key: aws.String(key)})
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) && apiErr.ErrorCode() == "NotFound" {
		return object{}, false, nil
	}
	if err != nil {
		return object{}, false, fmt.Errorf("head %s: %w", key, err)
	}
	return object{key: key, size: aws.ToInt64(out.ContentLength), etag: strings.Trim(aws.ToString(out.ETag), `"`)}, true, nil
}

// state is an object as rollback found it: missing, or present with an
// MD5.
type state struct {
	obj    object
	exists bool
	md5    string
}

func (t *target) state(ctx context.Context, key string) (state, error) {
	o, ok, err := t.head(ctx, key)
	if err != nil || !ok {
		return state{}, err
	}
	m, err := t.md5Of(ctx, o)
	if err != nil {
		return state{}, err
	}
	return state{obj: o, exists: true, md5: m}, nil
}

// s3Write is one rollback write.
type s3Write struct {
	label string
	do    func(context.Context) error
}

// revert undoes the S3 writes in r.Steps, checking first that each object
// it touches still holds what the forward run left. If one doesn't, it
// fails and writes nothing.
func (t *target) revert(ctx context.Context, r *Result, dryRun bool) (RollbackAction, []string, error) {
	if len(r.Steps) == 0 || (len(r.Steps) == 1 && r.Steps[0] == StepDDB) {
		return RollbackNothing, nil, nil
	}
	did := func(s Step) bool { return slices.Contains(r.Steps, s) }
	var writes []s3Write
	fail := func(err error) (RollbackAction, []string, error) { return RollbackFail, nil, err }

	key, err := t.state(ctx, r.Key)
	if err != nil {
		return fail(err)
	}
	var backup state
	if r.BackupKey != "" {
		if backup, err = t.state(ctx, r.BackupKey); err != nil {
			return fail(err)
		}
	}
	// restoreTo plans copying the backup to dst. Unless overwrite, dst
	// must not exist when the copy is made.
	restoreTo := func(label, dst string, overwrite bool) error {
		if !backup.exists || backup.md5 != r.ReplacedMD5 {
			return fmt.Errorf("can't restore %s: backup %s is missing or doesn't hold the replaced bytes", dst, r.BackupKey)
		}
		etag := backup.obj.etag
		writes = append(writes, s3Write{label, func(ctx context.Context) error {
			in := &s3.CopyObjectInput{
				Bucket:            aws.String(t.Bucket),
				Key:               aws.String(dst),
				CopySource:        aws.String(copySource(t.Bucket, r.BackupKey)),
				CopySourceIfMatch: aws.String(`"` + etag + `"`),
			}
			if !overwrite {
				in.IfNoneMatch = aws.String("*")
			}
			if _, err := t.client.CopyObject(ctx, in); err != nil {
				return fmt.Errorf("restore %s from %s: %w", dst, r.BackupKey, err)
			}
			return nil
		}})
		return nil
	}
	deleteKey := func(label, k string) {
		writes = append(writes, s3Write{label, func(ctx context.Context) error {
			if _, err := t.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(t.Bucket), Key: aws.String(k)}); err != nil {
				return fmt.Errorf("delete %s: %w", k, err)
			}
			return nil
		}})
	}

	switch r.Action {
	case ActionUpload:
		if did(StepUpload) && key.exists {
			if key.md5 != r.UploadedMD5 {
				return fail(drift("%s no longer holds the uploaded bytes", r.Key))
			}
			deleteKey("delete key", r.Key)
		}
	case ActionBackupAndReplace:
		if did(StepUpload) {
			switch {
			case !key.exists:
				return fail(drift("%s is missing", r.Key))
			case key.md5 == r.ReplacedMD5:
				// Already restored.
			case key.md5 != r.UploadedMD5:
				return fail(drift("%s no longer holds the uploaded bytes", r.Key))
			default:
				if err := restoreTo("restore key from backup", r.Key, true); err != nil {
					return fail(err)
				}
			}
		}
	case ActionRenameVariant:
		if did(StepDeleteVariant) {
			variant, err := t.state(ctx, r.ReplacedKey)
			if err != nil {
				return fail(err)
			}
			switch {
			case !variant.exists:
				if err := restoreTo("restore variant from backup", r.ReplacedKey, false); err != nil {
					return fail(err)
				}
			case variant.md5 != r.ReplacedMD5:
				return fail(drift("%s holds other bytes than the variant that was replaced", r.ReplacedKey))
			}
		}
		if did(StepUpload) && key.exists {
			if key.md5 != r.UploadedMD5 {
				return fail(drift("%s no longer holds the uploaded bytes", r.Key))
			}
			deleteKey("delete key", r.Key)
		}
	default:
		return fail(fmt.Errorf("steps %v recorded for action %s", r.Steps, r.Action))
	}
	if did(StepBackup) && backup.exists {
		if backup.md5 != r.ReplacedMD5 {
			return fail(drift("backup %s holds other bytes than were backed up", r.BackupKey))
		}
		deleteKey("delete backup", r.BackupKey)
	}

	if len(writes) == 0 {
		return RollbackAlreadyReverted, nil, nil
	}
	var labels []string
	for _, w := range writes {
		if !dryRun {
			if err := w.do(ctx); err != nil {
				return RollbackFail, labels, err
			}
		}
		labels = append(labels, w.label)
	}
	return RollbackRevert, labels, nil
}

// revert restores the thumbnail_path and updatedAt r's forward run
// replaced. The record must still hold what that run wrote; if it holds
// the old values, it was already reverted.
func (rec *records) revert(ctx context.Context, r *Result, dryRun bool) (RollbackAction, error) {
	key := map[string]types.AttributeValue{"id": &types.AttributeValueMemberS{Value: r.DDBRecordID}}
	out, err := rec.client.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(rec.table), Key: key, ConsistentRead: aws.Bool(true)})
	if err != nil {
		return RollbackFail, fmt.Errorf("get record %s: %w", r.DDBRecordID, err)
	}
	if out.Item == nil {
		return RollbackFail, drift("record %s was deleted", r.DDBRecordID)
	}
	newThumb := &types.AttributeValueMemberS{Value: r.NewThumbnailPath}
	newAt := &types.AttributeValueMemberS{Value: r.NewUpdatedAt}
	holdsNew := reflect.DeepEqual(out.Item["thumbnail_path"], types.AttributeValue(newThumb)) &&
		reflect.DeepEqual(out.Item["updatedAt"], types.AttributeValue(newAt))
	if !holdsNew {
		if !slices.Contains(r.Steps, StepDDB) {
			// The forward UpdateItem errored and didn't land.
			return RollbackNothing, nil
		}
		if holdsOld(out.Item, r) {
			return RollbackAlreadyReverted, nil
		}
		return RollbackFail, drift("record %s no longer holds the thumbnail_path and updatedAt this run wrote", r.DDBRecordID)
	}
	if dryRun {
		return RollbackRevert, nil
	}

	names := map[string]string{"#id": "id", "#t": "thumbnail_path", "#u": "updatedAt"}
	values := map[string]types.AttributeValue{":newt": newThumb, ":newu": newAt}
	var set, remove []string
	switch r.OldThumbnailState {
	case ThumbMissing:
		remove = append(remove, "#t")
	case ThumbNull:
		set = append(set, "#t = :oldt")
		values[":oldt"] = &types.AttributeValueMemberNULL{Value: true}
	case ThumbString:
		set = append(set, "#t = :oldt")
		values[":oldt"] = &types.AttributeValueMemberS{Value: r.OldThumbnailPath}
	default:
		return RollbackFail, fmt.Errorf("report has old_thumbnail_state %q", r.OldThumbnailState)
	}
	if r.OldUpdatedAt == "" {
		remove = append(remove, "#u")
	} else {
		set = append(set, "#u = :oldu")
		values[":oldu"] = &types.AttributeValueMemberS{Value: r.OldUpdatedAt}
	}
	var expr []string
	if len(set) > 0 {
		expr = append(expr, "SET "+strings.Join(set, ", "))
	}
	if len(remove) > 0 {
		expr = append(expr, "REMOVE "+strings.Join(remove, ", "))
	}
	_, err = rec.client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(rec.table),
		Key:                       key,
		UpdateExpression:          aws.String(strings.Join(expr, " ")),
		ConditionExpression:       aws.String("attribute_exists(#id) AND #t = :newt AND #u = :newu"),
		ExpressionAttributeNames:  names,
		ExpressionAttributeValues: values,
	})
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return RollbackFail, drift("record %s changed while being reverted", r.DDBRecordID)
	}
	if err != nil {
		return RollbackFail, fmt.Errorf("revert record %s: %w", r.DDBRecordID, err)
	}
	return RollbackRevert, nil
}

// holdsOld reports whether item holds the thumbnail_path and updatedAt r's
// forward run replaced.
func holdsOld(item map[string]types.AttributeValue, r *Result) bool {
	t, hasT := item["thumbnail_path"]
	switch r.OldThumbnailState {
	case ThumbMissing:
		if hasT {
			return false
		}
	case ThumbNull:
		if _, ok := t.(*types.AttributeValueMemberNULL); !ok {
			return false
		}
	case ThumbString:
		if s, ok := t.(*types.AttributeValueMemberS); !ok || s.Value != r.OldThumbnailPath {
			return false
		}
	default:
		return false
	}
	u, hasU := item["updatedAt"].(*types.AttributeValueMemberS)
	if r.OldUpdatedAt == "" {
		_, has := item["updatedAt"]
		return !has
	}
	return hasU && u.Value == r.OldUpdatedAt
}

// runRollback rolls back rows, read from one upload report, with
// cfg.Concurrency goroutines, each working through whole files. Results
// are sorted by local path, preservation before access.
func runRollback(ctx context.Context, cfg *Config, rb *rollbacker, rows []Result, dryRun bool) []RollbackResult {
	type file struct{ pres, acc *Result }
	var order []string
	files := map[string]*file{}
	var out []RollbackResult
	for i := range rows {
		r := &rows[i]
		if r.Bucket == "" {
			res := newRollbackResult(r)
			res.S3 = RollbackNothing
			out = append(out, res)
			continue
		}
		f, ok := files[r.LocalPath]
		if !ok {
			f = &file{}
			files[r.LocalPath] = f
			order = append(order, r.LocalPath)
		}
		if r.Bucket == cfg.Preservation.Bucket {
			f.pres = r
		} else {
			f.acc = r
		}
	}

	results := make([][]RollbackResult, len(order))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range cfg.Concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				f := files[order[i]]
				pres, acc := rb.rollbackFile(ctx, f.pres, f.acc, dryRun)
				if f.pres != nil {
					results[i] = append(results[i], pres)
				}
				if f.acc != nil {
					results[i] = append(results[i], acc)
				}
			}
		}()
	}
	for i := range order {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	for _, rs := range results {
		out = append(out, rs...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LocalPath < out[j].LocalPath })
	return out
}

// summarizeRollback counts results by S3 and by DynamoDB rollback action.
func summarizeRollback(results []RollbackResult) (map[RollbackAction]int, map[RollbackAction]int) {
	n, d := map[RollbackAction]int{}, map[RollbackAction]int{}
	for _, r := range results {
		n[r.S3]++
		if r.DDB != "" {
			d[r.DDB]++
		}
	}
	return n, d
}

// rollbackFailures counts the results with an error.
func rollbackFailures(results []RollbackResult) int {
	n := 0
	for _, r := range results {
		if r.Err != nil {
			n++
		}
	}
	return n
}

func printRollbackSummary(w io.Writer, results []RollbackResult, dryRun bool) {
	if dryRun {
		fmt.Fprintln(w, "Dry run: nothing was written to S3 or DynamoDB. Planned rollback:")
	}
	n, d := summarizeRollback(results)
	all := []RollbackAction{RollbackRevert, RollbackAlreadyReverted, RollbackNothing, RollbackCancelled, RollbackFail}
	fmt.Fprintln(w, "S3:")
	for _, a := range all {
		fmt.Fprintf(w, "  %-26s %d\n", a, n[a])
	}
	fmt.Fprintln(w, "DynamoDB records:")
	for _, a := range all {
		fmt.Fprintf(w, "  %-26s %d\n", a, d[a])
	}
	for _, r := range results {
		if r.Err != nil {
			fmt.Fprintf(w, "FAIL %s -> s3://%s/%s: %v\n", r.LocalPath, r.Bucket, r.Key, r.Err)
		}
	}
}

// saveRollbackReport writes results to a timestamped CSV in dir and
// returns its path.
func saveRollbackReport(dir string, results []RollbackResult, dryRun bool, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := "rollback_"
	if dryRun {
		name += "dryrun_"
	}
	p := filepath.Join(dir, name+now.Format("20060102T150405")+".csv")
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	cw := csv.NewWriter(f)
	cw.Write([]string{"local_path", "bucket", "key", "forward_action", "s3_rollback", "s3_writes", "ddb_rollback", "error"})
	for _, r := range results {
		var e string
		if r.Err != nil {
			e = r.Err.Error()
		}
		cw.Write([]string{r.LocalPath, r.Bucket, r.Key, string(r.ForwardAction), string(r.S3), strings.Join(r.S3Writes, "; "), string(r.DDB), e})
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		f.Close()
		return "", err
	}
	return p, f.Close()
}
