# 03: Multi-image items with manifest and CSV metadata

**What to build:** Local mode processes a whole `Access` folder. Every image is tiled as in ticket 01, then one IIIF Presentation 2.x manifest and its satellite JSON files are written, using the title and description from the metadata CSV. The output matches the golden reference from ticket 02, except for the documented intended differences.

**Blocked by:** 01, 02

**Status:** ready-for-agent

## Scope

- Image discovery (D4): list the `Access` folder, filter by extension case-insensitively, skip dotfiles, sort by bytes, and number pages from 1.
- CSV (D5):
  - read `CSV_PATH/CSV_NAME` under `--src-dir` with `encoding/csv`, stripping a UTF-8 BOM
  - require an `identifier` header and take the first row where `identifier == I` (exact match, no trimming)
  - `title` becomes the manifest `label`
  - `description` becomes the manifest `description`, and is left out when empty
  - exit with an error if the header is missing or no row matches
- Keep each page's dimensions in memory (full and thumbnail width/height). The manifest is built once, after all images are done, and nothing is read back from `info.json` (D23).
- JSON writers, all using ordered structs, `SetEscapeHTML(false)`, a 2-space indent and a trailing newline (see ruby-reference.md §5):
  - `<P>/<I>/manifest.json`: the `ManifestOverride` layout. The thumbnail object has `@type: dctypes:Image`, `viewingDirection: left-to-right`, `viewingHint: individuals`, and a single sequence.
  - Canvas width and height are doubled when either side is under 1200, while the annotation resource keeps the real size (D12). The canvas thumbnail uses that canvas's own thumbnail height (D11).
  - `sequence/default.json`, `canvas/p{n}.json`, `annotation/p{n}.json`: each repeats its object with `"@context"` added as the last key, and nested objects get none (D14).
  - No `collection/top.json` (D13).
  - Ids are escaped per D15, and the JSON file paths come from the escaped ids.
- The CSV is copied to `<out-dir>/<DEST_PREFIX>/<COLLECTION_IDENTIFIER>/<CSV_NAME>` (D18).
- The source images are processed by the worker pool (D23, D24), with `WORKERS` defaulting to `runtime.NumCPU()`. Manifest order follows page number, not the order in which images finish.
- Logging (D26): at startup, the version and resolved config; then one line per image with its page number, dimensions, tile count and elapsed time.

## Acceptance criteria

- [ ] With the ticket-02 inputs (`testdata/golden/cache/src`, fetched by `testdata/golden/fetch.sh`; the test skips when the cache is missing), a test behind the `vips` build tag runs each sample item and checks the following against `testdata/golden/ruby/`:
  - `manifest.json`, `sequence/default.json`, and every `canvas/` and `annotation/` file are byte-identical to the golden files, except for the canvas thumbnail `height` (D11), which in the sample differs in `canvas/p2.json` of glink002121 and in the same canvas inside its `manifest.json` and `sequence/default.json`
  - the paths and dimensions of every derivative and tile equal the golden listing, minus zero-size tiles (D9), with edge tiles at the planned `xSize`×`ySize` where the golden listing has the 1px-smaller ImageMagick fit (D8)
  - every `info.json` equals the golden `@id`, `width` and `height`, in the D7 format
- [ ] Missing CSV, missing `identifier` header, no matching row, and an empty `Access` folder each exit non-zero with a distinct message (table test).
- [ ] With `WORKERS=1` and `WORKERS=8`, the JSON output is byte-identical.
- [ ] One corrupt image in a folder of three makes the job exit non-zero, and no manifest is written.
- [ ] Unit test: CSV values keep leading spaces; an empty `description` is left out of the manifest; `title` missing from the row gives `label: ""`.
- [ ] Unit test: an item id that needs escaping (for example containing a space) gives escaped `@id`s and JSON paths, and unescaped image/service URIs, as the gem does.
