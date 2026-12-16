# iiif-tiler: Go rewrite of `iiif_s3_docker`

`iiif-tiler` replaces the Ruby `iiif_s3_docker` job (`ruby:2.5` + ImageMagick + awscli + the `iiif_s3` 0.1.0 gem). It produces IIIF Image API 2 level0 tiles, size derivatives and `info.json` files, plus a IIIF Presentation 2.x manifest, for one item's `Access` folder. It runs as an AWS Batch job.

This rewrite replaces tickets 01–03 in the `iiif_s3_docker` repo (Ruby 2.7 upgrade, compliant `info.json`, release 1.0.3). Once the Go image is live, those tickets are dropped.

## Tickets

| # | Ticket | Blocked by |
|---|--------|-----------|
| 01 | [Tile one image locally with a compliant info.json](01-local-single-image-tiles.md) | none |
| 02 | [Capture golden reference output from the Ruby job](02-ruby-golden-fixtures.md) | none |
| 03 | [Multi-image items with manifest and CSV metadata](03-manifest-and-metadata.md) | 01, 02 |
| 04 | [S3 mode with a streaming worker pool](04-s3-streaming.md) | 03 |
| 05 | [Docker image and release 2.0.0](05-docker-and-release.md) | 04 |

## Design decisions

These were agreed before any code was written. The tickets refer to them by number (D1, D2, …).

**Shape and interface**

- **D1 Location:** a standalone Go module at `go/iiif-tiler/` with its own `go.mod`, Dockerfile and README, laid out like the other tools in this repo.
- **D2 Runtime contract:** the same environment variables as the Ruby job: `COLLECTION_IDENTIFIER`, `ACCESS_DIR`, `AWS_SRC_BUCKET`, `AWS_DEST_BUCKET`, `DEST_PREFIX`, `DEST_URL`, `CSV_PATH`, `CSV_NAME`, `AWS_REGION`. Each one also has a CLI flag, and a flag overrides its env var. Existing Batch job definitions and `batch_task_json_generator` output must work without changes.
- **D3 Local mode:** `--src-dir` and `--out-dir` switch S3 off. `--src-dir` is a local stand-in for the source bucket root, so `ACCESS_DIR` and `CSV_PATH/CSV_NAME` resolve under it. `--out-dir` is a local stand-in for the destination bucket root. Path logic is the same in both modes.
- **D4 Input types:** `.gif .jpg .jpeg .png .tif .tiff`, matched case-insensitively. Dotfiles are skipped. Files are sorted by byte order, as Go's `sort.Strings` does, and page n = index + 1. PDF and BMP support are dropped: BMP because libvips reads it only through ImageMagick, which the image leaves out (D21, ticket 05). A `.bmp` in `Access` is ignored like any other non-image file.
- **D5 Fail fast:** exit non-zero if the CSV can't be read, the `identifier` header is missing, no row matches the item id, no images are found, or any image fails. The Ruby job's `null`-label manifests can no longer happen.

**Output compatibility**

- **D6 Compatibility target:** S3 key layout, URL paths, `@id`s and JSON structure, including key order and pretty-printing, stay compatible with the Ruby job. Tile pixels are not byte-identical and don't need to be.
- **D7 info.json:** written directly in the compliant format of the `iiif-infoFile-modifier` tool. That tool lives in this repo on branch `iiif-infoFile-modifier`, as `go/iiif-infoFile-modifier/corrected_info.json` and `transformInfoJSON`:
  - keys in the order `@context, @id, profile, protocol, tiles, width, height`
  - no `sizes`
  - `profile[1]` = `{formats:[jpg], qualities:[default], supports:[cors, baseUriRedirect]}`
  - each tile entry has `scaleFactors` before `width`
  - 2-space indent and a single trailing newline
