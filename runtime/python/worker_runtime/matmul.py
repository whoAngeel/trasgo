"""matmul operation: one matrix multiplication on the worker's accelerator.

Input (the IPC request's input string): a JSON object {"size": N}, with N an
integer in [1, MAX_SIZE]. Output: a JSON string with the device, backend,
timing, CPU-reference validation and allocator memory figures. Matrices are
never returned.

The device comes from WORKER_DEVICE (see device.py). With "auto", a machine
without CUDA or MPS is an error rather than a silent CPU run; WORKER_DEVICE=cpu
must be set explicitly to run on CPU.

torch is imported lazily so that the runner stays importable without it.
"""

from __future__ import annotations

import json
import os
from dataclasses import asdict

from worker_runtime.device import ENV_VAR, backend_info, resolve_device
from worker_runtime.errors import InvalidInput
from worker_runtime.smoke import run_smoke

MAX_SIZE = 8192
INPUT_FIELDS = ("size",)


def parse_input(raw: str) -> int:
    """Validate the input and return the matrix size. Never touches torch."""
    try:
        data = json.loads(raw)
    except json.JSONDecodeError as exc:
        raise InvalidInput("matmul input must be a JSON object") from exc
    if not isinstance(data, dict):
        raise InvalidInput("matmul input must be a JSON object")

    unknown = sorted(set(data) - set(INPUT_FIELDS))
    if unknown:
        raise InvalidInput(f"unknown matmul input fields: {', '.join(unknown)}")
    if "size" not in data:
        raise InvalidInput("matmul input requires 'size'")

    size = data["size"]
    # bool is a subclass of int: true must not pass as 1.
    if type(size) is not int:
        raise InvalidInput("size must be an integer")
    if not 1 <= size <= MAX_SIZE:
        raise InvalidInput(f"size must be between 1 and {MAX_SIZE}, got {size}")
    return size


def select_device() -> str:
    device = resolve_device()
    if device == "cpu" and os.environ.get(ENV_VAR, "").strip().lower() != "cpu":
        raise RuntimeError(f"no accelerator available; set {ENV_VAR}=cpu to run matmul on CPU")
    return device


def matmul(raw_input: str) -> str:
    size = parse_input(raw_input)
    device = select_device()
    info = backend_info(device)

    import torch

    report = run_smoke(device, size=size)
    if not report["valid"]:
        raise RuntimeError("matmul validation failed: " + "; ".join(report["failures"]))
    return json.dumps({"torch": torch.__version__, **asdict(info), **report})
