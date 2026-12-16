#!/usr/bin/env bash
# Build the coordinator image from a deploy/build.sh output directory and save
# it as a compressed archive to copy to apps01.
#
# Usage: deploy/docker/build-image.sh DIST_DIR
#
# Produces, in DIST_DIR:
#   trasgo-coordinator-image.tar.gz   docker save of $IMAGE:<version>
#   SHA256SUMS                        updated with the archive checksum
#
# The image is tagged $IMAGE:<version>, with the version recorded in
# DIST_DIR/BUILDINFO (vX.Y.Z for a tagged commit, otherwise the Go
# pseudo-version; "+" becomes "-" because Docker tags do not allow it).
#
# Environment:
#   IMAGE   image name (default ghcr.io/whoangeel/trasgo-coordinator)
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
dist=${1:?usage: deploy/docker/build-image.sh DIST_DIR}
dist=$(cd "$dist" && pwd)

(cd "$dist" && sha256sum -c --ignore-missing --quiet SHA256SUMS)
IMAGE=${IMAGE:-ghcr.io/whoangeel/trasgo-coordinator}
commit=$(sed -nE 's/^commit=//p' "$dist/BUILDINFO" | head -n1)
version=$(sed -nE 's/^version=//p' "$dist/BUILDINFO" | head -n1)
[[ -n "$commit" && -n "$version" ]] || {
	echo "no commit or version in $dist/BUILDINFO" >&2
	exit 1
}
tag=$IMAGE:${version//+/-}

# Labels link the GHCR package to the repository and describe the build;
# they do not change the binary.
docker build --pull=false -f "$ROOT/deploy/docker/coordinator.Dockerfile" \
	--label org.opencontainers.image.source=https://github.com/whoAngeel/trasgo \
	--label org.opencontainers.image.version="$version" \
	--label org.opencontainers.image.revision="${commit%-dirty}" \
	-t "$tag" "$dist"
docker save "$tag" | gzip -n >"$dist/trasgo-coordinator-image.tar.gz"
(cd "$dist" && grep -v ' trasgo-coordinator-image.tar.gz$' SHA256SUMS >SHA256SUMS.tmp || true
	sha256sum trasgo-coordinator-image.tar.gz >>SHA256SUMS.tmp && mv SHA256SUMS.tmp SHA256SUMS)
echo "$tag -> $dist/trasgo-coordinator-image.tar.gz"
