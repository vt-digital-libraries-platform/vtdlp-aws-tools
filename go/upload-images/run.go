package main

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// scan lists cfg.SourceDir (not recursively). Files with a configured
// extension whose name matches the identifier pattern are returned for
// upload; other regular files are returned as skip-no-match results.
// Directories and dotfiles are ignored.
func scan(cfg *Config) ([]localFile, []Result, error) {
	entries, err := os.ReadDir(cfg.SourceDir)
	if err != nil {
		return nil, nil, err
	}
	var files []localFile
	var skipped []Result
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !e.Type().IsRegular() {
			continue
		}
		p := filepath.Join(cfg.SourceDir, name)
		ext := filepath.Ext(name)
		base := strings.TrimSuffix(name, ext)
		m := cfg.identifierRE.FindStringSubmatch(base)
		if !slices.Contains(cfg.Extensions, strings.ToLower(ext)) || m == nil {
			skipped = append(skipped, Result{LocalPath: p, Action: ActionSkipNoMatch})
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, nil, err
		}
		files = append(files, localFile{
			path: p,
			size: info.Size(),
			vars: map[string]string{
				"collection": cfg.Collection,
				"identifier": m[1],
				"basename":   base,
				"filename":   name,
				"ext":        strings.TrimPrefix(ext, "."),
			},
		})
	}
	return files, skipped, nil
}

// uploader is the per-file pipeline: preservation, then access, then the
// DynamoDB record.
type uploader struct {
	preservation *target
	access       *target
	urlTemplate  string
	records      *records
	// onStep, if not nil, is called with a snapshot of a row after each
	// completed step. It must be safe for concurrent use.
	onStep stepFunc
}

// processFile uploads f to the preservation bucket, then, unless that
// failed, to the access bucket, then, unless that failed, sets the
// record's thumbnail_path to the access URL.
func (u *uploader) processFile(ctx context.Context, f localFile, dryRun bool) (pres, acc Result) {
	pres = u.preservation.process(ctx, f, dryRun, u.onStep)
	if pres.Err != nil {
		acc = Result{
			LocalPath: f.path,
			Bucket:    u.access.Bucket,
			Key:       renderKey(u.access.KeyTemplate, f.vars),
			Action:    ActionCancelled,
			Err:       errors.New("preservation failed"),
		}
		return pres, acc
	}
	acc = u.access.process(ctx, f, dryRun, u.onStep)
	if acc.Err != nil {
		return pres, acc
	}
	vars := maps.Clone(f.vars)
	vars["key"] = acc.Key
	acc.NewThumbnailPath = renderKey(u.urlTemplate, vars)
	acc.DDBTable = u.records.table
	setDDB := func(res syncResult) {
		acc.DDBAction, acc.OldThumbnailState, acc.OldThumbnailPath = res.Action, res.OldState, res.Old
		acc.OldUpdatedAt, acc.NewUpdatedAt, acc.DDBRecordID = res.OldUpdatedAt, res.NewUpdatedAt, res.RecordID
	}
	res, err := u.records.sync(ctx, f.vars["identifier"], acc.NewThumbnailPath, dryRun, func(res syncResult) {
		setDDB(res)
		acc.emit(u.onStep)
	})
	setDDB(res)
	if err != nil {
		acc.Err = err
		return pres, acc
	}
	if res.Action == DDBUpdate && !dryRun {
		acc.done(StepDDB, u.onStep)
	}
	return pres, acc
}

// run processes every file with cfg.Concurrency goroutines, each working
// through whole files. Results are sorted by local path, preservation
// before access.
func run(ctx context.Context, cfg *Config, u *uploader, dryRun bool) ([]Result, error) {
	files, skipped, err := scan(cfg)
	if err != nil {
		return nil, err
	}
	jobs := make(chan int)
	results := make([]Result, 2*len(files))
	var wg sync.WaitGroup
	for range cfg.Concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				results[2*i], results[2*i+1] = u.processFile(ctx, files[i], dryRun)
			}
		}()
	}
	for i := range files {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	all := append(results, skipped...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].LocalPath < all[j].LocalPath })
	return all, nil
}

// reportHeader is the report's columns. Each line is one row (file and
// bucket) as it stood: during a run, a line is appended after every
// completed step, so the last line for a row is its latest state.
var reportHeader = []string{
	"local_path", "bucket", "key", "action", "backup_key", "replaced_key", "replaced_md5", "backup_created",
	"uploaded_md5", "steps_done", "ddb_table", "ddb_record_id", "ddb_action", "old_thumbnail_state",
	"old_thumbnail_path", "old_updated_at", "new_thumbnail_path", "new_updated_at", "error",
}

