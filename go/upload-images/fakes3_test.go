package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

type fakeObject struct {
	data        []byte
	etag        string
	contentType string
}

type fakeUpload struct {
	key         string
	contentType string
	parts       map[int32][]byte
}

// fakeS3 is an in-memory, single-bucket s3API. It ignores Bucket, and
// returns no continuation tokens, so every listing fits in one page.
// ETags are the MD5 of the bytes, or S3's "<md5 of part md5s>-<n>" for
// multipart uploads.
type fakeS3 struct {
	mu      sync.Mutex
	objects map[string]fakeObject
	uploads map[string]*fakeUpload
	nextID  int
	// failPut makes PutObject and CompleteMultipartUpload fail for these keys.
	failPut map[string]bool
	// copyThenFail makes CopyObject to these keys write the copy, then
	// return an error, as when the response is lost.
	copyThenFail map[string]bool
	// failCopy makes CopyObject to these keys fail without writing.
	failCopy map[string]bool
	// writes counts PutObject, CompleteMultipartUpload, CopyObject and
	// DeleteObject calls.
	writes int
	gets   int
}

func newFakeS3() *fakeS3 {
	return &fakeS3{objects: map[string]fakeObject{}, uploads: map[string]*fakeUpload{}, failPut: map[string]bool{}, copyThenFail: map[string]bool{}, failCopy: map[string]bool{}}
}

func apiErr(code string) error { return &smithy.GenericAPIError{Code: code, Message: code} }

func md5Hex(b []byte) string {
	s := md5.Sum(b)
	return hex.EncodeToString(s[:])
}

// put stores data at key with a single-part ETag.
func (f *fakeS3) put(key string, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = fakeObject{data: data, etag: md5Hex(data)}
}

func (f *fakeS3) get(key string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objects[key]
	return o.data, ok
}

func (f *fakeS3) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ks []string
	for k := range f.objects {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func (f *fakeS3) ListObjectsV2(_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	pfx, delim := aws.ToString(in.Prefix), aws.ToString(in.Delimiter)
	out := &s3.ListObjectsV2Output{}
	seen := map[string]bool{}
	for _, k := range f.keys() {
		if !strings.HasPrefix(k, pfx) {
			continue
		}
		if delim != "" {
			if i := strings.Index(k[len(pfx):], delim); i >= 0 {
				cp := k[:len(pfx)+i+len(delim)]
				if !seen[cp] {
					seen[cp] = true
					out.CommonPrefixes = append(out.CommonPrefixes, types.CommonPrefix{Prefix: aws.String(cp)})
				}
				continue
			}
		}
		f.mu.Lock()
		o := f.objects[k]
		f.mu.Unlock()
		out.Contents = append(out.Contents, types.Object{
			Key:  aws.String(k),
			Size: aws.Int64(int64(len(o.data))),
			ETag: aws.String(`"` + o.etag + `"`),
		})
	}
	return out, nil
}

func (f *fakeS3) HeadObject(_ context.Context, in *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objects[aws.ToString(in.Key)]
	if !ok {
		return nil, apiErr("NotFound")
	}
	return &s3.HeadObjectOutput{ContentLength: aws.Int64(int64(len(o.data))), ETag: aws.String(`"` + o.etag + `"`)}, nil
}

func (f *fakeS3) GetObject(_ context.Context, in *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets++
	o, ok := f.objects[aws.ToString(in.Key)]
	if !ok {
		return nil, apiErr("NoSuchKey")
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(o.data)), ContentLength: aws.Int64(int64(len(o.data)))}, nil
}

func (f *fakeS3) PutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	data, err := io.ReadAll(in.Body)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes++
	key := aws.ToString(in.Key)
	if f.failPut[key] {
		return nil, apiErr("InternalError")
	}
	if _, exists := f.objects[key]; exists && aws.ToString(in.IfNoneMatch) == "*" {
		return nil, apiErr("PreconditionFailed")
	}
	f.objects[key] = fakeObject{data: data, etag: md5Hex(data), contentType: aws.ToString(in.ContentType)}
	return &s3.PutObjectOutput{ETag: aws.String(`"` + md5Hex(data) + `"`)}, nil
}

