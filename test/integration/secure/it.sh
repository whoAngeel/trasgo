#!/usr/bin/env bash
# Secure end-to-end integration harness (stage 9.8e). See README.md.
#
# Commands:
#   setup        build binaries, create the test PKI, secrets and NATS config
#   document     (re)generate the synthetic document of the current run
#   start NAME   start nats | coordinator | worker
#   stop NAME    stop nats | coordinator | worker (SIGTERM; nats: container)
#   scenarios    run scenarios 1-11 once and write the evidence
#   report       print the verdicts of the last scenarios run
#   teardown     stop every component started by this harness
#
# It never touches the owner's NATS server or any service it did not start:
# NATS runs in its own container (trasgo-it-nats) with its own ports and
# store directory. Secrets stay in $RUN/secrets (mode 0600) and are never
# printed or written to the evidence.
set -Eeuo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)
IT_DIR="$ROOT/test/integration/secure"
BASE=${TRASGO_IT_BASE:-$HOME/.cache/trasgo-it}
RUN=${TRASGO_IT_RUN:-$BASE/current}
# Use the real run directory: the OCR workspace rejects paths with symlinks.
if [[ -e "$RUN" ]]; then
	RUN=$(readlink -f "$RUN")
fi
ENV_FILE=${TRASGO_IT_ENV:-$ROOT/.env}
JOB_TIMEOUT=${TRASGO_IT_JOB_TIMEOUT:-900}

NATS_IMAGE=${TRASGO_IT_NATS_IMAGE:-nats:2.11-alpine}
NATS_CONTAINER=trasgo-it-nats
NATS_PORT=14222
NATS_MON_PORT=18222
GRPC_PORT=15051
HTTP_PORT=3051 # fixed by the coordinator (cmd/server/apiauth.go)
API="http://127.0.0.1:$HTTP_PORT/api/v1"
WORKER_ID=desktop-01 # fixed by the worker (cmd/stream-client/main.go)
HEARTBEAT_SECONDS=10 # returned by the coordinator at registration
OBSERVE_SECONDS=$((HEARTBEAT_SECONDS * 3 + 5))

die() {
	echo "it.sh: $*" >&2
	exit 1
}

need() {
	local cmd
	for cmd in "$@"; do
		command -v "$cmd" >/dev/null || die "missing command: $cmd"
	done
}

now() { date -u +%Y-%m-%dT%H:%M:%SZ; }

# ev appends one line to the evidence log and prints it on stderr, so it
# never mixes with values returned on stdout.
ev() { printf '%s %s\n' "$(now)" "$*" | tee -a "$RUN/evidence.log" >&2; }

# ---------------------------------------------------------------- setup