func reportLine(r Result) []string {
	var e, created string
	if r.Err != nil {
		e = r.Err.Error()
	}
	if r.BackupKey != "" {
		created = strconv.FormatBool(r.BackupCreated)
	}
	steps := make([]string, len(r.Steps))
	for i, s := range r.Steps {
		steps[i] = string(s)
	}
	return []string{
		r.LocalPath, r.Bucket, r.Key, string(r.Action), r.BackupKey, r.ReplacedKey, r.ReplacedMD5, created,
		r.UploadedMD5, strings.Join(steps, ";"), r.DDBTable, r.DDBRecordID, string(r.DDBAction), r.OldThumbnailState,
		r.OldThumbnailPath, r.OldUpdatedAt, r.NewThumbnailPath, r.NewUpdatedAt, e,
	}
}

func writeReport(w io.Writer, results []Result) error {
	cw := csv.NewWriter(w)
	cw.Write(reportHeader)
	for _, r := range results {
		cw.Write(reportLine(r))
	}
	cw.Flush()
	return cw.Error()
}

// report is a run's CSV report. While the run goes, record appends a line
// per completed step and flushes it, so a crash loses at most the step in
// flight. finish replaces the file with one line per row.
type report struct {
	path string
	mu   sync.Mutex
	f    *os.File
	w    *csv.Writer
	err  error // first write error
}

// createReport creates a new <prefix>[dryrun_]<timestamp>.csv in dir.
func createReport(dir, prefix string, dryRun bool, now time.Time) (string, *os.File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, err
	}
	if dryRun {
		prefix += "dryrun_"
	}
	p := filepath.Join(dir, prefix+now.Format("20060102T150405")+".csv")
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	return p, f, err
}

// openReport creates the timestamped report in dir and writes its header.
func openReport(dir string, dryRun bool, now time.Time) (*report, error) {
	p, f, err := createReport(dir, "upload_", dryRun, now)
	if err != nil {
		return nil, err
	}
	r := &report{path: p, f: f, w: csv.NewWriter(f)}
	r.write(reportHeader)
	if r.err != nil {
		f.Close()
		return nil, r.err
	}
	return r, nil
}

func (r *report) write(line []string) {
	r.w.Write(line)
	r.w.Flush()
	if err := r.w.Error(); err != nil && r.err == nil {
		r.err = err
	}
}

// record appends a step line. It is safe for concurrent use.
func (r *report) record(res Result) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.write(reportLine(res))
}

// close closes the report, keeping the step lines as they are. It is for
// a run that ended early, whose step lines are its only undo log.
func (r *report) close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.f.Close()
}

// finish replaces the step lines with results, one line per row, and
// returns the report's path. The replacement is a rename, so the file
// holds either the step lines or the final rows. If writing the step
// lines failed, the file is left as it is and the error returned.
func (r *report) finish(results []Result) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.f.Close(); err != nil && r.err == nil {
		r.err = err
	}
	if r.err != nil {
		return r.path, fmt.Errorf("write step lines: %w", r.err)
	}
	tmp := r.path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return r.path, err
	}
	if err := writeReport(f, results); err != nil {
		f.Close()
		os.Remove(tmp)
		return r.path, err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return r.path, err
	}
	return r.path, os.Rename(tmp, r.path)
}

// summarize counts results by action and by DynamoDB action.
func summarize(results []Result) (map[Action]int, map[DDBAction]int) {
	n, d := map[Action]int{}, map[DDBAction]int{}
	for _, r := range results {
		n[r.Action]++
		if r.DDBAction != "" {
			d[r.DDBAction]++
		}
	}
	return n, d
}

// failures counts the results with an error.
func failures(results []Result) int {
	n := 0
	for _, r := range results {
		if r.Err != nil {
			n++
		}
	}
	return n
}

func printSummary(w io.Writer, results []Result, dryRun bool) {
	if dryRun {
		fmt.Fprintln(w, "Dry run: nothing was written to S3 or DynamoDB. Planned actions:")
	}
	n, d := summarize(results)
	fmt.Fprintln(w, "S3:")
	for _, a := range []Action{ActionUpload, ActionBackupAndReplace, ActionRenameVariant, ActionSkipIdentical, ActionSkipNoMatch, ActionCancelled, ActionFail} {
		fmt.Fprintf(w, "  %-26s %d\n", a, n[a])
	}
	fmt.Fprintln(w, "DynamoDB thumbnail_path:")
	for _, a := range []DDBAction{DDBUpdate, DDBSkipCurrent, DDBFail} {
		fmt.Fprintf(w, "  %-26s %d\n", a, d[a])
	}
	for _, r := range results {
		if r.Err != nil {
			fmt.Fprintf(w, "FAIL %s -> s3://%s/%s: %v\n", r.LocalPath, r.Bucket, r.Key, r.Err)
		}
	}
}
