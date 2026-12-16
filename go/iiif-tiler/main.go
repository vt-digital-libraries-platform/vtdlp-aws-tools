// Command iiif-tiler produces IIIF Image API 2 level0 tiles, size
// derivatives, info.json and a Presentation 2 manifest for one item's Access
// folder. It replaces the Ruby iiif_s3_docker job; see docs/README.md.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"vtdlp-aws-tools/iiif-tiler/internal/iiif"
	"vtdlp-aws-tools/iiif-tiler/internal/store"
	"vtdlp-aws-tools/iiif-tiler/internal/tiler"
)

var version = "dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	cfg, err := LoadConfig(args, os.Getenv, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if errors.Is(err, ErrVersion) {
		fmt.Println("iiif-tiler", version)
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "iiif-tiler:", err)
		return 2
	}
	log.Info("starting", "version", version,
		"collection_identifier", cfg.CollectionIdentifier, "access_dir", cfg.AccessDir,
		"src_bucket", cfg.SrcBucket, "dest_bucket", cfg.DestBucket, "region", cfg.Region,
		"dest_prefix", cfg.DestPrefix, "dest_url", cfg.DestURL,
		"csv_path", cfg.CSVPath, "csv_name", cfg.CSVName,
		"src_dir", cfg.SrcDir, "out_dir", cfg.OutDir, "workers", cfg.Workers)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runJob(ctx, cfg, log); err != nil {
		fmt.Fprintln(os.Stderr, "iiif-tiler:", err)
		return 1
	}
	return 0
}

