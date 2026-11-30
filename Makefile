.PHONY: proto server client build stream-client

proto:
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