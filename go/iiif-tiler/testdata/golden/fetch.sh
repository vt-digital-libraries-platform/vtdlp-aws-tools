#!/bin/bash
# Fetches the golden reference: source images for a sample of items from the
# ingest bucket, and the output the production Ruby job
# (wlhunter/iiif_s3_tiling:stable) wrote for them in the image bucket.
# See README.md in this directory.
#
# Usage, from go/iiif-tiler:
#   testdata/golden/fetch.sh            # sources into cache/ and refresh ruby/
#   testdata/golden/fetch.sh --sources  # sources into cache/ only
#
# Needs the aws CLI with read access to both buckets, python3 and
# ImageMagick (identify). Bucket names are not committed: put them in
# testdata/golden/fetch.env (gitignored) or the environment:
#   SRC_BUCKET=...   bucket holding <PREFIX>/<item>/Access/*.tif
#   REF_BUCKET=...   bucket the Ruby job wrote <PREFIX>/... to
set -euo pipefail

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
[[ -f "$SCRIPT_DIR/fetch.env" ]] && . "$SCRIPT_DIR/fetch.env"
: "${SRC_BUCKET:?set SRC_BUCKET (see fetch.sh header)}"
: "${REF_BUCKET:?set REF_BUCKET (see fetch.sh header)}"

PREFIX=federated/glink
ITEMS=(glink002091 glink002121 glink002128)
PLACEHOLDER_URL=https://example.cloudfront.net
CSV_NAME=golden_metadata.csv

CACHE="$SCRIPT_DIR/cache/src"
OUT="$SCRIPT_DIR/ruby"
shopt -s nullglob

for item in "${ITEMS[@]}"; do
  aws s3 sync --only-show-errors --delete "s3://$SRC_BUCKET/$PREFIX/$item/Access/" "$CACHE/$PREFIX/$item/Access/"
done

# The committed CSV goes beside the item folders, where --csv-path finds it.
copy_csv() { [[ -f "$OUT/$CSV_NAME" ]] && cp "$OUT/$CSV_NAME" "$CACHE/$PREFIX/$CSV_NAME"; return 0; }

if [[ "${1:-}" == --sources ]]; then
  copy_csv
  echo "Sources in $CACHE"
  exit 0
fi

STAGE=$(mktemp -d)
trap 'rm -rf "$STAGE"' EXIT
RAW="$STAGE/raw"
NEW="$STAGE/ruby"

for item in "${ITEMS[@]}"; do
  aws s3 cp --only-show-errors --recursive "s3://$REF_BUCKET/$PREFIX/$item/" "$RAW/$PREFIX/$item/"
  canvases=("$RAW/$PREFIX/$item/canvas/"p*.json)
  for n in $(seq 1 "${#canvases[@]}"); do
    aws s3 cp --only-show-errors --recursive "s3://$REF_BUCKET/$PREFIX/tiles/$item-$n/" "$RAW/$PREFIX/tiles/$item-$n/"
  done
done
aws s3 cp --only-show-errors "s3://$REF_BUCKET/$PREFIX/collection/top.json" "$RAW/$PREFIX/collection/top.json"

# The base URL the job ran with is the manifest @id minus its path.
REAL_URL=$(python3 -c 'import json,sys; i=json.load(open(sys.argv[1]))["@id"]; print(i[:i.index("/"+sys.argv[2]+"/")])' \
  "$RAW/$PREFIX/${ITEMS[0]}/manifest.json" "$PREFIX/${ITEMS[0]}")

mkdir -p "$NEW"
(
  cd "$RAW"
  find . -name '*.json' | LC_ALL=C sort | while read -r f; do
    mkdir -p "$NEW/$(dirname "$f")"
    # Plain text replacement keeps the Ruby pretty-printing byte for byte.
    python3 -c 'import sys; d=open(sys.argv[1],"rb").read(); open(sys.argv[2],"wb").write(d.replace(sys.argv[3].encode(),sys.argv[4].encode()))' \
      "$f" "$NEW/$f" "$REAL_URL" "$PLACEHOLDER_URL"
  done
  find . -name '*.jpg' | LC_ALL=C sort | while read -r f; do
    dims=$(identify -format '%wx%h' "$f")
    printf '%s %s\n' "${f#./}" "$dims"
  done > "$NEW/jpegs.txt"
  for item in "${ITEMS[@]}"; do
    srcs=("$CACHE/$PREFIX/$item/Access/"*)
    (( ${#srcs[@]} > 0 )) || { echo "no sources for $item in $CACHE" >&2; exit 1; }
    for src in "${srcs[@]}"; do
      info=$(identify -format '%wx%h %m depth=%z' "$src[0]" 2>/dev/null)
      printf '%s/%s/Access/%s %s\n' "$PREFIX" "$item" "$(basename "$src")" "$info"
    done
  done > "$NEW/sources.txt"
)

# The metadata CSVs in the buckets have been edited since the reference run,
# so the CSV is rebuilt from the reference manifests' label and description:
# the only CSV fields the job uses. A non-matching row comes first.
python3 - "$NEW/$PREFIX" "$NEW/$CSV_NAME" "${ITEMS[@]}" <<'PY'
import csv, json, sys
root, dest, items = sys.argv[1], sys.argv[2], sys.argv[3:]
with open(dest, "w", newline="", encoding="utf-8") as f:
    w = csv.writer(f, lineterminator="\n")
    w.writerow(["identifier", "title", "description"])
    w.writerow(["glink000000", "Not this one", "Wrong row"])
    for item in items:
        m = json.load(open(f"{root}/{item}/manifest.json", encoding="utf-8"))
        w.writerow([item, m["label"], m.get("description", "")])
PY

# Check before ruby/ is touched, so a leak never lands in the working tree.
if grep -rqF -e "$REAL_URL" -e "$SRC_BUCKET" -e "$REF_BUCKET" "$NEW"; then
  echo "real host or bucket name left in the output; ruby/ not changed" >&2
  exit 1
fi
rm -rf "$OUT"
cp -r "$NEW" "$OUT"
copy_csv
echo "Wrote $OUT"
