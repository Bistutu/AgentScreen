import struct
import sys
from pathlib import Path

sources, output = map(Path, sys.argv[1:])
kinds = {16: b"icp4", 32: b"icp5", 64: b"icp6", 128: b"ic07", 256: b"ic08", 512: b"ic09", 1024: b"ic10"}
chunks = []
for size, kind in kinds.items():
    image = (sources / f"icon-{size}.png").read_bytes()
    if image[:8] != b"\x89PNG\r\n\x1a\n" or struct.unpack(">II", image[16:24]) != (size, size):
        raise ValueError(f"Invalid PNG for {size}-pixel icon")
    chunks.append(kind + struct.pack(">I", len(image) + 8) + image)
body = b"".join(chunks)
output.write_bytes(b"icns" + struct.pack(">I", len(body) + 8) + body)
