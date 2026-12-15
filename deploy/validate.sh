#!/usr/bin/env bash
# Validate the deployment artifacts locally, without touching any machine.
#
# Usage: deploy/validate.sh [--smoke]
#
# Static checks:
#   - shell syntax of the deploy scripts;
#   - every variable in deploy/env/*.env.example is read by the binaries;
#   - systemd units with systemd-analyze verify (stub executables);
#   - deploy/nats/nats-server.conf with number-like passwords, through
#     nats-server -t ($NATS_SERVER_BIN, nats-server in PATH, and/or the
#     container image $NATS_IMAGE when docker is available);
#   - deploy/pki/gen-certs.sh output verified with openssl.
#
# --smoke also starts NATS, the coordinator and the worker on loopback with
# the rendered deployment configuration and the generated certificates
# (needs a nats-server binary). The worker runs without Python runtimes.
#
# Everything is created in a temporary directory that is removed at exit.
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
NATS_IMAGE=${NATS_IMAGE:-nats:2.11-alpine}
SMOKE=${1:-}
TMP=$(mktemp -d)
PIDS=()
cleanup() {
	local pid
	for pid in "${PIDS[@]}"; do
		kill "$pid" 2>/dev/null || true
	done
	wait 2>/dev/null || true
	rm -rf "$TMP"
}
trap cleanup EXIT

FAILED=0
pass() { echo "PASS $*"; }
fail() {
	echo "FAIL $*"
	FAILED=1
}
skip() { echo "SKIP $*"; }

nats_bin() {
	if [[ -n "${NATS_SERVER_BIN:-}" ]]; then
		echo "$NATS_SERVER_BIN"
	elif command -v nats-server >/dev/null; then
		command -v nats-server
	fi
}

# ------------------------------------------------------------- scripts
for script in deploy/build.sh deploy/validate.sh deploy/pki/gen-certs.sh; do
	if bash -n "$ROOT/$script"; then pass "syntax $script"; else fail "syntax $script"; fi
done

