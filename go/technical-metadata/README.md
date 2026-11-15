# techmeta

Extracts technical metadata from still-image originals (TIFF) for ingest. It reads only the bytes that hold IFDs and tag values, never the image data, except to compute a full-file checksum.

## Usage

```sh
go build -o techmeta .
./techmeta run [-o DIR] [-workers N] <path>...
```

`run` writes these files to `DIR` (default `./technical_metadata/`):

- `technical_metadata.csv`: one row per file, using the 63-column schema in `schema.go` (`SchemaVersion`). Columns that aren't implemented yet, or that the file doesn't record, are left blank.
- `errors.jsonl`: one JSON object per file that couldn't be processed (`key`, `file_name`, `location`, `error`).

A failure on one file doesn't stop the run. The process exits non-zero if any file failed.

Output rows are sorted by file key and duplicate inputs are dropped, so the output doesn't depend on `-workers`.

## Layout

- `internal/tiff`: a TIFF/IFD parser over `io.ReaderAt`. It handles both byte orders, IFDs anywhere in the file (Phase One keeps IFD0 at the end), and the EXIF sub-IFD.
- `extract.go`: maps the parsed tags to schema columns.
- `run.go`: input resolution and the goroutine worker pool.
- `output.go`: the CSV and `errors.jsonl` writers.

## Tests

```sh
git lfs pull   # fetches testdata/*.tif
go test ./...
```

The fixtures are the two glink example originals, stored with Git LFS:

- `testdata/glink001001001.tif`: Phase One / Capture One, IFD0 at the end of the file
- `testdata/glink002096001.tif`: i2s / Photoshop, IFD0 at offset 8

`testdata/reference.csv` holds their rows from the hand-built glink `technical_metadata.csv`. Tests that need the TIFFs are skipped when LFS hasn't fetched them.
