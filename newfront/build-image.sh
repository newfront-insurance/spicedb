#!/usr/bin/env bash
# Builds Newfront's SpiceDB image the same way upstream builds its release image:
# goreleaser's binary flags (.goreleaser.yml) and Dockerfile.release.
#
#   newfront/build-image.sh <version>           build, load the local platform as spicedb:<version>
#   newfront/build-image.sh <version> <repo>    build both platforms, push <repo>:<version> and <repo>:<version>-<sha>
set -euo pipefail

VERSION="${1:?usage: newfront/build-image.sh <version, e.g. v1.57.1-newfront.1> [image repository]}"
REPOSITORY="${2:-}"

case "${VERSION}" in
  v*-newfront.*) ;;
  *) echo "version must look like v1.57.1-newfront.1, got ${VERSION}" >&2; exit 1 ;;
esac
# Image tags can't contain "+", so the tag says v1.57.1-newfront.1. The binary reports v1.57.1+newfront.1:
# semver ignores build metadata after "+", so SpiceDB's release check sees v1.57.1. A "-newfront.1" suffix
# would read as a pre-release of v1.57.1 and log "this version of SpiceDB is out of date" on every start.
BINARY_VERSION="${VERSION/-newfront./+newfront.}"

ROOT="$(git rev-parse --show-toplevel)"
DIST="${ROOT}/dist/newfront-image"
rm -rf "${DIST}"

# Dockerfile.release copies ${TARGETPLATFORM}/spicedb, so each binary goes in linux/<arch>/.
for arch in amd64 arm64; do
  echo "Building spicedb ${BINARY_VERSION} for linux/${arch}"
  (cd "${ROOT}" && CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" go build \
    -tags memoryprotection \
    -ldflags "-s -w -checklinkname=0 -X github.com/jzelinskie/cobrautil/v2.Version=${BINARY_VERSION}" \
    -o "${DIST}/linux/${arch}/spicedb" \
    ./cmd/spicedb)
done

if [ -z "${REPOSITORY}" ]; then
  LOCAL_PLATFORM="linux/$(go env GOARCH)"
  docker buildx build -f "${ROOT}/Dockerfile.release" --platform "${LOCAL_PLATFORM}" \
    -t "spicedb:${VERSION}" --load "${DIST}"
  echo "Loaded spicedb:${VERSION} (${LOCAL_PLATFORM})"
  exit 0
fi

COMMIT_SHA="$(git -C "${ROOT}" rev-parse --short=10 HEAD)"
docker buildx build -f "${ROOT}/Dockerfile.release" --platform linux/amd64,linux/arm64 \
  -t "${REPOSITORY}:${VERSION}" \
  -t "${REPOSITORY}:${VERSION}-${COMMIT_SHA}" \
  --push "${DIST}"
echo "Pushed ${REPOSITORY}:${VERSION}"
