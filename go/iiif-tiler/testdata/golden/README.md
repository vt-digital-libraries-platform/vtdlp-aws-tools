# Golden reference output from the Ruby job

`ruby/` holds the JSON, and the JPEG paths and pixel sizes, that the production Ruby job (`wlhunter/iiif_s3_tiling:stable`: Ruby 2.6, ImageMagick 6.9.11, gem `iiif_s3` 0.1.5 with `ManifestOverride`) wrote to the pre-production image bucket when it tiled three items of the `glink` collection on 2026-11-29. Ticket 03 compares the Go output against it (design decision D6).

The source images aren't committed, because they are 7–160 MB TIFFs. `fetch.sh` downloads them into `cache/` (gitignored). Ticket 03's tests that need them should skip when the cache is missing.

## Sample

| Item | Pages | Sizes | Why |
|---|---|---|---|
| `glink002091` | 1 | 6522×8192 | 8192 is a multiple of 512·s for every s, so the gem's zero-size tiles appear (D9). 26 of them are in `jpegs.txt` |
| `glink002121` | 2 | 4309×2702, 4375×2797 | Different thumbnail heights (157 and 160), so the canvas thumbnail-height bug shows on canvas 2 (D11). Page 1 is the same size as `testdata/corrected_info.json` |
| `glink002128` | 7 | 1295–1847 × 1688–1992 | Multi-page manifest and page sort order |

No glink image is under 1200 px on a side, so canvas doubling (D12) and derivative upscaling (D10) aren't covered here. Ticket 01's synthetic tests cover the upscaling maths.

## Contents

All paths in `ruby/` are relative to the destination bucket root, so `ruby/federated/glink/...` corresponds to `<out-dir>/federated/glink/...` in Go local mode.

| File | What it is |
|---|---|
| `ruby/federated/glink/<item>/manifest.json`, `sequence/default.json`, `canvas/p{n}.json`, `annotation/p{n}.json` | manifest and satellite JSON |
| `ruby/federated/glink/tiles/<item>-<n>/info.json` | old-format `info.json` |
| `ruby/federated/glink/collection/top.json` | collection, as last overwritten by another item's job (`glink002140`). Go drops it (D13) |
| `ruby/jpegs.txt` | every JPEG the job wrote for the sample, with its pixel size (`identify`) |
| `ruby/sources.txt` | the source images: key, size, format, bit depth |
| `ruby/golden_metadata.csv` | metadata CSV for the Go run (see below) |

The CloudFront host in every `@id` is replaced by `https://example.cloudfront.net`, by plain text substitution, so the Ruby pretty-printing is unchanged byte for byte. No bucket name or real host is committed.

### The metadata CSV

The collection's metadata CSVs have been edited since the reference run; for example, glink002121's description now says "Gretchen Link's" where the manifest says "Gretchen's". So `golden_metadata.csv` is rebuilt from the reference manifests' `label` and `description`, which are the only CSV fields the job uses, with a non-matching row first. None of the sample descriptions has a leading space or is empty, so those CSV cases (ruby-reference.md §0 and §6.13) are left to ticket 03's unit tests.

## Running Go against it

The cache mirrors the source bucket root, so it works as `--src-dir` directly. `fetch.sh` also copies `golden_metadata.csv` beside the item folders. Run per item:

```
iiif-tiler --src-dir testdata/golden/cache/src --out-dir <out> \
  --collection-identifier glink --access-dir federated/glink/glink002121/Access \
  --dest-prefix federated --dest-url https://example.cloudfront.net \
  --csv-path federated/glink --csv-name golden_metadata.csv
```

This gives `P=/federated/glink` and `I=glink002121`, the same as the production job.

## Fetching

From `go/iiif-tiler`, with the aws CLI logged in, python3 and ImageMagick installed:

```
cat > testdata/golden/fetch.env <<EOF
SRC_BUCKET=<ingest bucket>
REF_BUCKET=<pre-production image bucket>
EOF
testdata/golden/fetch.sh             # sources into cache/, and rebuild ruby/
testdata/golden/fetch.sh --sources   # sources into cache/ only
```

`fetch.env` is gitignored. Re-running gives identical files in `ruby/`, as long as nobody re-tiles the sample items in the reference bucket. `collection/top.json` is the exception: it changes whenever any glink item is re-tiled, and only matters as an example of D13. The output is built in a temp dir and checked first: if a bucket name or the real host is left in it, `ruby/` is not changed.

## Known intended differences from the Go output

Ticket 03 must allow exactly these differences:

- **`info.json` format (D7):** Go writes the compliant layout (keys `@context, @id, profile, protocol, tiles, width, height`, no `sizes`, new `profile[1]`). `@id`, `width` and `height` must match.
- **Canvas thumbnail height (D11):** the gem uses page 1's thumbnail height on every canvas. In glink002121 that makes canvas 2's thumbnail `height` 157 instead of 160 in `canvas/p2.json`, `manifest.json` and `sequence/default.json`.
- **No `collection/top.json` (D13).**
- **No zero-size tiles (D9):** `jpegs.txt` lines whose region is 0 wide or 0 high (e.g. `0,8192,1024,0/512,`) are 1×1 junk files that Go doesn't write.
- **Edge tile pixel size (D8):** Go writes each tile at exactly `xSize`×`ySize`. ImageMagick's `-resize` fits the region inside that box keeping the aspect ratio, so 7 edge tiles in the sample are 1 px smaller in `jpegs.txt` (e.g. `4096,0,2426,4096/304,` is 303×512). `internal/iiif/golden_test.go` checks that every golden size is exactly that fit.
- **JPEG bytes (D16, D17):** only paths and pixel sizes are compared, never bytes.
