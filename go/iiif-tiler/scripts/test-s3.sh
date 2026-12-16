#!/bin/sh
# Runs the S3-mode integration tests (build tags vips,s3) against a throwaway
# SeaweedFS S3 server, inside the iiif-tiler-dev image (see README.md).
# Extra arguments are passed to `go test`, e.g. scripts/test-s3.sh -run EnvList
set -eu
cd "$(dirname "$0")/.."

name=iiif-tiler-s3test-$$
cleanup() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker network rm "$name" >/dev/null 2>&1 || true
}
trap cleanup EXIT INT TERM

docker network create "$name" >/dev/null
docker run -d --rm --name "$name" --network "$name" \
  -v "$PWD/testdata/s3/seaweedfs-identities.json:/etc/seaweedfs/s3.json:ro" \
  chrislusf/seaweedfs:4.58 server -dir=/data -s3 -s3.config=/etc/seaweedfs/s3.json >/dev/null

echo "waiting for SeaweedFS S3 on $name:8333"
i=0
until docker run --rm --network "$name" curlimages/curl:8.17.0 -s -o /dev/null "http://$name:8333/" 2>/dev/null; do
  i=$((i + 1))
  [ "$i" -lt 60 ] || { docker logs "$name"; exit 1; }
  sleep 1
done

# Set GOCACHE_DIR to a host folder to keep the build cache between runs.
cache=""
[ -z "${GOCACHE_DIR:-}" ] || cache="-v $GOCACHE_DIR:/tmp/gocache"
docker run --rm --network "$name" -u "$(id -u):$(id -g)" $cache \
  -e HOME=/tmp -e GOCACHE=/tmp/gocache \
  -e S3_TEST_ENDPOINT="http://$name:8333" \
  -e S3_TEST_ACCESS_KEY=testadmin -e S3_TEST_SECRET_KEY=testadmin-secret \
  -e S3_TEST_READONLY_ACCESS_KEY=testreader -e S3_TEST_READONLY_SECRET_KEY=testreader-secret \
  -v "$PWD":/src -v "${GOMODCACHE:-$HOME/go/pkg/mod}":/go/pkg/mod -w /src iiif-tiler-dev \
  go test -tags vips,s3 -run 'TestS3' "$@" .
