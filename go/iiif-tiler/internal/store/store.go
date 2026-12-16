// Package store is where the job reads its sources and writes its output: a
// local folder standing in for a bucket root (local mode, D3) or an S3
// bucket. Keys are slash-separated paths relative to the root, with no
// leading slash.
package store

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Store is one bucket, or one local folder standing in for a bucket root.
type Store interface {
	// List returns the names of the files directly in folder dir, in no
	// particular order. Subfolders are left out.
	List(ctx context.Context, dir string) ([]string, error)
	// Fetch copies the file at key to the local file path, creating its
	// folder.
	Fetch(ctx context.Context, key, path string) error
	// PutFile writes the local file at path to key, overwriting (D19).
	PutFile(ctx context.Context, key, path string) error
	// PutBytes writes data to key, overwriting (D19).
	PutBytes(ctx context.Context, key string, data []byte) error
	// URL names key for errors and logs.
	URL(key string) string
}

// Local is a Store on the local folder it names.
type Local string

func (l Local) path(key string) string { return filepath.Join(string(l), filepath.FromSlash(key)) }

func (l Local) URL(key string) string { return l.path(key) }

func (l Local) List(_ context.Context, dir string) ([]string, error) {
	entries, err := os.ReadDir(l.path(dir))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

func (l Local) Fetch(_ context.Context, key, path string) error {
	return copyFile(l.path(key), path)
}

func (l Local) PutFile(_ context.Context, key, path string) error {
	return copyFile(path, l.path(key))
}

func (l Local) PutBytes(_ context.Context, key string, data []byte) error {
	dst := l.path(key)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeFrom(dst, in)
}

// writeFrom writes r to the file dst, creating its folder and overwriting
// any existing file. dst is removed if the copy fails.
func writeFrom(dst string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, r)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
		return fmt.Errorf("write %s: %w", dst, err)
	}
	return nil
}
