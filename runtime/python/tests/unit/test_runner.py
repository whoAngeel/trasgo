import io
import json
import subprocess
import sys
from pathlib import Path

import pytest

from worker_runtime import runner

RUNTIME_DIR = Path(__file__).resolve().parents[2]


def run(raw, operations=None):
    stdout = io.StringIO()
    code = runner.main(stdin=io.StringIO(raw), stdout=stdout, operations=operations)
    return code, stdout.getvalue()


def request(**overrides):
    body = {"version": 1, "job_id": "job-1", "operation": "echo", "input": "doc.pdf"}
    body.update(overrides)
    return json.dumps(body)


def error(code, message):
    return {"version": 1, "ok": False, "error": {"code": code, "message": message}}


def test_echo_returns_input():
    code, out = run(request(input="doc.pdf"))
    assert code == 0
    assert out == '{"version": 1, "ok": true, "result": "doc.pdf"}\n'


def test_unknown_operation_is_rejected():
    code, out = run(request(operation="ocr"))
    assert code == 1
    assert json.loads(out) == error("unsupported_operation", "unsupported operation 'ocr'")


@pytest.mark.parametrize(
    ("raw", "message"),
    [
        ("not json", "request is not valid JSON"),
        ("[1, 2]", "request must be a JSON object"),
        (json.dumps({"job_id": "j", "operation": "echo", "input": ""}), "missing field 'version'"),
        (request(version=2), "unsupported protocol version 2"),
        (request(version=True), "unsupported protocol version True"),
        (request(version="1"), "unsupported protocol version '1'"),
        (json.dumps({"version": 1, "operation": "echo", "input": ""}), "missing field 'job_id'"),
        (request(job_id=""), "field 'job_id' must be a non-empty string"),
        (request(operation=7), "field 'operation' must be a non-empty string"),
        (json.dumps({"version": 1, "job_id": "j", "operation": "echo"}), "missing field 'input'"),
        (request(input=None), "field 'input' must be a string"),
        (request(extra=1), "unknown request fields: extra"),
    ],
)
def test_invalid_request_is_rejected(raw, message):
    code, out = run(raw)
    assert code == 1
    assert json.loads(out) == error("invalid_request", message)


def test_operation_exception_is_reported():
    def boom(_input):
        raise RuntimeError("exploded")

    code, out = run(request(operation="boom"), operations={"boom": boom})
    assert code == 1
    assert json.loads(out) == error("operation_failed", "exploded")


def test_process_writes_one_json_object_and_logs_to_stderr():
    completed = subprocess.run(
        [sys.executable, "-m", "worker_runtime.runner"],
        input=request(input="scan.png"),
        capture_output=True,
        text=True,
        cwd=RUNTIME_DIR,
        timeout=30,
    )
    assert completed.returncode == 0
    lines = completed.stdout.splitlines()
    assert len(lines) == 1
    assert json.loads(lines[0]) == {"version": 1, "ok": True, "result": "scan.png"}
    assert "job job-1 operation=echo" in completed.stderr


def test_echo_does_not_import_torch():
    code = (
        "import io, sys\n"
        "from worker_runtime import runner\n"
        "runner.main(stdin=io.StringIO(sys.argv[1]), stdout=io.StringIO())\n"
        "sys.exit(1 if 'torch' in sys.modules else 0)\n"
    )
    completed = subprocess.run(
        [sys.executable, "-c", code, request()], cwd=RUNTIME_DIR, capture_output=True, timeout=30
    )
    assert completed.returncode == 0, "runner imported torch"
