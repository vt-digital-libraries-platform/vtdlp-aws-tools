# 02: Capture golden reference output from the Ruby job

**What to build:** A fixed, checked-in reference of the JSON the current Ruby job produces for a small set of images. Ticket 03 compares the Go output against it (D6), which is how we show that existing viewers and collections won't notice the switch.

**Blocked by:** None (can start immediately; runs in parallel with 01)

**Status:** ready-for-agent

## Scope

- A script, `testdata/golden/generate.sh`, that:
  1. builds or uses the current `iiif_s3_docker` image, as live in production (the `ruby:2.5` build, not the ticket-01 Ruby 2.7 work)
  2. inside the container, generates deterministic source images with ImageMagick:
     - `page_001.jpg` 2400×1600 (landscape)
     - `page_002.jpg` 1600×2400 (portrait, so the thumbnail-height bug shows up)
     - `page_003.tif` 900×700 (under 1200, so the canvas doubles and the image is upscaled)
  3. writes a CSV with `identifier,title,description` and a row for the item, including a leading space in the description, as the example CSV has
  4. runs `create_iiif_s3.rb` as `test/harness.sh` does: no S3, `COLLECTION_IDENTIFIER=harnesscoll`, `ACCESS_DIR=harnesscoll/item001/Access`, `DEST_PREFIX=federated`, `DEST_URL=https://example.cloudfront.net`
  5. copies out every JSON file under `tmp/` (manifest, sequence, canvas, annotation, `collection/top.json`, each `info.json`), plus a listing of every JPEG path and its pixel dimensions (`identify -format`)
- The output is checked into `testdata/golden/ruby/`, with the source images' parameters recorded beside it.
- `testdata/golden/README.md` explains how to regenerate the files. It also lists the known intended differences from the Go output:
  - `info.json` format (D7)
  - per-canvas thumbnail height (D11)
  - no `collection/top.json` (D13)
  - no zero-size tiles (D9)
  - JPEG bytes (D16, D17)

## Acceptance criteria

- [ ] Running `generate.sh` twice gives identical JSON files and an identical path/dimension listing.
- [ ] The golden set contains a manifest with 3 canvases, 3 old-format `info.json` files, 3 canvas and 3 annotation files, and `sequence/default.json`.
- [ ] The listing includes the Ruby job's zero-size tiles if any were produced. At least one image size is a multiple of 512·s, so that quirk shows up in the data.
- [ ] Nothing in `testdata/golden/` contains a real bucket name, a real CloudFront host or credentials.
