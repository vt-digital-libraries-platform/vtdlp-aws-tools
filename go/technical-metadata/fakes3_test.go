package main

import (
	"context"
	"io"
	"os"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

type fakeObject struct {
	data         io.ReaderAt
	size         int64
	etag         string // quoted, as S3 returns it
	crc64nvme    string
	lastModified time.Time
}

// fakeS3 is an in-memory s3API keyed by "bucket/key". Object bodies are
// io.ReaderAts (the LFS fixtures on disk), so nothing is held in memory.
// It counts every request and the bytes it serves.
type fakeS3 struct {
	mu          sync.Mutex
	objects     map[string]fakeObject
	heads       int
	rangedGets  int
	fullGets    int
	bytesServed int64
}

func newFakeS3() *fakeS3 { return &fakeS3{objects: map[string]fakeObject{}} }

func apiErr(code string) error { return &smithy.GenericAPIError{Code: code, Message: code} }

// putFile serves the local file path as s3://bucket/key with the given
// ETag (unquoted) and CRC64NVME.
func (f *fakeS3) putFile(t *testing.T, bucket, key, path, etag, crc string) {
	t.Helper()
	fh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fh.Close() })
	fi, err := fh.Stat()
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[bucket+"/"+key] = fakeObject{
		data: fh, size: fi.Size(), etag: `"` + etag + `"`, crc64nvme: crc,
		lastModified: time.Date(2025, 11, 20, 15, 4, 5, 0, time.UTC),
	}
}

func (f *fakeS3) get(bucket, key *string) (fakeObject, bool) {
	o, ok := f.objects[aws.ToString(bucket)+"/"+aws.ToString(key)]
	return o, ok
}

func (f *fakeS3) HeadObject(_ context.Context, in *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heads++
	o, ok := f.get(in.Bucket, in.Key)
	if !ok {
		return nil, apiErr("NotFound")
	}
	out := &s3.HeadObjectOutput{
		ContentLength: aws.Int64(o.size),
		ETag:          aws.String(o.etag),
		LastModified:  aws.Time(o.lastModified),
	}
	if in.ChecksumMode == types.ChecksumModeEnabled && o.crc64nvme != "" {
		out.ChecksumCRC64NVME = aws.String(o.crc64nvme)
	}
	return out, nil
}

var rangeRE = regexp.MustCompile(`^bytes=(\d+)-(\d+)$`)

func (f *fakeS3) GetObject(_ context.Context, in *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.get(in.Bucket, in.Key)
	if !ok {
		return nil, apiErr("NoSuchKey")
	}
	if m := aws.ToString(in.IfMatch); m != "" && m != o.etag {
		return nil, apiErr("PreconditionFailed")
	}
	start, end := int64(0), o.size-1
	if r := aws.ToString(in.Range); r != "" {
		m := rangeRE.FindStringSubmatch(r)
		if m == nil {
			return nil, apiErr("InvalidRange")
		}
		start, _ = strconv.ParseInt(m[1], 10, 64)
		end, _ = strconv.ParseInt(m[2], 10, 64)
		if start >= o.size {
			return nil, apiErr("InvalidRange")
		}
		end = min(end, o.size-1)
		f.rangedGets++
	} else {
		f.fullGets++
	}
	n := end - start + 1
	f.bytesServed += n
	return &s3.GetObjectOutput{
		Body:          io.NopCloser(io.NewSectionReader(o.data, start, n)),
		ContentLength: aws.Int64(n),
		ETag:          aws.String(o.etag),
	}, nil
}

func (f *fakeS3) stats() (heads, ranged, full int, served int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.heads, f.rangedGets, f.fullGets, f.bytesServed
}
