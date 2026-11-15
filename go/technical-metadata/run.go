package main

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"technical-metadata/internal/tiff"
)

// Input is one file to process, resolved before any processing starts.
// Exactly one of Local and S3 is set.
type Input struct {
	Key   string // canonical key: sort order and sharding
	Name  string // base file name
	Local string // local path
	S3    string // s3://bucket/key
}

// Location is the path or URI the input is read from.
func (in Input) Location() string {
	if in.S3 != "" {
		return in.S3
	}
	return in.Local
}

// RunOptions configures a run.
type RunOptions struct {
	Workers int
	// SHA1 forces a full read of every file to compute its SHA1, recorded
	// in Record.Extra["sha1_checksum"].
	SHA1 bool
	// S3 is the client for s3:// inputs; nil when there are none.
	S3 s3API
	// S3Concurrency bounds S3 HEAD and ranged-GET requests in flight;
	// HashConcurrency bounds full-file checksum reads (local or S3).
	// Zero means the default.
	S3Concurrency   int
	HashConcurrency int
}

const (
	defaultS3Concurrency   = 32
	defaultHashConcurrency = 4
)

// RunResult is the outcome of processing every input. Records and Errors
// are sorted by key, whatever the concurrency.
type RunResult struct {
	Records []*Record
	Errors  []FileError
}

// runner holds what every worker shares.
type runner struct {
	opts      RunOptions
	s3Slots   chan struct{}
	hashSlots chan struct{}
}

func positiveOr(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}

// processAll runs every input through a pool of opts.Workers goroutines.
// A failure on one file never stops the others.
func processAll(ctx context.Context, inputs []Input, opts RunOptions) RunResult {
	rn := &runner{
		opts:      opts,
		s3Slots:   make(chan struct{}, positiveOr(opts.S3Concurrency, defaultS3Concurrency)),
		hashSlots: make(chan struct{}, positiveOr(opts.HashConcurrency, defaultHashConcurrency)),
	}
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
				recs[i], errs[i] = rn.processFile(ctx, inputs[i])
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
			res.Errors = append(res.Errors, FileError{Key: in.Key, FileName: in.Name, Location: in.Location(), Error: errs[i].Error()})
			continue
		}
		res.Records = append(res.Records, recs[i])
	}
	return res
}

func (rn *runner) open(ctx context.Context, in Input) (source, error) {
	if in.S3 == "" {
		return openLocal(in.Local)
	}
	if rn.opts.S3 == nil {
		return nil, errors.New("no S3 client for an s3:// input")
	}
	return openS3(ctx, rn.opts.S3, in.S3, rn.s3Slots)
}

// processFile extracts one file's technical metadata. Only the bytes the
// parser touches are read, unless a checksum needs the whole file: MD5
// for local files and multipart S3 uploads (a single-part upload's ETag
// is its MD5), and SHA1 when asked for.
func (rn *runner) processFile(ctx context.Context, in Input) (*Record, error) {
	src, err := rn.open(ctx, in)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	t, err := tiff.Parse(src, src.Size())
	if err != nil {
		return nil, err
	}
	r := newRecord(in.Key, in.Location())
	r.set("file_name", in.Name)
	r.set("file_size_bytes", strconv.FormatInt(src.Size(), 10))
	extract(r, t)

	var etagSum string
	if s, ok := src.(*s3Source); ok {
		r.set("s3_uri", s.uri())
		r.set("s3_crc64nvme_checksum", s.crc64nvme)
		r.Extra["s3_etag"] = s.etag
		if !s.lastModified.IsZero() {
			r.Extra["s3_last_modified"] = s.lastModified.UTC().Format(time.RFC3339)
		}
		etagSum, _ = etagMD5(s.etag)
	}
	r.set("md5_checksum", etagSum)
	if etagSum == "" || rn.opts.SHA1 {
		sums, err := streamChecksums(ctx, src, rn.opts.SHA1, rn.hashSlots)
		if err != nil {
			return nil, err
		}
		if etagSum != "" && sums.md5 != etagSum {
			r.warn(fmt.Sprintf("MD5 of the object (%s) differs from its ETag (%s)", sums.md5, etagSum))
		}
		r.set("md5_checksum", sums.md5)
		if sums.sha1 != "" {
			r.Extra["sha1_checksum"] = sums.sha1
		}
	}
	return r, ctx.Err()
}

// parseInput turns one command-line argument, a local path or an
// s3://bucket/key URI, into an Input.
func parseInput(arg string) (Input, error) {
	if isS3URI(arg) {
		_, key, err := parseS3URI(arg)
		if err != nil {
			return Input{}, err
		}
		name := path.Base(key)
		return Input{Key: name, Name: name, S3: arg}, nil
	}
	name := filepath.Base(arg)
	return Input{Key: name, Name: name, Local: arg}, nil
}

// resolveInputs turns command-line paths and URIs into a deduplicated,
// sorted input list.
func resolveInputs(args []string) ([]Input, error) {
	seen := map[string]bool{}
	var out []Input
	for _, a := range args {
		in, err := parseInput(a)
		if err != nil {
			return nil, err
		}
		id := in.S3
		if id == "" {
			if id, err = filepath.Abs(in.Local); err != nil {
				return nil, err
			}
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, in)
	}
	sortInputs(out)
	return out, nil
}

func sortInputs(in []Input) {
	sort.SliceStable(in, func(i, j int) bool {
		if in[i].Key != in[j].Key {
			return in[i].Key < in[j].Key
		}
		return in[i].Location() < in[j].Location()
	})
}
