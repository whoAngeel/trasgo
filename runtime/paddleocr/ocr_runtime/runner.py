"""One-shot OCR runner: python -m ocr_runtime.runner

IPC protocol, version 1 (same contract as runtime/python/worker_runtime/runner.py).
One process handles exactly one request.

stdin: one JSON request, then EOF.
    {"version": 1, "job_id": "...", "operation": "ocr", "input": "{\"document_id\": \"...\"}"}

stdout: exactly one JSON response, nothing else.
    {"version": 1, "ok": true, "result": "..."}                                exit 0
    {"version": 1, "ok": false, "error": {"code": "...", "message": "..."}}    exit 1

stderr: logs only. Recognized document content is never logged.

Error codes: invalid_request, unsupported_operation, invalid_input,
operation_failed.

Operations: ocr (see ocr.py).

This module must stay importable without paddle.
"""

from __future__ import annotations

import json
import logging
import sys
from collections.abc import Callable, Mapping
from typing import Any, TextIO

from ocr_runtime.errors import InvalidInput
from ocr_runtime.ocr import ocr

PROTOCOL_VERSION = 1
EXIT_OK = 0
EXIT_ERROR = 1
REQUEST_FIELDS = ("version", "job_id", "operation", "input")

# The Go executor caps stdout at 1 MiB (internal/executor, PythonExecutor) and
# treats an overflow as a protocol failure. A response that would not fit is
# replaced by an explicit error instead of being truncated.
MAX_RESPONSE_BYTES = 1 << 20

log = logging.getLogger("ocr_runtime.runner")

Operation = Callable[[str], str]

OPERATIONS: Mapping[str, Operation] = {"ocr": ocr}


class RequestError(Exception):
    def __init__(self, code: str, message: str) -> None:
        super().__init__(message)
        self.code = code
        self.message = message


def parse_request(raw: str) -> dict[str, Any]:
    try:
        request = json.loads(raw)
    except json.JSONDecodeError as exc:
        raise RequestError("invalid_request", "request is not valid JSON") from exc
    if not isinstance(request, dict):
        raise RequestError("invalid_request", "request must be a JSON object")

    unknown = sorted(set(request) - set(REQUEST_FIELDS))
    if unknown:
        raise RequestError("invalid_request", f"unknown request fields: {', '.join(unknown)}")
    for field in REQUEST_FIELDS:
        if field not in request:
            raise RequestError("invalid_request", f"missing field {field!r}")

    version = request["version"]
    # bool is a subclass of int in Python: true must not pass as version 1.
    if type(version) is not int or version != PROTOCOL_VERSION:
        raise RequestError("invalid_request", f"unsupported protocol version {version!r}")
    for field in ("job_id", "operation"):
        if not isinstance(request[field], str) or not request[field]:
            raise RequestError("invalid_request", f"field {field!r} must be a non-empty string")
    if not isinstance(request["input"], str):
        raise RequestError("invalid_request", "field 'input' must be a string")
    return request


def success(result: str) -> dict[str, Any]:
    return {"version": PROTOCOL_VERSION, "ok": True, "result": result}


def failure(code: str, message: str) -> dict[str, Any]:
    return {"version": PROTOCOL_VERSION, "ok": False, "error": {"code": code, "message": message}}


def handle(raw: str, operations: Mapping[str, Operation]) -> tuple[dict[str, Any], int]:
    try:
        request = parse_request(raw)
        operation = operations.get(request["operation"])
        if operation is None:
            raise RequestError("unsupported_operation", f"unsupported operation {request['operation']!r}")
    except RequestError as exc:
        log.error("rejected request: %s", exc.message)
        return failure(exc.code, exc.message), EXIT_ERROR

    job, name = request["job_id"], request["operation"]
    log.info("job %s operation=%s started", job, name)
    try:
        result = operation(request["input"])
    except InvalidInput as exc:
        log.error("job %s operation=%s rejected input: %s", job, name, exc)
        return failure("invalid_input", str(exc)), EXIT_ERROR
    except Exception as exc:  # every operation failure becomes a protocol error response
        log.exception("job %s operation=%s failed", job, name)
        return failure("operation_failed", str(exc)), EXIT_ERROR

    log.info("job %s operation=%s finished (%d result bytes)", job, name, len(result.encode()))
    return success(result), EXIT_OK


def encode(response: dict[str, Any], code: int) -> tuple[str, int]:
    """Serialize the response, replacing it with an error if it exceeds the IPC limit."""
    line = json.dumps(response, ensure_ascii=False) + "\n"
    size = len(line.encode())
    if size <= MAX_RESPONSE_BYTES:
        return line, code
    log.error("response of %d bytes exceeds the %d byte IPC limit", size, MAX_RESPONSE_BYTES)
    message = f"result of {size} bytes exceeds the {MAX_RESPONSE_BYTES} byte IPC limit"
    return json.dumps(failure("operation_failed", message)) + "\n", EXIT_ERROR


def _configure_logging() -> None:
    handler = logging.StreamHandler(sys.stderr)
    handler.setFormatter(logging.Formatter("%(levelname)s %(name)s: %(message)s"))
    logger = logging.getLogger("ocr_runtime")
    logger.handlers = [handler]
    logger.setLevel(logging.INFO)
    logger.propagate = False


def main(
    stdin: TextIO | None = None,
    stdout: TextIO | None = None,
    operations: Mapping[str, Operation] | None = None,
) -> int:
    stdin = stdin or sys.stdin
    stdout = stdout or sys.stdout
    raw = stdin.read()
    # Libraries (paddle, paddlex) print progress to stdout; keep stdout for the
    # single response by routing anything else to stderr while handling.
    real_stdout, sys.stdout = sys.stdout, sys.stderr
    try:
        response, code = handle(raw, OPERATIONS if operations is None else operations)
    finally:
        sys.stdout = real_stdout
    line, code = encode(response, code)
    stdout.write(line)
    stdout.flush()
    return code


if __name__ == "__main__":
    _configure_logging()
    sys.exit(main())
