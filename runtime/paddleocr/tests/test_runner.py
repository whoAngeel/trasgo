import io
import json
import subprocess
import sys
from pathlib import Path

import pytest

from ocr_runtime import ocr as ocr_module
from ocr_runtime import runner

ROOT = Path(__file__).resolve().parent.parent


def request(operation="ocr", input_='{"document_id": "invoice_mx"}', **extra):
    return json.dumps({"version": 1, "job_id": "job-1", "operation": operation, "input": input_, **extra})


def run(raw):
    out = io.StringIO()
    code = runner.main(stdin=io.StringIO(raw), stdout=out)
    lines = out.getvalue().splitlines()
    assert len(lines) == 1, "stdout must hold exactly one response line"
    return json.loads(lines[0]), code


class FakeEngine:
    """Stands in for PaddleEngine: no paddle, no GPU."""

    def __init__(self, model_dirs):
        self.model_dirs = model_dirs
        self.info = {"paddle": "3.4.0", "paddleocr": "3.8.0", "cuda": "13.0", "gpu": "Fake GPU"}
        self.seconds = {"import": 0.1, "model_load": 0.2}

    def run(self, image):
        print("library noise on stdout")  # must not reach the IPC stdout
        regions = [{"order": 1, "label": "text", "bbox": [1, 2, 3, 4]}]
        metrics = {"inference": 0.3, "vram_bytes": {"max_allocated": 1, "max_reserved": 2}, "child_processes": []}
        return "# FACTURA", regions, metrics


@pytest.fixture
def prepared_models(tmp_path, monkeypatch):
    for model in ocr_module.MODELS:
        directory = tmp_path / model.directory
        meta = directory / ".cache" / "huggingface" / "download"
        meta.mkdir(parents=True)
        for name in model.files:
            (directory / name).write_text("x")
            (meta / f"{name}.metadata").write_text(f"{model.revision}\netag\n1\n")
    monkeypatch.setattr(ocr_module, "MODELS_DIR", tmp_path)
    return tmp_path


def test_valid_request_returns_result(prepared_models, monkeypatch):
    monkeypatch.setattr(ocr_module, "ENGINE", FakeEngine)
    response, code = run(request())
    assert code == 0 and response["ok"] is True
    result = json.loads(response["result"])
    assert result["schema_version"] == 1
    assert result["document_id"] == "invoice_mx"
    assert result["engine"]["model"] == "PaddlePaddle/PaddleOCR-VL-1.8"
    assert result["engine"]["model_revision"] == ocr_module.VL_MODEL.revision
    assert result["device"] == {"id": "gpu:0", "name": "Fake GPU", "cuda": "13.0"}
    assert result["image"] == {"format": "PNG", "width": 1240, "height": 1754, "bytes": result["image"]["bytes"]}
    assert result["markdown"] == "# FACTURA"
    assert result["regions"] == [{"order": 1, "label": "text", "bbox": [1, 2, 3, 4]}]
    assert "content" not in result["regions"][0]
    assert set(result["metrics"]["seconds"]) == {"import", "model_load", "inference", "total"}
    assert "confidence" not in response["result"]


def test_invalid_json():
    response, code = run("{not json")
    assert code == 1 and response["error"]["code"] == "invalid_request"


def test_unknown_operation():
    response, code = run(request(operation="matmul"))
    assert code == 1 and response["error"]["code"] == "unsupported_operation"


@pytest.mark.parametrize(
    "input_",
    [
        '{"document_id": "missing_doc"}',
        '{"document_id": "../../etc/passwd"}',
        '{"document_id": "invoice_mx/../../x"}',
        '{"document_id": "/etc/passwd"}',
        '{"document_id": "https://example.com/a.png"}',
        '{"document_id": "invoice_mx", "path": "/etc/passwd"}',
        '{"image": "iVBORw0KGgo="}',
        '"invoice_mx"',
        "not json",
    ],
)
def test_rejected_inputs_never_reach_the_engine(input_, monkeypatch):
    monkeypatch.setattr(ocr_module, "ENGINE", None)  # any engine use would fail differently
    response, code = run(request(input_=input_))
    assert code == 1 and response["error"]["code"] == "invalid_input"


def test_catalog_entry_outside_documents_is_rejected(tmp_path):
    (tmp_path / "catalog.json").write_text(json.dumps({"evil": {"file": "../secret.png"}}))
    (tmp_path.parent / "secret.png").write_bytes(b"x")
    with pytest.raises(ocr_module.InvalidInput):
        ocr_module.resolve_document("evil", tmp_path)


def test_missing_models(tmp_path, monkeypatch):
    monkeypatch.setattr(ocr_module, "MODELS_DIR", tmp_path)
    monkeypatch.setattr(ocr_module, "ENGINE", None)
    response, code = run(request())
    assert code == 1 and response["error"]["code"] == "operation_failed"
    assert "is not prepared" in response["error"]["message"]


def test_model_at_wrong_revision(prepared_models, monkeypatch):
    meta = prepared_models / "PaddleOCR-VL-1.8" / ".cache" / "huggingface" / "download" / "model.safetensors.metadata"
    meta.write_text("0000000000000000000000000000000000000000\n")
    monkeypatch.setattr(ocr_module, "ENGINE", None)
    response, code = run(request())
    assert code == 1 and "want " + ocr_module.VL_MODEL.revision in response["error"]["message"]