- **D8 Tile math:** the same as the gem: 512px tiles at scale factors `[1,2,4,8]`, always all four. Edge tiles are clipped to `w = W - x` with `xSize = ceil(w/s)`, and the same for y. Paths are `{x},{y},{w},{h}/{xSize},/0/default.jpg`. Each tile is written at exactly `xSize`×`ySize`. The gem's ImageMagick `-resize` fits the region inside that box keeping the aspect ratio, so some of its edge tiles are 1px smaller.
- **D9 Zero-size tiles dropped:** the gem's inclusive loop emits 0-wide or 0-high tiles when W or H is an exact multiple of 512·s. Go does not produce them.
- **D10 Derivatives:** `full/full/0/default.jpg`, plus three images that fit inside 250×250 (thumbnail), 600×600 (reference) and 1200×1200 (access) boxes, written at `full/{w},/0/default.jpg`. Each side is `max(1, floor(dim·min(S/W, S/H) + 0.5))`, computed in float64. Small images are **upscaled**, as in the gem. All four derivatives are still generated even though `info.json` no longer lists them.
- **D11 Canvas thumbnail height fixed:** each canvas uses its own thumbnail height. The gem used page 1's height for every canvas.
- **D12 Canvas doubling kept:** if either side is under 1200, both canvas dimensions are doubled. The annotation resource keeps the real size. This follows the IIIF Presentation 2.1 recommendation.
- **D13 `collection/top.json` dropped:** the gem overwrote it on every item job, so it held only the last job's manifest.
- **D14 Satellite JSON kept:** `sequence/default.json`, `canvas/p{n}.json` and `annotation/p{n}.json` are still written. Each adds `"@context"` as its **last** key, and nested objects don't get one.
- **D15 ID escaping:** the gem's mix is reproduced exactly:
  - `generate_id` ids (manifest, sequence, canvas, annotation) and the `info.json` `@id` go through Ruby `URI.escape`.
  - Image, service and thumbnail URIs are not escaped.
  - JSON file paths are the escaped `@id` with `DEST_URL` replaced by the output root.
- **D16 JPEG encoding:** quality 90, 4:4:4 (no chroma subsampling), metadata stripped.
- **D17 Colour:** convert to sRGB using the embedded ICC profile, and don't embed a profile in the output. EXIF orientation is **ignored**, as in the gem, so dimensions match.
- **D18 CSV copy:** the metadata CSV is copied to `s3://$AWS_DEST_BUCKET/$DEST_PREFIX/$COLLECTION_IDENTIFIER/$CSV_NAME`.
- **D19 Overwrite:** existing destination objects are overwritten unconditionally, so re-runs are idempotent.

**Engine and runtime**

- **D20 Image engine:** libvips through `github.com/cshum/vipsgen` (CGO).
- **D21 Base image:** a multi-stage build. The builder is `golang:<current>-trixie` and the runtime is `debian:trixie-slim`. Debian's `libvips42t64` package depends on ImageMagick, poppler, OpenEXR, librsvg, HDF5 and more (about 232 MB in all), so the builder compiles libvips 8.16.1, trixie's version, with only the JPEG, PNG (spng), TIFF, GIF (nsgif), lcms and highway support the job needs. The runtime gets that `libvips.so`, the small codec libraries it links, and the CA bundle copied from the builder; the `ca-certificates` package is left out because it brings in the `openssl` CLI (ticket 05). glibc is chosen over musl because of libvips' multi-threaded allocator behaviour. Images are multi-arch: `linux/amd64` and `linux/arm64`.
- **D22 S3:** AWS SDK for Go v2 (`config`, `s3`; plain `GetObject`/`PutObject`, so no `feature/s3/manager`, see ticket 04) with the default credential chain, which is the Batch job role. There is no awscli in the image.
- **D23 Pipeline:** a bounded worker pool. Each worker downloads one image, generates its tiles, derivatives and `info.json`, uploads them, then deletes its local files. The manifest and satellite JSON are written last, from dimensions kept in memory. Nothing is re-read from `info.json`.
- **D24 Concurrency:** workers default to the container's vCPU count (`runtime.NumCPU()`), and `WORKERS` overrides it. Each libvips operation runs single-threaded per worker, and the libvips operation cache is disabled.
- **D25 Retries:** the SDK's standard retryer handles S3 calls, and the app has no retry of its own. A failed job leaves partial output, and a re-run overwrites it (D19). Transient failures are left to the Batch job definition's retry strategy.
- **D26 Logging:** `log/slog` text handler to stdout. At startup it logs the version and resolved config; after that, one line per image with timings.
- **D27 Toolchain:** current stable Go, pinned in `go.mod` and the Dockerfile. Dependencies are limited to the AWS SDK v2 and `vipsgen`; everything else is standard library (`flag`, `encoding/csv`, `encoding/json`, `log/slog`).
- **D28 Registry and versioning:** `wlhunter/iiif_s3_tiling` on Docker Hub, tag `2.0.0`.

## Reference

The exact behaviour of the Ruby job (gem 0.1.0 plus the `ManifestOverride`) is described in [ruby-reference.md](ruby-reference.md): path and id construction, tile loop, variant sizing, JSON layouts and quirks.
