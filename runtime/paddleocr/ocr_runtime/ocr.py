"""The `ocr` operation: PaddleOCR-VL-1.8 on one document, on the GPU.

Input (the IPC `input` string), built by the Go worker, never by clients:

- {"document_id": "<uuid>", "file_path": "<abs path>"}: a file the worker
  downloaded. The path must resolve (symlinks included) inside the directory
  named by TRASGO_OCR_WORK_DIR; without that variable local files are refused.
- {"document_id": "<id>"}: a documents/catalog.json entry, kept only for the
  startup smoke test and tests.

URLs and inline images are not accepted. Everything that can be checked
without paddle (input, file location, image limits, prepared models) is
checked before paddle is imported.
"""

from __future__ import annotations

import json
import logging
import os
import re
import threading
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from ocr_runtime.errors import InvalidInput

log = logging.getLogger("ocr_runtime.ocr")

SCHEMA_VERSION = 1
ROOT = Path(__file__).resolve().parent.parent
DOCUMENTS_DIR = ROOT / "documents"
MODELS_DIR = ROOT / "models"

DOCUMENT_ID = re.compile(r"[a-z0-9][a-z0-9_-]{0,63}")
WORK_DIR_ENV = "TRASGO_OCR_WORK_DIR"

# Conservative input limits (stage 9.5.2). A letter page scanned at 300 dpi is
# about 2550x3300 = 8.4 MP; the 4096 px side and 12 MP caps leave room for
# that while keeping the decoded RGB image under ~36 MB and the VLM input
# bounded. Validated in 9.5.1: 1240x1754 used ~6.2 GB of allocated VRAM.
MAX_FILE_BYTES = 10 * 1024 * 1024
MIN_SIDE = 64
MAX_SIDE = 4096
MAX_PIXELS = 12_000_000
FORMATS = {"PNG", "JPEG"}

DEVICE = "gpu:0"


@dataclass(frozen=True)
class Model:
    repo: str
    revision: str
    directory: str
    files: tuple[str, ...]


VL_MODEL = Model(
    repo="PaddlePaddle/PaddleOCR-VL-1.8",
    revision="104b2c073daf3dd0fa96d2f1eca46c5002f0e6f5",
    directory="PaddleOCR-VL-1.8",
    files=("config.json", "model.safetensors"),
)
LAYOUT_MODEL = Model(
    repo="PaddlePaddle/PP-DocLayoutV4",
    revision="d77d29861881a39d6ca2585a586c34d8e0caffb1",
    directory="PP-DocLayoutV4",
    files=("inference.json", "inference.pdiparams"),
)
MODELS = (VL_MODEL, LAYOUT_MODEL)


def parse_input(raw: str) -> tuple[str, str | None]:
    try:
        data = json.loads(raw)
    except json.JSONDecodeError as exc:
        raise InvalidInput("ocr input must be a JSON object") from exc
    if not isinstance(data, dict):
        raise InvalidInput("ocr input must be a JSON object")
    unknown = sorted(set(data) - {"document_id", "file_path"})
    if unknown:
        raise InvalidInput(f"unknown ocr input fields: {', '.join(unknown)}")
    document_id = data.get("document_id")
    if not isinstance(document_id, str) or not DOCUMENT_ID.fullmatch(document_id):
        raise InvalidInput("document_id must match [a-z0-9][a-z0-9_-]{0,63}")
    file_path = data.get("file_path")
    if file_path is not None and (not isinstance(file_path, str) or not file_path):
        raise InvalidInput("file_path must be a non-empty string")
    return document_id, file_path


def resolve_local_file(file_path: str, work_dir: str | None = None) -> Path:
    """Return the real path of a worker-prepared file inside the work dir.

    The path is resolved with symlinks, so a link (or `..`) pointing outside
    the work directory is rejected like any other outside path.
    """
    work_dir = work_dir if work_dir is not None else os.environ.get(WORK_DIR_ENV)
    if not work_dir:
        raise InvalidInput("local files are not enabled")
    path = Path(file_path)
    if not path.is_absolute():
        raise InvalidInput("file_path must be absolute")
    try:
        base = Path(work_dir).resolve(strict=True)
        resolved = path.resolve(strict=True)
    except (OSError, RuntimeError) as exc:
        raise InvalidInput("file_path is not available") from exc
    if resolved == base or not resolved.is_relative_to(base) or not resolved.is_file():
        raise InvalidInput("file_path is outside the work directory")
    return resolved


