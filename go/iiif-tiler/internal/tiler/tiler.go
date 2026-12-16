// Package tiler turns one source image into IIIF level0 tiles, size
// derivatives and info.json using libvips. Call Startup once per process
// before Process, and Shutdown at exit.
package tiler

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/cshum/vipsgen/vips816"

	"vtdlp-aws-tools/iiif-tiler/internal/iiif"
)

// Startup initialises libvips with one thread per operation and the
// operation cache disabled (D24).
func Startup() {
	vips.Startup(&vips.Config{ConcurrencyLevel: 1, MaxCacheFiles: 0, MaxCacheMem: 0, MaxCacheSize: 0})
}

// Shutdown releases libvips.
func Shutdown() { vips.Shutdown() }

// Result describes what Process wrote for one image.
type Result struct {
	Width, Height int
	Derivatives   []iiif.Derivative
	Tiles         int
}

// Process tiles the image at srcPath into imageDir (the on-disk image base,
// e.g. <out>/<P>/tiles/<I>-<n>). id is the info.json @id, already escaped.
// info.json is written last, so its presence marks a complete image.
func Process(srcPath, imageDir, id string) (Result, error) {
	base, err := loadSRGB(srcPath)
	if err != nil {
		return Result{}, err
	}
	defer base.Close()
	w, h := base.Width(), base.Height()

	derivs := iiif.PlanDerivatives(w, h)
	for _, d := range derivs {
		if err := writeDerivative(base, d, filepath.Join(imageDir, d.Path)); err != nil {
			return Result{}, fmt.Errorf("%s derivative: %w", d.Name, err)
		}
	}

	tiles := iiif.PlanTiles(w, h)
	if err := writeTiles(base, tiles, imageDir); err != nil {
		return Result{}, err
	}

	f, err := os.Create(filepath.Join(imageDir, "info.json"))
	if err != nil {
		return Result{}, err
	}
	if err := iiif.WriteInfoJSON(f, id, w, h); err != nil {
		f.Close()
		return Result{}, err
	}
	if err := f.Close(); err != nil {
		return Result{}, err
	}
	return Result{Width: w, Height: h, Derivatives: derivs, Tiles: len(tiles)}, nil
}

// loadSRGB decodes page/frame 0 of srcPath without EXIF auto-rotation,
// converts it to 8-bit sRGB using the embedded ICC profile when there is one
// (D17), flattens any alpha onto white, and holds the pixels in memory so
// the many crops that follow don't re-decode the source.
func loadSRGB(srcPath string) (*vips.Image, error) {
	if _, err := os.Stat(srcPath); err != nil {
		return nil, fmt.Errorf("source image: %w", err)
	}
	img, err := vips.NewImageFromFile(srcPath, &vips.LoadOptions{FailOn: vips.FailOnError})
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", srcPath, err)
	}
	if err := toSRGB(img); err != nil {
		img.Close()
		return nil, fmt.Errorf("colour-convert %s: %w", srcPath, err)
	}
	mem, err := materialize(img)
	img.Close()
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", srcPath, err)
	}
	return mem, nil
}

func toSRGB(img *vips.Image) error {
	if img.HasICCProfile() {
		if err := img.IccTransform("srgb", &vips.IccTransformOptions{
			Embedded: true,
			Intent:   vips.IntentRelative,
			Depth:    8,
		}); err != nil {
			return err
		}
	}
	if img.Interpretation() != vips.InterpretationSrgb || img.BandFormat() != vips.BandFormatUchar {
		if err := img.Colourspace(vips.InterpretationSrgb, nil); err != nil {
			return err
		}
	}
	if img.HasAlpha() {
		if err := img.Flatten(&vips.FlattenOptions{Background: []float64{255, 255, 255}, MaxAlpha: 255}); err != nil {
			return err
		}
	}
	if img.BandFormat() != vips.BandFormatUchar {
		if err := img.Cast(vips.BandFormatUchar, nil); err != nil {
			return err
		}
	}
	if img.Bands() != 3 {
		return fmt.Errorf("expected 3 bands after sRGB conversion, got %d", img.Bands())
	}
	return nil
}

// materialize renders img into a fresh in-memory 8-bit image. The result
// carries no metadata, so nothing from the source can leak into the JPEGs.
func materialize(img *vips.Image) (*vips.Image, error) {
	buf, err := img.WriteToMemory()
	if err != nil {
		return nil, err
	}
	return vips.NewImageFromMemory(buf, img.Width(), img.Height(), img.Bands())
}

// resized returns a copy of base scaled to exactly w×h, using separate
// horizontal and vertical scales, and checks the result.
func resized(base *vips.Image, w, h int) (*vips.Image, error) {
	out, err := base.Copy(nil)
	if err != nil {
		return nil, err
	}
	if w == base.Width() && h == base.Height() {
		return out, nil
	}
	hscale := float64(w) / float64(base.Width())
	vscale := float64(h) / float64(base.Height())
	if err := out.Resize(hscale, &vips.ResizeOptions{Kernel: vips.KernelLanczos3, Vscale: vscale}); err != nil {
		out.Close()
		return nil, err
	}
	if out.Width() != w || out.Height() != h {
		got := fmt.Sprintf("%dx%d", out.Width(), out.Height())
		out.Close()
		return nil, fmt.Errorf("resize to %dx%d produced %s", w, h, got)
	}
	return out, nil
}

func writeDerivative(base *vips.Image, d iiif.Derivative, path string) error {
	img, err := resized(base, d.Width, d.Height)
	if err != nil {
		return err
	}
	defer img.Close()
	return saveJPEG(img, path)
}

// writeTiles shrinks the image once per scale factor and crops every tile at
// that scale from the shrunk copy. At scale s, a tile's region starts at
// (x/s, y/s) with size xSize×ySize, and the shrunk image is
// ceil(W/s)×ceil(H/s), which is exactly where the last tile ends.
func writeTiles(base *vips.Image, tiles []iiif.Tile, imageDir string) error {
	var scaled *vips.Image
	scale := 0
	defer func() { scaled.Close() }()
	for _, t := range tiles {
		if t.Scale != scale {
			scaled.Close()
			sw := (base.Width() + t.Scale - 1) / t.Scale
			sh := (base.Height() + t.Scale - 1) / t.Scale
			r, err := resized(base, sw, sh)
			if err != nil {
				return fmt.Errorf("scale %d: %w", t.Scale, err)
			}
			scaled, err = materialize(r)
			r.Close()
			if err != nil {
				return fmt.Errorf("scale %d: %w", t.Scale, err)
			}
			scale = t.Scale
		}
		if err := writeTile(scaled, t, filepath.Join(imageDir, t.Path())); err != nil {
			return fmt.Errorf("tile %s: %w", t.Path(), err)
		}
	}
	return nil
}

func writeTile(scaled *vips.Image, t iiif.Tile, path string) error {
	img, err := scaled.Copy(nil)
	if err != nil {
		return err
	}
	defer img.Close()
	if err := img.ExtractArea(t.X/t.Scale, t.Y/t.Scale, t.XSize, t.YSize); err != nil {
		return err
	}
	return saveJPEG(img, path)
}

// saveJPEG writes a baseline JPEG at Q90 with 4:4:4 chroma and no metadata
// (D16), overwriting any existing file (D19).
func saveJPEG(img *vips.Image, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return img.Jpegsave(path, &vips.JpegsaveOptions{
		Q:             90,
		SubsampleMode: vips.SubsampleOff,
		Keep:          vips.KeepNone,
	})
}
