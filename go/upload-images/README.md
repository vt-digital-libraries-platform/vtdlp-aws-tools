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
buckets differ until the next run. Nothing is rolled back automatically
(see [Rollback](#rollback) to undo a run by hand). Re-running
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
kill loses at most the step that was running. A line is also written
just before a row's first S3 write and just before its record update,
with `steps_done` as it stands; it carries the MD5s, record id and
`new_updated_at` that rollback needs, so a write whose step line was
lost can still be undone. In such a file, the **last** line for a
`local_path` and `bucket` is that row's state. When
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
| `ddb_record_id` | the record's `id`, once it was found |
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

## Rollback

```
./upload-images -config config.yaml -rollback output/upload_<ts>.csv -dry-run   # check first
./upload-images -config config.yaml -rollback output/upload_<ts>.csv
```

This undoes one run: the preservation bucket, the access bucket and the
records it touched go back to how they were before it. The run's report
is the undo log. The preservation bucket isn't versioned and the table
has no point-in-time recovery, so the report is the only record of what
to undo. A report left by a killed run works too, since its last line
for each row shows how far that row got.

The bucket and table names come from the config. Rollback refuses:

- dry-run reports
- reports from before the report recorded what rollback needs (no
  `steps_done`, `replaced_md5`, `ddb_record_id` and so on)
- reports whose buckets or table aren't the config's
- configs whose preservation and access buckets are the same

A malformed last line (one being written when the run was killed) is
ignored.

### What is undone

Each file is undone in the reverse of forward order: **the record, then
the access object, then the preservation object**. If one of these fails,
the file's later ones are `cancelled`, so a record never points at a
missing object.

Rollback goes by what the objects hold now, not only by `steps_done`, so
a write that landed but whose step line was lost is undone too:

| Forward action | Rollback |
|---|---|
| `upload` | delete `key` if it holds the uploaded bytes |
| `backup-and-replace` | if `key` holds the uploaded bytes, copy the backup back to it |
| `rename-variant-and-upload` | if `replaced_key` is gone, copy the backup back to it; delete `key` if it holds the uploaded bytes |
| anything else | nothing |

A backup is deleted only if this run made it (`backup_created`) and the
original is back in place, so it is never the last copy.

The record's `thumbnail_path` is put back exactly: removed if it was
missing, NULL if it was NULL, the old string otherwise. `updatedAt` is
set back to `old_updated_at`, or removed if that is empty. A record is
rolled back if it holds the `thumbnail_path` and `updatedAt` the run
wrote, whether or not the `ddb` step line was written. If it holds the
old values and the `ddb` step was recorded, it shows
`skip-already-reverted`; if it was not recorded, the write never landed
and the row shows `nothing`.

### Drift

Before writing, rollback reads each object and the record, and checks
that each holds either what the run left there or what was there before
it: `uploaded_md5` or `replaced_md5` at the keys, `replaced_md5` in the
backup, and for the record the `thumbnail_path` and `updatedAt` the run
wrote or the ones it replaced. If one holds anything else, because
something changed it since, the row fails and nothing there is
overwritten. Deletes are not conditional, so a change in the moment
between the check and the delete is not caught. The record update is also
conditioned on those values.

If several runs need undoing, roll back the newest first. Drift checks
refuse anything a later run changed.

### Re-running

An interrupted rollback can be run again. Rows it already undid show
`skip-already-reverted`: an uploaded key that is gone, a key that holds
the replaced bytes again, a record that holds its old values.

### Running it

- `-dry-run` makes only the read calls and reports the planned actions.
- A live run first prints the planned counts and asks for `y`. `-yes`
  skips the question.
- The report goes to `output_dir` as `rollback_<timestamp>.csv`
  (`rollback_dryrun_<timestamp>.csv` for a dry run), with columns
  `local_path, bucket, key, forward_action, s3_rollback, s3_writes,
  ddb_rollback, error`. `s3_rollback` and `ddb_rollback` are `revert`,
  `skip-already-reverted`, `nothing`, `cancelled` or `fail`. `s3_writes`
  lists the writes done (or planned).
- Counts and failing rows are printed. It exits 1 if any row failed.
- Files are rolled back by `concurrency` goroutines, one file per job.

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