setup() {
	need openssl python3 curl docker go ss
	local run_id
	run_id=$(date -u +%Y%m%dT%H%M%SZ)
	local dir="$BASE/run-$run_id"
	mkdir -p "$BASE"
	mkdir -m 700 "$dir"
	mkdir -m 700 "$dir"/{pki,secrets,bin,logs,pids,nats,nats/js,ocr-work,coordinator}
	echo "$run_id" >"$dir/run-id"
	ln -sfn "$dir" "$BASE/current"
	RUN="$dir"

	echo "building binaries"
	(cd "$ROOT" && make proto >/dev/null &&
		go build -o "$RUN/bin/server" ./cmd/server &&
		go build -o "$RUN/bin/stream-client" ./cmd/stream-client)

	echo "creating test PKI"
	setup_pki

	echo "creating secrets"
	(
		umask 077
		openssl rand -hex 32 >"$RUN/secrets/api.token"
		printf 'Authorization: Bearer %s\n' "$(cat "$RUN/secrets/api.token")" \
			>"$RUN/secrets/auth.header"
		openssl rand -hex 32 >"$RUN/secrets/coordinator.nats.pass"
		openssl rand -hex 32 >"$RUN/secrets/worker.nats.pass"
		# nats-server parses a substituted variable as a config value: an
		# unquoted hex password starting with a digit is a parse error, so
		# the value carries its own quotes (docker --env-file keeps them).
		{
			printf 'COORDINATOR_NATS_PASSWORD="%s"\n' "$(cat "$RUN/secrets/coordinator.nats.pass")"
			printf 'WORKER_NATS_PASSWORD="%s"\n' "$(cat "$RUN/secrets/worker.nats.pass")"
		} >"$RUN/secrets/nats.env"
	)

	echo "writing NATS config from deploy/nats/nats-server.conf"
	python3 -I - "$ROOT/deploy/nats/nats-server.conf" "$RUN/nats/nats-server.conf" <<'PY'
import sys

src, dst = sys.argv[1], sys.argv[2]
text = open(src).read()
# Inside the container the broker listens on all interfaces; the host
# publishes the ports on 127.0.0.1 only. Permissions are kept verbatim.
for old, new in [
    ("listen: 127.0.0.1:4222", "listen: 0.0.0.0:4222"),
    ("http: 127.0.0.1:8222", "http: 0.0.0.0:8222"),
    ('"/etc/trasgo/nats/server.crt"', '"/etc/trasgo-it/nats-server.crt"'),
    ('"/etc/trasgo/nats/server.key"', '"/etc/trasgo-it/nats-server.key"'),
    ('"/var/lib/nats/jetstream"', '"/data"'),
]:
    if text.count(old) != 1:
        sys.exit(f"reference config changed: {old!r} not found exactly once")
    text = text.replace(old, new)
open(dst, "w").write(text)
PY
	cp "$RUN/pki/nats-server.crt" "$RUN/pki/nats-server.key" "$RUN/nats/"
	chmod 600 "$RUN/nats/nats-server.key"

	echo "generating the synthetic document"
	gen_document

	echo "run directory: $dir"
}

# sign NAME EXT_FILE: create NAME.key/NAME.crt signed by the test CA.
sign() {
	local name=$1 ext=$2
	(
		cd "$RUN/pki"
		umask 077
		openssl ecparam -name prime256v1 -genkey -noout -out "$name.key"
		openssl req -new -key "$name.key" -subj "/CN=$name" -out "$name.csr"
		openssl x509 -req -in "$name.csr" -sha256 -days 30 \
			-CA ca.crt -CAkey ca.key -CAcreateserial \
			-extfile "$ext" -out "$name.crt" 2>/dev/null
		rm -f "$name.csr"
	)
}

setup_pki() {
	(
		cd "$RUN/pki"
		umask 077
		openssl ecparam -name prime256v1 -genkey -noout -out ca.key
		openssl req -x509 -new -key ca.key -sha256 -days 30 \
			-subj "/CN=trasgo-it-ca" \
			-addext "basicConstraints=critical,CA:true" \
			-addext "keyUsage=critical,keyCertSign,cRLSign" \
			-out ca.crt
		cat >server-ext.cnf <<'EOF'
basicConstraints=critical,CA:false
keyUsage=critical,digitalSignature
extendedKeyUsage=serverAuth
subjectAltName=DNS:localhost,IP:127.0.0.1
EOF
		cat >worker-ext.cnf <<EOF
basicConstraints=critical,CA:false
keyUsage=critical,digitalSignature
extendedKeyUsage=clientAuth
subjectAltName=URI:trasgo://worker/$WORKER_ID
EOF
	)
	sign coordinator-grpc "$RUN/pki/server-ext.cnf"
	sign nats-server "$RUN/pki/server-ext.cnf"
	sign "$WORKER_ID" "$RUN/pki/worker-ext.cnf"
	chmod 644 "$RUN/pki/ca.crt"
}

gen_document() {
	python3 -I "$IT_DIR/gen_document.py" \
		"$RUN/trasgo-it-$(cat "$RUN/run-id").png" "$(cat "$RUN/run-id")"
}

