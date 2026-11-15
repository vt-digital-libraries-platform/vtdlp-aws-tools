package main

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"

	"technical-metadata/internal/tiff"
)

// Input is one file to process, resolved before any processing starts.
type Input struct {
	Key   string // canonical key: sort order and sharding
	Name  string // base file name
	Local string // local path
}

// RunOptions configures a run.
type RunOptions struct {
	Workers int
}

// RunResult is the outcome of processing every input. Records and Errors
// are sorted by key, whatever the concurrency.
type RunResult struct {
	Records []*Record
	Errors  []FileError
}

// processAll runs every input through a pool of opts.Workers goroutines.
// A failure on one file never stops the others.
func processAll(ctx context.Context, inputs []Input, opts RunOptions) RunResult {
	workers := max(opts.Workers, 1)
	recs := make([]*Record, len(inputs))
	errs := make([]error, len(inputs))
	idx := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range idx {
				recs[i], errs[i] = processFile(ctx, inputs[i])
			}
		}()
	}
	for i := range inputs {
		idx <- i
	}
	close(idx)
	wg.Wait()

	var res RunResult
	for i, in := range inputs {
		if errs[i] != nil {
			res.Errors = append(res.Errors, FileError{Key: in.Key, FileName: in.Name, Location: in.Local, Error: errs[i].Error()})
			continue
		}
		res.Records = append(res.Records, recs[i])
	}
	return res
}

// processFile extracts one file's technical metadata.
func processFile(ctx context.Context, in Input) (*Record, error) {
	f, err := os.Open(in.Local)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	t, err := tiff.Parse(f, fi.Size())
	if err != nil {
		return nil, err
	}
	r := newRecord(in.Key, in.Local)
	r.set("file_name", in.Name)
	r.set("file_size_bytes", strconv.FormatInt(fi.Size(), 10))
	extract(r, t)

	h := md5.New()
	if _, err := io.Copy(h, io.NewSectionReader(f, 0, fi.Size())); err != nil {
		return nil, fmt.Errorf("md5: %w", err)
	}
	r.set("md5_checksum", hex.EncodeToString(h.Sum(nil)))
	return r, ctx.Err()
}

// resolveInputs turns command-line paths into a deduplicated, sorted
// input list.
func resolveInputs(paths []string) ([]Input, error) {
	seen := map[string]bool{}
	var out []Input
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, err
		}
		if seen[abs] {
			continue
		}
		seen[abs] = true
		name := filepath.Base(abs)
		out = append(out, Input{Key: name, Name: name, Local: p})
	}
	sortInputs(out)
	return out, nil
}

func sortInputs(in []Input) {
	sort.SliceStable(in, func(i, j int) bool {
		if in[i].Key != in[j].Key {
			return in[i].Key < in[j].Key
		}
		return in[i].Local < in[j].Local
	})
}
