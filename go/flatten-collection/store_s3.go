package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

const (
	// maxCopyObjectSize is the largest object CopyObject accepts; bigger
	// objects are copied in parts.
	maxCopyObjectSize = 5 << 30
	copyPartSize      = 512 << 20
)

// s3API is the subset of *s3.Client that s3Store uses.
type s3API interface {
	s3.ListObjectsV2APIClient
	HeadObject(context.Context, *s3.HeadObjectInput, ...func(*s3.Options)) (*s3.HeadObjectOutput, error)
	GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	CopyObject(context.Context, *s3.CopyObjectInput, ...func(*s3.Options)) (*s3.CopyObjectOutput, error)
	DeleteObject(context.Context, *s3.DeleteObjectInput, ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
	CreateMultipartUpload(context.Context, *s3.CreateMultipartUploadInput, ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error)
	UploadPartCopy(context.Context, *s3.UploadPartCopyInput, ...func(*s3.Options)) (*s3.UploadPartCopyOutput, error)
	CompleteMultipartUpload(context.Context, *s3.CompleteMultipartUploadInput, ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error)
	AbortMultipartUpload(context.Context, *s3.AbortMultipartUploadInput, ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error)
}

// s3Store is a backup under a prefix of an S3 bucket. S3 has no
// directories: a "directory" is a key prefix ending in "/", which exists as
// long as some object has it. A zero-byte object whose key is the prefix
// itself (a "folder" made in the S3 console) is treated as the directory,
// not as a file in it.
type s3Store struct {
	ctx    context.Context
	client s3API
	bucket string
	prefix string // key prefix of the root, without a trailing "/"

	// maxCopy and partSize are maxCopyObjectSize and copyPartSize, and
	// are fields only so tests can shrink them.
	maxCopy  int64
	partSize int64
}

func isS3URL(s string) bool { return strings.HasPrefix(s, "s3://") }

// parseS3URL splits s3://bucket/prefix into its bucket and prefix.
func parseS3URL(s string) (bucket, prefix string, err error) {
	rest := strings.TrimPrefix(s, "s3://")
	bucket, prefix, _ = strings.Cut(rest, "/")
	if bucket == "" {
		return "", "", fmt.Errorf("%s: no bucket", s)
	}
	return bucket, strings.Trim(prefix, "/"), nil
}

func openS3Store(ctx context.Context, region, root string) (*s3Store, error) {
	bucket, prefix, err := parseS3URL(root)
	if err != nil {
		return nil, err
	}
	var opts []func(*awsconfig.LoadOptions) error
	if region != "" {
		opts = append(opts, awsconfig.WithRegion(region))
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, err
	}
	return newS3Store(ctx, s3.NewFromConfig(awsCfg), bucket, prefix), nil
}

func newS3Store(ctx context.Context, client s3API, bucket, prefix string) *s3Store {
	return &s3Store{
		ctx:      ctx,
		client:   client,
		bucket:   bucket,
		prefix:   prefix,
		maxCopy:  maxCopyObjectSize,
		partSize: copyPartSize,
	}
}

func (s *s3Store) key(p string) string { return path.Join(s.prefix, p) }

// dirPrefix is the key prefix of the objects inside dir.
func (s *s3Store) dirPrefix(dir string) string {
	if k := s.key(dir); k != "" {
		return k + "/"
	}
	return ""
}

// copySource is the URL-encoded "bucket/key" that CopyObject expects.
func (s *s3Store) copySource(key string) string {
	parts := strings.Split(s.bucket+"/"+key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// isNotFound reports whether err is S3's answer for a missing object.
func isNotFound(err error) bool {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		switch ae.ErrorCode() {
		case "NotFound", "NoSuchKey":
			return true
		}
	}
	return false
}

func isPreconditionFailed(err error) bool {
	var ae smithy.APIError
	return errors.As(err, &ae) && ae.ErrorCode() == "PreconditionFailed"
}

func (s *s3Store) ReadDir(dir string) ([]Entry, error) {
	pfx := s.dirPrefix(dir)
	var out []Entry
	p := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket:    aws.String(s.bucket),
		Prefix:    aws.String(pfx),
		Delimiter: aws.String("/"),
	})
	for p.HasMorePages() {
		page, err := p.NextPage(s.ctx)
		if err != nil {
			return nil, err
		}
		for _, cp := range page.CommonPrefixes {
			name := strings.TrimSuffix(strings.TrimPrefix(aws.ToString(cp.Prefix), pfx), "/")
			out = append(out, Entry{Name: name, Dir: true})
		}
		for _, obj := range page.Contents {
			if name := strings.TrimPrefix(aws.ToString(obj.Key), pfx); name != "" {
				out = append(out, Entry{Name: name, Regular: true})
			}
		}
	}
	return out, nil
}

func (s *s3Store) IsDir(dir string) (bool, error) {
	out, err := s.client.ListObjectsV2(s.ctx, &s3.ListObjectsV2Input{
		Bucket:  aws.String(s.bucket),
		Prefix:  aws.String(s.dirPrefix(dir)),
		MaxKeys: aws.Int32(1),
	})
	if err != nil {
		return false, err
	}
	return len(out.Contents) > 0, nil
}