# ---------------------------------------------------------- environment

# load_env sources the owner's env file (RustFS and OCR runtime settings).
load_env() {
	[[ -f "$ENV_FILE" ]] || die "env file not found: $ENV_FILE (set TRASGO_IT_ENV)"
	set -a
	# shellcheck disable=SC1090
	. "$ENV_FILE"
	set +a
}

load_env_value() {
	(load_env >/dev/null 2>&1 && printf '%s' "${!1:-}") || true
}

# secure_env removes every insecure development switch and pins the
# addresses of the isolated components, whatever the env file says.
secure_env() {
	unset COORDINATOR_GRPC_INSECURE WORKER_GRPC_INSECURE \
		COORDINATOR_API_INSECURE COORDINATOR_NATS_INSECURE \
		WORKER_NATS_INSECURE WORKER_START_PAUSED \
		WORKER_OCR_ALLOW_INSECURE_HTTP
}

coordinator_env() {
	load_env
	secure_env
	export COORDINATOR_GRPC_ADDR="127.0.0.1:$GRPC_PORT"
	export COORDINATOR_TLS_CERT="$RUN/pki/coordinator-grpc.crt"
	export COORDINATOR_TLS_KEY="$RUN/pki/coordinator-grpc.key"
	export COORDINATOR_TLS_CLIENT_CA="$RUN/pki/ca.crt"
	COORDINATOR_API_TOKEN=$(cat "$RUN/secrets/api.token")
	export COORDINATOR_API_TOKEN
	export COORDINATOR_NATS_URL="tls://localhost:$NATS_PORT"
	export COORDINATOR_NATS_USER=coordinator
	COORDINATOR_NATS_PASSWORD=$(cat "$RUN/secrets/coordinator.nats.pass")
	export COORDINATOR_NATS_PASSWORD
	export COORDINATOR_NATS_CA="$RUN/pki/ca.crt"
	export COORDINATOR_ENABLED_JOB_TYPES=ocr
	export WORKER_DB_PATH="$RUN/coordinator/coordinator.db"
}

worker_env() {
	load_env
	secure_env
	# The worker reaches documents through presigned URLs only.
	unset S3_ACCESS_KEY_ID S3_SECRET_ACCESS_KEY COORDINATOR_API_TOKEN
	export WORKER_COORDINATOR_ADDR="localhost:$GRPC_PORT"
	export WORKER_TLS_CERT="$RUN/pki/$WORKER_ID.crt"
	export WORKER_TLS_KEY="$RUN/pki/$WORKER_ID.key"
	export WORKER_TLS_CA="$RUN/pki/ca.crt"
	export WORKER_TLS_SERVER_NAME=localhost
	export WORKER_NATS_URL="tls://localhost:$NATS_PORT"
	export WORKER_NATS_USER=worker
	WORKER_NATS_PASSWORD=$(cat "$RUN/secrets/worker.nats.pass")
	export WORKER_NATS_PASSWORD
	export WORKER_NATS_CA="$RUN/pki/ca.crt"
	export WORKER_OCR_WORK_DIR="$RUN/ocr-work"
}

# ------------------------------------------------------------ processes

port_free() { ! ss -ltnH "sport = :$1" | grep -q .; }

pid_of() {
	local file="$RUN/pids/$1.pid"
	[[ -f "$file" ]] && kill -0 "$(cat "$file")" 2>/dev/null && cat "$file"
}

