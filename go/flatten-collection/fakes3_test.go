package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"regexp"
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
	data         []byte
	storageClass types.StorageClass
}

type fakeUpload struct {
	key          string
	storageClass types.StorageClass
	parts        map[int32][]byte
}

// fakeS3 is an in-memory, single-bucket s3API. It ignores Bucket, and
// returns no continuation tokens, so every listing fits in one page.
type fakeS3 struct {
	mu         sync.Mutex
	objects    map[string]fakeObject
	uploads    map[string]*fakeUpload
	nextID     int
	copies     int // CopyObject calls
	partCopies int // UploadPartCopy calls
}

func newFakeS3() *fakeS3 {
	return &fakeS3{objects: map[string]fakeObject{}, uploads: map[string]*fakeUpload{}}
}

func apiErr(code string) error { return &smithy.GenericAPIError{Code: code, Message: code} }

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

// sourceKey decodes a "bucket/key" CopySource into the key.
func sourceKey(src *string) string {
	s, _ := url.PathUnescape(aws.ToString(src))
	_, k, _ := strings.Cut(s, "/")
	return k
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
		if in.MaxKeys != nil && len(out.Contents) >= int(*in.MaxKeys) {
			break
		}
		out.Contents = append(out.Contents, types.Object{Key: aws.String(k)})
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
	return &s3.HeadObjectOutput{ContentLength: aws.Int64(int64(len(o.data))), StorageClass: o.storageClass}, nil
}

func (f *fakeS3) GetObject(_ context.Context, in *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objects[aws.ToString(in.Key)]
	if !ok {
		return nil, apiErr("NoSuchKey")
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(o.data))}, nil
}

func (f *fakeS3) PutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	data, err := io.ReadAll(in.Body)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[aws.ToString(in.Key)] = fakeObject{data: data}
	return &s3.PutObjectOutput{}, nil
}

func (f *fakeS3) CopyObject(_ context.Context, in *s3.CopyObjectInput, _ ...func(*s3.Options)) (*s3.CopyObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.copies++
	src, ok := f.objects[sourceKey(in.CopySource)]
	if !ok {
		return nil, apiErr("NoSuchKey")
	}
	dst := aws.ToString(in.Key)
	if _, exists := f.objects[dst]; exists && aws.ToString(in.IfNoneMatch) == "*" {
		return nil, apiErr("PreconditionFailed")
	}
	f.objects[dst] = fakeObject{data: src.data, storageClass: in.StorageClass}
	return &s3.CopyObjectOutput{}, nil
}

func (f *fakeS3) DeleteObject(_ context.Context, in *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.objects, aws.ToString(in.Key))
	return &s3.DeleteObjectOutput{}, nil
}

func (f *fakeS3) CreateMultipartUpload(_ context.Context, in *s3.CreateMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := strconv.Itoa(f.nextID)
	f.uploads[id] = &fakeUpload{key: aws.ToString(in.Key), storageClass: in.StorageClass, parts: map[int32][]byte{}}
	return &s3.CreateMultipartUploadOutput{UploadId: aws.String(id)}, nil
}

var rangeRE = regexp.MustCompile(`^bytes=(\d+)-(\d+)$`)

func (f *fakeS3) UploadPartCopy(_ context.Context, in *s3.UploadPartCopyInput, _ ...func(*s3.Options)) (*s3.UploadPartCopyOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.partCopies++
	up, ok := f.uploads[aws.ToString(in.UploadId)]
	if !ok {
		return nil, apiErr("NoSuchUpload")
	}
	src, ok := f.objects[sourceKey(in.CopySource)]
	if !ok {
		return nil, apiErr("NoSuchKey")
	}
	m := rangeRE.FindStringSubmatch(aws.ToString(in.CopySourceRange))
	if m == nil {
		return nil, apiErr("InvalidArgument")
	}
	start, _ := strconv.Atoi(m[1])
	end, _ := strconv.Atoi(m[2])
	n := aws.ToInt32(in.PartNumber)
	up.parts[n] = src.data[start : end+1]
	return &s3.UploadPartCopyOutput{CopyPartResult: &types.CopyPartResult{ETag: aws.String(fmt.Sprint(n))}}, nil
}

func (f *fakeS3) CompleteMultipartUpload(_ context.Context, in *s3.CompleteMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := aws.ToString(in.UploadId)
	up, ok := f.uploads[id]
	if !ok {
		return nil, apiErr("NoSuchUpload")
	}
	if _, exists := f.objects[up.key]; exists && aws.ToString(in.IfNoneMatch) == "*" {
		return nil, apiErr("PreconditionFailed")
	}
	var data []byte
	for _, p := range in.MultipartUpload.Parts {
		data = append(data, up.parts[aws.ToInt32(p.PartNumber)]...)
	}
	f.objects[up.key] = fakeObject{data: data, storageClass: up.storageClass}
	delete(f.uploads, id)
	return &s3.CompleteMultipartUploadOutput{}, nil
}

func (f *fakeS3) AbortMultipartUpload(_ context.Context, in *s3.AbortMultipartUploadInput, _ ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.uploads, aws.ToString(in.UploadId))
	return &s3.AbortMultipartUploadOutput{}, nil
}
