# 04: S3 mode with a streaming worker pool

**What to build:** Without `--src-dir`/`--out-dir`, the job reads its sources from `AWS_SRC_BUCKET` and writes to `AWS_DEST_BUCKET`, using the same env-var contract as the Ruby job (D2). The S3 keys it writes are the same as what `createiiif.sh`'s `aws s3 sync` produced (D6). Each image is streamed through download, tiling, upload and cleanup, so local disk use stays around one image per worker (D23).

**Blocked by:** 03

**Status:** done

## Scope

- AWS SDK for Go v2 with the default credential chain and region taken from `AWS_REGION` (D22). The standard retryer is used, with no retry at the app level (D25).
- Put a storage interface between the pipeline and its I/O, with local and S3 implementations, so tickets 01 and 03 keep working unchanged. The interface needs: list the source prefix, fetch an object to a local file, put a local file or bytes to a key.
- Sources:
  - list `s3://$AWS_SRC_BUCKET/$ACCESS_DIR/`, keeping only direct children, with discovery rules per D4
  - fetch the CSV from `s3://$AWS_SRC_BUCKET/$CSV_PATH/$CSV_NAME`
- Each worker:
  1. downloads one image into its own temp dir
  2. tiles it
  3. uploads each output file as it is written, or the whole image directory once it's done, with a bounded number of concurrent uploads per worker
  4. deletes the source and output files
- After all pages finish, the manifest and satellite JSON are uploaded, then the CSV copy (D18).
- Key mapping: a local output path `<P>/...` becomes the key `<P without leading slash>/...` in `AWS_DEST_BUCKET`. That gives `$DEST_PREFIX/...`, the same as `aws s3 sync tmp/$DEST_PREFIX/ s3://$AWS_DEST_BUCKET/$DEST_PREFIX/`.
- Content-Type is `image/jpeg` for tiles and `application/json` for JSON. Uploads always overwrite (D19).
- The temp working dir comes from `TMPDIR`, defaulting to the OS temp dir, and is removed on exit, including on failure.
- Fail fast (D5): the first error cancels the context, stops outstanding work, and the process exits non-zero. Any partial output in S3 is left in place.

## Acceptance criteria

- [x] An integration test (build tags `vips` and `s3`) runs against a local S3-compatible endpoint (MinIO or similar, endpoint via env). It seeds the ticket-02 inputs, runs the job, and asserts:
  - the set of destination keys equals the local-mode output tree with `<out-dir>/` stripped
  - JSON objects are byte-identical to local-mode output
  - Content-Types are as specified
- [x] Peak temp-dir usage during a run of 3 images with `WORKERS=1` is about one image's sources and outputs, not three. Assert on the files present when each image starts.
- [x] A missing source prefix, a missing CSV object, or a denied PutObject exits non-zero with the bucket and key in the error.
- [x] Running the job twice against the same destination succeeds, and the second run overwrites.
- [x] No `aws` CLI is invoked anywhere.
- [x] An env file shaped like `env.list.example` from `iiif_s3_docker` works unchanged.

## Notes

- Downloads and uploads use plain `GetObject`/`PutObject`. `feature/s3/manager` (named in D22) isn't needed: sources are streamed to disk and outputs are well under the single-PUT limit, which keeps the dependencies to `config` and `s3`.
- The integration tests use SeaweedFS rather than MinIO, because MinIO no longer publishes its server image. `scripts/test-s3.sh` runs them.
- Peak temp-dir usage is checked in-process (`TestTempHoldsOneImageAtATime`, tag `vips`) with local stores. The pipeline is the same in both modes.