start() {
	[[ -d "$RUN/pki" ]] || die "run 'setup' first"
	case "$1" in
	nats)
		port_free "$NATS_PORT" && port_free "$NATS_MON_PORT" ||
			die "ports $NATS_PORT/$NATS_MON_PORT are in use"
		docker run -d --name "$NATS_CONTAINER" --user "$(id -u):$(id -g)" \
			--env-file "$RUN/secrets/nats.env" \
			-p "127.0.0.1:$NATS_PORT:4222" -p "127.0.0.1:$NATS_MON_PORT:8222" \
			-v "$RUN/nats:/etc/trasgo-it:ro" -v "$RUN/nats/js:/data" \
			"$NATS_IMAGE" -c /etc/trasgo-it/nats-server.conf >/dev/null
		wait_until 30 "NATS monitoring" nats_up
		;;
	coordinator)
		[[ -z "$(pid_of coordinator)" ]] || die "coordinator already running"
		port_free "$HTTP_PORT" && port_free "$GRPC_PORT" ||
			die "ports $HTTP_PORT/$GRPC_PORT are in use"
		(
			coordinator_env
			cd "$RUN/coordinator"
			exec "$RUN/bin/server"
		) >>"$RUN/logs/coordinator.log" 2>&1 </dev/null &
		echo $! >"$RUN/pids/coordinator.pid"
		wait_until 60 "coordinator health" coordinator_up
		;;
	worker)
		[[ -z "$(pid_of worker)" ]] || die "worker already running"
		(
			worker_env
			cd "$ROOT"
			exec "$RUN/bin/stream-client"
		) >>"$RUN/logs/worker.log" 2>&1 </dev/null &
		echo $! >"$RUN/pids/worker.pid"
		;;
	*) die "unknown component: $1" ;;
	esac
}

stop() {
	case "$1" in
	nats) docker rm -f "$NATS_CONTAINER" >/dev/null 2>&1 || true ;;
	coordinator | worker)
		local pid
		pid=$(pid_of "$1") || return 0
		kill -TERM "$pid"
		wait_until 60 "$1 exit" not_running "$pid"
		;;
	*) die "unknown component: $1" ;;
	esac
}

not_running() { ! kill -0 "$1" 2>/dev/null; }
nats_up() { curl -fsS "http://127.0.0.1:$NATS_MON_PORT/healthz" >/dev/null 2>&1; }
coordinator_up() {
	[[ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$HTTP_PORT/health")" == 200 ]]
}

teardown() {
	stop worker
	stop coordinator
	stop nats
}

# -------------------------------------------------------------- helpers

# wait_until SECONDS DESCRIPTION COMMAND...
wait_until() {
	local timeout=$1 what=$2
	shift 2
	local start=$SECONDS deadline=$((SECONDS + timeout)) next=$((SECONDS + 30))
	until "$@"; do
		((SECONDS < deadline)) || {
			echo "timeout after ${timeout}s waiting for $what" >&2
			return 1
		}
		if ((SECONDS >= next)); then
			echo "$(now) waiting for $what ($((SECONDS - start))s)" >&2
			next=$((SECONDS + 30))
		fi
		sleep 1
	done
}

# api METHOD PATH [curl args...]: authenticated REST call, body on stdout.
api() {
	local method=$1 path=$2
	shift 2
	curl -sS -X "$method" -H @"$RUN/secrets/auth.header" "$@" "$API$path"
}

# jf FIELD.PATH: read a field from the JSON on stdin ("" when absent).
jf() {
	python3 -I -c '
import json, sys
d = json.load(sys.stdin)
for k in sys.argv[1].split("."):
    d = d.get(k) if isinstance(d, dict) else None
if isinstance(d, bool):
    print("true" if d else "false")
elif d is None:
    print("")
elif isinstance(d, (dict, list)):
    print(json.dumps(d))
else:
    print(d)
' "$1"
}

job_json() { api GET "/jobs/$1"; }
job_state() { job_json "$1" | jf state; }
worker_json() { api GET "/workers/$WORKER_ID"; }

# db_job ID: state and attempt straight from SQLite (read-only).
db_job() {
	python3 -I - "$RUN/coordinator/coordinator.db" "$1" <<'PY'
import sqlite3, sys

con = sqlite3.connect(f"file:{sys.argv[1]}?mode=ro", uri=True)
row = con.execute(
    "SELECT state, attempt, worker_id FROM jobs WHERE id = ?", (sys.argv[2],)
).fetchone()
print("missing" if row is None else f"db_state={row[0]} attempt={row[1]} db_worker={row[2]}")
PY
}

