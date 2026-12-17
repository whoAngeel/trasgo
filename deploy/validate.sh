#!/usr/bin/env bash
# Validate the deployment artifacts locally, without touching any machine.
#
# Usage: deploy/validate.sh [--smoke]
#
# Static checks:
#   - shell syntax of the deploy scripts;
#   - every variable in deploy/env/*.env.example and in the coordinator
#     environment of deploy/compose/compose.yaml is read by the binaries;
#   - the worker systemd unit with systemd-analyze verify;
#   - deploy/pki/gen-certs.sh output verified with openssl;
#   - deploy/nats/nats-server.conf with number-like passwords, through
#     nats-server -t ($NATS_SERVER_BIN or nats-server in PATH, and the NATS
#     image pinned in compose.yaml when docker has it);
#   - deploy/compose/compose.yaml rendered from its templates, with
#     docker compose config.
#
# --smoke also builds the coordinator image and starts the compose stack
# with TRASGO_TAILSCALE_IP=127.0.0.2 and a temporary proxy network, then runs
# the worker binary on the host against it (without Python runtimes). It
# needs docker, the pinned images already pulled and free ports 4222/50051 on
# 127.0.0.2.
#
# Everything is created in a temporary directory, Docker project, network and
# image tag that are removed at exit.
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
COMPOSE_FILE=$ROOT/deploy/compose/compose.yaml
NATS_IMAGE=${NATS_IMAGE:-$(sed -nE 's/^ +image: (nats:[^ ]+)$/\1/p' "$COMPOSE_FILE")}
SMOKE=${1:-}
TMP=$(mktemp -d)
PIDS=()
RUN_ID=trasgo-validate-$$
STACK_UP=""
cleanup() {
	local pid
	for pid in "${PIDS[@]}"; do
		kill "$pid" 2>/dev/null || true
	done
	wait 2>/dev/null || true
	if [[ -n "$STACK_UP" ]]; then
		docker compose -p "$RUN_ID" --project-directory "$STACK_UP" down -v --remove-orphans >/dev/null 2>&1 || true
		docker network rm "$RUN_ID" >/dev/null 2>&1 || true
		docker image rm "ghcr.io/whoangeel/trasgo-coordinator:$RUN_ID" >/dev/null 2>&1 || true
	fi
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
for script in deploy/build.sh deploy/validate.sh deploy/pki/gen-certs.sh deploy/docker/build-image.sh deploy/update-worker.sh deploy/update-coordinator.sh deploy/check-worker-update.sh deploy/dashboard/build.sh; do
	if bash -n "$ROOT/$script"; then pass "syntax $script"; else fail "syntax $script"; fi
done

# --------------------------------------------------------- env templates
# unknown_keys: names on stdin that no binary reads, space separated.
unknown_keys() {
	local key bad=""
	while IFS= read -r key; do
		# Full name, or prefix plus suffix (natsconn builds PREFIX + "_NATS_URL").
		grep -rqF --include='*.go' --exclude='*_test.go' -e "\"$key\"" -e "\"_${key#*_}\"" \
			"$ROOT/cmd" "$ROOT/internal" || bad+=" $key"
	done
	printf '%s' "$bad"
}
for template in "$ROOT"/deploy/env/*.env.example; do
	bad=$(sed -nE 's/^#? ?([A-Z][A-Z0-9_]*)=.*/\1/p' "$template" | unknown_keys)
	name=${template#"$ROOT"/}
	if [[ -z "$bad" ]]; then pass "variables $name"; else fail "variables $name: unknown$bad"; fi
done
bad=$(sed -nE 's/^      ((COORDINATOR|WORKER)_[A-Z0-9_]+):.*/\1/p' "$COMPOSE_FILE" | unknown_keys)
if [[ -z "$bad" ]]; then pass "variables deploy/compose/compose.yaml"; else fail "variables deploy/compose/compose.yaml: unknown$bad"; fi

# --------------------------------------------------------------- systemd
if command -v systemd-analyze >/dev/null; then
	# The binaries are not installed here: ignore only those messages.
	out=$(cd "$ROOT/deploy/systemd" && systemd-analyze verify --man=no ./*.service 2>&1 |
		grep -vE 'Command /opt/trasgo/(current/bin/trasgo-worker|dashboard/current/bin/trasgo-dashboard) is not executable' ||
		true)
	if [[ -z "$out" ]]; then pass "systemd units"; else fail "systemd units: $out"; fi
else
	skip "systemd units (systemd-analyze not found)"
fi

# ------------------------------------------------------------------- PKI
pki="$TMP/pki"
if "$ROOT/deploy/pki/gen-certs.sh" "$pki" localhost 127.0.0.1 127.0.0.2 >/dev/null &&
	openssl x509 -in "$pki/grpc/desktop-01.crt" -noout -ext subjectAltName |
	grep -q 'URI:trasgo://worker/desktop-01' &&
	openssl x509 -in "$pki/nats/server.crt" -noout -ext subjectAltName | grep -q 'DNS:nats'; then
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
    ("listen: 0.0.0.0:4222", f"listen: 0.0.0.0:{client}"),
    ("http: 127.0.0.1:8222", f"http: 127.0.0.1:{monitor}"),
    ('"/etc/trasgo/nats/server.crt"', '"server.crt"'),
    ('"/etc/trasgo/nats/server.key"', '"server.key"'),
    ('"/data/jetstream"', f'"{store}"'),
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
have_docker() { command -v docker >/dev/null && docker info >/dev/null 2>&1; }

if have_docker && docker image inspect "$NATS_IMAGE" >/dev/null 2>&1; then
	if docker run --rm -v "$TMP/nats-t:/c:ro" -w /c "$NATS_IMAGE" -t -c nats-server.conf >/dev/null 2>&1; then
		pass "nats-server.conf ($NATS_IMAGE)"
	else
		fail "nats-server.conf ($NATS_IMAGE)"
	fi
else
	skip "nats-server.conf with $NATS_IMAGE (image not available)"
fi

# --------------------------------------------------------------- compose
# render_env TEMPLATE OUT KEY=VALUE...: template with overrides; keys set to
# "-" are removed.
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

# render_stack DIR TAILSCALE_IP VERSION PROXY_NETWORK: the ~/stacks/trasgo
# layout of docs/deployment.md, from the templates and the test PKI.
render_stack() {
	local dir=$1 ip=$2 version=$3 network=$4
	mkdir -p "$dir/grpc" "$dir/nats" "$dir/data/nats" "$dir/data/coordinator"
	cp "$COMPOSE_FILE" "$dir/compose.yaml"
	render_env "$ROOT/deploy/compose/compose.env.example" "$dir/.env" \
		"TRASGO_VERSION=$version" "TRASGO_TAILSCALE_IP=$ip" \
		"TRASGO_UID=$(id -u)" "TRASGO_GID=$(id -g)" "TRASGO_PROXY_NETWORK=$network"
	cp "$ROOT/deploy/nats/nats-server.conf" "$pki/nats/server.crt" "$pki/nats/server.key" \
		"$pki/nats/ca.crt" "$dir/nats/"
	sed -e '/^COORDINATOR_NATS_PASSWORD:/ s/REPLACE_ME/6143493e84aa01/' \
		-e '/^WORKER_NATS_PASSWORD:/ s/REPLACE_ME/1234567890/' \
		"$ROOT/deploy/nats/nats-secrets.conf.example" >"$dir/nats/nats-secrets.conf"
	cp "$pki/grpc/coordinator.crt" "$pki/grpc/coordinator.key" "$pki/grpc/ca.crt" "$dir/grpc/"
	render_env "$ROOT/deploy/env/coordinator.env.example" "$dir/coordinator.env" \
		"COORDINATOR_API_TOKEN=$(openssl rand -hex 32)" \
		"COORDINATOR_NATS_PASSWORD=6143493e84aa01" \
		S3_ENDPOINT=- S3_REGION=- S3_BUCKET=- S3_FORCE_PATH_STYLE=- \
		S3_ACCESS_KEY_ID=- S3_SECRET_ACCESS_KEY=-
	chmod 600 "$dir/coordinator.env" "$dir/nats/nats-secrets.conf" \
		"$dir/nats/server.key" "$dir/grpc/coordinator.key"
}

if have_docker && docker compose version >/dev/null 2>&1; then
	render_stack "$TMP/stack-config" 100.64.0.1 0000000 proxy
	if out=$(docker compose --project-directory "$TMP/stack-config" config -q 2>&1); then
		pass "compose.yaml (docker compose config)"
	else
		fail "compose.yaml: $out"
	fi
else
	skip "compose.yaml (docker compose not available)"
fi

# ----------------------------------------------------------------- smoke
smoke() {
	if ! have_docker; then
		skip "smoke (docker not available)"
		return
	fi
	local base image
	base=$(sed -nE 's/^FROM ([^ ]+)$/\1/p' "$ROOT/deploy/docker/coordinator.Dockerfile")
	for image in "$NATS_IMAGE" "$base"; do
		if ! docker image inspect "$image" >/dev/null 2>&1; then
			skip "smoke (image $image not pulled)"
			return
		fi
	done
	if ss -ltnH | awk '{print $4}' | grep -qE '^(127\.0\.0\.2|0\.0\.0\.0|\*|\[::\]):(4222|50051)$'; then
		skip "smoke (port 4222 or 50051 in use on 127.0.0.2)"
		return
	fi

	local dir="$TMP/smoke" stack="$TMP/smoke/stack"
	mkdir -p "$dir/image"
	CGO_ENABLED=0 go build -trimpath -o "$dir/image/trasgo-coordinator" "$ROOT/cmd/server"
	go build -o "$dir/worker" "$ROOT/cmd/stream-client"
	docker build -q --pull=false -f "$ROOT/deploy/docker/coordinator.Dockerfile" \
		-t "ghcr.io/whoangeel/trasgo-coordinator:$RUN_ID" "$dir/image" >/dev/null

	render_stack "$stack" 127.0.0.2 "$RUN_ID" "$RUN_ID"
	docker network create "$RUN_ID" >/dev/null
	STACK_UP=$stack
	local compose=(docker compose -p "$RUN_ID" --project-directory "$stack")
	if ! "${compose[@]}" up -d --wait --wait-timeout 90 >"$dir/up.log" 2>&1; then
		fail "smoke: compose up"
		cat "$dir/up.log"
		"${compose[@]}" logs --tail 20
		return
	fi

	# A client on the proxy network, like the reverse proxy.
	proxy_get() {
		docker run --rm --network "$RUN_ID" --entrypoint wget "$NATS_IMAGE" "$@" 2>&1
	}
	local i health=""
	for i in $(seq 1 30); do
		health=$(proxy_get -q -O - http://trasgo-coordinator:3051/health || true)
		[[ "$health" == *'"ok"'* ]] && break
		sleep 1
	done
	local unauth published nats_published
	unauth=$(proxy_get -q -O /dev/null http://trasgo-coordinator:3051/api/v1/jobs || true)
	# Every published mapping of each container, one per line.
	published=$(docker port "$("${compose[@]}" ps -q coordinator)" | sort -u)
	nats_published=$(docker port "$("${compose[@]}" ps -q nats)" | sort -u)

	render_env "$ROOT/deploy/env/worker.env.example" "$dir/worker.env" \
		"WORKER_COORDINATOR_ADDR=127.0.0.2:50051" \
		"WORKER_TLS_CERT=$pki/grpc/desktop-01.crt" \
		"WORKER_TLS_KEY=$pki/grpc/desktop-01.key" \
		"WORKER_TLS_CA=$pki/grpc/ca.crt" \
		"WORKER_NATS_URL=tls://127.0.0.2:4222" \
		"WORKER_NATS_PASSWORD=1234567890" \
		"WORKER_NATS_CA=$pki/nats/ca.crt" \
		WORKER_OCR_PYTHON=- WORKER_OCR_RUNTIME_DIR=- \
		WORKER_OCR_DOWNLOAD_ENDPOINT=- WORKER_OCR_WORK_DIR=-
	(set -a && . "$dir/worker.env" && set +a && cd "$dir" && exec ./worker) \
		>"$dir/worker.log" 2>&1 &
	PIDS+=($!)
	for i in $(seq 1 30); do
		grep -q 'consumer: started' "$dir/worker.log" && break
		sleep 1
	done

	local token state
	token=$(sed -nE 's/^COORDINATOR_API_TOKEN=(.*)$/\1/p' "$stack/coordinator.env")
	state=$(proxy_get -q -O - --header "Authorization: Bearer $token" \
		http://trasgo-coordinator:3051/api/v1/workers/desktop-01 |
		python3 -I -c 'import json,sys; print(json.load(sys.stdin).get("state",""))' 2>/dev/null || true)
	"${compose[@]}" logs coordinator >"$dir/coordinator.log" 2>&1 || true

	local ok=1
	[[ "$health" == *'"ok"'* ]] || { echo "  REST /health over the proxy network: $health"; ok=0; }
	[[ "$unauth" == *401* ]] || { echo "  REST without token: $unauth"; ok=0; }
	[[ "$published" == '50051/tcp -> 127.0.0.2:50051' ]] || { echo "  coordinator published: $published"; ok=0; }
	[[ "$nats_published" == '4222/tcp -> 127.0.0.2:4222' ]] || { echo "  nats published: $nats_published"; ok=0; }
	[[ "$state" == idle ]] || { echo "  worker state '$state'"; ok=0; }
	grep -q 'consumer: started' "$dir/worker.log" || { echo "  worker consumer not started"; ok=0; }
	! grep -q 'loopback development only' "$dir/coordinator.log" "$dir/worker.log" || {
		echo "  insecure mode in use"
		ok=0
	}
	! grep -q 'Running in "debug" mode' "$dir/coordinator.log" || {
		echo "  Gin in debug mode"
		ok=0
	}
	if ((ok)); then
		pass "smoke: compose stack (NATS TLS, REST only on the proxy network, only gRPC and NATS published on 127.0.0.2), worker over mTLS (state $state)"
	else
		fail "smoke"
		tail -n 5 "$dir/coordinator.log" "$dir/worker.log"
		"${compose[@]}" logs --tail 5 nats
	fi
}

if [[ "$SMOKE" == --smoke ]]; then
	smoke
fi

exit "$FAILED"
