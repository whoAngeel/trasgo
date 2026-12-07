#!/usr/bin/env bash
set -u

BASE="http://127.0.0.1:3051"
COORD="/tmp/wcoord"
WORKER="/tmp/wworker"
LOGDIR="/tmp/worker-experiments"
mkdir -p "$LOGDIR"

COORD_PID=""
WORKER_PID=""

cleanup() {
	if [ -n "$WORKER_PID" ]; then kill -INT "$WORKER_PID" 2>/dev/null || true; fi
	if [ -n "$COORD_PID" ]; then kill -INT "$COORD_PID" 2>/dev/null || true; fi
}
trap cleanup EXIT

port_open() {
	(exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null
}

wait_ports() {
	for _ in $(seq 1 100); do
		if port_open 50051 && port_open 3051; then return 0; fi
		sleep 0.1
	done
	return 1
}

job_id() {
	python3 -c 'import sys,json; print(json.load(sys.stdin)["id"])'
}

state_of() {
	curl -s "$BASE/api/v1/jobs/$1" | python3 -c 'import sys,json
try:
    print(json.load(sys.stdin).get("state","?"))
except Exception:
    print("?")'
}

progress_of() {
	curl -s "$BASE/api/v1/jobs/$1" | python3 -c 'import sys,json
try:
    print(json.load(sys.stdin).get("progress",-1))
except Exception:
    print(-1)'
}

running_ids() {
	curl -s "$BASE/api/v1/jobs?state=running" | python3 -c 'import sys,json
try:
    print(" ".join(x["id"] for x in json.load(sys.stdin)))
except Exception:
    print("")'
}

pending_count() {
	curl -s "$BASE/api/v1/jobs?state=pending" | python3 -c 'import sys,json
try:
    print(len(json.load(sys.stdin)))
except Exception:
    print(-1)'
}

post_job() {
	curl -s -o "$LOGDIR/post.json" -w '%{http_code}' \
		-X POST "$BASE/api/v1/jobs" \
		-H 'Content-Type: application/json' \
		-d "{\"type\":\"$1\",\"input\":\"$2\"}"
}

http_code() {
	curl -s -o /dev/null -w '%{http_code}' "$BASE$1"
}

start_coord() {
	"$COORD" > "$LOGDIR/coord.log" 2>&1 &
	COORD_PID=$!
	if ! wait_ports; then
		echo "  !! coordinador no arrancó"
		cat "$LOGDIR/coord.log"
		exit 1
	fi
}

echo "=== 1) Crear cinco jobs sin worker conectado ==="
start_coord
IDS=()
for i in 1 2 3 4 5; do
	code=$(post_job simulation "document-$i.pdf")
	id=$(job_id < "$LOGDIR/post.json")
	IDS+=("$id")
	echo "  create #$i -> HTTP $code id=$id state=$(state_of "$id")"
done
echo "  pending_count=$(pending_count)"

echo
echo "=== 4) Enviar un tipo de job inválido ==="
code=$(post_job bogus "x")
echo "  HTTP $code body=$(cat "$LOGDIR/post.json")"

echo
echo "=== 5) Consultar un UUID inexistente ==="
echo "  HTTP $(http_code /api/v1/jobs/00000000-0000-0000-0000-000000000000)"

echo
echo "=== 2-3) Iniciar worker; progreso durante ejecución ==="
"$WORKER" > "$LOGDIR/worker1.log" 2>&1 &
WORKER_PID=$!
RID=""
for _ in $(seq 1 30); do
	RID=$(running_ids | awk '{print $1}')
	[ -n "$RID" ] && break
	sleep 1
done
echo "  running_id=$RID state=$(state_of "$RID") progress_t1=$(progress_of "$RID")"
sleep 4
echo "  progress_t2=$(progress_of "$RID")"
echo "  pending_count=$(pending_count)"
echo "  (coord log) $(grep -E 'job assignment sent|job started|job progress' "$LOGDIR/coord.log" | tail -n 3 | tr '\n' '|')"

echo
echo "=== 6) Detener el worker durante una ejecución ==="
kill -INT "$WORKER_PID"; wait "$WORKER_PID" 2>/dev/null || true; WORKER_PID=""
sleep 2
echo "  job $RID state=$(state_of "$RID")  (esperado: running)"

echo
echo "=== 7) Reiniciar únicamente el worker (huérfano bloquea) ==="
code=$(post_job simulation "after-restart.pdf")
NEWID=$(job_id < "$LOGDIR/post.json")
echo "  nuevo job id=$NEWID http=$code state=$(state_of "$NEWID")"
"$WORKER" > "$LOGDIR/worker2.log" 2>&1 &
WORKER_PID=$!
sleep 14
echo "  orphan $RID state=$(state_of "$RID")"
echo "  new    $NEWID state=$(state_of "$NEWID")  (esperado: pending)"
echo "  running_ids=[$(running_ids)] pending_count=$(pending_count)"
kill -INT "$WORKER_PID"; wait "$WORKER_PID" 2>/dev/null || true; WORKER_PID=""

echo
echo "=== 8) Reiniciar el coordinador (se pierden los jobs) ==="
kill -INT "$COORD_PID"; wait "$COORD_PID" 2>/dev/null || true; COORD_PID=""
sleep 1
start_coord
for id in "${IDS[@]}" "$NEWID"; do
	echo "  $id -> HTTP $(http_code "/api/v1/jobs/$id")"
done

echo
echo "=== 9) Detener el coordinador (Ctrl+C) -> ambos puertos dejan de escuchar ==="
kill -INT "$COORD_PID"; wait "$COORD_PID" 2>/dev/null || true; COORD_PID=""
sleep 1
if port_open 50051; then echo "  gRPC 50051 OPEN"; else echo "  gRPC 50051 CLOSED"; fi
if port_open 3051; then echo "  HTTP 3051 OPEN"; else echo "  HTTP 3051 CLOSED"; fi