def test_gpu_unavailable(prepared_models, monkeypatch):
    class NoGPU:
        def __init__(self, _dirs):
            raise RuntimeError("no CUDA device available; OCR does not run on CPU")

    monkeypatch.setattr(ocr_module, "ENGINE", NoGPU)
    response, code = run(request())
    assert code == 1 and response["error"] == {
        "code": "operation_failed",
        "message": "no CUDA device available; OCR does not run on CPU",
    }


@pytest.mark.parametrize(
    ("make", "message"),
    [
        (lambda p: p.write_bytes(b"GIF89a" + b"\0" * 100), "cannot be decoded"),
        (lambda p: _png(p, 32, 32), "sides must be in"),
        (lambda p: _png(p, 5000, 100), "sides must be in"),
        (lambda p: _png(p, 4000, 4000), "pixels, limit is"),
        (lambda p: p.write_bytes(b"\x89PNG\r\n\x1a\n" + b"\0" * 64), "cannot be decoded"),
    ],
)
def test_image_limits(tmp_path, make, message):
    path = tmp_path / "doc.png"
    make(path)
    with pytest.raises(ocr_module.InvalidInput, match=message):
        ocr_module.validate_image(path)


def test_file_size_limit(tmp_path, monkeypatch):
    path = tmp_path / "doc.png"
    _png(path, 100, 100)
    monkeypatch.setattr(ocr_module, "MAX_FILE_BYTES", 10)
    with pytest.raises(ocr_module.InvalidInput, match="limit is 10"):
        ocr_module.validate_image(path)


def test_oversized_result_is_an_explicit_error(monkeypatch):
    monkeypatch.setattr(runner, "OPERATIONS", {"ocr": lambda _input: "x" * (runner.MAX_RESPONSE_BYTES + 1)})
    response, code = run(request())
    assert code == 1
    assert response["error"]["code"] == "operation_failed"
    assert "exceeds the 1048576 byte IPC limit" in response["error"]["message"]


def test_module_runs_without_paddle_and_keeps_stdout_clean():
    # Checked inside the child: the pytest process may already hold paddle
    # (the hardware test imports it).
    script = (
        "import sys\n"
        "from ocr_runtime import runner\n"
        "runner._configure_logging()\n"
        "code = runner.main()\n"
        "print('paddle imported' if 'paddle' in sys.modules else 'paddle not imported', file=sys.stderr)\n"
        "sys.exit(code)\n"
    )
    proc = subprocess.run(
        [sys.executable, "-c", script],
        input=request(input_='{"document_id": "../x"}'),
        capture_output=True, text=True, cwd=ROOT, timeout=30,
    )
    assert proc.returncode == 1
    assert json.loads(proc.stdout)["error"]["code"] == "invalid_input"
    assert "rejected input" in proc.stderr
    assert "paddle not imported" in proc.stderr


def _png(path, width, height):
    from PIL import Image

    Image.new("L", (width, height), 255).save(path, "PNG")


def test_local_file_inside_work_dir_is_processed(prepared_models, tmp_path, monkeypatch):
    work = tmp_path / "work"
    (work / "ocr-job-1").mkdir(parents=True)
    image = work / "ocr-job-1" / "document-download-1"
    image.write_bytes((ROOT / "documents" / "invoice_mx.png").read_bytes())
    monkeypatch.setenv(ocr_module.WORK_DIR_ENV, str(work))
    monkeypatch.setattr(ocr_module, "ENGINE", FakeEngine)
    doc_id = "8b0f3c1e-1111-4222-8333-944444444444"
    response, code = run(request(input_=json.dumps({"document_id": doc_id, "file_path": str(image)})))
    assert code == 0, response
    assert json.loads(response["result"])["document_id"] == doc_id


def test_local_file_outside_work_dir_is_rejected(tmp_path, monkeypatch):
    work = tmp_path / "work"
    work.mkdir()
    outside = tmp_path / "secret.png"
    outside.write_bytes(b"x")
    (work / "link.png").symlink_to(outside)
    monkeypatch.setenv(ocr_module.WORK_DIR_ENV, str(work))
    monkeypatch.setattr(ocr_module, "ENGINE", None)
    for path in [str(outside), str(work / "link.png"), str(work / ".." / "secret.png"), "secret.png", str(work)]:
        response, code = run(request(input_=json.dumps({"document_id": "doc", "file_path": path})))
        assert code == 1 and response["error"]["code"] == "invalid_input", path


def test_local_files_need_the_work_dir(tmp_path, monkeypatch):
    image = tmp_path / "a.png"
    image.write_bytes(b"x")
    monkeypatch.delenv(ocr_module.WORK_DIR_ENV, raising=False)
    monkeypatch.setattr(ocr_module, "ENGINE", None)
    response, code = run(request(input_=json.dumps({"document_id": "doc", "file_path": str(image)})))
    assert code == 1 and response["error"]["code"] == "invalid_input"
