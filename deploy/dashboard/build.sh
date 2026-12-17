#!/usr/bin/env bash
# Build the standalone monitoring dashboard binary and its Svelte frontend.
#
# Usage: deploy/dashboard/build.sh [output-dir]   (default: dist/dashboard)
#
# Output:
#   <output-dir>/bin/trasgo-dashboard   Linux binary from cmd/dashboard
#   <output-dir>/dist/                  Built frontend (index.html and assets)
#
# The frontend dependency tree is installed without creating a package-lock
# file, because the repository does not track one. Deploy the resulting
# directory layout to /opt/trasgo/dashboard/current on apps01 (see
# docs/monitoring-dashboard-deployment.md).
#
# Environment:
#   GOARCH   target architecture (default amd64)
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
out=${1:-$ROOT/dist/dashboard}
# Resolve relative output directories before changing into the frontend
# directory so `deploy/dashboard/build.sh dist/dashboard` writes to the
# caller's dist/dashboard (as documented), not into dashboard/frontend/dist.
if [[ "$out" != /* ]]; then
	out="$PWD/$out"
fi
mkdir -p "$out/bin" "$out/dist"

cd "$ROOT/dashboard/frontend"
if [[ -f package-lock.json ]]; then
	npm ci --no-audit --no-fund
else
	npm install --no-package-lock --no-audit --no-fund
fi
npm run build

rm -rf "$out/dist"
mkdir -p "$out/dist"
cp -a "$ROOT/dashboard/frontend/dist/." "$out/dist/"

cd "$ROOT"
export CGO_ENABLED=0 GOOS=linux GOARCH="${GOARCH:-amd64}" GOFLAGS=-mod=readonly
go build -trimpath -ldflags='-s -w -buildid=' -o "$out/bin/trasgo-dashboard" ./cmd/dashboard
echo "$out"
