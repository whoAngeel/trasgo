#!/usr/bin/env bash
# Update the coordinator stack on apps01 to a released version.
#
# Usage: deploy/update-coordinator.sh vX.Y.Z [--dry-run] [--yes] [--backup-data]
#
# Run it from a checkout of the repository, or copy it next to the stack. It
# reads only public data (the GHCR image and the compose file of the tag).
#
# Steps:
#   1. pull ghcr.io/whoangeel/trasgo-coordinator:vX.Y.Z;
#   2. download deploy/compose/compose.yaml of the tag and show the diff
#      against the stack's compose.yaml (asks before applying unless --yes);
#   3. with --backup-data: stop the stack and copy data/ (SQLite and JetStream
#      together, since SQLite migrations cannot be undone automatically);
#   4. keep compose.yaml.bak-<old> and .env.bak-<old>, set TRASGO_VERSION,
#      docker compose up -d;
#   5. wait until the container logs the new version and /health answers.
#
# Rolling back is running this script with the previous version (restore
# data/ from the backup first if the new version applied migrations).
#
# Environment:
#   TRASGO_STACK_DIR   default ~/stacks/trasgo
#   TRASGO_HEALTH_URL  default https://trasgo.home.whoangel.work/health
#   TRASGO_REPO        default whoAngeel/trasgo
set -euo pipefail

REPO=${TRASGO_REPO:-whoAngeel/trasgo}
STACK=${TRASGO_STACK_DIR:-$HOME/stacks/trasgo}
HEALTH=${TRASGO_HEALTH_URL:-https://trasgo.home.whoangel.work/health}
IMAGE=ghcr.io/$(tr '[:upper:]' '[:lower:]' <<<"${REPO%%/*}")/trasgo-coordinator

usage() {
	sed -n '2,/^set -/p' "${BASH_SOURCE[0]}" | sed '$d' | sed 's/^# \{0,1\}//'
	exit "${1:-2}"
}

die() {
	echo "update-coordinator.sh: $*" >&2
	exit 1
}

version=
dry_run=0
assume_yes=0
backup_data=0
for arg in "$@"; do
	case "$arg" in
	-h | --help) usage 0 ;;
	--dry-run) dry_run=1 ;;
	--yes) assume_yes=1 ;;
	--backup-data) backup_data=1 ;;
	-*) die "unknown option $arg" ;;
	*)
		[[ -z "$version" ]] || die "only one version is accepted"
		version=$arg
		;;
	esac
done
[[ -n "$version" ]] || usage
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "$version is not vMAJOR.MINOR.PATCH"

for cmd in curl docker diff; do
	command -v "$cmd" >/dev/null || die "missing command: $cmd"
done
[[ -f "$STACK/compose.yaml" && -f "$STACK/.env" ]] || die "no stack in $STACK (compose.yaml and .env expected)"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

run() {
	if ((dry_run)); then
		echo "DRY-RUN: $*"
	else
		"$@"
	fi
}

cd "$STACK"
current=$(sed -nE 's/^TRASGO_VERSION=(.*)$/\1/p' .env)
[[ -n "$current" ]] || die "TRASGO_VERSION is not set in $STACK/.env"
echo "== $current -> $version"
[[ "$current" != "$version" ]] || echo "note: $version is already configured; the stack is only reconciled"

# 1. Image.
echo "== pulling $IMAGE:$version"
docker pull -q "$IMAGE:$version" >/dev/null ||
	die "cannot pull $IMAGE:$version (does the tag exist and is the GHCR package public?). Nothing was changed."
label=$(docker image inspect "$IMAGE:$version" --format '{{index .Config.Labels "org.opencontainers.image.version"}}')
[[ "$label" == "$version" ]] || die "image label says '$label', expected $version"
echo "ok: image reports $label"

# 2. Compose file of the tag.
curl -fsSL -o "$tmp/compose.yaml" \
	"https://raw.githubusercontent.com/$REPO/$version/deploy/compose/compose.yaml" ||
	die "cannot download compose.yaml of $version"
if diff -u compose.yaml "$tmp/compose.yaml" >"$tmp/compose.diff"; then
	echo "ok: compose.yaml is identical to the one of $version"
else
	echo "== compose.yaml differs from the one of $version:"
	cat "$tmp/compose.diff"
	if ((!assume_yes && !dry_run)); then
		read -r -p "Apply this compose.yaml? [y/N] " answer
		[[ "$answer" == y || "$answer" == Y ]] || die "aborted, nothing changed"
	fi
fi

# 3. Optional data backup.
stamp=$(date +%Y%m%d-%H%M%S)
if ((backup_data)); then
	echo "== backing up data/ (the stack is stopped meanwhile)"
	run docker compose stop
	run cp -a data "data-backup-$stamp"
fi

# 4. Apply.
echo "== applying"
run cp -p compose.yaml "compose.yaml.bak-$current"
run cp -p .env ".env.bak-$current"
run cp "$tmp/compose.yaml" compose.yaml
run sed -i "s/^TRASGO_VERSION=.*/TRASGO_VERSION=$version/" .env
run docker compose config -q
run docker compose up -d

if ((dry_run)); then
	echo "DRY-RUN: would wait for the log line 'trasgo-coordinator $version' and GET $HEALTH"
	exit 0
fi

# 5. Verify.
echo "== waiting for the coordinator"
for _ in $(seq 1 24); do
	# Read the logs into a variable first: with pipefail, `grep -q` closing the
	# pipe early makes `docker compose logs` die of SIGPIPE and the pipeline
	# report failure even though the line is there.
	logs=$(docker compose logs coordinator 2>/dev/null || true)
	if grep -q "trasgo-coordinator $version " <<<"$logs" &&
		[[ "$(curl -s -o /dev/null -w '%{http_code}' "$HEALTH" || true)" == 200 ]]; then
		echo "ok: coordinator runs $version and $HEALTH answers 200"
		docker compose ps
		exit 0
	fi
	sleep 5
done
docker compose logs --tail 20 coordinator | grep -v -i -E 'accesskey|secret|token' >&2 || true
echo "To roll back: deploy/update-coordinator.sh $current  (restore data-backup-* first if migrations ran)" >&2
die "timed out waiting for the coordinator to report $version"
