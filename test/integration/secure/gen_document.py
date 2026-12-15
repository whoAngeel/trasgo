"""Generate the synthetic PNG used by the secure integration test.

Usage: python3 -I gen_document.py <output.png> <run-id>

Standard library only: the text is drawn with a built-in 5x7 bitmap font
scaled up. The document contains only synthetic text and the run id, so the
object stored in RustFS can be identified and contains no real data.

The page is an A4 sheet at 300 dpi filled with text, so one OCR job lasts
long enough to observe a pause while the worker is busy (two heartbeat
intervals) without changing any timing of the system.
"""

import struct
import sys
import zlib

WIDTH, HEIGHT = 2480, 3508  # A4 at 300 dpi, under the 12 MP upload limit
SCALE = 4  # one font pixel becomes SCALE x SCALE image pixels
ADVANCE = 6 * SCALE  # 5 columns plus 1 column of spacing
LINE_HEIGHT = 11 * SCALE
LEFT, TOP = 120, 160
COLUMNS = (WIDTH - 2 * LEFT) // ADVANCE
WORDS = [
    "WIDGET", "BOLT", "PANEL", "CABLE", "SENSOR", "VALVE", "FRAME", "GEAR",
    "PUMP", "MODULE", "BRACKET", "FILTER", "SWITCH", "ROTOR", "SPRING",
    "HOUSING", "LEVER", "COVER", "SHAFT", "SEAL",
]

FONT = {
    " ": ["00000"] * 7,
    "-": ["00000", "00000", "00000", "11111", "00000", "00000", "00000"],
    ".": ["00000", "00000", "00000", "00000", "00000", "01100", "01100"],
    "0": ["01110", "10001", "10011", "10101", "11001", "10001", "01110"],
    "1": ["00100", "01100", "00100", "00100", "00100", "00100", "01110"],
    "2": ["01110", "10001", "00001", "00010", "00100", "01000", "11111"],
    "3": ["11110", "00001", "00001", "01110", "00001", "00001", "11110"],
    "4": ["00010", "00110", "01010", "10010", "11111", "00010", "00010"],
    "5": ["11111", "10000", "11110", "00001", "00001", "10001", "01110"],
    "6": ["00110", "01000", "10000", "11110", "10001", "10001", "01110"],
    "7": ["11111", "00001", "00010", "00100", "01000", "01000", "01000"],
    "8": ["01110", "10001", "10001", "01110", "10001", "10001", "01110"],
    "9": ["01110", "10001", "10001", "01111", "00001", "00010", "01100"],
    "A": ["01110", "10001", "10001", "11111", "10001", "10001", "10001"],
    "B": ["11110", "10001", "10001", "11110", "10001", "10001", "11110"],
    "C": ["01110", "10001", "10000", "10000", "10000", "10001", "01110"],
    "D": ["11110", "10001", "10001", "10001", "10001", "10001", "11110"],
    "E": ["11111", "10000", "10000", "11110", "10000", "10000", "11111"],
    "F": ["11111", "10000", "10000", "11110", "10000", "10000", "10000"],
    "G": ["01110", "10001", "10000", "10111", "10001", "10001", "01111"],
    "H": ["10001", "10001", "10001", "11111", "10001", "10001", "10001"],
    "I": ["01110", "00100", "00100", "00100", "00100", "00100", "01110"],
    "J": ["00111", "00010", "00010", "00010", "00010", "10010", "01100"],
    "K": ["10001", "10010", "10100", "11000", "10100", "10010", "10001"],
    "L": ["10000", "10000", "10000", "10000", "10000", "10000", "11111"],
    "M": ["10001", "11011", "10101", "10101", "10001", "10001", "10001"],
    "N": ["10001", "10001", "11001", "10101", "10011", "10001", "10001"],
    "O": ["01110", "10001", "10001", "10001", "10001", "10001", "01110"],
    "P": ["11110", "10001", "10001", "11110", "10000", "10000", "10000"],
    "Q": ["01110", "10001", "10001", "10001", "10101", "10010", "01101"],
    "R": ["11110", "10001", "10001", "11110", "10100", "10010", "10001"],
    "S": ["01111", "10000", "10000", "01110", "00001", "00001", "11110"],
    "T": ["11111", "00100", "00100", "00100", "00100", "00100", "00100"],
    "U": ["10001", "10001", "10001", "10001", "10001", "10001", "01110"],
    "V": ["10001", "10001", "10001", "10001", "10001", "01010", "00100"],
    "W": ["10001", "10001", "10001", "10101", "10101", "10101", "01010"],
    "X": ["10001", "10001", "01010", "00100", "01010", "10001", "10001"],
    "Y": ["10001", "10001", "01010", "00100", "00100", "00100", "00100"],
    "Z": ["11111", "00001", "00010", "00100", "01000", "10000", "11111"],
}


def draw_text(pixels: bytearray, x: int, y: int, text: str) -> None:
    for i, char in enumerate(text.upper()):
        glyph = FONT[char]
        for row, bits in enumerate(glyph):
            for col, bit in enumerate(bits):
                if bit != "1":
                    continue
                px = x + i * ADVANCE + col * SCALE
                py = y + row * SCALE
                for dy in range(SCALE):
                    start = (py + dy) * WIDTH + px
                    pixels[start:start + SCALE] = bytes(SCALE)


def write_png(path: str, pixels: bytearray) -> None:
    raw = b"".join(
        b"\x00" + bytes(pixels[y * WIDTH:(y + 1) * WIDTH]) for y in range(HEIGHT)
    )

    def chunk(kind: bytes, data: bytes) -> bytes:
        body = kind + data
        return struct.pack(">I", len(data)) + body + struct.pack(">I", zlib.crc32(body))

    header = struct.pack(">IIBBBBB", WIDTH, HEIGHT, 8, 0, 0, 0, 0)  # 8-bit gray
    with open(path, "wb") as f:
        f.write(b"\x89PNG\r\n\x1a\n")
        f.write(chunk(b"IHDR", header))
        f.write(chunk(b"IDAT", zlib.compress(raw, 9)))
        f.write(chunk(b"IEND", b""))


def main() -> None:
    out, run_id = sys.argv[1], sys.argv[2]
    lines = [
        "TRASGO INTEGRATION TEST",
        f"RUN {run_id}",
        "SYNTHETIC DOCUMENT - NO REAL DATA",
        "",
        "LINE  ITEM                 CODE      QTY     PRICE     AMOUNT",
    ]
    # Deterministic synthetic rows until the page is full.
    rows = (HEIGHT - TOP - 120) // LINE_HEIGHT - len(lines)
    total = 0
    for n in range(1, rows + 1):
        item = f"{WORDS[n % len(WORDS)]} {WORDS[(n * 7) % len(WORDS)]}"
        qty = n % 9 + 1
        price = (n * 37) % 900 + 10
        total += qty * price
        line = f"{n:04d}  {item:<20} X{(n * 7919) % 100000:05d}  {qty:>3}  {price:>8}.00  {qty * price:>8}.00"
        lines.append(line[:COLUMNS])
    lines[-1] = f"TOTAL {total}.00"
    pixels = bytearray(b"\xff" * (WIDTH * HEIGHT))
    for n, line in enumerate(lines):
        draw_text(pixels, LEFT, TOP + n * LINE_HEIGHT, line)
    write_png(out, pixels)


if __name__ == "__main__":
    main()
