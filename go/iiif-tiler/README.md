# iiif-tiler

Go rewrite of the Ruby `iiif_s3_docker` job. It produces IIIF Image API 2 level0 tiles, size derivatives and a compliant `info.json` for each image in one item's `Access` folder, plus a IIIF Presentation 2.x manifest with its satellite JSON. Design decisions and tickets are in [docs/](docs/README.md).

**Status:** tickets 01–03. Local mode is complete; S3 mode (ticket 04) is still to come.

## Usage (local mode)

Every setting can come from its environment variable (the Ruby job's contract) or a flag, and a flag wins.

```sh
COLLECTION_IDENTIFIER=harnesscoll \
ACCESS_DIR=harnesscoll/item001/Access/ \
DEST_PREFIX=federated \
DEST_URL=https://example.cloudfront.net \
CSV_PATH=harnesscoll CSV_NAME=metadata.csv \
./iiif-tiler --src-dir ./bucket-src --out-dir ./bucket-dest
```

This reads the title and description for `item001` from `./bucket-src/harnesscoll/metadata.csv`, tiles `./bucket-src/harnesscoll/item001/Access/*` into `./bucket-dest/federated/harnesscoll/tiles/item001-{n}/...`, then writes `./bucket-dest/federated/harnesscoll/item001/manifest.json` (plus `sequence/`, `canvas/` and `annotation/`) and copies the CSV to `./bucket-dest/federated/harnesscoll/metadata.csv`. Images are processed in parallel by `WORKERS` workers (default: the number of CPUs). The job exits non-zero, before tiling, if the CSV is missing, has no `identifier` column or no row for the item; and without writing a manifest if any image fails. Run `./iiif-tiler -h` for every flag.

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
