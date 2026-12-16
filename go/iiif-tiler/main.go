// Command iiif-tiler produces IIIF Image API 2 level0 tiles, size
// derivatives and info.json for one item's Access folder. It replaces the
// Ruby iiif_s3_docker job; see docs/README.md.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
		"src_dir", cfg.SrcDir, "out_dir", cfg.OutDir)

	tiler.Startup()
	defer tiler.Shutdown()

	if err := tileItem(cfg, log); err != nil {
		fmt.Fprintln(os.Stderr, "iiif-tiler:", err)
		return 1
	}
	return 0
}

// tileItem tiles every image in the item's Access folder, in local mode.
func tileItem(cfg Config, log *slog.Logger) error {
	paths, err := iiif.DerivePaths(cfg.CollectionIdentifier, cfg.AccessDir, cfg.DestPrefix)
	if err != nil {
		return err
	}
	srcFolder := filepath.Join(cfg.SrcDir, cfg.AccessDir)
	images, err := listImages(srcFolder)
	if err != nil {
		return err
	}
	if len(images) == 0 {
		return fmt.Errorf("no images found in %s", srcFolder)
	}
	for i, name := range images {
		n := i + 1
		rel := paths.Prefix + "/tiles/" + paths.ItemID + "-" + strconv.Itoa(n)
		id := iiif.RubyURIEscape(cfg.DestURL + rel)
		start := time.Now()
		res, err := tiler.Process(filepath.Join(srcFolder, name), filepath.Join(cfg.OutDir, rel), id)
		if err != nil {
			return fmt.Errorf("image %s: %w", name, err)
		}
		log.Info("tiled image", "page", n, "source", name,
			"width", res.Width, "height", res.Height, "tiles", res.Tiles,
			"elapsed", time.Since(start).Round(time.Millisecond))
	}
	return nil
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
