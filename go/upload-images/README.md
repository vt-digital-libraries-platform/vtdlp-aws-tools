# upload-images

Uploads the images in a local directory to a preservation bucket and an
access bucket, then points each record's `thumbnail_path` in DynamoDB at
the access copy. Each bucket builds its object key from a template. Files
are processed by a pool of `concurrency` goroutines, one file per job.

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

## Order of steps

Each file goes through three steps, in order:

1. **Preservation upload** to `preservation_bucket`.
2. **Access upload** to `access_bucket`. Skipped as `cancelled` if the
   preservation upload failed, so the two buckets don't drift apart.
3. **DynamoDB update.** Runs when the access upload didn't fail, including
   when it was `skip-identical`, so a re-run repairs a stale record.

If the access upload fails after the preservation upload succeeded, the
buckets differ until the next run. Nothing is rolled back. Re-running
fixes it: the preservation upload comes back `skip-identical`, and the
access upload and DynamoDB update are retried.

## Key templates

| Placeholder    | Value for `VTEC000004385_thumbnail.png`  |
|----------------|------------------------------------------|
| `{collection}` | `collection` from the config             |
| `{identifier}` | `VTEC000004385`                          |
| `{basename}`   | `VTEC000004385_thumbnail`                |
| `{filename}`   | `VTEC000004385_thumbnail.png`            |
| `{ext}`        | `png` (no dot, case as written)          |

An unknown placeholder is a config error.

`access_bucket.thumbnail_url_template` builds the URL stored in
`thumbnail_path`. It takes the placeholders above plus `{key}`, the
rendered access key, e.g. `https://<cloudfront-distribution-id>.cloudfront.net/{key}`.

## DynamoDB

The record is found by querying the `dynamodb.index` global secondary
index (default `Identifier`) of `dynamodb.table` for `{identifier}`.

| Record                                        | `ddb_action`   | What is done |
|-----------------------------------------------|----------------|--------------|
| `thumbnail_path` equals the URL               | `skip-current` | nothing |
| `thumbnail_path` missing, NULL or different   | `update`       | set `thumbnail_path` to the URL and `updatedAt` to now |
| no record, or more than one                   | `fail`         | nothing |
| `thumbnail_path` is not a string              | `fail`         | nothing |

URLs are compared exactly, including case. The update is an `UpdateItem`
on `id`, conditioned on the record still existing and `thumbnail_path`
still holding the value that was read. If someone changes or deletes the
record in between, the row fails and the record is left alone.

`updatedAt` is written in Amplify's format, e.g.
`2026-11-23T15:04:05.123Z`.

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

Each file succeeds or fails on its own, and nothing is rolled back. A
failed file is retried on the next run. A file that fails while
checking the bucket shows `fail`. One that fails during its writes keeps
its intended action (e.g. `rename-variant-and-upload`), and `steps_done`
shows how far it got. If a backup copy returns an error, the tool checks
whether the backup landed anyway; if it did, with the right bytes, it is
recorded as this run's backup and the file carries on.

## Uploads

- Uploads use the SDK's `transfermanager`. Files of `multipart_threshold_mb`
  MiB or more go up in parts of `part_size_mb` MiB.
- Each object gets a `Content-Type` based on its extension and a SHA-256
  checksum, which S3 verifies.
- The storage class is the bucket default (STANDARD).
- Buckets with dots in their name (e.g. `<dev-image-bucket>`)
  are addressed path-style.

## Dry run

`-dry-run` makes all the read calls: it lists folders, downloads objects
when it has to hash them, and queries DynamoDB. It writes nothing to S3 or
DynamoDB. Its report shows the action each row *would* take, including
every planned backup and record update. If the preservation upload would
fail, the access row shows `cancelled`.

## Report

A CSV is written to `output_dir`:
- `upload_<timestamp>.csv` for a normal run
- `upload_dryrun_<timestamp>.csv` for a dry run

The report is the run's undo log. The file is created when the run
starts. After each completed step (`backup`, `upload`, `delete-variant`,
`ddb`), the row's current state is appended and flushed, so a crash or
kill loses at most the step that was running. In such a file, the
**last** line for a `local_path` and `bucket` is that row's state. When
the run finishes, the file is replaced, using a rename, with one sorted
line per row. If the run stops with an error, the step lines are kept.

There is one row per file and bucket, preservation first, plus one
`skip-no-match` row for each file that wasn't selected.

| Column | Meaning |
|---|---|
| `local_path`, `bucket`, `key` | the file and where it goes |
| `action` | the S3 action; kept on failure, see above |
| `backup_key` | where the replaced object was backed up |
| `replaced_key` | the object that was backed up: `key`, or the case variant for `rename-variant-and-upload` |
| `replaced_md5` | MD5 of the replaced object, which is also what the backup holds |
| `backup_created` | `true` if this run made the backup, `false` if it reused one from an earlier run |
| `uploaded_md5` | MD5 of the bytes put at `key` |
| `steps_done` | completed steps, `;`-separated |
| `ddb_table` | the DynamoDB table, on rows whose record was checked |
| `ddb_action` | `update`, `skip-current` or `fail` |
| `old_thumbnail_state` | `missing`, `null` or `string` |
| `old_thumbnail_path` | the old value when it was a string |
| `old_updated_at` | the record's `updatedAt` before the update; empty if it had none |
| `new_thumbnail_path` | the URL set |
| `new_updated_at` | the `updatedAt` set |
| `error` | why the row failed |

The `ddb_*`, `old_*` and `new_thumbnail_path` columns are filled only on
access rows whose record was checked.

A DynamoDB failure keeps the row's S3 `action` (the upload did happen),
sets `ddb_action` to `fail` and puts the message in `error`.

The tool prints counts per S3 action and per `ddb_action`, then every row
with an error. Failed rows are counted under their intended action. It
exits 1 if any row has an error.

## Limitations

- **No CloudFront invalidation.** When `backup-and-replace` overwrites an
  access image at the same key, the URL doesn't change, so the record is
  left alone. CloudFront may serve the old image until its cache expires.
  The same applies to an access image restored at the same key by a
  rollback.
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
(`fakes3_test.go`) and fake DynamoDB table (`fakeddb_test.go`).
