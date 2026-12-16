// Command iiif-tiler produces IIIF Image API 2 level0 tiles, size
// derivatives, info.json and a Presentation 2 manifest for one item's Access
// folder. It replaces the
// Ruby iiif_s3_docker job; see docs/README.md.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vtdlp-aws-tools/iiif-tiler/internal/iiif"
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
	if err != nil {
		fmt.Fprintln(os.Stderr, "iiif-tiler:", err)
		return 2
	}
	log.Info("starting", "version", version,
		"collection_identifier", cfg.CollectionIdentifier, "access_dir", cfg.AccessDir,
		"dest_prefix", cfg.DestPrefix, "dest_url", cfg.DestURL,
		"csv_path", cfg.CSVPath, "csv_name", cfg.CSVName,
		"src_dir", cfg.SrcDir, "out_dir", cfg.OutDir, "workers", cfg.Workers)

	tiler.Startup()
	defer tiler.Shutdown()

	if err := processItem(cfg, log); err != nil {
		fmt.Fprintln(os.Stderr, "iiif-tiler:", err)
		return 1
	}
	return 0
}

// processItem tiles every image in the item's Access folder, then writes the
// manifest and its satellite JSON and copies the metadata CSV, in local mode.
// The CSV is checked before any image is tiled, and nothing but tiles is
// written if any image fails (D5).
func processItem(cfg Config, log *slog.Logger) error {
	paths, err := iiif.DerivePaths(cfg.CollectionIdentifier, cfg.AccessDir, cfg.DestPrefix)
	if err != nil {
		return err
	}
	csvPath := filepath.Join(cfg.SrcDir, cfg.CSVPath, cfg.CSVName)
	csvData, err := os.ReadFile(csvPath)
	if err != nil {
		return fmt.Errorf("read metadata CSV: %w", err)
	}
	md, err := iiif.ReadMetadata(bytes.NewReader(csvData), paths.ItemID)
	if err != nil {
		return fmt.Errorf("read metadata CSV %s: %w", csvPath, err)
	}
	srcFolder := filepath.Join(cfg.SrcDir, cfg.AccessDir)
	images, err := listImages(srcFolder)
	if err != nil {
		return err
	}
	if len(images) == 0 {
		return fmt.Errorf("no images found in %s", srcFolder)
	}

	pages, err := forEachPage(len(images), cfg.Workers, func(i int) (iiif.Page, error) {
		n := i + 1
		rel := paths.Prefix + "/tiles/" + paths.ItemID + "-" + strconv.Itoa(n)
		id := iiif.RubyURIEscape(cfg.DestURL + rel)
		start := time.Now()
		res, err := tiler.Process(filepath.Join(srcFolder, images[i]), filepath.Join(cfg.OutDir, rel), id)
		if err != nil {
			return iiif.Page{}, fmt.Errorf("image %s: %w", images[i], err)
		}
		log.Info("tiled image", "page", n, "source", images[i],
			"width", res.Width, "height", res.Height, "tiles", res.Tiles,
			"elapsed", time.Since(start).Round(time.Millisecond))
		return iiif.NewPage(res.Width, res.Height), nil
	})
	if err != nil {
		return err
	}

	files, err := iiif.ManifestFiles(iiif.ManifestInput{BaseURL: cfg.DestURL, Paths: paths, Metadata: md, Pages: pages})
	if err != nil {
		return err
	}
	for _, f := range files {
		if err := writeFile(filepath.Join(cfg.OutDir, filepath.FromSlash(f.Path)), f.Data); err != nil {
			return err
		}
	}
	// D18: the CSV goes beside the collection's output.
	return writeFile(filepath.Join(cfg.OutDir, cfg.DestPrefix, cfg.CollectionIdentifier, cfg.CSVName), csvData)
}

// forEachPage runs process for pages 0..count-1 on up to workers goroutines
// and returns the results in page order. After the first error no new page
// is started; pages already running finish, and that error is returned.
func forEachPage(count, workers int, process func(i int) (iiif.Page, error)) ([]iiif.Page, error) {
	pages := make([]iiif.Page, count)
	var (
		next     atomic.Int64
		failed   atomic.Bool
		errOnce  sync.Once
		firstErr error
		wg       sync.WaitGroup
	)
	for range min(workers, count) {
		wg.Go(func() {
			for !failed.Load() {
				i := int(next.Add(1) - 1)
				if i >= count {
					return
				}
				p, err := process(i)
				if err != nil {
					errOnce.Do(func() { firstErr = err })
					failed.Store(true)
					return
				}
				pages[i] = p
			}
		})
	}
	wg.Wait()
	return pages, firstErr
}

// writeFile writes data to path, creating parent folders and overwriting
// any existing file (D19).
func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

var imageExts = []string{".bmp", ".gif", ".jpg", ".jpeg", ".png", ".tif", ".tiff"}

// listImages returns the image file names in dir, filtered and ordered as
// the Ruby job does (D4): known extensions in any case, no dotfiles, byte
// order.
func listImages(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read source folder: %w", err)
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if slices.Contains(imageExts, strings.ToLower(filepath.Ext(name))) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}
