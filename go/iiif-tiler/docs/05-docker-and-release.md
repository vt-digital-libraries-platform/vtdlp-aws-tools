# 05: Docker image and release 2.0.0

**What to build:** A small, current, multi-arch container image that a drop-in AWS Batch job can run. It is released as `wlhunter/iiif_s3_tiling:2.0.0`.

**Blocked by:** 04

**Status:** ready-for-agent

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

- [ ] `docker buildx build --platform linux/amd64,linux/arm64 .` succeeds.
- [ ] The runtime image is under 150 MB uncompressed on amd64, and its size is recorded in the README.
- [ ] `docker run --rm <image> --version` prints `iiif-tiler 2.0.0`, and the startup log line includes the version.
- [ ] Inside the built image, local mode runs end to end on generated test images, with the source and out dirs mounted as volumes.
- [ ] The container runs as a non-root user and has no shell tooling beyond what `debian:trixie-slim` ships.
- [ ] The README documents every env var the Ruby job accepted, with the same names and meanings.
