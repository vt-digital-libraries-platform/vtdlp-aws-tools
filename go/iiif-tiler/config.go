package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// Config is the job configuration. Every field has an environment variable
// (the Ruby job's runtime contract, D2) and a CLI flag; a flag overrides its
// env var.
type Config struct {
	CollectionIdentifier string
	AccessDir            string
	SrcBucket            string
	DestBucket           string
	DestPrefix           string
	DestURL              string
	CSVPath              string
	CSVName              string
	Region               string

	// SrcDir and OutDir switch S3 off (D3): SrcDir stands in for the source
	// bucket root and OutDir for the destination bucket root.
	SrcDir string
	OutDir string

	// Workers is how many images are processed at once: WORKERS, defaulting
	// to the number of CPUs (D24).
	Workers    int
	workersRaw string
}

type option struct {
	flag, env, usage string
	dst              *string
}

func (c *Config) options() []option {
	return []option{
		{"collection-identifier", "COLLECTION_IDENTIFIER", "collection identifier; ACCESS_DIR is read from its first occurrence onward", &c.CollectionIdentifier},
		{"access-dir", "ACCESS_DIR", "item's Access folder, relative to the source bucket root", &c.AccessDir},
		{"src-bucket", "AWS_SRC_BUCKET", "source S3 bucket", &c.SrcBucket},
		{"dest-bucket", "AWS_DEST_BUCKET", "destination S3 bucket", &c.DestBucket},
		{"dest-prefix", "DEST_PREFIX", "key prefix in the destination bucket, e.g. federated", &c.DestPrefix},
		{"dest-url", "DEST_URL", "public base URL of the destination bucket, used in IIIF ids", &c.DestURL},
		{"csv-path", "CSV_PATH", "folder of the metadata CSV, relative to the source bucket root", &c.CSVPath},
		{"csv-name", "CSV_NAME", "file name of the metadata CSV", &c.CSVName},
		{"region", "AWS_REGION", "AWS region", &c.Region},
		{"src-dir", "", "local mode: directory standing in for the source bucket root", &c.SrcDir},
		{"out-dir", "", "local mode: directory standing in for the destination bucket root", &c.OutDir},
		{"workers", "WORKERS", "images processed at once (default: number of CPUs)", &c.workersRaw},
	}
}

// ErrVersion is returned by LoadConfig when --version is given: the caller
// prints the version and exits, and no other setting is needed.
var ErrVersion = errors.New("version requested")

// LoadConfig reads env vars via getenv, then applies flags from args.
func LoadConfig(args []string, getenv func(string) string, usageOut io.Writer) (Config, error) {
	var c Config
	fs := flag.NewFlagSet("iiif-tiler", flag.ContinueOnError)
	fs.SetOutput(usageOut)
	opts := c.options()
	for _, o := range opts {
		usage := o.usage
		if o.env != "" {
			usage += " (env " + o.env + ")"
		}
		fs.StringVar(o.dst, o.flag, "", usage)
	}
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if *showVersion {
		return Config{}, ErrVersion
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	for _, o := range opts {
		if !set[o.flag] && o.env != "" {
			*o.dst = getenv(o.env)
		}
	}
	if err := c.validate(opts); err != nil {
		return Config{}, err
	}
	c.Workers = runtime.NumCPU()
	if c.workersRaw != "" {
		n, err := strconv.Atoi(c.workersRaw)
		if err != nil || n < 1 {
			return Config{}, fmt.Errorf("WORKERS (--workers) must be a positive integer, got %q", c.workersRaw)
		}
		c.Workers = n
	}
	return c, nil
}

// LocalMode reports whether --src-dir and --out-dir switch S3 off (D3).
func (c Config) LocalMode() bool { return c.SrcDir != "" }

func (c Config) validate(opts []option) error {
	if (c.SrcDir == "") != (c.OutDir == "") {
		return errors.New("local mode needs both --src-dir and --out-dir")
	}
	required := []string{"collection-identifier", "access-dir", "dest-prefix", "dest-url", "csv-name"}
	if !c.LocalMode() {
		required = append(required, "src-bucket", "dest-bucket")
	}
	var missing []string
	for _, o := range opts {
		if slices.Contains(required, o.flag) && *o.dst == "" {
			missing = append(missing, fmt.Sprintf("%s (--%s)", o.env, o.flag))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required settings: %s", strings.Join(missing, ", "))
	}
	return nil
}
