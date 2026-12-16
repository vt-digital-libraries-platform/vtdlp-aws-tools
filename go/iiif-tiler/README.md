# iiif-tiler

Go rewrite of the Ruby `iiif_s3_docker` job. It produces IIIF Image API 2 level0 tiles, size derivatives and a compliant `info.json` for each image in one item's `Access` folder, plus a IIIF Presentation 2.x manifest with its satellite JSON. Design decisions and tickets are in [docs/](docs/README.md).

**Status:** tickets 01–04. Local and S3 modes are complete; the Docker image and release (ticket 05) are still to come.

## Usage

Every setting can come from its environment variable (the Ruby job's contract) or a flag, and a flag wins. Run `./iiif-tiler -h` for every flag.

### S3 mode

Without `--src-dir`/`--out-dir` the job reads from `AWS_SRC_BUCKET` and writes to `AWS_DEST_BUCKET`, with the same variables as the Ruby job:

```sh
AWS_REGION=us-east-1 \
AWS_SRC_BUCKET=<ingest bucket> AWS_DEST_BUCKET=<image bucket> \
COLLECTION_IDENTIFIER=harnesscoll \
ACCESS_DIR=harnesscoll/item001/Access \
DEST_PREFIX=federated \
DEST_URL=https://example.cloudfront.net \
CSV_PATH=harnesscoll CSV_NAME=metadata.csv \
./iiif-tiler
```

It lists the files directly under `s3://$AWS_SRC_BUCKET/$ACCESS_DIR/`, reads the CSV from `s3://$AWS_SRC_BUCKET/$CSV_PATH/$CSV_NAME`, and writes the same keys `aws s3 sync tmp/$DEST_PREFIX/ s3://$AWS_DEST_BUCKET/$DEST_PREFIX/` did, overwriting what is there. Credentials come from the default AWS chain (the Batch job role). Each worker downloads one image into a temp folder under `TMPDIR`, tiles it, uploads the output (`info.json` last) and deletes it, so disk use stays around one image per worker. The temp folder is removed when the job ends. The first failure stops the job with a non-zero exit, naming the bucket and key; output already uploaded is left in place, and a re-run overwrites it.

### Local mode

```sh
COLLECTION_IDENTIFIER=harnesscoll \
ACCESS_DIR=harnesscoll/item001/Access/ \
DEST_PREFIX=federated \
DEST_URL=https://example.cloudfront.net \
CSV_PATH=harnesscoll CSV_NAME=metadata.csv \
./iiif-tiler --src-dir ./bucket-src --out-dir ./bucket-dest
```

This reads the title and description for `item001` from `./bucket-src/harnesscoll/metadata.csv`, tiles `./bucket-src/harnesscoll/item001/Access/*` into `./bucket-dest/federated/harnesscoll/tiles/item001-{n}/...`, then writes `./bucket-dest/federated/harnesscoll/item001/manifest.json` (plus `sequence/`, `canvas/` and `annotation/`) and copies the CSV to `./bucket-dest/federated/harnesscoll/metadata.csv`. Images are processed in parallel by `WORKERS` workers (default: the number of CPUs). The job exits non-zero, before tiling, if the CSV is missing, has no `identifier` column or no row for the item; and without writing a manifest if any image fails. Local mode goes through the same temp-folder pipeline as S3 mode.

The integration tests compare the output with the production Ruby job's when the golden sources are fetched (see [testdata/golden/README.md](testdata/golden/README.md)); otherwise that test skips.

## Building and testing

The binary needs libvips 8.16 (Debian trixie) through CGO, using `github.com/cshum/vipsgen/vips816`. The pure logic in `internal/iiif` builds and tests without libvips:

```sh
go test ./internal/iiif/
```

To run the full build, vet and the libvips integration tests (build tag `vips`) without installing libvips locally, build a dev image once and run the tests in it:

```sh
printf 'FROM golang:1.27-trixie\nRUN apt-get update && apt-get install -y --no-install-recommends libvips-dev\n' \
  | docker build -t iiif-tiler-dev -
docker run --rm -u $(id -u):$(id -g) -e HOME=/tmp -e GOCACHE=/tmp/gocache \
  -v "$PWD":/src -v "$(go env GOMODCACHE)":/go/pkg/mod -w /src iiif-tiler-dev \
  sh -c 'go vet -tags vips ./... && go test -tags vips ./...'
```

The S3-mode tests (build tags `vips,s3`) need a local S3-compatible server. `scripts/test-s3.sh` starts a throwaway SeaweedFS container, with a read-write and a read-only identity from `testdata/s3/`, and runs them in the dev image; extra arguments go to `go test`. Set `GOCACHE_DIR` to a host folder to keep the build cache between runs:

```sh
scripts/test-s3.sh
scripts/test-s3.sh -run TestS3EnvListFile -v
```
