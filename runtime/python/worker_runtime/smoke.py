"""Hardware smoke test: run a matmul on the resolved device and report evidence.

Usage: python -m worker_runtime.smoke [--size N] [--hold SECONDS]

stdout carries exactly one JSON object; logs go to stderr. The exit code is
0 when validation passes, 1 when the device cannot be resolved and 2 when
validation fails.

--hold keeps the tensors alive so an external tool (nvidia-smi) can observe
the process using the GPU before it exits.

Memory figures describe the PyTorch allocator only. allocated_after_release
reaching 0 does not prove the process released all device memory: the CUDA
context and allocator cache stay mapped until the process exits.
"""

from __future__ import annotations

import argparse
import json
import logging
import math
import sys
import time
from dataclasses import asdict

from worker_runtime.device import DeviceUnavailableError, backend_info, resolve_device

log = logging.getLogger("worker_runtime.smoke")

EXIT_OK = 0
EXIT_DEVICE_ERROR = 1
EXIT_VALIDATION_FAILED = 2

# TF32 and kernel differences make accelerator results inexact.
RTOL = 1e-2
ATOL = 1e-1


def _synchronize(torch, device: str) -> None:
    if device == "cuda":
        torch.cuda.synchronize()
    elif device == "mps":
        torch.mps.synchronize()


def _memory(torch, device: str) -> dict[str, int | None]:
    """Allocator figures; None where the backend has no such API."""
    if device == "cuda":  # also covers ROCm, which reuses torch.cuda
        return {
            "allocated_bytes": torch.cuda.memory_allocated(),
            "reserved_bytes": torch.cuda.memory_reserved(),
            "peak_allocated_bytes": torch.cuda.max_memory_allocated(),
            "peak_reserved_bytes": torch.cuda.max_memory_reserved(),
        }
    if device == "mps":
        return {
            "allocated_bytes": torch.mps.current_allocated_memory(),
            "reserved_bytes": torch.mps.driver_allocated_memory(),
            "peak_allocated_bytes": None,
            "peak_reserved_bytes": None,
        }
    return dict.fromkeys(
        ("allocated_bytes", "reserved_bytes", "peak_allocated_bytes", "peak_reserved_bytes")
    )


def _empty_cache(torch, device: str) -> None:
    if device == "cuda":
        torch.cuda.empty_cache()
    elif device == "mps":
        torch.mps.empty_cache()


def validate(requested_device: str, result_device: str, matches_cpu: bool) -> list[str]:
    """Return validation failures; empty means the smoke test passed."""
    failures = []
    if result_device != requested_device:
        failures.append(f"result on {result_device!r}, expected {requested_device!r}")
    if not matches_cpu:
        failures.append(f"result differs from CPU reference (rtol={RTOL}, atol={ATOL})")
    return failures


def run_smoke(device: str, size: int = 2048, hold: float = 0.0) -> dict:
    if size <= 0:
        raise ValueError(f"size must be positive, got {size}")
    if not math.isfinite(hold) or hold < 0:
        raise ValueError(f"hold must be a finite number >= 0, got {hold}")

    import torch

    generator = torch.Generator().manual_seed(0)
    a_cpu = torch.randn(size, size, generator=generator)
    b_cpu = torch.randn(size, size, generator=generator)
    expected = a_cpu @ b_cpu

    if device == "cuda":
        torch.cuda.reset_peak_memory_stats()

    a = a_cpu.to(device)
    b = b_cpu.to(device)
    _synchronize(torch, device)
    started = time.perf_counter()
    result = a @ b
    _synchronize(torch, device)
    elapsed_ms = (time.perf_counter() - started) * 1000

    result_device = result.device.type
    matches_cpu = bool(torch.allclose(result.cpu(), expected, rtol=RTOL, atol=ATOL))
    in_use = _memory(torch, device)

    if hold > 0:
        log.info("holding tensors for %ss", hold)
        time.sleep(hold)

    del a, b, result
    _synchronize(torch, device)
    after_release = _memory(torch, device)
    _empty_cache(torch, device)
    _synchronize(torch, device)
    after_empty_cache = _memory(torch, device)

    failures = validate(device, result_device, matches_cpu)
    return {
        "device": device,
        "result_device": result_device,
        "size": size,
        "matmul_ms": round(elapsed_ms, 3),
        "matches_cpu": matches_cpu,
        "valid": not failures,
        "failures": failures,
        "memory": {
            "allocated_bytes": in_use["allocated_bytes"],
            "reserved_bytes": in_use["reserved_bytes"],
            "peak_allocated_bytes": in_use["peak_allocated_bytes"],
            "peak_reserved_bytes": in_use["peak_reserved_bytes"],
            "allocated_after_release_bytes": after_release["allocated_bytes"],
            "reserved_after_empty_cache_bytes": after_empty_cache["reserved_bytes"],
        },
    }


def _positive_int(value: str) -> int:
    number = int(value)
    if number <= 0:
        raise argparse.ArgumentTypeError(f"must be a positive integer, got {value}")
    return number


def _hold_seconds(value: str) -> float:
    number = float(value)
    if not math.isfinite(number) or number < 0:
        raise argparse.ArgumentTypeError(f"must be a finite number >= 0, got {value}")
    return number


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(prog="python -m worker_runtime.smoke")
    parser.add_argument("--size", type=_positive_int, default=2048)
    parser.add_argument("--hold", type=_hold_seconds, default=0.0)
    return parser.parse_args(argv)


def _configure_logging() -> None:
    handler = logging.StreamHandler(sys.stderr)
    handler.setFormatter(logging.Formatter("%(levelname)s %(name)s: %(message)s"))
    log.handlers = [handler]
    log.setLevel(logging.INFO)
    log.propagate = False


def main(argv: list[str] | None = None) -> int:
    _configure_logging()
    args = parse_args(argv)

    try:
        info = backend_info(resolve_device())
    except (DeviceUnavailableError, ValueError, RuntimeError) as exc:
        log.error("%s", exc)
        print(json.dumps({"valid": False, "error": str(exc)}))
        return EXIT_DEVICE_ERROR

    import torch

    log.info("running smoke test on %s (%s)", info.device, info.backend)
    report = run_smoke(info.device, size=args.size, hold=args.hold)
    for failure in report["failures"]:
        log.error("validation failed: %s", failure)
    print(json.dumps({"torch": torch.__version__, **asdict(info), **report}))
    return EXIT_OK if report["valid"] else EXIT_VALIDATION_FAILED


if __name__ == "__main__":
    sys.exit(main())
