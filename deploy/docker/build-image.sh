#!/usr/bin/env bash
# Build the coordinator image from a deploy/build.sh output directory and save
# it as a compressed archive to copy to apps01.
#
# Usage: deploy/docker/build-image.sh DIST_DIR
#
# Produces, in DIST_DIR:
#   trasgo-coordinator-image.tar.gz   docker save of trasgo-coordinator:<commit>
#   SHA256SUMS                        updated with the archive checksum
#
# The image tag is the commit recorded in DIST_DIR/BUILDINFO.
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
dist=${1:?usage: deploy/docker/build-image.sh DIST_DIR}
dist=$(cd "$dist" && pwd)

(cd "$dist" && sha256sum -c --ignore-missing --quiet SHA256SUMS)
commit=$(sed -nE 's/^commit[:=] *//p' "$dist/BUILDINFO" | head -n1)
[[ -n "$commit" ]] || {
	echo "no commit in $dist/BUILDINFO" >&2
	exit 1
}
tag=trasgo-coordinator:$commit

docker build --pull=false -f "$ROOT/deploy/docker/coordinator.Dockerfile" -t "$tag" "$dist"
docker save "$tag" | gzip -n >"$dist/trasgo-coordinator-image.tar.gz"
(cd "$dist" && grep -v ' trasgo-coordinator-image.tar.gz$' SHA256SUMS >SHA256SUMS.tmp || true
	sha256sum trasgo-coordinator-image.tar.gz >>SHA256SUMS.tmp && mv SHA256SUMS.tmp SHA256SUMS)
echo "$tag -> $dist/trasgo-coordinator-image.tar.gz"
