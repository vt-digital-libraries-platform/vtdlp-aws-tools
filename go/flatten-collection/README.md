# flatten-collection

Flattens a collection's media backup, and expands it back. The backup can
be on the local filesystem or in AWS S3.

A backup rooted at `root_path` is shaped like:

```
<root>/<identifier>/Access/<file>.tif
```

Two subcommands:

- `flatten` — moves every matching file up to `<root>/<file>.tif`, then
  removes each `Access/` and `<identifier>/` directory left empty. Top-level
  directories with no `Access/` (e.g. `targets/`, `ingest_results/`) and
  non-matching files are left alone. Records each move in a manifest file in
  the root.
- `expand` — the reverse: moves each matching root file back into
  `<identifier>/Access/`. Files listed in the manifest go back to their
  exact original path; others get their `<identifier>` from
  `identifier_pattern`. Restored entries are dropped from the manifest, and
  the manifest is deleted once it's empty.

Files are moved by a pool of `concurrency` goroutines. Neither command
overwrites an existing file: a name collision is reported as an error and
that file is left where it was.

## Local and S3 backups

`root_path` picks the backend:

- A directory path: files are moved with `os.Rename` (no copying).
- An `s3://bucket/prefix` URL: S3 has no rename, so each file is moved with
  `CopyObject` then `DeleteObject`. The copy is conditional (`If-None-Match:
  *`), so S3 itself refuses to overwrite an existing key, and it keeps the
  object's metadata, tags and storage class. Objects over 5 GiB are copied
  with a multipart upload (`UploadPartCopy`), which keeps metadata and
  storage class but not tags. Objects in Glacier Flexible Retrieval or Deep
  Archive must be restored before they can be copied.

  S3 "directories" are just key prefixes, so they vanish once their last
  object is moved. Zero-byte folder markers (`<identifier>/`,
  `<identifier>/Access/`, as made by the S3 console) are treated as the
  directory and deleted with it. The manifest is an object in the root
  prefix.

  Credentials come from the standard AWS chain (environment, `AWS_PROFILE`,
  SSO, instance role). The caller needs `s3:ListBucket` on the bucket and
  `s3:GetObject`, `s3:PutObject` and `s3:DeleteObject` on the prefix.

## Build

```
go build -o flatten-collection .
```

## Config

Both commands take `-config config.yaml` (default `config.yaml`):

```yaml
# Substituted for {collection_identifier} in root_path.
collection_identifier: glink

# A local directory, or an s3://bucket/prefix URL.
root_path: ~/dev/dlp/assets/{collection_identifier}/media
# root_path: s3://my-bucket/backups/{collection_identifier}

region: us-east-1       # S3 only; default from the AWS environment/profile

subdir: Access          # default Access
extensions: [.tif]      # case-insensitive; default [.tif]
concurrency: 16         # default 16
manifest_file: flatten_manifest.json

# expand only, for files not in the manifest: matched against the file name
# without its extension; capture group 1 is the identifier.
# glink001001003 -> glink001001. Empty means the whole name is the identifier.
identifier_pattern: '^(.+)\d{3}$'
```

## Usage

```
flatten-collection flatten [-config config.yaml] [-collection_identifier ID] [-root_path PATH|s3://...] [-dry_run] [-v]
flatten-collection expand  [-config config.yaml] [-collection_identifier ID] [-root_path PATH|s3://...] [-dry_run] [-v]
```

- `-collection_identifier` overrides the config value, so one config serves
  every collection.
- `-root_path` overrides the config value, e.g. to run the same config
  against S3: `-root_path 's3://my-bucket/backups/{collection_identifier}'`.
- `-dry_run` checks every move (including collisions) without changing
  anything.
- `-v` prints each file moved and directory removed.

The process exits non-zero if any file could not be moved.

## Test

```
go test ./...
```

Every scenario runs against both a temporary directory and an in-memory fake
S3 client, so the tests need no AWS access.
