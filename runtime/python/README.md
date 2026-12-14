# worker-runtime (Python)

Inference runtime launched by the Go worker. Managed with [uv](https://docs.astral.sh/uv/);
Python is pinned to 3.12 (`requires-python = ">=3.12,<3.13"`).

```sh
uv sync                                   # create .venv from uv.lock
uv run python -m worker_runtime           # resolved device and backend as JSON
uv run python -m worker_runtime.smoke     # matmul smoke test on the resolved device
uv run pytest -q                          # unit tests; hardware tests skip without an accelerator
uv run pytest -q -m hardware              # only tests on a real accelerator
```

## IPC protocol (v1)

The Go worker (`internal/executor`, `PythonExecutor`) starts one process per task with the
virtual environment interpreter directly (no shell, no `uv run`):
`.venv/bin/python -m worker_runtime.runner`, working directory `runtime/python`.

- stdin: one JSON request, then EOF:
  `{"version": 1, "job_id": "...", "operation": "...", "input": "..."}`
- stdout: exactly one JSON response, nothing else:
  - `{"version": 1, "ok": true, "result": "..."}` with exit code 0
  - `{"version": 1, "ok": false, "error": {"code": "...", "message": "..."}}` with exit code 1
- stderr: logs only.

Error codes: `invalid_request`, `unsupported_operation`, `invalid_input`, `operation_failed`.
Unknown fields are rejected on both sides. Supported operations: `echo` (diagnostic) and
`matmul`.

### `matmul`

Input: the job input is a JSON object `{"size": N}` with `N` an integer in `[1, 8192]`.
It is validated before torch is imported; invalid input fails with `invalid_input`.
The device comes from `WORKER_DEVICE`; with `auto`, a machine without CUDA or MPS fails
instead of running on CPU. The result is a JSON string with the device, backend, timing,
CPU-reference validation and allocator memory figures; matrices are never returned.

## Running it from the worker

`cmd/stream-client` enables the runtime with environment variables. Without them the worker
only runs `simulation` and needs neither Python nor CUDA.

| Variable | Meaning |
|---|---|
| `WORKER_PYTHON` | absolute path of the interpreter, e.g. `<repo>/runtime/python/.venv/bin/python` |
| `WORKER_RUNTIME_DIR` | absolute path of `runtime/python` |
| `WORKER_DEVICE` | `cuda`, `mps` or `cpu`; required and explicit when the runtime is enabled |

At startup the worker runs a `{"size": 64}` matmul through the runtime. If it fails, the
worker exits instead of announcing `matmul`. Each job then runs
`$WORKER_PYTHON -m worker_runtime.runner` in `WORKER_RUNTIME_DIR`, in its own process group.

The own process group keeps Ctrl+C away from the runtime: the worker stops it on shutdown
(SIGTERM, then SIGKILL after the grace period). If the worker itself is killed with SIGKILL or
crashes, on Linux the kernel sends SIGKILL to the runtime (parent death signal), so it does not
keep running and holding the GPU. Linux sends that signal when the *thread* that started the
runtime exits, so the executor keeps that thread locked until the runtime has been waited for.
Only the runtime process is covered, not processes it starts (`runner.py` starts none); the
interrupted job is recovered by lease expiry and redelivery. Other systems have no such signal.

### Error handling under the current consumer policy

| Executor outcome | Supervisor action |
|---|---|
| `context.Canceled` / `context.DeadlineExceeded` (lease or ACK renewal lost, worker shutdown, `MaxExecutionTime`) | interruption: no `FailJob`, no ACK; the job is recovered by redelivery or the reaper |
| `*TaskError` (`invalid_input`, `operation_failed`, `unsupported_operation`) | terminal: `FailJob` + ACK |
| `*ProcessError` (crash, unexpected exit code, start failure) | terminal: `FailJob` + ACK |
| `ErrProtocol`, `ErrOutputLimitExceeded` | terminal: `FailJob` + ACK |

The executor never retries.

## Device selection

`WORKER_DEVICE` selects the logical device: `auto` (default), `cuda`, `mps` or `cpu`.
`auto` prefers `cuda`, then `mps`, then `cpu`. An explicitly requested device that is
not available fails; it never falls back to CPU.

The backend is reported separately from the device: a `cuda` device is backed by NVIDIA
CUDA (`torch.version.cuda`) or AMD ROCm (`torch.version.hip`), since PyTorch exposes both
through `torch.cuda`.

## Smoke test output

stdout carries one JSON object; logs go to stderr. Exit codes: `0` valid, `1` device
cannot be resolved, `2` validation failed (result not on the requested device, or not
matching the CPU reference). Memory figures come from the PyTorch allocator and are
`null` where the backend has no API (all on CPU; peaks on MPS). `allocated_after_release_bytes`
reaching 0 does not prove the process freed all device memory: the CUDA context and
allocator cache stay mapped until the process exits.

## Tested platforms

| Platform | Backend | torch | Status |
|---|---|---|---|
| Omarchy Linux, RTX 4070 12 GB, driver 620.73.04 | CUDA 13.2 (`cu132` wheel) | 2.15.0 | unit + hardware tests, smoke test and VRAM release on process exit verified |
| Debian 13 VM, no GPU | CPU | 2.15.0+cpu (test-only) | unit tests and CPU smoke test verified |
| Windows | — | — | not tested; PyPI torch is CPU-only there |
| macOS (MPS) | — | — | not tested |
| ROCm | — | — | not tested |

No platform-specific package indexes are configured yet: `uv.lock` resolves torch from PyPI.
