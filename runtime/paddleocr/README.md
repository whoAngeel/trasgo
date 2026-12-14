# PaddleOCR runtime (stage 9.5.2)

One-shot OCR runtime speaking the worker IPC protocol v1. PaddleOCR-VL-1.8 with the native
Paddle backend, on the GPU only. Separate from `runtime/python` (torch cu132): this project
uses `paddlepaddle-gpu==3.4.0` (cu130) and cannot share that environment.

## Setup (Linux + NVIDIA, driver R580+)

```sh
cd runtime/paddleocr
uv sync
uv run hf download PaddlePaddle/PaddleOCR-VL-1.8 --revision 104b2c073daf3dd0fa96d2f1eca46c5002f0e6f5 --local-dir models/PaddleOCR-VL-1.8
uv run hf download PaddlePaddle/PP-DocLayoutV4 --revision d77d29861881a39d6ca2585a586c34d8e0caffb1 --local-dir models/PP-DocLayoutV4
```

The runtime never downloads. It checks that each model file exists and that its
`.cache/huggingface/download/<file>.metadata` records the pinned revision. Weights and the
venv are gitignored.

## IPC contract

Run: `.venv/bin/python -m ocr_runtime.runner` in `runtime/paddleocr`.

- stdin: `{"version": 1, "job_id": "...", "operation": "ocr", "input": "{\"document_id\": \"invoice_mx\"}"}`
- stdout: one line, `{"version": 1, "ok": true, "result": "<json string>"}` (exit 0) or
  `{"version": 1, "ok": false, "error": {"code": "...", "message": "..."}}` (exit 1).
- stderr: logs only; the recognized content is never logged.
- Error codes: `invalid_request`, `unsupported_operation`, `invalid_input`, `operation_failed`.
- Only operation: `ocr`.

`input` is a JSON object with exactly `document_id`, matching `[a-z0-9][a-z0-9_-]{0,63}`,
resolved only through `documents/catalog.json` (the resolved file must stay inside
`documents/`). Paths, URLs and inline images are rejected with `invalid_input`.

Input limits, checked before paddle is imported: PNG or JPEG, at most 10 MiB, each side in
[64, 4096] px, at most 12 MP. Missing or mismatched models and a missing CUDA device fail with
`operation_failed`; there is no CPU fallback.

`result` (schema_version 1):

```json
{
  "schema_version": 1,
  "engine": {"name": "paddleocr-vl", "model": "PaddlePaddle/PaddleOCR-VL-1.8", "model_revision": "...",
             "layout_model": "PaddlePaddle/PP-DocLayoutV4", "layout_model_revision": "...",
             "paddle": "3.4.0", "paddleocr": "3.8.0"},
  "device": {"id": "gpu:0", "name": "NVIDIA GeForce RTX 4070", "cuda": "13.0"},
  "document_id": "invoice_mx",
  "image": {"format": "PNG", "width": 1240, "height": 1754, "bytes": 113000},
  "markdown": "...",
  "regions": [{"order": 1, "label": "doc_title", "bbox": [x1, y1, x2, y2]}],
  "metrics": {"seconds": {"import": 0, "model_load": 0, "inference": 0, "total": 0},
              "vram_bytes": {"max_allocated": 0, "max_reserved": 0},
              "child_processes": []}
}
```

The text lives only in `markdown` (tables as HTML); `regions` carry layout labels, boxes and
reading order without repeating it. No per-text confidence is reported: the VLM does not
produce one. A response larger than the 1 MiB stdout limit of the Go executor is replaced by
an explicit `operation_failed` error, never truncated.

`metrics.child_processes` lists the names of descendant processes seen during inference.

## Running it from the worker

`cmd/stream-client` enables this runtime independently of the PyTorch one:

| Variable | Meaning |
|---|---|
| `WORKER_OCR_PYTHON` | absolute path of `runtime/paddleocr/.venv/bin/python` |
| `WORKER_OCR_RUNTIME_DIR` | absolute path of `runtime/paddleocr` |
| `WORKER_OCR_DOWNLOAD_ENDPOINT` | `scheme://host[:port]` of the RustFS object store; required when the OCR runtime is enabled |
| `WORKER_OCR_ALLOW_INSECURE_HTTP` | `true`/`false` (default `false`); allows an `http://` endpoint, development only |
| `WORKER_OCR_WORK_DIR` | directorio base de las ejecuciones OCR; por defecto `os.TempDir()/trasgo-ocr`, se crea con `0700` y el worker lo bloquea con `flock` mientras está activo (ver `docs/workspace.md`) |

The runtime variables must be set together. At startup the worker runs `ocr` on `invoice_mx`
(3 min timeout) and checks the result reports a GPU device, non-empty markdown and regions; on
failure it exits before registering or consuming jobs. The catalog (`invoice_mx`) is only for
that startup smoke test and for the runtime's own tests: real OCR jobs need a ready document
UUID as input, `{"document_id":"<uuid>"}`. The worker authorizes the download through
`GetDocumentAccess` (job id plus lease), downloads the document into
`WORKER_OCR_WORK_DIR`, and passes the local `file_path` to the runtime. Historical OCR jobs
whose input has no `document_id` (for example `invoice_mx`) fail terminally as invalid input
instead of running the catalog document or blocking the queue — but only once `ocr` is enabled
in the coordinator. Only then is `ocr` announced. The coordinator accepts `ocr` jobs only when
enabled explicitly: `COORDINATOR_ENABLED_JOB_TYPES=simulation,matmul,ocr` (the default stays
`simulation,matmul`, so `ocr` stays out unless enabled).

## Tests

```sh
uv run pytest -q                 # mocks; GPU test skipped without paddle/models
uv run pytest -q -m hardware -s  # real IPC run on invoice_mx (GPU)
```
