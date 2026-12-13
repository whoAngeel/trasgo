import json
import sys

import pytest

from worker_runtime import matmul, runner


@pytest.fixture
def no_torch(monkeypatch):
    """Fail if validation reaches torch: invalid input must be rejected first."""
    monkeypatch.setitem(sys.modules, "torch", None)


@pytest.mark.parametrize(
    ("raw", "message"),
    [
        ("not json", "matmul input must be a JSON object"),
        ("[1]", "matmul input must be a JSON object"),
        ("{}", "matmul input requires 'size'"),
        ('{"size": 8, "hold": 5}', "unknown matmul input fields: hold"),
        ('{"size": true}', "size must be an integer"),
        ('{"size": 8.0}', "size must be an integer"),
        ('{"size": "8"}', "size must be an integer"),
        ('{"size": 0}', "size must be between 1 and 8192, got 0"),
        ('{"size": -4}', "size must be between 1 and 8192, got -4"),
        ('{"size": 8193}', "size must be between 1 and 8192, got 8193"),
    ],
)
def test_invalid_input_rejected_before_torch(raw, message, no_torch):
    with pytest.raises(runner.InvalidInput, match=message):
        matmul.parse_input(raw)


def test_valid_input():
    assert matmul.parse_input('{"size": 8192}') == 8192


def test_auto_device_falling_back_to_cpu_is_rejected(monkeypatch):
    monkeypatch.delenv("WORKER_DEVICE", raising=False)
    monkeypatch.setattr(matmul, "resolve_device", lambda: "cpu")
    with pytest.raises(RuntimeError, match="no accelerator available"):
        matmul.select_device()


def test_explicit_cpu_is_allowed(monkeypatch):
    monkeypatch.setenv("WORKER_DEVICE", "cpu")
    assert matmul.select_device() == "cpu"


def test_runner_reports_invalid_input():
    request = json.dumps({"version": 1, "job_id": "j", "operation": "matmul", "input": '{"size": 0}'})
    response, code = runner.handle(request, runner.OPERATIONS)
    assert code == 1
    assert response["error"] == {"code": "invalid_input", "message": "size must be between 1 and 8192, got 0"}


def test_matmul_on_cpu(monkeypatch):
    pytest.importorskip("torch")
    monkeypatch.setenv("WORKER_DEVICE", "cpu")
    result = json.loads(matmul.matmul('{"size": 16}'))
    assert result["device"] == "cpu"
    assert result["backend"] == "cpu"
    assert result["valid"] is True
    assert result["size"] == 16
    assert "memory" in result