def resolve_document(document_id: str, documents_dir: Path | None = None) -> Path:
    documents_dir = (documents_dir or DOCUMENTS_DIR).resolve()
    catalog = json.loads((documents_dir / "catalog.json").read_text())
    entry = catalog.get(document_id)
    if not isinstance(entry, dict) or not isinstance(entry.get("file"), str):
        raise InvalidInput(f"unknown document_id {document_id!r}")
    path = (documents_dir / entry["file"]).resolve()
    # The catalog itself must not point outside the documents directory.
    if not path.is_relative_to(documents_dir) or not path.is_file():
        raise InvalidInput(f"document {document_id!r} is not available")
    return path


def validate_image(path: Path) -> dict[str, Any]:
    from PIL import Image

    size = path.stat().st_size
    if size > MAX_FILE_BYTES:
        raise InvalidInput(f"image is {size} bytes, limit is {MAX_FILE_BYTES}")
    try:
        with Image.open(path) as image:  # reads the header only
            fmt, (width, height) = image.format, image.size
            if fmt not in FORMATS:
                raise InvalidInput(f"image format {fmt} is not PNG or JPEG")
            if min(width, height) < MIN_SIDE or max(width, height) > MAX_SIDE:
                raise InvalidInput(f"image is {width}x{height}, sides must be in [{MIN_SIDE}, {MAX_SIDE}]")
            if width * height > MAX_PIXELS:
                raise InvalidInput(f"image has {width * height} pixels, limit is {MAX_PIXELS}")
            image.verify()
    except InvalidInput:
        raise
    except Exception as exc:
        raise InvalidInput(f"image cannot be decoded: {exc}") from exc
    return {"format": fmt, "width": width, "height": height, "bytes": size}


def check_models(models_dir: Path | None = None) -> dict[str, Path]:
    """Check that every model is downloaded at its pinned revision.

    `hf download --revision R --local-dir D` records the commit of each file in
    D/.cache/huggingface/download/<file>.metadata (first line). Nothing is
    downloaded here.
    """
    models_dir = models_dir or MODELS_DIR
    found = {}
    for model in MODELS:
        directory = models_dir / model.directory
        for name in model.files:
            file = directory / name
            metadata = directory / ".cache" / "huggingface" / "download" / f"{name}.metadata"
            if not file.is_file() or not metadata.is_file():
                raise RuntimeError(f"model {model.repo} is not prepared: {file} missing (see README)")
            commit = metadata.read_text().splitlines()[0].strip()
            if commit != model.revision:
                raise RuntimeError(f"model {model.repo} file {name} is at {commit}, want {model.revision}")
        found[model.directory] = directory
    return found


class ProcessWatch:
    """Records descendant processes of this process while it runs (Linux /proc)."""

    def __init__(self, interval: float = 0.05) -> None:
        self._interval = interval
        self._stop = threading.Event()
        self.seen: dict[int, str] = {}
        self._thread = threading.Thread(target=self._run, daemon=True)

    def __enter__(self) -> ProcessWatch:
        self._thread.start()
        return self

    def __exit__(self, *_: object) -> None:
        self._stop.set()
        self._thread.join()
        self._scan()

    def _run(self) -> None:
        while not self._stop.wait(self._interval):
            self._scan()

    def _scan(self) -> None:
        parents: dict[int, list[tuple[int, str]]] = {}
        for entry in Path("/proc").iterdir():
            if not entry.name.isdigit():
                continue
            try:
                stat = (entry / "stat").read_text()
            except OSError:
                continue
            comm = stat[stat.index("(") + 1 : stat.rindex(")")]
            ppid = int(stat[stat.rindex(")") + 2 :].split()[1])
            parents.setdefault(ppid, []).append((int(entry.name), comm))
        stack = [os.getpid()]
        while stack:
            for pid, comm in parents.get(stack.pop(), []):
                self.seen.setdefault(pid, comm)
                stack.append(pid)


