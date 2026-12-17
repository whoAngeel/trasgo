#!/usr/bin/env bash
# Tell whether a newer trasgo release than the installed worker exists.
#
# Usage: deploy/check-worker-update.sh [--json] [--refresh]
#
# It compares `trasgo-worker --version` with the latest GitHub Release (a
# public, unauthenticated GET; no token, nothing is sent about this machine).
# It only reports: it never downloads or installs anything. Update with
# deploy/update-worker.sh, coordinator first.
#
# Status:
#   current           installed version is the latest release
#   update-available  a newer PATCH release exists (compatible)
#   minor-update      a newer MINOR or MAJOR release exists; while 0.x this can
#                     be incompatible, so update the coordinator, then this
#   ahead             installed version is newer than the latest release
#   unknown           the installed version is not a release (dev build) or
#                     the latest release could not be determined
#
# The answer is cached (default 1 hour) so a status bar can poll it freely.
# When GitHub cannot be reached the stale cache is used.
#
# Exit code: 0 for every status (the status is the answer); 2 for bad usage.
#
# Environment:
#   TRASGO_ROOT          default /opt/trasgo
#   TRASGO_WORKER_BIN    default $TRASGO_ROOT/current/bin/trasgo-worker
#   TRASGO_REPO          default whoAngeel/trasgo
#   TRASGO_CACHE_DIR     default ${XDG_CACHE_HOME:-~/.cache}/trasgo
#   TRASGO_CHECK_TTL     seconds a cached answer stays fresh, default 3600
#   TRASGO_RELEASE_API   default https://api.github.com/repos/$TRASGO_REPO/releases/latest
set -euo pipefail

REPO=${TRASGO_REPO:-whoAngeel/trasgo}
ROOT=${TRASGO_ROOT:-/opt/trasgo}
BIN=${TRASGO_WORKER_BIN:-$ROOT/current/bin/trasgo-worker}
CACHE_DIR=${TRASGO_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/trasgo}
TTL=${TRASGO_CHECK_TTL:-3600}
API=${TRASGO_RELEASE_API:-https://api.github.com/repos/$REPO/releases/latest}
CACHE=$CACHE_DIR/latest-release

usage() {
	sed -n '2,/^set -/p' "${BASH_SOURCE[0]}" | sed '$d' | sed 's/^# \{0,1\}//'
	exit "${1:-2}"
}

json=0
refresh=0
for arg in "$@"; do
	case "$arg" in
	-h | --help) usage 0 ;;
	--json) json=1 ;;
	--refresh) refresh=1 ;;
	*) usage ;;
	esac
done
[[ "$TTL" =~ ^[0-9]+$ ]] || { echo "check-worker-update.sh: TRASGO_CHECK_TTL must be a number" >&2; exit 2; }
for cmd in curl python3; do
	command -v "$cmd" >/dev/null || { echo "check-worker-update.sh: missing command: $cmd" >&2; exit 2; }
done

# Installed version: "trasgo-worker vX.Y.Z (commit ...)" -> vX.Y.Z, or "".
installed=
if [[ -x "$BIN" ]]; then
	installed=$("$BIN" --version 2>/dev/null | sed -nE 's/^trasgo-worker (v[0-9]+\.[0-9]+\.[0-9]+) .*/\1/p' | head -1 || true)
fi

# Latest release tag, from the cache when it is fresh.
latest=
mkdir -p "$CACHE_DIR"
now=$(date +%s)
if ((!refresh)) && [[ -f "$CACHE" ]]; then
	cached_at=$(date -r "$CACHE" +%s)
	if ((now - cached_at < TTL)); then
		latest=$(<"$CACHE")
	fi
fi
if [[ -z "$latest" ]]; then
	body=$(curl -fsS --max-time 10 -H 'Accept: application/vnd.github+json' "$API" 2>/dev/null || true)
	tag=$(printf '%s' "$body" | python3 -c 'import json,sys
try: print(json.load(sys.stdin).get("tag_name",""))
except Exception: print("")' 2>/dev/null || true)
	if [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
		latest=$tag
		printf '%s' "$latest" >"$CACHE"
	elif [[ -f "$CACHE" ]]; then
		latest=$(<"$CACHE") # stale, better than nothing
	fi
fi

status=unknown
if [[ -n "$installed" && -n "$latest" ]]; then
	status=$(python3 - "$installed" "$latest" <<'PY'
import sys
i = tuple(int(x) for x in sys.argv[1][1:].split("."))
l = tuple(int(x) for x in sys.argv[2][1:].split("."))
if i == l:
    print("current")
elif i > l:
    print("ahead")
elif i[:2] == l[:2]:
    print("update-available")
else:
    print("minor-update")
PY
)
fi

if ((json)); then
	python3 - "$status" "$installed" "$latest" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" <<'PY'
import json, sys
s, i, l, t = sys.argv[1:5]
print(json.dumps({"status": s, "installed": i or None, "latest": l or None, "checked_at": t}))
PY
else
	case "$status" in
	current) echo "trasgo-worker $installed is up to date" ;;
	update-available) echo "trasgo-worker $installed -> $latest available (compatible patch update)" ;;
	minor-update) echo "trasgo-worker $installed -> $latest available (minor update: update the coordinator first)" ;;
	ahead) echo "trasgo-worker $installed is newer than the latest release $latest" ;;
	*) echo "trasgo-worker update status unknown (installed: ${installed:-not a release}, latest: ${latest:-unreachable})" ;;
	esac
fi
