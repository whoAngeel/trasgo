#!/usr/bin/env bash
# Reproducible Linux build of the coordinator and worker binaries.
#
# Usage: deploy/build.sh [output-dir]   (default: dist/<commit>)
#
# The same commit built with the same Go toolchain and the same protoc
# plugins produces byte-identical binaries: no cgo, -trimpath, an empty build
# id and VCS data that depends only on the commit. The tree must be clean so
# the embedded VCS data and the sources match the commit.
#
# The version is the one the Go toolchain embeds: vX.Y.Z when the commit has
# that tag, otherwise a pseudo-version. It is recorded in BUILDINFO and
# reported by the binaries with --version.
#
# Environment:
#   GOARCH                  target architecture (default amd64)
#   TRASGO_BUILD_ALLOW_DIRTY=1  build a dirty tree (not reproducible; marked)
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$ROOT"

commit=$(git rev-parse HEAD)
if [[ -n "$(git status --porcelain --untracked-files=no)" ]]; then
	if [[ "${TRASGO_BUILD_ALLOW_DIRTY:-}" != 1 ]]; then
		echo "build.sh: the working tree has uncommitted changes" >&2
		exit 1
	fi
	commit="$commit-dirty"
fi

out=${1:-$ROOT/dist/$commit}
arch=${GOARCH:-amd64}
mkdir -p "$out"

make proto >/dev/null

export CGO_ENABLED=0 GOOS=linux GOARCH="$arch" GOFLAGS=-mod=readonly
flags=(-trimpath -buildvcs=true -ldflags=-s\ -w\ -buildid=)

go build "${flags[@]}" -o "$out/trasgo-coordinator" ./cmd/server
go build "${flags[@]}" -o "$out/trasgo-worker" ./cmd/stream-client

version=$(go version -m "$out/trasgo-coordinator" | awk '$1 == "mod" { print $3 }')
{
	echo "version=$version"
	echo "commit=$commit"
	echo "goos=linux goarch=$arch cgo=0"
	echo "go=$(go env GOVERSION)"
	echo "protoc=$(protoc --version)"
	echo "protoc-gen-go=$(protoc-gen-go --version)"
	echo "protoc-gen-go-grpc=$(protoc-gen-go-grpc --version)"
} >"$out/BUILDINFO"

(cd "$out" && sha256sum trasgo-coordinator trasgo-worker BUILDINFO >SHA256SUMS)
echo "$out"
cat "$out/SHA256SUMS"
