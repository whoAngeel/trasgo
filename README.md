#


### Regenerar el codigo de pb(proto buffer)
```
protoc -I proto \
  --go_out=gen \
  --go_opt=paths=source_relative \
  --go-grpc_out=gen \
  --go-grpc_opt=paths=source_relative \
  proto/worker/v1/worker.proto
```

### Client GPRCurl 
```
grpcurl -plaintext \
  -import-path proto \
  -proto worker/v1/worker.proto \
  -d '{}' \
  localhost:50051 \
  worker.v1.WorkerService/Ping
```

### GET WORKER GRPCURL
```
watch -n 2 'grpcurl -plaintext \
  -import-path proto \
  -proto worker/v1/worker.proto \
  -d "{\"worker_id\":\"desktop-01\"}" \
  localhost:50051 \
  worker.v1.WorkerService/GetWorker'

```