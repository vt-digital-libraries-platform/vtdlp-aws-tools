//go:build vips

package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vtdlp-aws-tools/iiif-tiler/internal/store"
)

// recordingStore wraps a Store and calls onFetch before each fetch and
// onPut before each upload.
type recordingStore struct {
	store.Store
	onFetch, onPut func(key string)
}

func (r recordingStore) Fetch(ctx context.Context, key, path string) error {
	if r.onFetch != nil {
		r.onFetch(key)
	}
	return r.Store.Fetch(ctx, key, path)
}

func (r recordingStore) PutFile(ctx context.Context, key, path string) error {
	if r.onPut != nil {
		r.onPut(key)
	}
	return r.Store.PutFile(ctx, key, path)
}

// TestTempHoldsOneImageAtATime runs three images with one worker and checks
// the temp folder: empty when each image starts, and only one image's files
// in it while that image uploads (D23).
func TestTempHoldsOneImageAtATime(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"p1.png", "p2.png", "p3.png"} {
		writePNG(t, f.source(name), 1100, 700)
	}
	tmp := t.TempDir()
	filesIn := func() []string {
		var files []string
		filepath.WalkDir(tmp, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				rel, _ := filepath.Rel(tmp, p)
				files = append(files, filepath.ToSlash(rel))
			}
			return err
		})
		return files
	}

	var (
		mu       sync.Mutex
		starts   int
		pageDirs = map[string]bool{}
		maxFiles int
	)
	src := recordingStore{Store: store.Local(f.srcDir), onFetch: func(key string) {
		if !strings.HasSuffix(key, ".png") {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		starts++
		if files := filesIn(); len(files) > 0 {
			t.Errorf("image %s starts with files left in temp: %v", key, files)
		}
	}}
	dst := recordingStore{Store: store.Local(f.outDir), onPut: func(string) {
		mu.Lock()
		defer mu.Unlock()
		files := filesIn()
		maxFiles = max(maxFiles, len(files))
		dirs := map[string]bool{}
		for _, file := range files {
			dir, _, _ := strings.Cut(file, "/")
			dirs[dir] = true
			pageDirs[dir] = true
		}
		if len(dirs) != 1 {
			t.Errorf("uploading with %d image folders in temp: %v", len(dirs), dirs)
		}
		for _, file := range files {
			if strings.Contains(file, "/source/") {
				t.Errorf("source image still in temp while uploading: %s", file)
			}
		}
	}}

	cfg, err := LoadConfig([]string{"--src-dir", f.srcDir, "--out-dir", f.outDir, "--workers", "1"},
		envFrom(defaultEnv), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	j := job{cfg: cfg, src: src, dst: dst, tmp: tmp, log: slog.New(slog.DiscardHandler)}
	if err := processItem(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if starts != 3 || len(pageDirs) != 3 {
		t.Errorf("saw %d image starts and %d image folders, want 3 and 3", starts, len(pageDirs))
	}
	if files := filesIn(); len(files) > 0 {
		t.Errorf("files left in temp after the job: %v", files)
	}
	// One 1100×700 image: 4 derivatives, 6+2+1+1 tiles, info.json.
	if maxFiles > 15 {
		t.Errorf("up to %d files in temp at once, want one image's 15 at most", maxFiles)
	}
}

func envFrom(env []string) func(string) string {
	return func(k string) string {
		for _, kv := range env {
			if name, v, ok := strings.Cut(kv, "="); ok && name == k {
				return v
			}
		}
		return ""
	}
}
