"""Integration tests on real accelerators. Skipped when the hardware is absent."""

import pytest

torch = pytest.importorskip("torch")

from worker_runtime.device import backend_info  # noqa: E402
from worker_runtime.smoke import run_smoke  # noqa: E402

pytestmark = pytest.mark.hardware


@pytest.mark.skipif(not torch.cuda.is_available(), reason="no CUDA/ROCm device")
def test_cuda_smoke():
    info = backend_info("cuda")
    assert info.backend in ("cuda", "rocm")
    assert info.runtime_version

    report = run_smoke("cuda", size=1024)
    memory = report["memory"]
    assert report["valid"], report["failures"]
    assert report["result_device"] == "cuda"
    assert memory["peak_allocated_bytes"] > 0
    assert memory["peak_reserved_bytes"] >= memory["peak_allocated_bytes"]
    assert memory["allocated_after_release_bytes"] == 0
    assert memory["reserved_after_empty_cache_bytes"] <= memory["reserved_bytes"]


@pytest.mark.skipif(not torch.backends.mps.is_available(), reason="no MPS device")
def test_mps_smoke():
    assert backend_info("mps").backend == "mps"
    report = run_smoke("mps", size=1024)
    assert report["valid"], report["failures"]
    assert report["result_device"] == "mps"
