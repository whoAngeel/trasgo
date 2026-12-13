"""Smoke-test logic that needs no accelerator. Tests that run torch use the CPU."""

import json

import pytest

from worker_runtime import smoke


@pytest.fixture(autouse=True)
def force_cpu(monkeypatch):
    monkeypatch.setenv("WORKER_DEVICE", "cpu")


def test_validate_passes():
    assert smoke.validate("cuda", "cuda", True) == []


def test_validate_reports_wrong_device():
    assert smoke.validate("cuda", "cpu", True) == ["result on 'cpu', expected 'cuda'"]


def test_validate_reports_numeric_mismatch():
    assert smoke.validate("cpu", "cpu", False) == [
        "result differs from CPU reference (rtol=0.01, atol=0.1)"
    ]


@pytest.mark.parametrize("argv", [["--size", "0"], ["--size", "-3"], ["--hold", "-1"], ["--hold", "nan"], ["--hold", "inf"]])
def test_invalid_arguments_are_rejected(argv, capsys):
    with pytest.raises(SystemExit) as exc:
        smoke.parse_args(argv)
    assert exc.value.code == 2
    assert capsys.readouterr().out == ""


@pytest.mark.parametrize(("size", "hold"), [(0, 0.0), (8, -1.0), (8, float("nan"))])
def test_run_smoke_rejects_invalid_values(size, hold):
    with pytest.raises(ValueError):
        smoke.run_smoke("cpu", size=size, hold=hold)


def test_failed_validation_exits_non_zero(monkeypatch, capsys):
    pytest.importorskip("torch")
    monkeypatch.setattr(smoke, "validate", lambda *_: ["forced failure"])
    assert smoke.main(["--size", "8"]) == smoke.EXIT_VALIDATION_FAILED
    out, err = capsys.readouterr()
    assert json.loads(out)["valid"] is False
    assert "forced failure" in err


def test_unavailable_device_exits_with_device_error(monkeypatch, capsys):
    monkeypatch.setenv("WORKER_DEVICE", "rocm")
    assert smoke.main([]) == smoke.EXIT_DEVICE_ERROR
    out, err = capsys.readouterr()
    assert json.loads(out) == {"valid": False, "error": "unsupported device 'rocm'; expected one of: auto, cuda, mps, cpu"}
    assert "unsupported device" in err


def test_cpu_run_writes_only_json_to_stdout(capsys):
    pytest.importorskip("torch")
    assert smoke.main(["--size", "8"]) == smoke.EXIT_OK
    out, err = capsys.readouterr()
    lines = out.strip().splitlines()
    assert len(lines) == 1
    report = json.loads(lines[0])
    assert report["backend"] == "cpu"
    assert report["result_device"] == "cpu"
    assert report["valid"] is True
    assert set(report["memory"].values()) == {None}
    assert "running smoke test on cpu" in err
