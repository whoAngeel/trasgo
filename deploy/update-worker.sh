#!/usr/bin/env bash
# Install a released trasgo-worker on the desktop and restart the service.
#
# Usage: deploy/update-worker.sh vX.Y.Z [--dry-run] [--skip-idle-check]
#
# Steps:
#   1. download trasgo-worker and SHA256SUMS from the GitHub Release and check
#      the checksum and the embedded version;
#   2. check that the worker is idle or paused (it only reads the REST API; it
#      never pauses or resumes the worker);
#   3. install it under $TRASGO_ROOT/releases/vX.Y.Z/ without activating it;
#   4. point $TRASGO_ROOT/current at it, restart the service and wait until the
#      worker reports the new version and registers.
#
# The previous release stays on disk. To roll back, switch `current` back
# (the script prints the exact commands when a step fails).
#
# Environment:
#   TRASGO_API_TOKEN   REST token, needed for the idle check. Never pass it as
#                      an argument. Not needed with --skip-idle-check.
#   TRASGO_API_URL     default https://trasgo.home.whoangel.work/api/v1
#   TRASGO_WORKER_ID   default desktop-01
#   TRASGO_ROOT        default /opt/trasgo
#   TRASGO_REPO        default whoAngeel/trasgo
#   TRASGO_SERVICE     default trasgo-worker
set -euo pipefail

REPO=${TRASGO_REPO:-whoAngeel/trasgo}
ROOT=${TRASGO_ROOT:-/opt/trasgo}
API=${TRASGO_API_URL:-https://trasgo.home.whoangel.work/api/v1}
WORKER_ID=${TRASGO_WORKER_ID:-desktop-01}
SERVICE=${TRASGO_SERVICE:-trasgo-worker}

usage() {
	sed -n '2,/^set -/p' "${BASH_SOURCE[0]}" | sed '$d' | sed 's/^# \{0,1\}//'
	exit "${1:-2}"
}

die() {
	echo "update-worker.sh: $*" >&2
	exit 1
}

version=
dry_run=0
skip_idle=0
for arg in "$@"; do
	case "$arg" in
	-h | --help) usage 0 ;;
	--dry-run) dry_run=1 ;;
	--skip-idle-check) skip_idle=1 ;;
	-*) die "unknown option $arg" ;;
	*)
		[[ -z "$version" ]] || die "only one version is accepted"
		version=$arg
		;;
	esac
done
[[ -n "$version" ]] || usage
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "$version is not vMAJOR.MINOR.PATCH"

for cmd in curl sha256sum python3 systemctl journalctl sudo; do
	command -v "$cmd" >/dev/null || die "missing command: $cmd"
done

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

run() {
	if ((dry_run)); then
		echo "DRY-RUN: $*"
	else
		"$@"
	fi
}

# 1. Download and verify.
base=https://github.com/$REPO/releases/download/$version
echo "== downloading $version from $REPO"
curl -fsSL -o "$tmp/trasgo-worker" "$base/trasgo-worker" || die "cannot download trasgo-worker $version"
curl -fsSL -o "$tmp/SHA256SUMS" "$base/SHA256SUMS" || die "cannot download SHA256SUMS $version"
curl -fsSL -o "$tmp/BUILDINFO" "$base/BUILDINFO" || die "cannot download BUILDINFO $version"

(cd "$tmp" && grep ' trasgo-worker$' SHA256SUMS | sha256sum -c --quiet -) || die "checksum mismatch for trasgo-worker"
(cd "$tmp" && grep ' BUILDINFO$' SHA256SUMS | sha256sum -c --quiet -) || die "checksum mismatch for BUILDINFO"
chmod +x "$tmp/trasgo-worker"
reported=$("$tmp/trasgo-worker" --version)
[[ "$reported" == "trasgo-worker $version "* ]] || die "binary reports '$reported', expected version $version"
echo "ok: $reported (checksum verified)"

# 2. Idle check (read only).
if ((skip_idle)); then
	echo "== idle check skipped (--skip-idle-check)"
else
	[[ -n "${TRASGO_API_TOKEN:-}" ]] || die "set TRASGO_API_TOKEN for the idle check, or pass --skip-idle-check"
	body=$(curl -fsS --config <(printf 'header = "Authorization: Bearer %s"\n' "$TRASGO_API_TOKEN") \
		"$API/workers/$WORKER_ID") || die "cannot read $API/workers/$WORKER_ID"
	state=$(printf '%s' "$body" | python3 -c 'import json,sys; print(json.load(sys.stdin)["state"])')
	case "$state" in
	idle | paused) echo "ok: worker $WORKER_ID is $state" ;;
	*) die "worker $WORKER_ID is '$state': wait for the job to finish, or pause it first (see docs/deployment.md)" ;;
	esac
fi

# 3. Install without activating.
dest=$ROOT/releases/$version
previous=$(readlink -f "$ROOT/current" || true)
echo "== installing into $dest (current: ${previous:-none})"
if [[ -x "$dest/bin/trasgo-worker" ]] && cmp -s "$tmp/trasgo-worker" "$dest/bin/trasgo-worker"; then
	echo "already installed, identical binary"
else
	run sudo install -d -m 0755 "$dest/bin"
	run sudo install -m 0755 "$tmp/trasgo-worker" "$dest/bin/trasgo-worker"
	run sudo install -m 0644 "$tmp/BUILDINFO" "$dest/BUILDINFO"
fi

if [[ "$previous" == "$dest" ]]; then
	echo "$version is already the active release"
	exit 0
fi

# 4. Activate, restart, verify.
rollback_hint() {
	echo "To roll back:" >&2
	echo "  sudo ln -s $previous $ROOT/current.new && sudo mv -T $ROOT/current.new $ROOT/current && sudo systemctl restart $SERVICE" >&2
}

echo "== activating"
run sudo ln -sfn "$dest" "$ROOT/current.new"
run sudo mv -T "$ROOT/current.new" "$ROOT/current"
since=$(date '+%Y-%m-%d %H:%M:%S')
run sudo systemctl restart "$SERVICE"

if ((dry_run)); then
	echo "DRY-RUN: would wait for '$SERVICE' to report $version and register"
	exit 0
fi

echo "== waiting for the worker (the OCR startup probe takes about a minute)"
for _ in $(seq 1 36); do
	log=$(sudo journalctl -u "$SERVICE" --since "$since" --no-pager 2>/dev/null || true)
	if ! systemctl is-active --quiet "$SERVICE"; then
		echo "$log" | grep -v Heartbeat | tail -15 >&2
		rollback_hint
		die "$SERVICE is not active"
	fi
	if grep -q "trasgo-worker $version " <<<"$log" && grep -q "Registered: $WORKER_ID" <<<"$log"; then
		echo "ok: $SERVICE runs $version and registered as $WORKER_ID"
		echo "$log" | grep -E 'ocr runtime ready|Registered|consumer: started' || true
		exit 0
	fi
	sleep 5
done
echo "$log" | grep -v Heartbeat | tail -15 >&2
rollback_hint
die "timed out waiting for $SERVICE to register"
