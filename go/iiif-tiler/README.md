# iiif-tiler

Go rewrite of the Ruby `iiif_s3_docker` job. It produces IIIF Image API 2 level0 tiles, size derivatives and a compliant `info.json` for one item's `Access` folder. Design decisions and tickets are in [docs/](docs/README.md).

**Status:** ticket 01 only. Local mode tiles every image in the Access folder; the manifest, CSV metadata and S3 mode are still to come.

## Usage (local mode)

Every setting can come from its environment variable (the Ruby job's contract) or a flag, and a flag wins.

```sh
COLLECTION_IDENTIFIER=harnesscoll \
ACCESS_DIR=harnesscoll/item001/Access/ \
DEST_PREFIX=federated \
DEST_URL=https://example.cloudfront.net \
./iiif-tiler --src-dir ./bucket-src --out-dir ./bucket-dest
```

This reads `./bucket-src/harnesscoll/item001/Access/*` and writes `./bucket-dest/federated/harnesscoll/tiles/item001-{n}/...`. Run `./iiif-tiler -h` for every flag.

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
