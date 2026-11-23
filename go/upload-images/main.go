// Command upload-images uploads the images in a local directory to a
// preservation and an access S3 bucket, building each object key from a
// template, and points each record's thumbnail_path in DynamoDB at the
// access copy. See README.md.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func main() {
	configPath := flag.String("config", "config.yaml", "path to the YAML config file")
	dryRun := flag.Bool("dry-run", false, "check S3 and DynamoDB and report what would be done, without writing anything")
	rollbackReport := flag.String("rollback", "", "undo the run that wrote this upload report")
	yes := flag.Bool("yes", false, "with -rollback, don't ask before writing")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := mainErr(ctx, *configPath, *dryRun, *rollbackReport, *yes); err != nil {
		fmt.Fprintln(os.Stderr, "upload-images:", err)
		os.Exit(1)
	}
}

func mainErr(ctx context.Context, configPath string, dryRun bool, rollbackReport string, yes bool) error {
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	var opts []func(*awsconfig.LoadOptions) error
	if cfg.Region != "" {
		opts = append(opts, awsconfig.WithRegion(cfg.Region))
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return err
	}
	s3Client := func(bucket string) *s3.Client {
		return s3.NewFromConfig(awsCfg, func(o *s3.Options) {
			// A dotted bucket name in a virtual-hosted URL doesn't match
			// S3's wildcard TLS certificate.
			o.UsePathStyle = strings.Contains(bucket, ".")
		})
	}
	u := &uploader{
		preservation: newTarget(cfg.Preservation, s3Client(cfg.Preservation.Bucket), cfg),
		access:       newTarget(cfg.Access.Target, s3Client(cfg.Access.Bucket), cfg),
		urlTemplate:  cfg.Access.ThumbnailURLTemplate,
		records: &records{
			client: dynamodb.NewFromConfig(awsCfg),
			table:  cfg.DynamoDB.Table,
			index:  cfg.DynamoDB.Index,
			now:    time.Now,
		},
	}
	if rollbackReport != "" {
		rb := &rollbacker{preservation: u.preservation, access: u.access, records: u.records}
		return mainRollback(ctx, cfg, rb, rollbackReport, dryRun, yes, os.Stdin, os.Stdout)
	}

	rep, err := openReport(cfg.OutputDir, dryRun, time.Now())
	if err != nil {
		return fmt.Errorf("create report: %w", err)
	}
	u.onStep = rep.record
	results, err := run(ctx, cfg, u, dryRun)
	if err != nil {
		rep.close()
		return fmt.Errorf("%w (step lines so far: %s)", err, rep.path)
	}
	path, err := rep.finish(results)
	if err != nil {
		return fmt.Errorf("write report %s: %w", path, err)
	}
	printSummary(os.Stdout, results, dryRun)
	fmt.Println("Report:", path)
	if n := failures(results); n > 0 {
		return fmt.Errorf("%d row(s) failed", n)
	}
	return nil
}

func newTarget(t Target, client s3API, cfg *Config) *target {
	return &target{
		Target: t,
		client: client,
		tm: transfermanager.New(client, func(o *transfermanager.Options) {
			o.PartSizeBytes = cfg.PartSizeMB << 20
			o.MultipartUploadThreshold = cfg.MultipartThresholdMB << 20
		}),
	}
}

// mainRollback undoes the run that wrote reportPath. A live run first
// makes a dry pass, prints the planned counts and asks for y, unless yes.
func mainRollback(ctx context.Context, cfg *Config, rb *rollbacker, reportPath string, dryRun, yes bool, in io.Reader, out io.Writer) error {
	rows, err := readReport(reportPath, cfg)
	if err != nil {
		return err
	}
	if !dryRun && !yes {
		plan := runRollback(ctx, cfg, rb, rows, true)
		printRollbackSummary(out, plan, true)
		fmt.Fprint(out, "Roll back? [y/N] ")
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if strings.TrimSpace(strings.ToLower(answer)) != "y" {
			fmt.Fprintln(out, "Not rolled back.")
			return nil
		}
	}
	results := runRollback(ctx, cfg, rb, rows, dryRun)
	path, err := saveRollbackReport(cfg.OutputDir, results, dryRun, time.Now())
	if err != nil {
		return fmt.Errorf("write rollback report: %w", err)
	}
	printRollbackSummary(out, results, dryRun)
	fmt.Fprintln(out, "Report:", path)
	if n := rollbackFailures(results); n > 0 {
		return fmt.Errorf("%d row(s) failed", n)
	}
	return nil
}
