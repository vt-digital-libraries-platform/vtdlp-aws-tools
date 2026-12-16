# 05: Docker image and release 2.0.0

**What to build:** A small, current, multi-arch container image that a drop-in AWS Batch job can run. It is released as `wlhunter/iiif_s3_tiling:2.0.0`.

**Blocked by:** 04

**Status:** done

## Scope

- `Dockerfile`, multi-stage (D21):
  - **Builder:** `golang:<current stable>-trixie` with `libvips-dev`, `CGO_ENABLED=1`. It builds `/out/iiif-tiler` with `-trimpath -ldflags "-s -w -X main.version=2.0.0"`.
  - **Runtime:** `debian:trixie-slim`, which installs only the libvips runtime library package (no `-dev`, no `-tools`) and `ca-certificates` using `--no-install-recommends`, then clears the apt lists.
  - The process runs as a non-root user, and `ENTRYPOINT ["/usr/local/bin/iiif-tiler"]` takes no arguments, so env vars drive it exactly as the Ruby `CMD` did.
  - Pin both base images by tag. Digests are optional and left to the maintainer.
- Multi-arch build instructions for `linux/amd64` and `linux/arm64` with `docker buildx` go in the README. Building and pushing is left to the maintainer.
- `README.md` for `go/iiif-tiler`, following the style of `iiif_s3_docker/readme.md`:
  - what the tool produces
  - environment variables and flags (D2, D3, `WORKERS`)
  - local mode
  - running the tests (`go test ./...`, `-tags vips`, `-tags vips,s3`)
  - a short **Differences from 1.x (Ruby)** section listing D7, D9, D11, D13, D16 and D17
  - that `info.json` is IIIF Image API 2 level0 compliant, so collections tiled with 2.0.0+ don't need `iiif-infoFile-modifier` run against them
- Batch notes in the README: suggested vCPU and memory starting points, how `WORKERS` relates to vCPUs, and the fact that the job role needs `s3:ListBucket`/`GetObject` on the source and `PutObject` on the destination.

## Acceptance criteria

- [x] `docker buildx build --platform linux/amd64,linux/arm64 .` succeeds.
- [x] The runtime image is under 150 MB uncompressed on amd64, and its size is recorded in the README.
- [x] `docker run --rm <image> --version` prints `iiif-tiler 2.0.0`, and the startup log line includes the version.
- [x] Inside the built image, local mode runs end to end on generated test images, with the source and out dirs mounted as volumes.
- [x] The container runs as a non-root user and has no shell tooling beyond what `debian:trixie-slim` ships.
- [x] The README documents every env var the Ruby job accepted, with the same names and meanings.

## Notes

- **libvips is built from source.** Debian's `libvips42t64` package depends on ImageMagick, poppler, OpenEXR, librsvg, HDF5 and more, which made the runtime image about 232 MB uncompressed. The builder compiles libvips 8.16.1 (trixie's version, pinned by checksum) with only JPEG, PNG (spng), TIFF, GIF (nsgif), lcms and highway support. The runtime image installs only the libraries that build links. It is 116 MB on amd64. D21 is updated.
- **BMP dropped.** libvips reads BMP only through ImageMagick, so `.bmp` is no longer an input type (D4 updated, `TestBMPIsNotAnImage`). This was agreed with the maintainer as the price of the size limit.
- **CA bundle copied, not installed.** The `ca-certificates` package depends on `openssl`, which adds the `openssl` and `c_rehash` binaries. The runtime copies `/etc/ssl/certs/ca-certificates.crt` from the builder instead, which is the file Go reads.
- **Image size** is measured as the sum of the image's layers (`docker history`). With the containerd image store, `docker image inspect`'s `Size` also counts the compressed blobs.
- **Checks:** `scripts/test-docker.sh` checks `--version`, the non-root user, that the image has no executables beyond `debian:trixie-slim`'s, the size, and local mode end to end on mounted folders, with JPEG, PNG, TIFF, GIF and a CMYK TIFF that exercises ICC conversion. `TestVersionFlag` (tag `vips`) covers `--version` without the image.
- The dev image recipe in the README now installs `libvips-tools` too, because the smoke script generates its images with the `vips` CLI.