# consumer: JetStream consumer counters from the NATS monitoring endpoint.
consumer() {
	curl -fsS "http://127.0.0.1:$NATS_MON_PORT/jsz?accounts=true&streams=true&consumers=true" |
		python3 -I -c '
import json, sys
d = json.load(sys.stdin)
for acc in d.get("account_details", []):
    for st in acc.get("stream_detail", []):
        for c in st.get("consumer_detail", []) or []:
            if st["name"] == "WORKER_JOBS" and c["name"] == "GPU_WORKER":
                print("delivered_stream_seq=%d ack_floor_stream_seq=%d num_ack_pending=%d num_redelivered=%d num_pending=%d" % (
                    c["delivered"]["stream_seq"], c["ack_floor"]["stream_seq"],
                    c["num_ack_pending"], c["num_redelivered"], c["num_pending"]))
                sys.exit(0)
print("consumer=missing")
'
}

acked() {
	local c
	c=$(consumer)
	[[ "$c" == *"num_ack_pending=0 "* ]] || return 1
	local delivered floor
	delivered=$(sed -E 's/.*delivered_stream_seq=([0-9]+).*/\1/' <<<"$c")
	floor=$(sed -E 's/.*ack_floor_stream_seq=([0-9]+).*/\1/' <<<"$c")
	[[ "$delivered" == "$floor" ]]
}

# deliveries ID: num_delivered values the worker logged for a job.
deliveries() {
	grep -F "$1" "$RUN/logs/worker.log" 2>/dev/null |
		grep -oE 'num_delivered=[0-9]+' | sort -u | tr '\n' ' ' || true
}

state_is() { [[ "$(job_state "$1")" == "$2" ]]; }
terminal() { [[ "$(job_state "$1")" =~ ^(completed|failed|canceled)$ ]]; }

# job_evidence NAME ID: record a job without its OCR text.
job_evidence() {
	local name=$1 id=$2 body
	body=$(job_json "$id")
	local result_len result_sha
	result_len=$(jf result <<<"$body" | tr -d '\n' | wc -c)
	result_sha=$(jf result <<<"$body" | tr -d '\n' | sha256sum | cut -c1-16)
	ev "$name id=$id state=$(jf state <<<"$body") worker=$(jf worker_id <<<"$body")" \
		"created=$(jf created_at <<<"$body") started=$(jf started_at <<<"$body")" \
		"finished=$(jf finished_at <<<"$body") error=$(jf error <<<"$body")" \
		"result_bytes=$result_len result_sha256_16=$result_sha" \
		"$(db_job "$id") deliveries=[$(deliveries "$id")]"
}

worker_evidence() {
	local body
	body=$(worker_json)
	ev "worker state=$(jf state <<<"$body")" \
		"applied_mode=$(jf availability.applied_mode <<<"$body")" \
		"applied_revision=$(jf availability.applied_revision <<<"$body")" \
		"reported_at=$(jf availability.reported_at <<<"$body")" \
		"current=$(jf availability.current <<<"$body") last_seen=$(jf last_seen <<<"$body")"
}

worker_is() {
	local body
	body=$(worker_json) || return 1
	[[ "$(jf state <<<"$body")" == "$1" &&
		"$(jf availability.current <<<"$body")" == true ]]
}

create_job() {
	local doc=$1 body
	body=$(api POST /jobs -H 'Content-Type: application/json' \
		-d "{\"type\":\"ocr\",\"input\":\"{\\\"document_id\\\":\\\"$doc\\\"}\"}")
	jf id <<<"$body"
}

