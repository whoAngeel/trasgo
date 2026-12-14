# PaddleOCR-VL-1.8 lab (stage 9.5.1, reduced scope)

Isolated uv project to check that PaddleOCR-VL-1.8 runs on the local NVIDIA GPU.
Not integrated with the Go worker or `runtime/python` (different CUDA stack:
paddlepaddle-gpu 3.4.0 cu130 vs torch cu132, so it cannot share that venv).

- Backend: native PaddlePaddle (`paddlepaddle-gpu==3.4.0` from the cu130 index, CUDA 13.0
  libraries come as pip packages; driver R580+ required) + `paddleocr[doc-parser]` 3.8.0.
- Models (Apache-2.0), pinned:
  - `PaddlePaddle/PaddleOCR-VL-1.8` @ `104b2c073daf3dd0fa96d2f1eca46c5002f0e6f5` (~1.9 GB)
  - `PaddlePaddle/PP-DocLayoutV4` @ `d77d29861881a39d6ca2585a586c34d8e0caffb1` (~136 MB)
- Weights, venv and outputs are gitignored.

## Run (desktop, RTX 4070)

```sh
cd labs/ocr/paddleocr-vl
uv sync
uv run python -c "import paddle; paddle.utils.run_check()"
uv run hf download PaddlePaddle/PaddleOCR-VL-1.8 --revision 104b2c073daf3dd0fa96d2f1eca46c5002f0e6f5 --local-dir models/PaddleOCR-VL-1.8
uv run hf download PaddlePaddle/PP-DocLayoutV4 --revision d77d29861881a39d6ca2585a586c34d8e0caffb1 --local-dir models/PP-DocLayoutV4
uv run python ocr_one.py samples/invoice_mx.png > result.json
```

`ocr_one.py` is offline (no downloads), refuses to run without a CUDA device and prints a
JSON report: timings (import, model load, inference), peak VRAM seen by Paddle, and the
markdown/JSON result. `samples/invoice_mx.png` is a synthetic invoice with no real data;
`samples/expected/invoice_mx.json` holds its expected content.
