package store

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// NewS3Client returns an S3 client using the default credential chain (the
// Batch job role in production, D22) and the SDK's standard retryer (D25).
// An empty region falls back to the chain's own. When an endpoint is set
// through AWS_ENDPOINT_URL or AWS_ENDPOINT_URL_S3, as for a local
// S3-compatible server, path-style addressing is used.
func NewS3Client(ctx context.Context, region string) (*s3.Client, error) {
	var opts []func(*config.LoadOptions) error
	if region != "" {
		opts = append(opts, config.WithRegion(region))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	return s3.NewFromConfig(cfg, func(o *s3.Options) {
		if o.BaseEndpoint != nil {
			o.UsePathStyle = true
		}
	}), nil
}

// S3 is a Store on one bucket.
type S3 struct {
	client *s3.Client
	bucket string
}

// NewS3 returns a Store on bucket.
func NewS3(client *s3.Client, bucket string) *S3 { return &S3{client: client, bucket: bucket} }

func (s *S3) URL(key string) string { return "s3://" + s.bucket + "/" + key }

// List lists the keys directly under dir/, as `aws s3 sync s3://bucket/dir`
// followed by a glob of the folder would see them. A missing prefix gives no
// names and no error, as S3 has no folders.
func (s *S3) List(ctx context.Context, dir string) ([]string, error) {
	prefix := strings.Trim(dir, "/")
	if prefix != "" {
		prefix += "/"
	}
	var names []string
	p := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket:    aws.String(s.bucket),
		Prefix:    aws.String(prefix),
		Delimiter: aws.String("/"),
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", s.URL(prefix), err)
		}
		for _, o := range page.Contents {
			if name := strings.TrimPrefix(aws.ToString(o.Key), prefix); name != "" {
				names = append(names, name)
			}
		}
	}
	return names, nil
}

func (s *S3) Fetch(ctx context.Context, key, dst string) error {
	if err := s.fetch(ctx, key, dst); err != nil {
		return fmt.Errorf("get %s: %w", s.URL(key), err)
	}
	return nil
}

func (s *S3) fetch(ctx context.Context, key, dst string) error {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		return err
	}
	defer out.Body.Close()
	return writeFrom(dst, out.Body)
}

func (s *S3) PutFile(ctx context.Context, key, src string) error {
	f, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("put %s: %w", s.URL(key), err)
	}
	defer f.Close()
	return s.put(ctx, key, f)
}

func (s *S3) PutBytes(ctx context.Context, key string, data []byte) error {
	return s.put(ctx, key, bytes.NewReader(data))
}

// put uploads body to key. body is seekable so the SDK can size it and
// rewind it for retries.
func (s *S3) put(ctx context.Context, key string, body io.ReadSeeker) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(key),
		Body:        body,
		ContentType: aws.String(contentType(key)),
	})
	if err != nil {
		return fmt.Errorf("put %s: %w", s.URL(key), err)
	}
	return nil
}

func contentType(key string) string {
	switch strings.ToLower(path.Ext(key)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".json":
		return "application/json"
	case ".csv":
		return "text/csv"
	}
	return "application/octet-stream"
}