set_mode() {
	local body
	body=$(api PUT "/workers/$WORKER_ID/availability" \
		-H 'Content-Type: application/json' -d "{\"desired_mode\":\"$1\"}")
	ev "PUT availability mode=$1 response=$(python3 -I -c '
import json, sys
d = json.load(sys.stdin)
print("mode=%s revision=%s changed=%s updated_at=%s" % (d.get("desired_mode"), d.get("revision"), d.get("changed"), d.get("updated_at")))
' <<<"$body")"
	jf revision <<<"$body"
}

python_runtimes() { pgrep -af 'ocr_runtime\.runner|worker_runtime\.runner' || true; }
leftover_dirs() { find "$RUN/ocr-work" -mindepth 1 -maxdepth 1 -name 'trasgo-job-*' 2>/dev/null; }

# ------------------------------------------------------------ scenarios

VERDICTS=()
FAILED=""

verdict() {
	VERDICTS+=("$1 $2")
	ev "SCENARIO $1 $2${3:+ - $3}"
	[[ "$2" == PASS ]] || FAILED=$1
}

# run_scenario N FUNCTION: skip as BLOCKED after an earlier failure.
run_scenario() {
	local n=$1 fn=$2
	if [[ -n "$FAILED" ]]; then
		verdict "$n" BLOCKED "scenario $FAILED did not pass"
		return
	fi
	ev "--- scenario $n"
	if ! "$fn"; then
		[[ "$FAILED" == "$n" ]] || verdict "$n" FAIL "${REASON:-see evidence above}"
	fi
	REASON=""
}

DOC=""
JOB1="" JOB2="" JOB3="" JOB4=""
REV_PAUSE=""

s1_start() {
	start nats || { REASON="NATS did not start"; return 1; }
	start coordinator || { REASON="coordinator did not start"; return 1; }
	start worker
	wait_until 300 "worker idle over mTLS" worker_is idle ||
		{ REASON="worker did not register"; return 1; }
	[[ "$(worker_json | jf capabilities)" == *'"ocr"'* ]] ||
		{ REASON="worker does not advertise the ocr capability"; return 1; }
	local code
	code=$(curl -s -o /dev/null -w '%{http_code}' "$API/jobs")
	ev "REST without token -> HTTP $code"
	[[ "$code" == 401 ]] || { REASON="REST accepted a request without token"; return 1; }
	if grep -q 'loopback development only' "$RUN/logs/coordinator.log" "$RUN/logs/worker.log"; then
		REASON="a component logged an insecure mode"
		return 1
	fi
	ev "NATS container=$NATS_CONTAINER image=$NATS_IMAGE port=$NATS_PORT (TLS, user/password)"
	ev "consumer $(consumer)"
	worker_evidence
	verdict 1 PASS
}

s2_upload() {
	local file
	file="$RUN/trasgo-it-$(cat "$RUN/run-id").png"
	local body
	body=$(api POST /documents -F "file=@$file;type=image/png")
	DOC=$(jf id <<<"$body")
	local sha
	sha=$(sha256sum "$file" | cut -d' ' -f1)
	ev "document id=$DOC name=$(jf original_name <<<"$body") state=$(jf state <<<"$body")" \
		"size=$(jf size_bytes <<<"$body") sha256_match=$([[ "$(jf sha256 <<<"$body")" == "$sha" ]] && echo yes || echo no)" \
		"object=documents/$DOC/original"
	[[ -n "$DOC" && "$(jf state <<<"$body")" == ready ]] ||
		{ REASON="upload did not reach ready"; return 1; }
	verdict 2 PASS
}

s3_first_job() {
	JOB1=$(create_job "$DOC")
	ev "created job1=$JOB1"
	wait_until "$JOB_TIMEOUT" "job1 terminal" terminal "$JOB1" ||
		{ REASON="job1 did not finish"; return 1; }
	wait_until 30 "job1 ack" acked || true
	job_evidence job1 "$JOB1"
	ev "consumer $(consumer)"
	state_is "$JOB1" completed || { REASON="job1 not completed"; return 1; }
	acked || { REASON="JetStream ack not observed"; return 1; }
	verdict 3 PASS
}

