# iiif-tiler

Go rewrite of the Ruby [`iiif_s3_docker`](https://github.com/VTUL/iiif_s3_docker) job (1.x), released as version 2.0.0. It runs as an AWS Batch job and works on one item's `Access` folder at a time:

- For each image, it writes IIIF Image API 2 level0 tiles (512px, scale factors 1, 2, 4 and 8), the full-size image, three size derivatives (thumbnail 250, reference 600, access 1200) and an `info.json`.
- For the item, it writes a IIIF Presentation 2.x `manifest.json` with its `sequence/`, `canvas/` and `annotation/` JSON. The title and description come from the collection's metadata CSV.
- It copies the metadata CSV next to the collection's output.

Each `info.json` is IIIF Image API 2 level0 compliant as written, so collections tiled with 2.0.0 or later don't need [`iiif-infoFile-modifier`](../iiif-infoFile-modifier) run against them.

Image hosted at: [wlhunter/iiif_s3_tiling](https://hub.docker.com/repository/docker/wlhunter/iiif_s3_tiling) (tag `2.0.0`). Design decisions and tickets are in [docs/](docs/README.md).

## Output layout

With `DEST_PREFIX=federated`, `COLLECTION_IDENTIFIER=coll` and an `ACCESS_DIR` of `coll/item001/Access`, the job writes these keys to the destination bucket, which are the same keys 1.x wrote:

```
federated/coll/tiles/item001-{n}/info.json
federated/coll/tiles/item001-{n}/full/full/0/default.jpg
federated/coll/tiles/item001-{n}/full/{w},/0/default.jpg     # derivatives fitting 250, 600 and 1200 boxes
federated/coll/tiles/item001-{n}/{x},{y},{w},{h}/{tile width},/0/default.jpg
federated/coll/item001/manifest.json
federated/coll/item001/sequence/default.json
federated/coll/item001/canvas/p{n}.json
federated/coll/item001/annotation/p{n}.json
federated/coll/$CSV_NAME
```

Pages are numbered from 1 in byte order of the source file names. The input types are `.gif .jpg .jpeg .png .tif .tiff` in any case. Other files, dotfiles and subfolders are ignored.

## Environment variables and flags

1.x's environment variables are unchanged, with the same names and meanings, so existing Batch job definitions and `batch_task_json_generator` output work as they are. Every setting also has a flag, and a flag wins over its variable. `iiif-tiler -h` lists them.

| Variable | Flag | Meaning |
|----------|------|---------|
| `AWS_REGION` | `--region` | AWS region, e.g. `us-east-1` |
| `COLLECTION_IDENTIFIER` | `--collection-identifier` | identifier of the collection the item belongs to; output paths use `ACCESS_DIR` from its first occurrence onward |
| `ACCESS_DIR` | `--access-dir` | path of the item's image folder in the source bucket, e.g. `iawa/iawa_collection_1/iawa_collection_1_item_1/Access` |
| `AWS_SRC_BUCKET` | `--src-bucket` | S3 bucket holding the source images and the CSV |
| `AWS_DEST_BUCKET` | `--dest-bucket` | S3 bucket the tiles, manifest and CSV are written to |
| `DEST_PREFIX` | `--dest-prefix` | folder inside `AWS_DEST_BUCKET` to write under |
| `DEST_URL` | `--dest-url` | root URL the destination bucket is served from, used in IIIF ids, e.g. `https://img.cloud.lib.vt.edu` |
| `CSV_PATH` | `--csv-path` | folder of the metadata CSV in the source bucket |
| `CSV_NAME` | `--csv-name` | file name of the metadata CSV. It needs an `identifier` column; `title` and `description` are used for the item's row |
| `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` | | credentials, as in 1.x. They are optional: the AWS SDK's default chain also picks up the Batch job role, a profile, or instance metadata |
| `WORKERS` | `--workers` | new in 2.0.0: images processed at once. The default is the number of CPUs the process sees; see [Batch notes](#batch-notes) |
| `TMPDIR` | | new in 2.0.0: where each worker's temp folder goes. The default is `/tmp` |
| | `--src-dir`, `--out-dir` | local mode: see below |
| | `--version` | print `iiif-tiler 2.0.0` and exit |

The job needs `COLLECTION_IDENTIFIER`, `ACCESS_DIR`, `DEST_PREFIX`, `DEST_URL` and `CSV_NAME`, and in S3 mode also both buckets. At startup it logs the version and the settings it resolved, then one line per image with timings.

## Running the container

As in 1.x, put the variables in an env file (see `env.list.example` in `iiif_s3_docker`) and pass credentials separately:

```sh
docker run --rm -e AWS_ACCESS_KEY_ID=your_id -e AWS_SECRET_ACCESS_KEY=your_secret_key \
  --env-file ./env.list wlhunter/iiif_s3_tiling:2.0.0
```

The entrypoint is `/usr/local/bin/iiif-tiler` with no arguments, so the environment drives it, as the 1.x `CMD` did. Arguments after the image name are passed to it as flags.

### S3 mode

Without `--src-dir`/`--out-dir`, the job lists the files directly under `s3://$AWS_SRC_BUCKET/$ACCESS_DIR/`, reads the CSV from `s3://$AWS_SRC_BUCKET/$CSV_PATH/$CSV_NAME`, and writes the keys above to `AWS_DEST_BUCKET`, overwriting what is there. Each worker downloads one image into a temp folder under `TMPDIR`, tiles it, uploads the output (`info.json` last) and deletes it, so disk use stays around one image and its tiles per worker.

The job fails, with a non-zero exit, before tiling anything if the CSV is missing, has no `identifier` column or has no row for the item, or if the folder has no images. The first image that fails stops the job; the error names the bucket and key. Tiles already uploaded are left in place, no manifest is written, and a re-run overwrites them.

### Local mode

`--src-dir` stands in for the source bucket root and `--out-dir` for the destination bucket root. Everything else is the same as S3 mode, including the paths. In the container, mount both folders. The output folder must be writable by the image's user (uid 65532), or run with `-u`:

```sh
docker run --rm -u "$(id -u):$(id -g)" \
  -e COLLECTION_IDENTIFIER=harnesscoll -e ACCESS_DIR=harnesscoll/item001/Access \
  -e DEST_PREFIX=federated -e DEST_URL=https://example.cloudfront.net \
  -e CSV_PATH=harnesscoll -e CSV_NAME=metadata.csv \
  -v "$PWD/bucket-src":/src:ro -v "$PWD/bucket-dest":/out \
  wlhunter/iiif_s3_tiling:2.0.0 --src-dir /src --out-dir /out
```

This reads the title and description for `item001` from `bucket-src/harnesscoll/metadata.csv` and tiles `bucket-src/harnesscoll/item001/Access/*` into `bucket-dest/federated/harnesscoll/tiles/item001-{n}/`. It writes `bucket-dest/federated/harnesscoll/item001/manifest.json` and its satellite JSON, then copies the CSV to `bucket-dest/federated/harnesscoll/metadata.csv`. Without Docker, run the binary with the same variables and `--src-dir ./bucket-src --out-dir ./bucket-dest`.

## Batch notes

- **vCPU and memory:** start at 4 vCPUs and 8 GiB, with `WORKERS=4`. Each worker holds one decoded image and runs libvips single-threaded, so allow about 1.5 GiB per worker for large scans (a 6522×8192 RGB page is about 160 MB decoded, and several copies are in flight while it is tiled and resized), plus about 0.5 GiB for the job. Items with a few small images do fine on 2 vCPUs and 4 GiB.
- **`WORKERS` and vCPUs:** set `WORKERS` to the job's vCPU count. The default is the number of CPUs the process sees, but on EC2-backed Batch that is the host instance's count, not the job's vCPU reservation, so the default can oversubscribe a shared instance and run out of memory. More workers than vCPUs doesn't help, since tiling is CPU-bound.
- **Disk:** each worker needs room under `TMPDIR` for one source image and its output, which is about twice the source size.
- **IAM:** the job role needs `s3:ListBucket` on the source bucket (for `ACCESS_DIR`), `s3:GetObject` on the source objects (images and CSV), and `s3:PutObject` on the destination bucket's `DEST_PREFIX`. No delete permission is needed. There is no awscli in the image.
- **Retries:** S3 calls use the AWS SDK's standard retryer. A job that fails part way leaves partial output, and a re-run overwrites it, so the job definition's retry strategy can retry it safely.

## Differences from 1.x (Ruby)

The keys, URLs, `@id`s and JSON layout match 1.x, so viewers and collections don't notice the switch. Tile pixels are not byte-identical. These differences are intended:

- **Compliant `info.json` (D7):** written directly in the format `iiif-infoFile-modifier` produced. Keys are in the order `@context, @id, profile, protocol, tiles, width, height`, there is no `sizes`, the profile includes `formats`/`qualities`/`supports`, and each tile entry has `scaleFactors` before `width`.
- **No zero-size tiles (D9):** 1.x wrote 0-wide or 0-high tiles when a side was an exact multiple of 512 × the scale factor. 2.0.0 doesn't.
- **Canvas thumbnail heights (D11):** each canvas uses its own thumbnail height, not page 1's.
- **No `collection/top.json` (D13):** 1.x overwrote it on every item job, so it only ever held the last item.
- **JPEG encoding (D16):** quality 90 with no chroma subsampling (4:4:4), and metadata stripped.
- **Colour (D17):** images are converted to sRGB using their embedded ICC profile, and no profile is embedded in the output. EXIF orientation is ignored, as in 1.x, so dimensions match.

Also changed: the job fails instead of writing a manifest with a `null` label when the CSV has no row for the item (D5). PDF and BMP sources are no longer accepted (D4). Workers run in parallel, and `--version` and local mode are new.

## The image

`Dockerfile` is a multi-stage build. The builder (`golang:1.27.5-trixie`) compiles libvips 8.16.1 with only the JPEG, PNG, TIFF, GIF and ICC support the job needs, then builds `iiif-tiler` with CGO. The runtime (`debian:trixie-slim`) gets that libvips, the small codec libraries it links, the CA bundle and the binary. It adds no shell tools to what `debian:trixie-slim` ships (not even the `openssl` CLI that the `ca-certificates` package would bring), and runs as uid 65532. Debian's own `libvips42t64` package would bring ImageMagick, poppler, OpenEXR, librsvg and HDF5 and more than double the image's size.

Size of `2.0.0` on `linux/amd64`: **116 MB uncompressed** (116,097,024 bytes, the sum of its layers).

To build for both Batch architectures and push (Docker Hub login needed):

```sh
docker buildx create --name multiarch --use   # once, if the default builder can't do multi-platform
docker buildx build --platform linux/amd64,linux/arm64 \
  -t wlhunter/iiif_s3_tiling:2.0.0 --push .
```

Without `--push`, the build only checks that both platforms build. Building `linux/arm64` on an amd64 host runs under QEMU emulation and takes several minutes. Pass `--build-arg VERSION=x.y.z` to stamp another version into the binary and image label. The CA bundle and runtime libraries are fixed when the image is built, so rebuild from the same tags now and then to pick up Debian security and CA updates.

To build a local image and smoke-test it (it checks `--version`, the non-root user, the image's executables and size, and local mode end to end on generated JPEG, PNG, TIFF, GIF and CMYK TIFF images in mounted folders):

```sh
scripts/test-docker.sh                  # builds iiif-tiler:2.0.0, then tests it
scripts/test-docker.sh some/image:tag   # tests an existing image
```

## Building and testing

The binary needs libvips 8.16 through CGO, using `github.com/cshum/vipsgen/vips816`. Because the main package imports the libvips binding, a plain `go test ./...` needs libvips even without build tags. The pure logic in `internal/iiif` builds and tests without it:

```sh
go test ./internal/iiif/
```

To run the full build, vet and the libvips integration tests (build tag `vips`) without installing libvips locally, build a dev image once and run the tests in it. `scripts/test-docker.sh` uses the same image to generate its test images.

```sh
printf 'FROM golang:1.27-trixie\nRUN apt-get update && apt-get install -y --no-install-recommends libvips-dev libvips-tools\n' \
  | docker build -t iiif-tiler-dev -
docker run --rm -u $(id -u):$(id -g) -e HOME=/tmp -e GOCACHE=/tmp/gocache \
  -v "$PWD":/src -v "$(go env GOMODCACHE)":/go/pkg/mod -w /src iiif-tiler-dev \
  sh -c 'go vet -tags vips ./... && go test -tags vips ./...'
```

The integration tests compare the output with the 1.x production job's output when the golden sources are fetched (see [testdata/golden/README.md](testdata/golden/README.md)); otherwise that test skips.

The S3-mode tests (build tags `vips,s3`) need a local S3-compatible server. `scripts/test-s3.sh` starts a throwaway SeaweedFS container with a read-write and a read-only identity from `testdata/s3/`, then runs the tests in the dev image. Extra arguments go to `go test`. Set `GOCACHE_DIR` to a host folder to keep the build cache between runs:

```sh
scripts/test-s3.sh
scripts/test-s3.sh -run TestS3EnvListFile -v
```
