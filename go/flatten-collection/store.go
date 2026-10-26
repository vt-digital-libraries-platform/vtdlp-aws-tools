package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Store is where the backup lives. Every path is slash-separated and
// relative to the backup root; "" is the root itself.
type Store interface {
	// ReadDir lists the immediate children of dir.
	ReadDir(dir string) ([]Entry, error)
	// IsDir reports whether dir exists and is a directory.
	IsDir(dir string) (bool, error)
	// Exists reports whether a file or directory exists at p.
	Exists(p string) (bool, error)
	// Move moves the file at from to to, creating to's parents as needed.
	// It must not overwrite an existing file where the backend allows
	// checking that atomically.
	Move(from, to string) error
	// RemoveDir removes dir, failing if it is not empty.
	RemoveDir(dir string) error
	// ReadFile returns p's contents, or an error wrapping fs.ErrNotExist.
	ReadFile(p string) ([]byte, error)
	WriteFile(p string, data []byte) error
	Remove(p string) error
}

type Entry struct {
	Name    string
	Dir     bool
	Regular bool // a regular file (not a directory, symlink, etc.)
}

// localStore is a backup in a directory on the local filesystem.
type localStore struct {
	root string
}

func (s localStore) abs(p string) string {
	return filepath.Join(s.root, filepath.FromSlash(p))
}

func (s localStore) ReadDir(dir string) ([]Entry, error) {
	des, err := os.ReadDir(s.abs(dir))
	if err != nil {
		return nil, err
	}
	out := make([]Entry, len(des))
	for i, d := range des {
		out[i] = Entry{Name: d.Name(), Dir: d.IsDir(), Regular: d.Type().IsRegular()}
	}
	return out, nil
}

func (s localStore) IsDir(dir string) (bool, error) {
	fi, err := os.Stat(s.abs(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return fi.IsDir(), nil
}

func (s localStore) Exists(p string) (bool, error) {
	_, err := os.Lstat(s.abs(p))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (s localStore) Move(from, to string) error {
	dst := s.abs(to)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.Rename(s.abs(from), dst)
}

func (s localStore) RemoveDir(dir string) error { return os.Remove(s.abs(dir)) }

func (s localStore) ReadFile(p string) ([]byte, error) { return os.ReadFile(s.abs(p)) }

func (s localStore) WriteFile(p string, data []byte) error {
	return os.WriteFile(s.abs(p), data, 0o644)
}

func (s localStore) Remove(p string) error { return os.Remove(s.abs(p)) }