s4_pause_during_job() {
	JOB2=$(create_job "$DOC")
	JOB3=$(create_job "$DOC")
	ev "created job2=$JOB2 job3=$JOB3"
	wait_until "$JOB_TIMEOUT" "job2 running" state_is "$JOB2" running ||
		{ REASON="job2 never ran"; return 1; }
	REV_PAUSE=$(set_mode paused)
	[[ -n "$REV_PAUSE" ]] || { REASON="PUT paused failed"; return 1; }
	verdict 4 PASS
}

paused_while_busy() {
	local body
	body=$(worker_json)
	[[ "$(jf availability.applied_mode <<<"$body")" == paused &&
		"$(jf availability.applied_revision <<<"$body")" == "$REV_PAUSE" &&
		"$(jf availability.current <<<"$body")" == true &&
		"$(jf state <<<"$body")" == busy ]]
}

s5_applied_while_busy() {
	local deadline=$((SECONDS + JOB_TIMEOUT))
	while ((SECONDS < deadline)); do
		if paused_while_busy && state_is "$JOB2" running; then
			worker_evidence
			ev "job2 state=running while applied_mode=paused"
			verdict 5 PASS
			return 0
		fi
		if terminal "$JOB2"; then
			worker_evidence
			REASON="job2 finished before the worker reported paused while busy"
			return 1
		fi
		sleep 1
	done
	REASON="timeout"
	return 1
}

# stays_pending ID SECONDS: the job stays pending with no attempt.
stays_pending() {
	local id=$1 end=$((SECONDS + $2))
	while ((SECONDS < end)); do
		[[ "$(job_state "$id")" == pending && "$(db_job "$id")" == *"attempt=0 "* ]] ||
			return 1
		sleep 2
	done
}

s6_first_finishes_second_waits() {
	wait_until "$JOB_TIMEOUT" "job2 terminal" terminal "$JOB2" ||
		{ REASON="job2 did not finish"; return 1; }
	wait_until 30 "job2 ack" acked || true
	job_evidence job2 "$JOB2"
	ev "consumer $(consumer)"
	state_is "$JOB2" completed || { REASON="job2 not completed"; return 1; }
	stays_pending "$JOB3" "$OBSERVE_SECONDS" || {
		job_evidence job3 "$JOB3"
		REASON="job3 left pending while paused"
		return 1
	}
	job_evidence job3 "$JOB3"
	worker_evidence
	worker_is paused || { REASON="worker not reported paused"; return 1; }
	verdict 6 PASS
}

s7_restart_coordinator() {
	local before
	before=$(pid_of coordinator)
	stop coordinator || { REASON="coordinator did not stop"; return 1; }
	ev "coordinator stopped pid=$before"
	start coordinator || { REASON="coordinator did not restart"; return 1; }
	ev "coordinator started pid=$(pid_of coordinator)"
	wait_until 120 "worker reconnected" worker_is paused ||
		{ REASON="worker did not reconnect paused"; return 1; }
	worker_evidence
	verdict 7 PASS
}

s8_pause_persists() {
	local desired
	desired=$(api GET "/workers/$WORKER_ID/availability")
	ev "desired mode=$(jf desired_mode <<<"$desired") revision=$(jf revision <<<"$desired")"
	[[ "$(jf desired_mode <<<"$desired")" == paused && "$(jf revision <<<"$desired")" == "$REV_PAUSE" ]] ||
		{ REASON="desired mode lost after restart"; return 1; }
	stays_pending "$JOB3" "$OBSERVE_SECONDS" ||
		{ REASON="job3 acquired while paused"; return 1; }
	job_evidence job3 "$JOB3"
	worker_evidence
	local body
	body=$(worker_json)
	[[ "$(jf availability.applied_mode <<<"$body")" == paused &&
		"$(jf availability.applied_revision <<<"$body")" == "$REV_PAUSE" ]] ||
		{ REASON="applied mode differs after restart"; return 1; }
	ev "consumer $(consumer)"
	verdict 8 PASS
}

