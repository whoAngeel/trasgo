"""Run PaddleOCR-VL-1.8 on one local image on the GPU and print a JSON report.

Usage: uv run python ocr_one.py samples/invoice_mx.png

Models must be downloaded beforehand into models/ (see README). This script
never downloads them and never falls back to CPU. The report goes to stdout;
library logs go to stderr.
"""

import contextlib
import json
import os
import sys
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
MODELS = HERE / "models"
LAYOUT_DIR = MODELS / "PP-DocLayoutV4"
VL_DIR = MODELS / "PaddleOCR-VL-1.8"
ALLOWED = {".png", ".jpg", ".jpeg"}


def fail(message: str) -> None:
    print(json.dumps({"ok": False, "error": message}), flush=True)
    sys.exit(1)


def main() -> None:
    if len(sys.argv) != 2:
        fail("usage: ocr_one.py <image.png|jpg>")
    image = Path(sys.argv[1]).resolve()
    if not image.is_file() or image.suffix.lower() not in ALLOWED:
        fail(f"image must be an existing PNG or JPEG file: {image}")
    for directory in (LAYOUT_DIR, VL_DIR):
        if not directory.is_dir():
            fail(f"model directory missing: {directory} (download the models first)")

    # Offline and no silent CPU fallback; must be set before importing paddle.
    os.environ["PADDLE_PDX_DISABLE_MODEL_SOURCE_CHECK"] = "True"
    os.environ["PADDLE_PDX_DISABLE_DEVICE_FALLBACK"] = "True"
    os.environ["HF_HUB_OFFLINE"] = "1"

    real_stdout = sys.stdout
    with contextlib.redirect_stdout(sys.stderr):
        started = time.perf_counter()
        import paddle
        from paddleocr import PaddleOCRVL

        imported = time.perf_counter()

        if not paddle.is_compiled_with_cuda() or paddle.device.cuda.device_count() < 1:
            sys.stdout = real_stdout
            fail("paddle has no CUDA device; refusing to run on CPU")
        paddle.set_device("gpu:0")

        pipeline = PaddleOCRVL(
            pipeline_version="v1.8",
            device="gpu:0",
            layout_detection_model_name="PP-DocLayoutV4",
            layout_detection_model_dir=str(LAYOUT_DIR),
            vl_rec_model_name="PaddleOCR-VL-1.8-0.9B",
            vl_rec_model_dir=str(VL_DIR),
            use_queues=False,
        )
        loaded = time.perf_counter()

        results = list(pipeline.predict(str(image)))
        finished = time.perf_counter()

        cuda = paddle.device.cuda
        report = {
            "ok": True,
            "image": str(image),
            "device": paddle.get_device(),
            "gpu_name": cuda.get_device_name(0),
            "paddle": paddle.__version__,
            "cuda": paddle.version.cuda(),
            "cudnn": paddle.version.cudnn(),
            "seconds": {
                "import": round(imported - started, 3),
                "model_load": round(loaded - imported, 3),
                "inference": round(finished - loaded, 3),
                "total": round(finished - started, 3),
            },
            "vram_bytes": {
                "max_allocated": int(cuda.max_memory_allocated()),
                "max_reserved": int(cuda.max_memory_reserved()),
            },
            "pages": [
                {"markdown": result.markdown, "json": result.json} for result in results
            ],
        }

    print(json.dumps(report, ensure_ascii=False, default=str), file=real_stdout, flush=True)


if __name__ == "__main__":
    main()