// sourceKey decodes a "bucket/key" CopySource into the key.
func sourceKey(src *string) string {
	s, _ := url.PathUnescape(aws.ToString(src))
	_, k, _ := strings.Cut(s, "/")
	return k
}

func (f *fakeS3) CopyObject(_ context.Context, in *s3.CopyObjectInput, _ ...func(*s3.Options)) (*s3.CopyObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes++
	src, ok := f.objects[sourceKey(in.CopySource)]
	if !ok {
		return nil, apiErr("NoSuchKey")
	}
	dst := aws.ToString(in.Key)
	if f.failCopy[dst] {
		return nil, apiErr("InternalError")
	}
	if _, exists := f.objects[dst]; exists && aws.ToString(in.IfNoneMatch) == "*" {
		return nil, apiErr("PreconditionFailed")
	}
	// A single-part copy gets the MD5 ETag, whatever the source's was.
	f.objects[dst] = fakeObject{data: src.data, etag: md5Hex(src.data), contentType: src.contentType}
	if f.copyThenFail[dst] {
		return nil, apiErr("RequestTimeout")
	}
	return &s3.CopyObjectOutput{}, nil
}

func (f *fakeS3) DeleteObject(_ context.Context, in *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes++
	delete(f.objects, aws.ToString(in.Key))
	return &s3.DeleteObjectOutput{}, nil
}

func (f *fakeS3) CreateMultipartUpload(_ context.Context, in *s3.CreateMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := strconv.Itoa(f.nextID)
	f.uploads[id] = &fakeUpload{key: aws.ToString(in.Key), contentType: aws.ToString(in.ContentType), parts: map[int32][]byte{}}
	return &s3.CreateMultipartUploadOutput{UploadId: aws.String(id), Bucket: in.Bucket, Key: in.Key}, nil
}

func (f *fakeS3) UploadPart(_ context.Context, in *s3.UploadPartInput, _ ...func(*s3.Options)) (*s3.UploadPartOutput, error) {
	data, err := io.ReadAll(in.Body)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	up, ok := f.uploads[aws.ToString(in.UploadId)]
	if !ok {
		return nil, apiErr("NoSuchUpload")
	}
	up.parts[aws.ToInt32(in.PartNumber)] = data
	return &s3.UploadPartOutput{ETag: aws.String(`"` + md5Hex(data) + `"`)}, nil
}

func (f *fakeS3) CompleteMultipartUpload(_ context.Context, in *s3.CompleteMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes++
	id := aws.ToString(in.UploadId)
	up, ok := f.uploads[id]
	if !ok {
		return nil, apiErr("NoSuchUpload")
	}
	if f.failPut[up.key] {
		return nil, apiErr("InternalError")
	}
	var data, sums []byte
	for _, p := range in.MultipartUpload.Parts {
		part := up.parts[aws.ToInt32(p.PartNumber)]
		data = append(data, part...)
		s := md5.Sum(part)
		sums = append(sums, s[:]...)
	}
	etag := fmt.Sprintf("%s-%d", md5Hex(sums), len(in.MultipartUpload.Parts))
	f.objects[up.key] = fakeObject{data: data, etag: etag, contentType: up.contentType}
	delete(f.uploads, id)
	return &s3.CompleteMultipartUploadOutput{ETag: aws.String(`"` + etag + `"`)}, nil
}

func (f *fakeS3) AbortMultipartUpload(_ context.Context, in *s3.AbortMultipartUploadInput, _ ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.uploads, aws.ToString(in.UploadId))
	return &s3.AbortMultipartUploadOutput{}, nil
}