s9_resume() {
	set_mode enabled >/dev/null
	wait_until "$JOB_TIMEOUT" "job3 terminal" terminal "$JOB3" ||
		{ REASON="job3 did not finish"; return 1; }
	wait_until 30 "job3 ack" acked || true
	job_evidence job3 "$JOB3"
	worker_evidence
	ev "consumer $(consumer)"
	state_is "$JOB3" completed || { REASON="job3 not completed"; return 1; }
	verdict 9 PASS
}

s10_worker_crash() {
	JOB4=$(create_job "$DOC")
	ev "created job4=$JOB4"
	wait_until "$JOB_TIMEOUT" "job4 running" state_is "$JOB4" running ||
		{ REASON="job4 never ran"; return 1; }
	sleep 5
	local pid
	pid=$(pid_of worker)
	ev "runtimes before kill: $(python_runtimes | wc -l)"
	kill -KILL "$pid"
	ev "worker killed with SIGKILL pid=$pid"
	wait_until 10 "worker exit" not_running "$pid" || true
	sleep 3
	ev "runtimes after kill: $(python_runtimes | wc -l)"
	job_evidence job4-after-kill "$JOB4"
	ev "consumer $(consumer)"
	start worker
	ev "worker restarted pid=$(pid_of worker)"
	wait_until "$JOB_TIMEOUT" "job4 terminal" terminal "$JOB4" ||
		{ REASON="job4 did not recover"; return 1; }
	wait_until 30 "job4 ack" acked || true
	job_evidence job4 "$JOB4"
	ev "consumer $(consumer)"
	state_is "$JOB4" completed || { REASON="job4 not completed"; return 1; }
	verdict 10 PASS
}

s11_no_leftovers() {
	wait_until 60 "worker idle" worker_is idle || true
	local runtimes dirs
	runtimes=$(python_runtimes)
	dirs=$(leftover_dirs)
	ev "python runtimes: $(printf '%s' "$runtimes" | grep -c . || true)"
	ev "leftover workspace dirs: $(printf '%s' "$dirs" | grep -c . || true)"
	[[ -z "$runtimes" && -z "$dirs" ]] ||
		{ REASON="orphan runtime or leftover temporary directory"; return 1; }
	verdict 11 PASS
}

scenarios() {
	[[ -d "$RUN/pki" ]] || die "run 'setup' first"
	need python3 curl docker pgrep sha256sum
	[[ ! -s "$RUN/evidence.log" ]] || die "evidence exists; run setup again for a new run"
	ev "run $(cat "$RUN/run-id") commit=$(git -C "$ROOT" rev-parse --short HEAD)"
	run_scenario 1 s1_start
	run_scenario 2 s2_upload
	run_scenario 3 s3_first_job
	run_scenario 4 s4_pause_during_job
	run_scenario 5 s5_applied_while_busy
	run_scenario 6 s6_first_finishes_second_waits
	run_scenario 7 s7_restart_coordinator
	run_scenario 8 s8_pause_persists
	run_scenario 9 s9_resume
	run_scenario 10 s10_worker_crash
	run_scenario 11 s11_no_leftovers
	printf '%s\n' "${VERDICTS[@]}" >"$RUN/verdicts"
	report
}

report() {
	echo "evidence: $RUN/evidence.log"
	cat "$RUN/verdicts"
}

case "${1:-}" in
setup) setup ;;
document) gen_document ;;
start) start "${2:?component}" ;;
stop) stop "${2:?component}" ;;
scenarios) scenarios ;;
report) report ;;
teardown) teardown ;;
*) sed -n '2,11p' "$0" | sed 's/^# \{0,1\}//' && exit 2 ;;
esac
