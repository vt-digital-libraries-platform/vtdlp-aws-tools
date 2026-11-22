// Command upload-images uploads the images in a local directory to one or
// more S3 targets, building each object key from a template. See README.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func main() {
	configPath := flag.String("config", "config.yaml", "path to the YAML config file")
	dryRun := flag.Bool("dry-run", false, "check S3 and report what would be done, without writing anything")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := mainErr(ctx, *configPath, *dryRun); err != nil {
		fmt.Fprintln(os.Stderr, "upload-images:", err)
		os.Exit(1)
	}
}

func mainErr(ctx context.Context, configPath string, dryRun bool) error {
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
	targets := make([]*target, len(cfg.Targets))
	for i, t := range cfg.Targets {
		client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
			// A dotted bucket name in a virtual-hosted URL doesn't match
			// S3's wildcard TLS certificate.
			o.UsePathStyle = strings.Contains(t.Bucket, ".")
		})
		targets[i] = newTarget(t, client, cfg)
	}

	results, err := run(ctx, cfg, targets, dryRun)
	if err != nil {
		return err
	}
	report, err := saveReport(cfg.OutputDir, results, dryRun, time.Now())
	if err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	printSummary(os.Stdout, results, dryRun)
	fmt.Println("Report:", report)
	if n := summarize(results)[ActionFail]; n > 0 {
		return fmt.Errorf("%d upload(s) failed", n)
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