func (s *s3Store) Exists(p string) (bool, error) {
	_, err := s.client.HeadObject(s.ctx, &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(s.key(p)),
	})
	if isNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// Move copies from to to (refusing to overwrite an existing object), then
// deletes from. The copy keeps from's metadata and storage class.
func (s *s3Store) Move(from, to string) error {
	src, dst := s.key(from), s.key(to)
	head, err := s.client.HeadObject(s.ctx, &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(src),
	})
	if err != nil {
		return err
	}
	if aws.ToInt64(head.ContentLength) > s.maxCopy {
		err = s.copyParts(src, dst, head)
	} else {
		_, err = s.client.CopyObject(s.ctx, &s3.CopyObjectInput{
			Bucket:       aws.String(s.bucket),
			Key:          aws.String(dst),
			CopySource:   aws.String(s.copySource(src)),
			StorageClass: head.StorageClass,
			IfNoneMatch:  aws.String("*"),
		})
	}
	if isPreconditionFailed(err) {
		return fmt.Errorf("destination %s already exists", to)
	}
	if err != nil {
		return fmt.Errorf("copy to %s: %w", to, err)
	}
	_, err = s.client.DeleteObject(s.ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(src),
	})
	return err
}

// copyParts copies an object too large for CopyObject with a multipart
// upload. Unlike CopyObject, it does not carry over the object's tags.
func (s *s3Store) copyParts(src, dst string, head *s3.HeadObjectOutput) error {
	up, err := s.client.CreateMultipartUpload(s.ctx, &s3.CreateMultipartUploadInput{
		Bucket:             aws.String(s.bucket),
		Key:                aws.String(dst),
		ContentType:        head.ContentType,
		ContentEncoding:    head.ContentEncoding,
		ContentDisposition: head.ContentDisposition,
		ContentLanguage:    head.ContentLanguage,
		CacheControl:       head.CacheControl,
		Metadata:           head.Metadata,
		StorageClass:       head.StorageClass,
	})
	if err != nil {
		return err
	}
	abort := func(err error) error {
		s.client.AbortMultipartUpload(s.ctx, &s3.AbortMultipartUploadInput{
			Bucket:   aws.String(s.bucket),
			Key:      aws.String(dst),
			UploadId: up.UploadId,
		})
		return err
	}

	size := aws.ToInt64(head.ContentLength)
	var parts []types.CompletedPart
	for n, off := int32(1), int64(0); off < size; n, off = n+1, off+s.partSize {
		end := min(off+s.partSize, size) - 1
		out, err := s.client.UploadPartCopy(s.ctx, &s3.UploadPartCopyInput{
			Bucket:          aws.String(s.bucket),
			Key:             aws.String(dst),
			UploadId:        up.UploadId,
			PartNumber:      aws.Int32(n),
			CopySource:      aws.String(s.copySource(src)),
			CopySourceRange: aws.String(fmt.Sprintf("bytes=%d-%d", off, end)),
		})
		if err != nil {
			return abort(err)
		}
		parts = append(parts, types.CompletedPart{ETag: out.CopyPartResult.ETag, PartNumber: aws.Int32(n)})
	}

	_, err = s.client.CompleteMultipartUpload(s.ctx, &s3.CompleteMultipartUploadInput{
		Bucket:          aws.String(s.bucket),
		Key:             aws.String(dst),
		UploadId:        up.UploadId,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
		IfNoneMatch:     aws.String("*"),
	})
	if err != nil {
		return abort(err)
	}
	return nil
}

// RemoveDir fails if any object other than dir's own folder marker is left
// under dir, and otherwise deletes that marker if there is one. Once its
// last object is gone, the directory no longer exists in S3.
func (s *s3Store) RemoveDir(dir string) error {
	pfx := s.dirPrefix(dir)
	out, err := s.client.ListObjectsV2(s.ctx, &s3.ListObjectsV2Input{
		Bucket:  aws.String(s.bucket),
		Prefix:  aws.String(pfx),
		MaxKeys: aws.Int32(2),
	})
	if err != nil {
		return err
	}
	marker := false
	for _, obj := range out.Contents {
		if aws.ToString(obj.Key) != pfx {
			return fmt.Errorf("%s: directory not empty", dir)
		}
		marker = true
	}
	if !marker {
		return nil
	}
	_, err = s.client.DeleteObject(s.ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(pfx),
	})
	return err
}

func (s *s3Store) ReadFile(p string) ([]byte, error) {
	out, err := s.client.GetObject(s.ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(s.key(p)),
	})
	if isNotFound(err) {
		return nil, fmt.Errorf("s3://%s/%s: %w", s.bucket, s.key(p), fs.ErrNotExist)
	}
	if err != nil {
		return nil, err
	}
	defer out.Body.Close()
	return io.ReadAll(out.Body)
}

func (s *s3Store) WriteFile(p string, data []byte) error {
	_, err := s.client.PutObject(s.ctx, &s3.PutObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(s.key(p)),
		Body:   bytes.NewReader(data),
	})
	return err
}

// Remove deletes p. S3 does not report deleting a missing key as an error.
func (s *s3Store) Remove(p string) error {
	_, err := s.client.DeleteObject(s.ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(s.key(p)),
	})
	return err
}
