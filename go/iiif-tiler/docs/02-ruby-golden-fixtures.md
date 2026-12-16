# 02: Capture golden reference output from the Ruby job

**What to build:** A fixed, checked-in reference of the JSON the current Ruby job produces for a small set of images. Ticket 03 compares the Go output against it (D6), which is how we show that existing viewers and collections won't notice the switch.

**Blocked by:** None (can start immediately; runs in parallel with 01)

**Status:** done

## Approach

The first plan was to rebuild the 1.0.2 Ruby image and run it on generated images. It no longer builds: Debian buster's apt repos have moved to the archive, and `gem install iiif_s3` stalls fetching every version of every `aws-sdk` service gem. Instead, the reference is real production output. The `glink` collection was tiled into the pre-production image bucket by `wlhunter/iiif_s3_tiling:stable` (Ruby 2.6, ImageMagick 6.9.11, `iiif_s3` 0.1.5), and its sources are still in the ingest bucket.

## Scope

- `testdata/golden/fetch.sh`, with bucket names from a gitignored `fetch.env`:
  - downloads the sources of three sample items into the gitignored `testdata/golden/cache/src/`, mirroring the source bucket root so it works as `--src-dir`
  - copies every JSON file the job wrote for them into `testdata/golden/ruby/`, with the CloudFront host replaced by `https://example.cloudfront.net`
  - writes `jpegs.txt` (every JPEG path and its pixel size) and `sources.txt`
  - builds `golden_metadata.csv` from the reference manifests' label and description, because the collection's CSVs have been edited since the run, and copies it beside the item folders in the cache
  - checks the result for the real host and bucket names before replacing `ruby/`
- Sample items:
  - `glink002091`: 6522×8192, which produces zero-size tiles (D9)
  - `glink002121`: two landscape pages with different thumbnail heights, which shows D11
  - `glink002128`: seven pages
- `testdata/golden/README.md` explains the sample, fetching, how to run Go against it, and the known intended differences: D7, D8 (edge tile ±1 px), D9, D11, D13, D16/D17.
- `internal/iiif/golden_test.go` (no libvips) checks `jpegs.txt` against `PlanTiles`/`PlanDerivatives` for each reference image.

No glink image is under 1200 px, so D10 upscaling and D12 canvas doubling aren't in the golden set. Ticket 01's unit tests cover the upscaling maths. The original scope's CSV with a leading space in the description is dropped too, because the CSV now comes from the manifests: ticket 03 covers leading spaces and empty descriptions with unit tests.

## Acceptance criteria

- [x] Running `fetch.sh` twice gives identical files in `ruby/`.
- [x] The golden set contains multi-page manifests (2 and 7 canvases), old-format `info.json` files, canvas and annotation files and `sequence/default.json` for every item.
- [x] The listing includes the Ruby job's zero-size tiles (26, from glink002091).
- [x] Nothing in `testdata/golden/` contains a real bucket name, a real CloudFront host or credentials. `fetch.sh` checks this before it finishes.
