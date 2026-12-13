"""Compute device selection and backend identification for the worker runtime.

The logical device ("cuda", "mps", "cpu") is what torch tensors are placed
on. The backend is the runtime that actually executes it: a "cuda" device is
backed by NVIDIA CUDA or by AMD ROCm (HIP), which PyTorch exposes through the
same torch.cuda interface.

The device is chosen from an explicit argument, then the WORKER_DEVICE
environment variable, then "auto". An explicitly requested accelerator that
is not available raises instead of silently falling back to CPU.
"""

from __future__ import annotations

import os
from collections.abc import Callable, Mapping
from dataclasses import dataclass

ENV_VAR = "WORKER_DEVICE"
SUPPORTED_DEVICES = ("auto", "cuda", "mps", "cpu")
AUTO_PREFERENCE = ("cuda", "mps")

Probes = Mapping[str, Callable[[], bool]]


class DeviceUnavailableError(RuntimeError):
    """Raised when an explicitly requested device is not available."""


@dataclass(frozen=True)
class BackendInfo:
    device: str
    backend: str
    runtime_version: str | None
    device_name: str | None


def _torch_probes() -> Probes:
    import torch

    return {
        "cuda": torch.cuda.is_available,
        "mps": torch.backends.mps.is_available,
    }


def resolve_device(requested: str | None = None, *, probes: Probes | None = None) -> str:
    """Return the logical torch device to use: "cuda", "mps" or "cpu"."""
    choice = (requested or os.environ.get(ENV_VAR) or "auto").strip().lower()
    if choice not in SUPPORTED_DEVICES:
        raise ValueError(
            f"unsupported device {choice!r}; expected one of: {', '.join(SUPPORTED_DEVICES)}"
        )
    if choice == "cpu":
        return "cpu"

    available = probes if probes is not None else _torch_probes()
    if choice == "auto":
        return next((name for name in AUTO_PREFERENCE if available[name]()), "cpu")
    if not available[choice]():
        raise DeviceUnavailableError(f"requested device {choice!r} is not available")
    return choice


def identify_backend(device: str, *, cuda_version: str | None, hip_version: str | None) -> str:
    """Map a logical device to the backend that executes it.

    Returns "cuda" (NVIDIA), "rocm" (AMD via HIP), "mps" (Apple Metal) or "cpu".
    """
    if device in ("cpu", "mps"):
        return device
    if device != "cuda":
        raise ValueError(f"unknown device {device!r}")
    if hip_version:
        return "rocm"
    if cuda_version:
        return "cuda"
    raise RuntimeError("torch reports a cuda device but was built without CUDA or HIP")


def backend_info(device: str) -> BackendInfo:
    """Describe the backend for a resolved device using the installed torch build."""
    import torch

    hip_version = getattr(torch.version, "hip", None)
    backend = identify_backend(device, cuda_version=torch.version.cuda, hip_version=hip_version)
    runtime_version = {"cuda": torch.version.cuda, "rocm": hip_version}.get(backend)
    device_name = torch.cuda.get_device_name(0) if device == "cuda" else None
    return BackendInfo(device, backend, runtime_version, device_name)
