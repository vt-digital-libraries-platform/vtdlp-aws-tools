package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// s3API is the subset of *s3.Client that techmeta uses.
type s3API interface {
	HeadObject(context.Context, *s3.HeadObjectInput, ...func(*s3.Options)) (*s3.HeadObjectOutput, error)
	GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error)
}

// openS3Client builds an S3 client from the default AWS configuration
// (environment, profile, instance or Lambda role). region overrides the
// configured region when non-empty.
func openS3Client(ctx context.Context, region string) (s3API, error) {
	var opts []func(*awsconfig.LoadOptions) error
	if region != "" {
		opts = append(opts, awsconfig.WithRegion(region))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, err
	}
	return s3.NewFromConfig(cfg), nil
}

func isS3URI(s string) bool { return strings.HasPrefix(s, "s3://") }

// parseS3URI splits s3://bucket/key. The key must name an object.
func parseS3URI(s string) (bucket, key string, err error) {
	bucket, key, _ = strings.Cut(strings.TrimPrefix(s, "s3://"), "/")
	if bucket == "" || key == "" || strings.HasSuffix(key, "/") {
		return "", "", fmt.Errorf("%s: not an s3://bucket/key object URI", s)
	}
	return bucket, key, nil
}

// s3BlockSize is the unit of ranged reads and of the block cache. The
// metadata of both glink layouts fits in a handful of blocks.
const s3BlockSize = 64 << 10

// s3Source is an S3 object. Its HEAD supplies the size, ETag,
// last-modified time and CRC64NVME; ReadAt fetches only the blocks the
// parser touches. Every GET carries If-Match with the HEAD's ETag, so a
// file replaced mid-run fails instead of mixing two versions.
type s3Source struct {
	client       s3API
	bucket, key  string
	size         int64
	etag         string // as S3 returns it, quoted
	crc64nvme    string // base64, "" when S3 has none
	lastModified time.Time
	*blockReader
}

// openS3 HEADs the object (with checksum mode, for CRC64NVME). HEAD and
// each ranged GET hold one of slots while in flight.
func openS3(ctx context.Context, client s3API, uri string, slots chan struct{}) (*s3Source, error) {
	bucket, key, err := parseS3URI(uri)
	if err != nil {
		return nil, err
	}
	var head *s3.HeadObjectOutput
	err = withSlot(ctx, slots, func() error {
		head, err = client.HeadObject(ctx, &s3.HeadObjectInput{
			Bucket:       aws.String(bucket),
			Key:          aws.String(key),
			ChecksumMode: types.ChecksumModeEnabled,
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("head: %w", err)
	}
	if head.ContentLength == nil {
		return nil, errors.New("head: no Content-Length")
	}
	s := &s3Source{
		client:       client,
		bucket:       bucket,
		key:          key,
		size:         aws.ToInt64(head.ContentLength),
		etag:         aws.ToString(head.ETag),
		crc64nvme:    aws.ToString(head.ChecksumCRC64NVME),
		lastModified: aws.ToTime(head.LastModified),
	}
	s.blockReader = newBlockReader(s.size, s3BlockSize, func(start, end int64) ([]byte, error) {
		var b []byte
		err := withSlot(ctx, slots, func() error {
			body, err := s.get(ctx, fmt.Sprintf("bytes=%d-%d", start, end-1))
			if err != nil {
				return err
			}
			defer body.Close()
			b, err = io.ReadAll(body)
			return err
		})
		if err == nil && int64(len(b)) != end-start {
			err = fmt.Errorf("range %d-%d: got %d bytes", start, end-1, len(b))
		}
		return b, err
	})
	return s, nil
}

// get GETs the object: the byte range rng ("bytes=a-b"), or all of it
// when rng is "".
func (s *s3Source) get(ctx context.Context, rng string) (io.ReadCloser, error) {
	in := &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(s.key)}
	if s.etag != "" {
		in.IfMatch = aws.String(s.etag)
	}
	if rng != "" {
		in.Range = aws.String(rng)
	}
	out, err := s.client.GetObject(ctx, in)
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (s *s3Source) Size() int64  { return s.size }
func (s *s3Source) Close() error { return nil }
func (s *s3Source) uri() string  { return "s3://" + s.bucket + "/" + s.key }

// stream is a single whole-object GET. It is throttled by the hashing
// limit (the caller's), not the S3 request limit, since it lasts as long
// as the hash does.
func (s *s3Source) stream(ctx context.Context) (io.ReadCloser, error) { return s.get(ctx, "") }

// etagMD5 returns the object's MD5 when its ETag is one. A single-part
// upload's ETag is the MD5 of the object; a multipart upload's ETag ends
// in "-N" (N parts) and is not. An ETag that is not 32 hex digits is not
// trusted either.
func etagMD5(etag string) (string, bool) {
	e := strings.Trim(etag, `"`)
	if strings.Contains(e, "-") || len(e) != 32 {
		return "", false
	}
	if _, err := hex.DecodeString(e); err != nil {
		return "", false
	}
	return strings.ToLower(e), true
}

// blockReader is an io.ReaderAt over a remote object that fetches whole
// blocks, coalescing adjacent missing blocks into one fetch, and caches
// them. fetch(start, end) returns bytes [start, end).
type blockReader struct {
	size, block int64
	fetch       func(start, end int64) ([]byte, error)
	mu          sync.Mutex
	blocks      map[int64][]byte
}

func newBlockReader(size, block int64, fetch func(start, end int64) ([]byte, error)) *blockReader {
	return &blockReader{size: size, block: block, fetch: fetch, blocks: map[int64][]byte{}}
}

func (r *blockReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= r.size {
		return 0, io.EOF
	}
	end := min(off+int64(len(p)), r.size)
	first, last := off/r.block, (end-1)/r.block

	r.mu.Lock()
	defer r.mu.Unlock()
	for b := first; b <= last; {
		if r.cached(b) {
			b++
			continue
		}
		run := b
		for run+1 <= last && !r.cached(run+1) {
			run++
		}
		start, stop := b*r.block, min((run+1)*r.block, r.size)
		data, err := r.fetch(start, stop)
		if err != nil {
			return 0, err
		}
		for i := b; i <= run; i++ {
			lo := (i - b) * r.block
			r.blocks[i] = data[lo:min(lo+r.block, int64(len(data)))]
		}
		b = run + 1
	}

	n := 0
	for b := first; b <= last; b++ {
		blk := r.blocks[b]
		lo := max(off-b*r.block, 0)
		hi := min(end-b*r.block, int64(len(blk)))
		n += copy(p[n:], blk[lo:hi])
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (r *blockReader) cached(b int64) bool {
	_, ok := r.blocks[b]
	return ok
}

// withSlot runs fn while holding one of slots.
func withSlot(ctx context.Context, slots chan struct{}, fn func() error) error {
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-slots }()
	return fn()
}
