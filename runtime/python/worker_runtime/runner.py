"""One-shot task runner launched by the Go worker: python -m worker_runtime.runner

IPC protocol, version 1. One process handles exactly one request.

stdin: one JSON request, then EOF.
    {"version": 1, "job_id": "...", "operation": "...", "input": "..."}

stdout: exactly one JSON response, nothing else.
    {"version": 1, "ok": true, "result": "..."}                                exit 0
    {"version": 1, "ok": false, "error": {"code": "...", "message": "..."}}    exit 1

stderr: logs only.

Error codes: invalid_request, unsupported_operation, invalid_input,
operation_failed.

Operations: echo, matmul (see matmul.py).

This module must stay importable without torch and must not spawn processes.
"""

from __future__ import annotations

import json
import logging
import sys
from collections.abc import Callable, Mapping
from typing import Any, TextIO

from worker_runtime.errors import InvalidInput
from worker_runtime.matmul import matmul

PROTOCOL_VERSION = 1
EXIT_OK = 0
EXIT_ERROR = 1
REQUEST_FIELDS = ("version", "job_id", "operation", "input")

log = logging.getLogger("worker_runtime.runner")

Operation = Callable[[str], str]


class RequestError(Exception):
    def __init__(self, code: str, message: str) -> None:
        super().__init__(message)
        self.code = code
        self.message = message


def echo(input_: str) -> str:
    return input_


OPERATIONS: Mapping[str, Operation] = {"echo": echo, "matmul": matmul}

__all__ = ["InvalidInput", "OPERATIONS", "main"]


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

    log.info("job %s operation=%s started", request["job_id"], request["operation"])
    try:
        result = operation(request["input"])
    except InvalidInput as exc:
        log.error("job %s operation=%s rejected input: %s", request["job_id"], request["operation"], exc)
        return failure("invalid_input", str(exc)), EXIT_ERROR
    except Exception as exc:  # every operation failure becomes a protocol error response
        log.exception("job %s operation=%s failed", request["job_id"], request["operation"])
        return failure("operation_failed", str(exc)), EXIT_ERROR

    log.info("job %s operation=%s finished", request["job_id"], request["operation"])
    return success(result), EXIT_OK


def _configure_logging() -> None:
    handler = logging.StreamHandler(sys.stderr)
    handler.setFormatter(logging.Formatter("%(levelname)s %(name)s: %(message)s"))
    logger = logging.getLogger("worker_runtime")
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
    response, code = handle(stdin.read(), OPERATIONS if operations is None else operations)
    stdout.write(json.dumps(response) + "\n")
    stdout.flush()
    return code


if __name__ == "__main__":
    _configure_logging()
    sys.exit(main())
