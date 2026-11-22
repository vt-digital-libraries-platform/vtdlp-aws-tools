# upload-images

Uploads the images in a local directory to one or more S3 targets. Each
target builds its object key from a template. Files are uploaded by a pool
of `concurrency` goroutines, with one job per (file, target) pair.

```
go build -o upload-images .
./upload-images -config config.yaml -dry-run   # check first
./upload-images -config config.yaml
```

## What gets uploaded

Only the top level of `source_dir` is read; subdirectories are not searched.
A file is uploaded when both of these hold:

- its extension is in `extensions` (case-insensitive), and
- its name without the extension matches `identifier_pattern`.

The pattern's first capture group becomes `{identifier}`. Other regular
files appear in the report as `skip-no-match`. Directories and dotfiles
are ignored. Local files are only read, never changed.

## Key templates

| Placeholder    | Value for `VTEC000004385_thumbnail.png`  |
|----------------|------------------------------------------|
| `{collection}` | `collection` from the config             |
| `{identifier}` | `VTEC000004385`                          |
| `{basename}`   | `VTEC000004385_thumbnail`                |
| `{filename}`   | `VTEC000004385_thumbnail.png`            |
| `{ext}`        | `png` (no dot, case as written)          |

An unknown placeholder is a config error.

## What happens at each key

Before uploading, the tool lists the key's "folder". It then looks for an
object whose name equals the key **ignoring case**. Objects with the same
name but another extension, such as an existing `…_thumbnail.jpg`, don't
count as a match and are left alone.

| Existing object                         | Action                      | What is done |
|-----------------------------------------|-----------------------------|--------------|
| none                                    | `upload`                    | upload |
| exact key, same bytes                   | `skip-identical`            | nothing |
| exact key, different bytes              | `backup-and-replace`        | copy it to `<name>_backup<ext>`, then upload over it |
| key differing only in case              | `rename-variant-and-upload` | copy it to *its own* `<name>_backup<ext>`, upload at the exact key, then delete the variant |
| more than one case-insensitive match    | `fail`                      | nothing |

Rules for backups:

- A backup copy never overwrites anything. If a `_backup` object already
  exists (also matched ignoring case), what happens depends on its bytes:
  - **The same bytes** as the object being backed up: an earlier run was
    interrupted after the backup was made. The existing backup is reused,
    so re-running is safe.
  - **Different bytes:** the file fails and nothing is written.
- Bytes are compared by MD5. The tool uses the object's ETag when it is a
  plain MD5. For multipart ETags (`…-N`) it downloads the object and
  hashes it.

Each (file, target) pair succeeds or fails on its own, and nothing is
rolled back. A failed pair is retried on the next run.

## Uploads

- Uploads use the SDK's `transfermanager`. Files of `multipart_threshold_mb`
  MiB or more go up in parts of `part_size_mb` MiB.
- Each object gets a `Content-Type` based on its extension and a SHA-256
  checksum, which S3 verifies.
- The storage class is the bucket default (STANDARD).
- Buckets with dots in their name (e.g. `<dev-image-bucket>`)
  are addressed path-style.

## Dry run

`-dry-run` makes all the read calls: it lists folders and downloads objects
when it has to hash them. It writes nothing. Its report shows the action
each pair *would* take, including every planned backup.

## Report

A CSV is written to `output_dir`:
- `upload_<timestamp>.csv` for a normal run
- `upload_dryrun_<timestamp>.csv` for a dry run

Columns: `local_path, bucket, key, action, backup_key, error`.

The tool prints counts per action and every failure. It exits 1 if any pair
failed.

## Limitations

- **Case-insensitive matching covers the file name only.** S3 prefixes are
  case-sensitive, so the folder part of the key has to match exactly.
  `…/3d/X.png` and `…/3D/x.png` are treated as different keys.
- **Some ETags aren't MD5s.** Objects encrypted with SSE-KMS or SSE-C look
  like plain MD5 ETags but aren't. Identical bytes then compare as
  different, which causes a needless backup or a backup-exists failure.
  Both target buckets use SSE-S3 (AES256), which is unaffected.
- **No objects over 5 GiB.** Backups use a single `CopyObject`, which is
  limited to 5 GiB.

## Tests

`go test -race ./...`. The tests run against an in-memory fake S3
(`fakes3_test.go`).
