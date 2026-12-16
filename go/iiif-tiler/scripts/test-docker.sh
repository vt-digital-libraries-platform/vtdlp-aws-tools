#!/bin/sh
# Smoke-tests the runtime image (ticket 05): --version, non-root user, no
# binaries beyond debian:trixie-slim's, image size, and local mode end to end
# on generated images in mounted folders. Test images are made with the vips
# CLI in the iiif-tiler-dev image (see README.md).
#
#   scripts/test-docker.sh [image]     # default iiif-tiler:2.0.0, built first
set -eu
cd "$(dirname "$0")/.."

image=${1:-iiif-tiler:2.0.0}
want_version=2.0.0
max_bytes=$((150 * 1000 * 1000))

if [ $# -eq 0 ]; then
  docker buildx build --load -t "$image" .
fi

fail() { echo "FAIL: $*" >&2; exit 1; }

work=$(mktemp -d)
cleanup() {
  # Local-mode output is owned by the image's user: remove it from a container.
  [ ! -d "$work/out" ] || docker run --rm -u 0 --entrypoint rm -v "$work":/work "$image" -rf /work/out
  rm -rf "$work"
}
trap cleanup EXIT INT TERM

# --version
got=$(docker run --rm "$image" --version)
[ "$got" = "iiif-tiler $want_version" ] || fail "--version printed '$got'"
echo "ok   --version: $got"

# Non-root user
uid=$(docker run --rm --entrypoint id "$image" -u)
[ "$uid" != 0 ] || fail "container runs as root"
echo "ok   runs as uid $uid"

# No executables beyond those debian:trixie-slim ships
list_bins='find /bin /sbin /usr/bin /usr/sbin /usr/local/bin -type f -o -type l | sort'
docker run --rm debian:trixie-slim sh -c "$list_bins" >"$work/slim-bins"
extra=$(docker run --rm --entrypoint sh "$image" -c "$list_bins" |
  comm -23 - "$work/slim-bins" | grep -vx /usr/local/bin/iiif-tiler || true)
[ -z "$extra" ] || fail "executables not in debian:trixie-slim: $extra"
echo "ok   no executables beyond debian:trixie-slim's"

# Uncompressed size: the sum of the image's layers
size=$(docker history "$image" --human=false --format '{{.Size}}' | awk '{s += $1} END {print s}')
[ "$size" -lt "$max_bytes" ] || fail "image is $size bytes, limit $max_bytes"
echo "ok   uncompressed size $size bytes ($((size / 1000000)) MB)"

# Local mode end to end, one image per input type, run as the image's user
mkdir -p "$work/src/smoke/item001/Access" "$work/out"
chmod 777 "$work/out"
printf 'identifier,title,description\nitem001,Smoke item,Generated images\n' >"$work/src/smoke/metadata.csv"
docker run --rm -u "$(id -u):$(id -g)" -v "$work/src/smoke/item001/Access":/a -w /a iiif-tiler-dev sh -ec '
  vips gaussnoise /tmp/n.v 1300 900
  vips cast /tmp/n.v /tmp/g.v uchar
  vips colourspace /tmp/g.v /tmp/rgb.v srgb
  vips copy /tmp/rgb.v p1.jpg
  vips copy /tmp/rgb.v p2.png
  vips copy /tmp/rgb.v p3.tif
  vips crop /tmp/rgb.v /tmp/small.v 0 0 300 200
  vips gifsave /tmp/small.v p4.gif
  vips icc_export /tmp/rgb.v p5.tif --output-profile cmyk'

docker run --rm \
  -e COLLECTION_IDENTIFIER=smoke -e ACCESS_DIR=smoke/item001/Access \
  -e DEST_PREFIX=federated -e DEST_URL=https://iiif.example.org \
  -e CSV_PATH=smoke -e CSV_NAME=metadata.csv \
  -v "$work/src":/src:ro -v "$work/out":/out \
  "$image" --src-dir /src --out-dir /out >"$work/log" 2>&1 || { cat "$work/log"; fail "local mode run"; }
grep -q "version=$want_version" "$work/log" || { cat "$work/log"; fail "startup log has no version=$want_version"; }

root="$work/out/federated/smoke"
for n in 1 2 3 4 5; do
  [ -s "$root/tiles/item001-$n/info.json" ] || fail "no info.json for page $n"
  [ -s "$root/tiles/item001-$n/full/full/0/default.jpg" ] || fail "no full-size image for page $n"
done
[ -s "$root/item001/manifest.json" ] || fail "no manifest.json"
[ -s "$root/metadata.csv" ] || fail "metadata CSV not copied"
grep -q '"Smoke item"' "$root/item001/manifest.json" || fail "manifest has no label"
# Page 5 is CMYK with an embedded profile: its output must be 3-band sRGB.
bands=$(docker run --rm -v "$root/tiles/item001-5":/t:ro iiif-tiler-dev vipsheader -f bands /t/full/full/0/default.jpg)
[ "$bands" = 3 ] || fail "CMYK page converted to $bands bands, want 3"
tiles=$(find "$root/tiles" -name default.jpg | wc -l)
echo "ok   local mode: 5 pages (JPEG, PNG, TIFF, GIF, CMYK TIFF), $tiles JPEGs, manifest and CSV written"
echo PASS