// runJob sets up the stores and a temp working folder under TMPDIR, which is
// removed when the job ends, whether it succeeds or not.
func runJob(ctx context.Context, cfg Config, log *slog.Logger) error {
	var src, dst store.Store
	if cfg.LocalMode() {
		src, dst = store.Local(cfg.SrcDir), store.Local(cfg.OutDir)
	} else {
		client, err := store.NewS3Client(ctx, cfg.Region)
		if err != nil {
			return err
		}
		src, dst = store.NewS3(client, cfg.SrcBucket), store.NewS3(client, cfg.DestBucket)
	}
	tmp, err := os.MkdirTemp("", "iiif-tiler-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	tiler.Startup()
	defer tiler.Shutdown()
	return processItem(ctx, job{cfg: cfg, src: src, dst: dst, tmp: tmp, log: log})
}

// uploadsPerWorker bounds the concurrent uploads of one image's output.
const uploadsPerWorker = 8

// job is one item's run: where it reads and writes, and its temp folder.
type job struct {
	cfg      Config
	src, dst store.Store
	tmp      string
	log      *slog.Logger
}

// processItem tiles every image in the item's Access folder, then writes the
// manifest and its satellite JSON and copies the metadata CSV. The CSV is
// checked before any image is tiled, and nothing but tiles is written if any
// image fails (D5). Each image goes through its own temp folder, which is
// removed once its output is uploaded (D23).
func processItem(ctx context.Context, j job) error {
	cfg := j.cfg
	paths, err := iiif.DerivePaths(cfg.CollectionIdentifier, cfg.AccessDir, cfg.DestPrefix)
	if err != nil {
		return err
	}
	csvKey := key(cfg.CSVPath, cfg.CSVName)
	csvFile := filepath.Join(j.tmp, "metadata.csv")
	if err := j.src.Fetch(ctx, csvKey, csvFile); err != nil {
		return fmt.Errorf("read metadata CSV: %w", err)
	}
	csvData, err := os.ReadFile(csvFile)
	if err != nil {
		return fmt.Errorf("read metadata CSV: %w", err)
	}
	os.Remove(csvFile)
	md, err := iiif.ReadMetadata(bytes.NewReader(csvData), paths.ItemID)
	if err != nil {
		return fmt.Errorf("read metadata CSV %s: %w", j.src.URL(csvKey), err)
	}
	names, err := j.src.List(ctx, cfg.AccessDir)
	if err != nil {
		return fmt.Errorf("read source folder: %w", err)
	}
	images := imageNames(names)
	if len(images) == 0 {
		return fmt.Errorf("no images found in %s", j.src.URL(key(cfg.AccessDir)+"/"))
	}

	pages := make([]iiif.Page, len(images))
	err = parallel(ctx, len(images), cfg.Workers, func(ctx context.Context, i int) error {
		p, err := j.processPage(ctx, paths, i+1, images[i])
		if err != nil {
			return fmt.Errorf("image %s: %w", images[i], err)
		}
		pages[i] = p
		return nil
	})
	if err != nil {
		return err
	}

	files, err := iiif.ManifestFiles(iiif.ManifestInput{BaseURL: cfg.DestURL, Paths: paths, Metadata: md, Pages: pages})
	if err != nil {
		return err
	}
	for _, f := range files {
		if err := j.dst.PutBytes(ctx, f.Path, f.Data); err != nil {
			return err
		}
	}
	// D18: the CSV goes beside the collection's output.
	return j.dst.PutBytes(ctx, key(cfg.DestPrefix, cfg.CollectionIdentifier, cfg.CSVName), csvData)
}

// processPage fetches page n's source image, tiles it, uploads the output
// and removes its local files.
func (j job) processPage(ctx context.Context, paths iiif.ItemPaths, n int, name string) (iiif.Page, error) {
	work, err := os.MkdirTemp(j.tmp, fmt.Sprintf("page%d-", n))
	if err != nil {
		return iiif.Page{}, err
	}
	defer os.RemoveAll(work)

	start := time.Now()
	srcFile := filepath.Join(work, "source", name)
	if err := j.src.Fetch(ctx, key(j.cfg.AccessDir, name), srcFile); err != nil {
		return iiif.Page{}, err
	}
	fetched := time.Now()

	base := paths.ImageBase(n)
	outDir := filepath.Join(work, "out")
	res, err := tiler.Process(srcFile, outDir, iiif.RubyURIEscape(j.cfg.DestURL+base))
	if err != nil {
		return iiif.Page{}, err
	}
	os.Remove(srcFile)
	tiled := time.Now()

	if err := uploadDir(ctx, j.dst, outDir, key(base)); err != nil {
		return iiif.Page{}, err
	}
	j.log.Info("tiled image", "page", n, "source", name,
		"width", res.Width, "height", res.Height, "tiles", res.Tiles,
		"fetch", fetched.Sub(start).Round(time.Millisecond),
		"tile", tiled.Sub(fetched).Round(time.Millisecond),
		"upload", time.Since(tiled).Round(time.Millisecond),
		"elapsed", time.Since(start).Round(time.Millisecond))
	return iiif.NewPage(res.Width, res.Height), nil
}

// uploadDir puts every file under dir to prefix/<its path under dir>, up to
// uploadsPerWorker at a time. info.json goes last, so that, as on local disk, its
// presence marks a complete image.
func uploadDir(ctx context.Context, dst store.Store, dir, prefix string) error {
	var files []string
	hasInfo := false
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if rel == "info.json" {
			hasInfo = true
		} else {
			files = append(files, rel)
		}
		return err
	})
	if err != nil {
		return err
	}
	put := func(ctx context.Context, rel string) error {
		return dst.PutFile(ctx, prefix+"/"+filepath.ToSlash(rel), filepath.Join(dir, rel))
	}
	if err := parallel(ctx, len(files), uploadsPerWorker, func(ctx context.Context, i int) error {
		return put(ctx, files[i])
	}); err != nil {
		return err
	}
	if hasInfo {
		return put(ctx, "info.json")
	}
	return nil
}

// parallel runs fn for 0..count-1 on up to limit goroutines. The first error
// cancels the context the other calls get, no new call starts, and that
// error is returned once the calls already running have finished.
func parallel(ctx context.Context, count, limit int, fn func(ctx context.Context, i int) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var (
		next atomic.Int64
		wg   sync.WaitGroup
	)
	for range min(limit, count) {
		wg.Go(func() {
			for ctx.Err() == nil {
				i := int(next.Add(1) - 1)
				if i >= count {
					return
				}
				if err := fn(ctx, i); err != nil {
					cancel(err)
					return
				}
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

// key joins parts into a store key: slash-separated, without a leading
// slash.
func key(parts ...string) string {
	return strings.TrimLeft(path.Join(parts...), "/")
}

var imageExts = []string{".gif", ".jpg", ".jpeg", ".png", ".tif", ".tiff"}

// imageNames picks the image files from the names in a source folder, and
// orders them, as the Ruby job does (D4): known extensions in any case, no
// dotfiles, byte order.
func imageNames(names []string) []string {
	var images []string
	for _, name := range names {
		if strings.HasPrefix(name, ".") {
			continue
		}
		if slices.Contains(imageExts, strings.ToLower(filepath.Ext(name))) {
			images = append(images, name)
		}
	}
	slices.Sort(images)
	return images
}
