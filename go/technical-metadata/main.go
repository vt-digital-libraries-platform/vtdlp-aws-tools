// techmeta extracts technical metadata from still-image originals (TIFF)
// for ingest, reading only the bytes that hold the metadata.
//
//	techmeta run [flags] <path|s3://bucket/key>...
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
)

func main() {
	os.Exit(runMain(context.Background(), os.Args[1:], os.Stdout, os.Stderr, os.Getenv, openS3Client))
}

const usage = `usage: techmeta run [flags] <path|s3://bucket/key>...

Writes technical_metadata.csv and errors.jsonl to the output directory.
Exits non-zero if any file failed.
`

// s3Opener makes the S3 client, given the -region flag.
type s3Opener func(ctx context.Context, region string) (s3API, error)

// runMain is the CLI. getenv is the environment lookup (os.Getenv outside
// tests); openS3 makes the S3 client (openS3Client outside tests), and is
// called only when some input is an s3:// URI.
func runMain(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string, openS3 s3Opener) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "run":
		return cmdRun(ctx, args[1:], stdout, stderr, openS3)
	default:
		fmt.Fprintf(stderr, "techmeta: unknown command %q\n%s", args[0], usage)
		return 2
	}
}

func cmdRun(ctx context.Context, args []string, stdout, stderr io.Writer, openS3 s3Opener) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("o", "technical_metadata", "output directory")
	workers := fs.Int("workers", runtime.NumCPU(), "number of files processed in parallel")
	sha1 := fs.Bool("sha1", false, "also compute SHA1, reading every file in full (local or S3)")
	region := fs.String("region", "", "AWS region for s3:// inputs (default: from the AWS environment/profile)")
	s3Conc := fs.Int("s3-concurrency", defaultS3Concurrency, "max S3 HEAD/ranged-GET requests in flight")
	hashConc := fs.Int("hash-concurrency", defaultHashConcurrency, "max full-file checksum reads in flight")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	inputs, err := resolveInputs(fs.Args())
	if err != nil {
		fmt.Fprintln(stderr, "techmeta:", err)
		return 1
	}
	opts := RunOptions{Workers: *workers, SHA1: *sha1, S3Concurrency: *s3Conc, HashConcurrency: *hashConc}
	if slices.ContainsFunc(inputs, func(in Input) bool { return in.S3 != "" }) {
		if opts.S3, err = openS3(ctx, *region); err != nil {
			fmt.Fprintln(stderr, "techmeta: S3:", err)
			return 1
		}
	}
	res := processAll(ctx, inputs, opts)
	if err := writeOutputs(*out, res); err != nil {
		fmt.Fprintln(stderr, "techmeta:", err)
		return 1
	}
	fmt.Fprintf(stdout, "%d files, %d records, %d errors -> %s\n", len(inputs), len(res.Records), len(res.Errors), *out)
	if len(res.Errors) > 0 {
		for _, e := range res.Errors {
			fmt.Fprintf(stderr, "techmeta: %s: %s\n", e.Location, e.Error)
		}
		return 1
	}
	return 0
}
