import pytest

from worker_runtime.device import (
    ENV_VAR,
    DeviceUnavailableError,
    identify_backend,
    resolve_device,
)


def probes(cuda=False, mps=False):
    return {"cuda": lambda: cuda, "mps": lambda: mps}


@pytest.fixture(autouse=True)
def clear_env(monkeypatch):
    monkeypatch.delenv(ENV_VAR, raising=False)


def test_auto_prefers_cuda():
    assert resolve_device("auto", probes=probes(cuda=True, mps=True)) == "cuda"


def test_auto_falls_back_to_mps():
    assert resolve_device("auto", probes=probes(mps=True)) == "mps"


def test_auto_falls_back_to_cpu():
    assert resolve_device("auto", probes=probes()) == "cpu"


def test_default_is_auto():
    assert resolve_device(probes=probes(cuda=True)) == "cuda"


def test_env_var_selects_device(monkeypatch):
    monkeypatch.setenv(ENV_VAR, "cpu")
    assert resolve_device(probes=probes(cuda=True)) == "cpu"


def test_explicit_argument_overrides_env(monkeypatch):
    monkeypatch.setenv(ENV_VAR, "cpu")
    assert resolve_device("cuda", probes=probes(cuda=True)) == "cuda"


def test_explicit_device_is_case_insensitive():
    assert resolve_device(" CUDA ", probes=probes(cuda=True)) == "cuda"


@pytest.mark.parametrize("device", ["cuda", "mps"])
def test_explicit_unavailable_device_fails(device):
    with pytest.raises(DeviceUnavailableError, match=f"'{device}' is not available"):
        resolve_device(device, probes=probes())


def test_unsupported_device_fails():
    with pytest.raises(ValueError, match="unsupported device 'rocm'"):
        resolve_device("rocm", probes=probes())


@pytest.mark.parametrize(
    ("device", "cuda_version", "hip_version", "expected"),
    [
        ("cuda", "13.2", None, "cuda"),
        ("cuda", None, "6.4.0", "rocm"),
        ("mps", None, None, "mps"),
        ("cpu", "13.2", None, "cpu"),
    ],
)
def test_identify_backend(device, cuda_version, hip_version, expected):
    assert identify_backend(device, cuda_version=cuda_version, hip_version=hip_version) == expected


def test_identify_backend_rejects_cuda_without_runtime():
    with pytest.raises(RuntimeError, match="without CUDA or HIP"):
        identify_backend("cuda", cuda_version=None, hip_version=None)
