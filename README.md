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
### Tipos de job habilitados
`COORDINATOR_ENABLED_JOB_TYPES` (por defecto `simulation,matmul`) controla qué
tipos admite `POST /api/v1/jobs`. Ver [docs/job-types.md](docs/job-types.md).

### Documentos

`POST /api/v1/documents` sube imágenes PNG/JPEG a RustFS (S3) y `GET /api/v1/documents/:id`
consulta sus metadatos. Ver [docs/documents.md](docs/documents.md).
