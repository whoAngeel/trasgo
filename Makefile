.PHONY: test-executor-race proto server client build stream-client nats-up nats-down nats-logs publisher subscriber js-setup js-publisher js-consumer

proto:
	mkdir -p gen
	protoc -I proto \
		--go_out=gen \
		--go_opt=paths=source_relative \
		--go-grpc_out=gen \
		--go-grpc_opt=paths=source_relative \
		proto/worker/v1/worker.proto

server:
	go run ./cmd/server

client:
	go run ./cmd/client

build:
	go build ./...

stream-client:
	go run ./cmd/stream-client

nats-up:
	docker compose -f labs/messaging/compose.yaml up -d

nats-down:
	docker compose -f labs/messaging/compose.yaml down

nats-logs:
	docker compose -f labs/messaging/compose.yaml logs -f

publisher:
	go run ./labs/messaging/publisher

subscriber:
	go run ./labs/messaging/subscriber

js-setup:
	go run ./labs/messaging/jetstream/setup

js-publisher:
	go run ./labs/messaging/jetstream/publisher

js-consumer:
	go run ./labs/messaging/jetstream/consumer

# Repeated race-detector run of the executor. The tests launch the
# race-instrumented test binary as a subprocess; atexit_sleep_ms=0 removes
# the race runtime's default 1s sleep at each subprocess exit.
test-executor-race:
	GORACE="atexit_sleep_ms=0" go test -race -count=100 -timeout=15m ./internal/executor
