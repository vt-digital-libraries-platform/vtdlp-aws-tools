# techmeta

Extracts technical metadata from still-image originals (TIFF) for ingest, from local disk or S3. It reads only the bytes that hold IFDs and tag values, never the image data, except when a full-file checksum is needed (see [Checksums](#checksums)).

## Usage

```sh
go build -o techmeta .
./techmeta run [-o DIR] [-workers N] [-sha1] [-region R] \
    [-s3-concurrency N] [-hash-concurrency N] <path|s3://bucket/key>...
```

`s3://bucket/key` inputs work wherever local paths do. AWS credentials and the region come from the usual AWS environment/profile; `-region` overrides the region. No S3 client is created unless an input is an `s3://` URI.

`run` writes these files to `DIR` (default `./technical_metadata/`):

- `technical_metadata.csv`: one row per file, using the 63-column schema in `schema.go` (`SchemaVersion`). Columns that aren't implemented yet, or that the file doesn't record, are left blank.
- `errors.jsonl`: one JSON object per file that couldn't be processed (`key`, `file_name`, `location`, `error`).

A failure on one file doesn't stop the run. The process exits non-zero if any file failed.

Output rows are sorted by file key and duplicate inputs are dropped, so the output doesn't depend on `-workers`.

## S3 reads

Each S3 object gets one `HeadObject` call (checksum mode enabled), which supplies the size, ETag, last-modified time and CRC64NVME. After that the parser reads through ranged `GetObject` calls, in 64 KiB blocks with a per-file block cache (adjacent missing blocks are fetched together). For the glink fixtures, that comes to 3 GETs and 140 KB of a 79 MB Phase One file, and 2 GETs and 113 KB of a 371 MB i2s file. Every GET sends `If-Match` with the HEAD's ETag, so an object replaced mid-run fails rather than mixing two versions.

## Checksums

| Column / field | Local file | S3, single-part upload | S3, multipart upload (`-N` ETag) |
|---|---|---|---|
| `md5_checksum` | streamed | the ETag | streamed |
| `s3_crc64nvme_checksum` | blank | from HEAD (base64; blank if S3 has none) | same |
| `s3_uri` | blank | the input URI | same |
| SHA1 (`-sha1`) | streamed | streamed | streamed |

The `-N` suffix on the ETag, not the object size, decides whether the ETag is the MD5. An ETag that isn't 32 hex digits is also streamed. Streaming happens in memory (nothing is written to disk, so it fits within Lambda's `/tmp`), and a file is read at most once however many digests it needs. When `-sha1` streams an object whose ETag is an MD5, the streamed MD5 is used, and a mismatch with the ETag is recorded as a warning.

SHA1, the ETag and the S3 last-modified time have no CSV column. They go in the record's JSONL-only fields (`sha1_checksum`, `s3_etag`, `s3_last_modified`), which the JSONL output (#9) will write.

Concurrency has two separate limits: `-s3-concurrency` (default 32) bounds HEAD and ranged-GET requests in flight, and `-hash-concurrency` (default 4) bounds full-file checksum reads, local or S3. A whole-object streaming GET counts against the hashing limit, not the S3 limit, because it lasts as long as the hash does. Each file's metadata reads happen one at a time, so S3 requests in flight are also capped by `-workers`. For S3-heavy runs, raise `-workers` to make use of `-s3-concurrency`.

## Capture-device columns

These are filled from IFD0 (Make, Model, Software, DateTime), the EXIF IFD, and the XMP `aux:Firmware` and `aux:ImageNumber` properties (Phase One records those only in XMP). Tags a file lacks leave their columns blank.

- **Model:** i2s writes `SupraScan Quartz A0 [SN: ] - Quartz HD [SN: 400203]`. The `[SN: …]` parts and the head after ` - ` are dropped. The head comes from `UniqueCameraModel` (50708) and goes in `camera_head_sensor_unit`.
- **Serial:** `BodySerialNumber` (42033). If that's missing, `CameraSerialNumber` (50735) is used, followed by the head it belongs to (`400203 (Quartz HD head)`). `LocalizedCameraModel` (50709) is a JSONL-only field (`localized_camera_model`).
- **Software:** if the EXIF IFD has its own `Software` tag (i2s puts the capture application there), that tag is `capture_software`, prefixed with the first word of Make, and IFD0 `Software` is `post_processing_software`. Otherwise IFD0 `Software` is the capture software and the file counts as exported directly from it.
- **Original capture dimensions:** the EXIF IFD's own `ImageWidth`, `ImageLength` and `XResolution` (i2s).
- **Formats:** exposure is `1/3 s` for exact reciprocals and `0.4 s` otherwise; aperture is `f/8`; dates are `2025-11-14T02:08:53`, followed by the EXIF `OffsetTime*` value or ` (no time zone)`. Sensor pixel pitch and reproduction ratio are derived from `FocalPlaneXResolution` and the output ppi.
- **Values the files don't hold:** scanning-guide values in the glink reference, such as i2s firmware 0.02, the 135 mm lens, "Not recorded" placeholders and the expanded Phase One model name, are left blank for the collection config (#10). `exif_test.go` lists these differences from `reference.csv`.

## XMP, Photoshop resource and ICC profile columns

- **ICC profile** (IFD0 tag 34675): `icc_profile` and `icc_profile_copyright_string` come from the profile's `desc` and `cprt` tags. Both ICC v2 (`desc`/`text`) and v4 (`mluc`, English record preferred) types are read. The profile's size goes in the JSONL-only field `icc_profile_size_bytes`. The two glink device types embed different copies of Adobe RGB (1998): 560 bytes and "Copyright 2000" for Phase One, 544 bytes and "(c) 1998" for i2s.
- **EXIF color space:** `ColorSpace` (40961) as `65535 (Uncalibrated)`. If the file has an EXIF IFD without that tag, the column is `(not set)`, as in the glink reference. With no EXIF IFD, it's blank.
- **XMP** (tag 700):
  - `photoshop:ColorMode` gives `photoshop_color_mode` (`3 (RGB)`).
  - `xmpMM:DocumentID` gives `photoshop_document_id`.
  - `xmp:ModifyDate`, when present, replaces the TIFF `DateTime` in `last_modified_date_time`. It is kept as written (`2026-03-28T06:59:30-04:00`), with ` (no time zone)` added when it has no zone.
  - JSONL-only fields: `xmp_modify_date` (raw), `creator_tool` (`xmp:CreatorTool`), `xmp_derived_from` (`xmpMM:DerivedFrom`'s `stRef:documentID`) and `xmp_history`. `xmp_history` is the `xmpMM:History` events as `<action> <when> <agent>`, joined by `; `.
  - Struct and history fields can be written as attributes or as child elements.
- **Photoshop image resources** (tag 34377, `8BIM` blocks): the slices group name (resource 1050, version-6 layout) is the document name Photoshop recorded. For i2s scans that is the original capture file name (`lgpst…`). It goes in `original_capture_file_name` unless it equals the file's own name without its extension.

These blocks are ordinary IFD0 tag values, so on S3 they come through the same ranged reads as the other tags. A file without one of the blocks, or with a block that is truncated or not in the expected format, gets blank columns rather than an error.

## Layout

- `internal/tiff`: a TIFF/IFD parser over `io.ReaderAt`. It handles both byte orders, IFDs anywhere in the file (Phase One keeps IFD0 at the end), and the EXIF sub-IFD.
- `source.go`: the `source` interface (random reads plus one full stream), local files, and streaming checksums.
- `source_s3.go`: the S3 source (HEAD, then ranged GETs through a block cache) and the ETag-as-MD5 rule.
- `internal/xmp`: reads simple XMP properties, structs (`Struct`) and `xmpMM:History` events (attribute or element form) from the tag-700 packet.
- `internal/icc`: reads an ICC profile's size, description and copyright.
- `internal/psir`: splits Photoshop image resources (`8BIM`) and reads the slices group name.
- `extract.go`: maps the parsed baseline tags to schema columns.
- `exif.go`: maps IFD0, the EXIF IFD and XMP `aux:` properties to the capture-device columns (see [Capture-device columns](#capture-device-columns)).
- `profile.go`: maps the ICC profile, EXIF color space, XMP and Photoshop resources to their columns (see [XMP, Photoshop resource and ICC profile columns](#xmp-photoshop-resource-and-icc-profile-columns)).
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

S3 tests use an in-memory fake S3 (`fakes3_test.go`, the same pattern as `flatten-collection`). It serves the fixtures from disk, honours `Range` and `If-Match`, and counts requests and bytes served.

`testdata/reference.csv` holds their rows from the hand-built glink `technical_metadata.csv`. Tests that need the TIFFs are skipped when LFS hasn't fetched them.
