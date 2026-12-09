#!/usr/bin/env python3
"""Convert an old per-frame telemetry log (.jsonl) to the binary .mrdump container.

    scripts/jsonl_to_mrdump.py physio_raw_20260514_175320.jsonl [out.mrdump]

Every frame becomes one type-2 record holding the frame as JSON, so nothing is
lost. The record's time is the frame's tsf_us (the old log has no host clock).
Read it back with read_dump.read() or telemetry.load_frames().
"""
import json
import struct
import sys
from pathlib import Path


def convert(src, dst):
    n = 0
    with open(src, encoding="utf-8") as f, open(dst, "wb") as out:
        out.write(b"MRDUMP1\n")
        for line in f:
            if not line.strip():
                continue
            frame = json.loads(line)
            data = json.dumps(frame, separators=(",", ":")).encode()
            out.write(struct.pack("<qBI", int(frame["tsf_us"]) * 1000, 2, len(data)) + data)
            n += 1
    return n


if __name__ == "__main__":
    src = Path(sys.argv[1])
    dst = Path(sys.argv[2]) if len(sys.argv) > 2 else src.with_suffix(".mrdump")
    print(f"{convert(src, dst)} frames -> {dst}")
