package main

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"
)

// source is one original opened for reading. The parser reads it through
// ReadAt, touching only the bytes it needs; stream reads the whole file
// once, for checksums.
type source interface {
	io.ReaderAt
	Size() int64
	stream(ctx context.Context) (io.ReadCloser, error)
	Close() error
}

// localSource is a file on local disk.
type localSource struct {
	f    *os.File
	size int64
}

func openLocal(path string) (*localSource, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &localSource{f: f, size: fi.Size()}, nil
}

func (s *localSource) ReadAt(p []byte, off int64) (int, error) { return s.f.ReadAt(p, off) }
func (s *localSource) Size() int64                             { return s.size }
func (s *localSource) Close() error                            { return s.f.Close() }

func (s *localSource) stream(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(io.NewSectionReader(s.f, 0, s.size)), nil
}

// checksums are the digests computed by streaming a source.
type checksums struct {
	md5, sha1 string // hex; sha1 is "" unless asked for
}

// streamChecksums reads src end to end, in memory only (nothing touches
// disk, so it works within Lambda's small /tmp), and returns its MD5 and,
// if withSHA1, its SHA1. It holds a hashing slot for the whole read.
func streamChecksums(ctx context.Context, src source, withSHA1 bool, slots chan struct{}) (sums checksums, err error) {
	err = withSlot(ctx, slots, func() error {
		sums, err = hashStream(ctx, src, withSHA1)
		return err
	})
	return sums, err
}

func hashStream(ctx context.Context, src source, withSHA1 bool) (checksums, error) {
	body, err := src.stream(ctx)
	if err != nil {
		return checksums{}, err
	}
	defer body.Close()
	m := md5.New()
	hashers := []io.Writer{m}
	var s hash.Hash
	if withSHA1 {
		s = sha1.New()
		hashers = append(hashers, s)
	}
	n, err := io.Copy(io.MultiWriter(hashers...), body)
	if err != nil {
		return checksums{}, fmt.Errorf("checksum: %w", err)
	}
	if n != src.Size() {
		return checksums{}, fmt.Errorf("checksum: read %d bytes, want %d", n, src.Size())
	}
	sums := checksums{md5: hex.EncodeToString(m.Sum(nil))}
	if s != nil {
		sums.sha1 = hex.EncodeToString(s.Sum(nil))
	}
	return sums, nil
}
