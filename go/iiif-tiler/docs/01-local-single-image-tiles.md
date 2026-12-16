# 01: Tile one image locally with a compliant info.json

**What to build:** The first end-to-end slice of `iiif-tiler`. Given one local source image, it writes every tile, the four size derivatives and a compliant `info.json` to a local output directory, at the same paths the Ruby job uses. S3, the manifest and the CSV are out of scope.

This ticket also sets up the module, the libvips binding and the test layout that later tickets build on.

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

## Scope

- Module `go/iiif-tiler` (D1, D27), using `github.com/cshum/vipsgen` (D20). Call libvips startup and shutdown once per process, and disable the operation cache (D24).
- Config: flags and env vars per D2. Only the fields this slice needs are required here: `COLLECTION_IDENTIFIER`, `ACCESS_DIR`, `DEST_PREFIX`, `DEST_URL`, `--src-dir`, `--out-dir` (D3). Flags override env vars.
- Path derivation, ported from `create_iiif_s3.rb` (see [ruby-reference.md](ruby-reference.md) §0):
  - `inputFolder` = `ACCESS_DIR` from the first occurrence of `COLLECTION_IDENTIFIER` onward.
  - `P` = `"/" + DEST_PREFIX + "/" + inputFolder` minus its last two segments.
  - `I` = the second-to-last segment of `inputFolder`, i.e. the folder above `Access`.
  - Trailing slashes make no difference.
  - Exit with an error if `COLLECTION_IDENTIFIER` does not occur in `ACCESS_DIR`, or if fewer than two segments remain.
- Pure, unit-tested functions:
  - **Tile plan** (D8, D9): the list of `(x, y, w, h, xSize, ySize)` for W×H at scale factors `[1,2,4,8]`, with no zero-size tiles.
  - **Derivative sizes** (D10), using the float64 rounding rule. Images are upscaled.
  - **URI escaping** (D15): a Go port of Ruby `URI::DEFAULT_PARSER.escape`. Bytes outside ``A-Za-z0-9-_.!~*'();/?:@&=+$,[]`` become `%XX` with uppercase hex, `%` included.
  - **info.json writer** (D7): ordered struct fields, a `json.Encoder` with `SetEscapeHTML(false)` and a 2-space indent, and one trailing newline.
- Image pipeline per source image:
  1. Load with libvips, page/frame 0 only. Ignore EXIF orientation. Convert to sRGB from the embedded ICC profile (D17).
  2. Write `full/full/0/default.jpg` and the thumbnail, reference and access derivatives. Each derivative's output must be exactly the computed size, so resize with separate horizontal and vertical scales or verify the result.
  3. Write every planned tile at `{x},{y},{w},{h}/{xSize},/0/default.jpg` at exactly `xSize`×`ySize`. It's fine to shrink once per scale factor and crop tiles from that, as long as the output dimensions match the plan.
  4. Encode JPEGs at Q90, 4:4:4, with metadata stripped (D16).
  5. Write `info.json` last.
- Output goes to `<out-dir>/<P>/tiles/<I>-<n>/...`, with n = 1 in this slice.

## Acceptance criteria

- [ ] `go build ./...` and `go vet ./...` pass. The module path and the Go version are pinned.
- [ ] Unit tests (no libvips needed) cover:
  - tile plans for 2400×1600, 4309×2702, 4096×4096 (no zero-size tiles), 512×512 and 300×200
  - derivative sizes for 4309×2702 (250×157, 600×376, 1200×752) and 300×200 (upscaled to 600×400 at reference)
  - URI escaping on `"a b/%41/#frag/[x]/é/|\^`{}\"<>"`, which must give `a%20b/%2541/%23frag/[x]/%C3%A9/%7C%5C%5E%60%7B%7D%22%3C%3E`
  - path derivation for both examples in ruby-reference.md §0
- [ ] For a 4309×2702 image, `info.json` is byte-identical to `corrected_info.json` from the `iiif-infoFile-modifier` branch, with only `@id` swapped in. Copy that file into `testdata/`.
- [ ] An integration test behind the build tag `vips` generates a 2400×1600 JPEG and a 16-bit or CMYK TIFF and runs local mode on each. It asserts:
  - every planned tile file exists, with the planned pixel dimensions
  - all four derivatives exist, with the computed dimensions
  - outputs are baseline JPEG, sRGB, with no ICC/EXIF
  - `info.json` has keys exactly `@context, @id, profile, protocol, tiles, width, height`, no `sizes`, `profile[1].formats == ["jpg"]`, and tile entries with keys `scaleFactors, width`
- [ ] A source path that doesn't exist, or a file libvips can't decode, gives a non-zero exit and a clear error message.
