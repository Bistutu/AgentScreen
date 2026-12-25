#!/usr/bin/env python3
"""Assemble a multi-resolution macOS .icns icon from pre-scaled PNG files."""

import struct
import sys
from pathlib import Path

ICON_CHUNKS = (
    (16, b"icp4"),
    (32, b"icp5"),
    (64, b"icp6"),
    (128, b"ic07"),
    (256, b"ic08"),
    (512, b"ic09"),
    (1024, b"ic10"),
)
PNG_SIGNATURE = b"\x89PNG\r\n\x1a\n"


def build_icns(sources: Path, output: Path) -> None:
    chunks = []
    for size, kind in ICON_CHUNKS:
        png_path = sources / f"icon-{size}.png"
        if not png_path.is_file():
            raise FileNotFoundError(f"Missing required icon PNG: {png_path}")
        image = png_path.read_bytes()
        if len(image) < 24 or image[:8] != PNG_SIGNATURE:
            raise ValueError(f"File is not a valid PNG: {png_path}")
        width, height = struct.unpack(">II", image[16:24])
        if (width, height) != (size, size):
            raise ValueError(
                f"Expected {size}x{size} PNG at {png_path}, got {width}x{height}"
            )
        chunks.append(kind + struct.pack(">I", len(image) + 8) + image)

    body = b"".join(chunks)
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_bytes(b"icns" + struct.pack(">I", len(body) + 8) + body)


def main(argv: list[str]) -> int:
    if len(argv) != 3:
        sys.stderr.write("Usage: build-icns.py <sources-dir> <output.icns>\n")
        return 2
    build_icns(Path(argv[1]), Path(argv[2]))
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