class PaddleEngine:
    """Loads PaddleOCR-VL-1.8 on the GPU. Paddle is imported here, not at module import."""

    def __init__(self, model_dirs: dict[str, Path]) -> None:
        # Offline and no silent CPU fallback; must be set before importing paddle.
        os.environ["PADDLE_PDX_DISABLE_MODEL_SOURCE_CHECK"] = "True"
        os.environ["PADDLE_PDX_DISABLE_DEVICE_FALLBACK"] = "True"
        os.environ["HF_HUB_OFFLINE"] = "1"

        started = time.perf_counter()
        import paddle
        import paddleocr
        from paddleocr import PaddleOCRVL

        imported = time.perf_counter()
        if not paddle.is_compiled_with_cuda() or paddle.device.cuda.device_count() < 1:
            raise RuntimeError("no CUDA device available; OCR does not run on CPU")
        paddle.set_device(DEVICE)

        self._paddle = paddle
        self._pipeline = PaddleOCRVL(
            pipeline_version="v1.8",
            device=DEVICE,
            layout_detection_model_name="PP-DocLayoutV4",
            layout_detection_model_dir=str(model_dirs[LAYOUT_MODEL.directory]),
            vl_rec_model_name="PaddleOCR-VL-1.8-0.9B",
            vl_rec_model_dir=str(model_dirs[VL_MODEL.directory]),
            use_queues=False,
        )
        loaded = time.perf_counter()
        self.info = {
            "paddle": paddle.__version__,
            "paddleocr": getattr(paddleocr, "__version__", None),
            "cuda": paddle.version.cuda(),
            "gpu": paddle.device.cuda.get_device_name(0),
        }
        self.seconds = {"import": imported - started, "model_load": loaded - imported}

    def run(self, image: Path) -> tuple[str, list[dict[str, Any]], dict[str, Any]]:
        started = time.perf_counter()
        with ProcessWatch() as watch:
            results = list(self._pipeline.predict(str(image)))
        inference = time.perf_counter() - started
        if len(results) != 1:
            raise RuntimeError(f"expected one page result, got {len(results)}")
        markdown, regions = extract(results[0])
        cuda = self._paddle.device.cuda
        metrics = {
            "inference": inference,
            "vram_bytes": {
                "max_allocated": int(cuda.max_memory_allocated()),
                "max_reserved": int(cuda.max_memory_reserved()),
            },
            "child_processes": sorted(set(watch.seen.values())),
        }
        return markdown, regions, metrics


def extract(result: Any) -> tuple[str, list[dict[str, Any]]]:
    """Markdown plus the region layout. Region text is not repeated: it is in the markdown."""
    markdown = result.markdown
    if isinstance(markdown, dict):
        markdown = markdown.get("markdown_texts")
    data = result.json
    data = data.get("res", data) if isinstance(data, dict) else {}
    if not isinstance(markdown, str) or "parsing_res_list" not in data:
        raise RuntimeError("unexpected PaddleOCR-VL result structure")
    regions = [
        {"order": block.get("block_order"), "label": block.get("block_label"), "bbox": block.get("block_bbox")}
        for block in data["parsing_res_list"]
    ]
    return markdown, regions


ENGINE = PaddleEngine


def ocr(raw_input: str) -> str:
    started = time.perf_counter()
    document_id, file_path = parse_input(raw_input)
    image_path = resolve_local_file(file_path) if file_path else resolve_document(document_id)
    image = validate_image(image_path)
    model_dirs = check_models()

    engine = ENGINE(model_dirs)
    markdown, regions, run_metrics = engine.run(image_path)
    seconds = {**engine.seconds, "inference": run_metrics.pop("inference")}
    seconds["total"] = time.perf_counter() - started
    log.info(
        "document %s: %d regions, %d markdown chars, %.2fs total",
        document_id, len(regions), len(markdown), seconds["total"],
    )
    return json.dumps(
        {
            "schema_version": SCHEMA_VERSION,
            "engine": {
                "name": "paddleocr-vl",
                "model": VL_MODEL.repo,
                "model_revision": VL_MODEL.revision,
                "layout_model": LAYOUT_MODEL.repo,
                "layout_model_revision": LAYOUT_MODEL.revision,
                "paddle": engine.info["paddle"],
                "paddleocr": engine.info["paddleocr"],
            },
            "device": {"id": DEVICE, "name": engine.info["gpu"], "cuda": engine.info["cuda"]},
            "document_id": document_id,
            "image": image,
            "markdown": markdown,
            "regions": regions,
            "metrics": {"seconds": {k: round(v, 3) for k, v in seconds.items()}, **run_metrics},
        },
        ensure_ascii=False,
        default=str,
    )
