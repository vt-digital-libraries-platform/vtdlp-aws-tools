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
}

// processFile uploads f to the preservation bucket, then, unless that
// failed, to the access bucket, then, unless that failed, sets the
// record's thumbnail_path to the access URL.
func (u *uploader) processFile(ctx context.Context, f localFile, dryRun bool) (pres, acc Result) {
	pres = u.preservation.process(ctx, f, dryRun)
	if pres.Action == ActionFail {
		acc = Result{
			LocalPath: f.path,
			Bucket:    u.access.Bucket,
			Key:       renderKey(u.access.KeyTemplate, f.vars),
			Action:    ActionCancelled,
			Err:       errors.New("preservation failed"),
		}
		return pres, acc
	}
	acc = u.access.process(ctx, f, dryRun)
	if acc.Action == ActionFail {
		return pres, acc
	}
	vars := maps.Clone(f.vars)
	vars["key"] = acc.Key
	acc.NewThumbnailPath = renderKey(u.urlTemplate, vars)
	var err error
	acc.DDBAction, acc.OldThumbnailPath, err = u.records.sync(ctx, f.vars["identifier"], acc.NewThumbnailPath, dryRun)
	if err != nil {
		acc.Err = err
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

func writeReport(w io.Writer, results []Result) error {
	cw := csv.NewWriter(w)
	cw.Write([]string{"local_path", "bucket", "key", "action", "backup_key", "ddb_action", "old_thumbnail_path", "new_thumbnail_path", "error"})
	for _, r := range results {
		var e string
		if r.Err != nil {
			e = r.Err.Error()
		}
		cw.Write([]string{r.LocalPath, r.Bucket, r.Key, string(r.Action), r.BackupKey, string(r.DDBAction), r.OldThumbnailPath, r.NewThumbnailPath, e})
	}
	cw.Flush()
	return cw.Error()
}

// saveReport writes the report to a timestamped CSV in dir and returns its
// path.
func saveReport(dir string, results []Result, dryRun bool, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := "upload_"
	if dryRun {
		name += "dryrun_"
	}
	p := filepath.Join(dir, name+now.Format("20060102T150405")+".csv")
	f, err := os.Create(p)
	if err != nil {
		return "", err
	}
	if err := writeReport(f, results); err != nil {
		f.Close()
		return "", err
	}
	return p, f.Close()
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
