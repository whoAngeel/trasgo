"""Compute device selection for the worker runtime.

The device is chosen from an explicit argument, then the WORKER_DEVICE
environment variable, then "auto". An explicitly requested accelerator that
is not available raises instead of silently falling back to CPU.
"""

from __future__ import annotations

import os
from collections.abc import Callable, Mapping

ENV_VAR = "WORKER_DEVICE"
SUPPORTED_DEVICES = ("auto", "cuda", "mps", "cpu")
AUTO_PREFERENCE = ("cuda", "mps")

Probes = Mapping[str, Callable[[], bool]]


class DeviceUnavailableError(RuntimeError):
    """Raised when an explicitly requested device is not available."""


def _torch_probes() -> Probes:
    import torch

    return {
        "cuda": torch.cuda.is_available,
        "mps": torch.backends.mps.is_available,
    }


def resolve_device(requested: str | None = None, *, probes: Probes | None = None) -> str:
    """Return the torch device name to use: "cuda", "mps" or "cpu"."""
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