# --------------------------------------------------------- env templates
for template in "$ROOT"/deploy/env/*.env.example; do
	bad=""
	while IFS= read -r key; do
		# Full name, or prefix plus suffix (natsconn builds PREFIX + "_NATS_URL").
		grep -rqF --include='*.go' --exclude='*_test.go' -e "\"$key\"" -e "\"_${key#*_}\"" \
			"$ROOT/cmd" "$ROOT/internal" || bad+=" $key"
	done < <(sed -nE 's/^#? ?([A-Z][A-Z0-9_]*)=.*/\1/p' "$template")
	name=${template#"$ROOT"/}
	if [[ -z "$bad" ]]; then pass "variables $name"; else fail "variables $name: unknown$bad"; fi
done

# --------------------------------------------------------------- systemd
if command -v systemd-analyze >/dev/null; then
	# The binaries are not installed here: ignore only those messages.
	out=$(cd "$ROOT/deploy/systemd" && systemd-analyze verify --man=no ./*.service 2>&1 |
		grep -vE 'Command (/usr/local/bin/nats-server|/opt/trasgo/current/bin/trasgo-(coordinator|worker)) is not executable' ||
		true)
	if [[ -z "$out" ]]; then pass "systemd units"; else fail "systemd units: $out"; fi
else
	skip "systemd units (systemd-analyze not found)"
fi

# ------------------------------------------------------------------- PKI
pki="$TMP/pki"
if "$ROOT/deploy/pki/gen-certs.sh" "$pki" localhost 127.0.0.1 >/dev/null &&
	openssl x509 -in "$pki/grpc/desktop-01.crt" -noout -ext subjectAltName |
	grep -q 'URI:trasgo://worker/desktop-01'; then
	pass "gen-certs.sh"
else
	fail "gen-certs.sh"
fi

# ------------------------------------------------------------------ NATS
# render_nats DIR CLIENT_PORT MONITOR_PORT STORE: deployment config with
# test paths, ports and number-like passwords (see docs/nats-security.md).
render_nats() {
	local dir=$1 client=$2 monitor=$3 store=$4
	mkdir -p "$dir"
	cp "$pki/nats/server.crt" "$pki/nats/server.key" "$dir/"
	python3 -I - "$ROOT/deploy/nats/nats-server.conf" "$dir/nats-server.conf" \
		"$client" "$monitor" "$store" <<'PY'
import sys

src, dst, client, monitor, store = sys.argv[1:]
text = open(src).read()
for old, new in [
    ("listen: 127.0.0.1:4222", f"listen: 0.0.0.0:{client}"),
    ("http: 127.0.0.1:8222", f"http: 0.0.0.0:{monitor}"),
    ('"/etc/trasgo/nats/server.crt"', '"server.crt"'),
    ('"/etc/trasgo/nats/server.key"', '"server.key"'),
    ('"/var/lib/nats/jetstream"', f'"{store}"'),
]:
    if text.count(old) != 1:
        sys.exit(f"nats-server.conf changed: {old!r} not found exactly once")
    text = text.replace(old, new)
open(dst, "w").write(text)
PY
	sed -e '/^COORDINATOR_NATS_PASSWORD:/ s/REPLACE_ME/6143493e84aa01/' \
		-e '/^WORKER_NATS_PASSWORD:/ s/REPLACE_ME/1234567890/' \
		"$ROOT/deploy/nats/nats-secrets.conf.example" >"$dir/nats-secrets.conf"
	chmod 644 "$dir"/*
}

render_nats "$TMP/nats-t" 4222 8222 /tmp/js
bin=$(nats_bin)
if [[ -n "$bin" ]]; then
	# Relative cert paths resolve against the working directory.
	if (cd "$TMP/nats-t" && "$bin" -t -c nats-server.conf >/dev/null 2>&1); then
		pass "nats-server.conf ($("$bin" --version))"
	else
		fail "nats-server.conf ($bin)"
	fi
else
	skip "nats-server.conf with a binary (set NATS_SERVER_BIN)"
fi
if command -v docker >/dev/null && docker image inspect "$NATS_IMAGE" >/dev/null 2>&1; then
	if docker run --rm -v "$TMP/nats-t:/c:ro" -w /c "$NATS_IMAGE" -t -c nats-server.conf >/dev/null 2>&1; then
		pass "nats-server.conf ($NATS_IMAGE)"
	else
		fail "nats-server.conf ($NATS_IMAGE)"
	fi
else
	skip "nats-server.conf with $NATS_IMAGE (image not available)"
fi

# ----------------------------------------------------------------- smoke
smoke() {
	[[ -n "$bin" ]] || {
		skip "smoke (set NATS_SERVER_BIN)"
		return
	}
	local nport=24222 mport=28222 gport=25051 port
	for port in $nport $mport $gport 3051; do
		if ss -ltnH "sport = :$port" | grep -q .; then
			skip "smoke (port $port in use)"
			return
		fi
	done
	local dir="$TMP/smoke"
	render_nats "$dir/nats" $nport $mport "$dir/js"
	(cd "$dir/nats" && exec "$bin" -c nats-server.conf) >"$dir/nats.log" 2>&1 &
	PIDS+=($!)

	local coord_pass worker_pass
	coord_pass=$(sed -nE 's/^COORDINATOR_NATS_PASSWORD: "(.*)"$/\1/p' "$dir/nats/nats-secrets.conf")
	worker_pass=$(sed -nE 's/^WORKER_NATS_PASSWORD: "(.*)"$/\1/p' "$dir/nats/nats-secrets.conf")

	go build -o "$dir/coordinator" "$ROOT/cmd/server"
	go build -o "$dir/worker" "$ROOT/cmd/stream-client"

	# render_env TEMPLATE OUT KEY=VALUE...: template with overrides; keys
	# set to "-" are removed.
	render_env() {
		python3 -I - "$@" <<'PY'
import sys

template, out, *pairs = sys.argv[1:]
overrides = dict(p.split("=", 1) for p in pairs)
lines = []
for line in open(template):
    key = line.split("=", 1)[0]
    if line.startswith("#") or "=" not in line:
        continue
    if key in overrides:
        if overrides[key] != "-":
            lines.append(f"{key}={overrides.pop(key)}\n")
        continue
    if "REPLACE_ME" in line:
        sys.exit(f"{template}: {key} has no override")
    lines.append(line)
lines += [f"{k}={v}\n" for k, v in overrides.items() if v != "-"]
open(out, "w").writelines(lines)
PY
	}

	render_env "$ROOT/deploy/env/coordinator.env.example" "$dir/coordinator.env" \
		"COORDINATOR_GRPC_ADDR=127.0.0.1:$gport" \
		"COORDINATOR_TLS_CERT=$pki/grpc/coordinator.crt" \
		"COORDINATOR_TLS_KEY=$pki/grpc/coordinator.key" \
		"COORDINATOR_TLS_CLIENT_CA=$pki/grpc/ca.crt" \
		"COORDINATOR_API_TOKEN=$(openssl rand -hex 32)" \
		"COORDINATOR_NATS_URL=tls://localhost:$nport" \
		"COORDINATOR_NATS_PASSWORD=$coord_pass" \
		"COORDINATOR_NATS_CA=$pki/nats/ca.crt" \
		"WORKER_DB_PATH=$dir/coordinator.db" \
		S3_ENDPOINT=- S3_REGION=- S3_BUCKET=- S3_FORCE_PATH_STYLE=- \
		S3_ACCESS_KEY_ID=- S3_SECRET_ACCESS_KEY=-
	render_env "$ROOT/deploy/env/worker.env.example" "$dir/worker.env" \
		"WORKER_COORDINATOR_ADDR=localhost:$gport" \
		"WORKER_TLS_CERT=$pki/grpc/desktop-01.crt" \
		"WORKER_TLS_KEY=$pki/grpc/desktop-01.key" \
		"WORKER_TLS_CA=$pki/grpc/ca.crt" \
		"WORKER_NATS_URL=tls://localhost:$nport" \
		"WORKER_NATS_PASSWORD=$worker_pass" \
		"WORKER_NATS_CA=$pki/nats/ca.crt" \
		WORKER_OCR_PYTHON=- WORKER_OCR_RUNTIME_DIR=- \
		WORKER_OCR_DOWNLOAD_ENDPOINT=- WORKER_OCR_WORK_DIR=-

	(set -a && . "$dir/coordinator.env" && set +a && cd "$dir" && exec ./coordinator) \
		>"$dir/coordinator.log" 2>&1 &
	PIDS+=($!)
	local i
	for i in $(seq 1 30); do
		[[ "$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:3051/health)" == 200 ]] && break
		sleep 1
	done
	(set -a && . "$dir/worker.env" && set +a && cd "$dir" && exec ./worker) \
		>"$dir/worker.log" 2>&1 &
	PIDS+=($!)
	for i in $(seq 1 30); do
		grep -q 'consumer: started' "$dir/worker.log" && break
		sleep 1
	done

	local token
	token=$(sed -nE 's/^COORDINATOR_API_TOKEN=(.*)$/\1/p' "$dir/coordinator.env")
	local state
	state=$(curl -s -H "Authorization: Bearer $token" \
		http://127.0.0.1:3051/api/v1/workers/desktop-01 |
		python3 -I -c 'import json,sys; print(json.load(sys.stdin).get("state",""))' 2>/dev/null || true)
	if [[ "$state" == idle ]] && grep -q 'consumer: started' "$dir/worker.log" &&
		! grep -q 'loopback development only' "$dir/coordinator.log" "$dir/worker.log"; then
		pass "smoke: NATS TLS, coordinator and worker over mTLS (worker state $state)"
	else
		fail "smoke: worker state '$state'"
		tail -n 5 "$dir/nats.log" "$dir/coordinator.log" "$dir/worker.log"
	fi
}

if [[ "$SMOKE" == --smoke ]]; then
	smoke
fi

exit "$FAILED"
