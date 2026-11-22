package main

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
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

// run uploads every file to every target, with cfg.Concurrency goroutines
// each working through (file, target) pairs. Results are sorted by local
// path, then target order.
func run(ctx context.Context, cfg *Config, targets []*target, dryRun bool) ([]Result, error) {
	files, skipped, err := scan(cfg)
	if err != nil {
		return nil, err
	}
	type job struct{ file, target int }
	jobs := make(chan job)
	results := make([]Result, len(files)*len(targets))
	var wg sync.WaitGroup
	for range cfg.Concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				results[j.file*len(targets)+j.target] = targets[j.target].process(ctx, files[j.file], dryRun)
			}
		}()
	}
	for fi := range files {
		for ti := range targets {
			jobs <- job{fi, ti}
		}
	}
	close(jobs)
	wg.Wait()

	all := append(results, skipped...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].LocalPath < all[j].LocalPath })
	return all, nil
}

func writeReport(w io.Writer, results []Result) error {
	cw := csv.NewWriter(w)
	cw.Write([]string{"local_path", "bucket", "key", "action", "backup_key", "error"})
	for _, r := range results {
		var e string
		if r.Err != nil {
			e = r.Err.Error()
		}
		cw.Write([]string{r.LocalPath, r.Bucket, r.Key, string(r.Action), r.BackupKey, e})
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

// summarize counts results by action.
func summarize(results []Result) map[Action]int {
	n := map[Action]int{}
	for _, r := range results {
		n[r.Action]++
	}
	return n
}

func printSummary(w io.Writer, results []Result, dryRun bool) {
	if dryRun {
		fmt.Fprintln(w, "Dry run: nothing was written to S3. Planned actions:")
	}
	n := summarize(results)
	for _, a := range []Action{ActionUpload, ActionBackupAndReplace, ActionRenameVariant, ActionSkipIdentical, ActionSkipNoMatch, ActionFail} {
		fmt.Fprintf(w, "  %-26s %d\n", a, n[a])
	}
	for _, r := range results {
		if r.Err != nil {
			fmt.Fprintf(w, "FAIL %s -> s3://%s/%s: %v\n", r.LocalPath, r.Bucket, r.Key, r.Err)
		}
	}
}
