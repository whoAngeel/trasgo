"""Generate the synthetic PNG used by the secure integration test.

Usage: python -I gen_document.py <output.png> <run-id>

The document contains only fixed synthetic text and the run id, so the
object stored in RustFS can be identified and contains no real data.
"""

import sys

from PIL import Image, ImageDraw, ImageFont


def main() -> None:
    out, run_id = sys.argv[1], sys.argv[2]
    image = Image.new("RGB", (1240, 1754), "white")
    draw = ImageDraw.Draw(image)
    try:
        font = ImageFont.load_default(size=40)
    except TypeError:
        font = ImageFont.load_default()

    lines = [
        "TRASGO INTEGRATION TEST",
        f"RUN {run_id}",
        "SYNTHETIC DOCUMENT - NO REAL DATA",
        "",
        "ITEM          QTY    PRICE",
        "Widget A        2    10.00",
        "Widget B        1    25.50",
        "TOTAL                45.50",
    ]
    y = 120
    for line in lines:
        draw.text((100, y), line, fill="black", font=font)
        y += 70
    image.save(out, "PNG")


if __name__ == "__main__":
    main()
