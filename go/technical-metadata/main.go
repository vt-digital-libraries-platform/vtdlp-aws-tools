// techmeta extracts technical metadata from still-image originals (TIFF)
// for ingest, reading only the bytes that hold the metadata.
//
//	techmeta run [flags] <path>...
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
)

func main() {
	os.Exit(runMain(context.Background(), os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

const usage = `usage: techmeta run [flags] <path>...

Writes technical_metadata.csv and errors.jsonl to the output directory.
Exits non-zero if any file failed.
`

// runMain is the CLI. getenv is the environment lookup (os.Getenv outside
// tests).
func runMain(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "run":
		return cmdRun(ctx, args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "techmeta: unknown command %q\n%s", args[0], usage)
		return 2
	}
}

func cmdRun(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("o", "technical_metadata", "output directory")
	workers := fs.Int("workers", runtime.NumCPU(), "number of files processed in parallel")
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
	res := processAll(ctx, inputs, RunOptions{Workers: *workers})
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
