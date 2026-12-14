"""Real IPC run on the GPU. Needs paddle, CUDA and the prepared models; skipped otherwise."""

import json
import shutil
import subprocess
import sys
import time
from pathlib import Path

import pytest

from ocr_runtime import ocr as ocr_module

ROOT = Path(__file__).resolve().parent.parent


def _ready() -> str | None:
    try:
        import paddle  # noqa: F401
    except ImportError:
        return "paddle is not installed"
    try:
        ocr_module.check_models()
    except RuntimeError as exc:
        return str(exc)
    if shutil.which("nvidia-smi") is None:
        return "nvidia-smi not found"
    return None


@pytest.mark.hardware
def test_ocr_invoice_over_ipc_on_gpu():
    reason = _ready()
    if reason:
        pytest.skip(reason)

    request = {"version": 1, "job_id": "hw-1", "operation": "ocr", "input": '{"document_id": "invoice_mx"}'}
    proc = subprocess.Popen(
        [sys.executable, "-m", "ocr_runtime.runner"],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, cwd=ROOT,
    )
    stdout, stderr = proc.communicate(json.dumps(request), timeout=600)
    assert proc.returncode == 0, stderr[-2000:]

    response = json.loads(stdout)
    assert response["ok"] is True
    result = json.loads(response["result"])
    assert result["device"]["id"] == "gpu:0"
    assert "NVIDIA" in result["device"]["name"]
    for expected in ("2026-11-28", "XAXX010101000", "$33,344.78", "Régimen", "<table"):
        assert expected in result["markdown"]
    assert result["regions"]
    assert len(stdout.encode()) < 1 << 20
    print(json.dumps({k: result[k] for k in ("device", "image", "metrics")}, indent=2), file=sys.stderr)

    # The process is gone and holds no GPU memory.
    time.sleep(1)
    apps = subprocess.run(
        ["nvidia-smi", "--query-compute-apps=pid", "--format=csv,noheader"],
        capture_output=True, text=True, check=True,
    ).stdout.split()
    assert str(proc.pid) not in apps
