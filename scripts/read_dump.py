#!/usr/bin/env python3
"""Read a raw dump (.mrdump) written by the server's "Сырой дамп" switch.

    from read_dump import read
    for unix_s, kind, value in read(path):
        # kind "state": dict with the drive and calibration cues
        # kind "sensor": dict(id, tsf_us, x, y, z[, lsm_accel, lsm_gyro, emg])
        # kind "frame": a demodulated frame dict (old physio_raw layout)

Run directly for a summary: scripts/read_dump.py file.mrdump
"""
import json
import struct
import sys

SAMPLES, SLOTS = 120, 30
RAW_MAGIC = 0x4D58
ADXL_LEN = 16 + SAMPLES * 6
FULL_LEN = ADXL_LEN + 2 + SLOTS * 12 + SLOTS * 4 + 2 + SAMPLES * 2


def packet(p):
    """Decode one sensor packet; None for log packets and unknown types."""
    if len(p) < ADXL_LEN or struct.unpack_from("<H", p)[0] != RAW_MAGIC:
        return None
    tsf, n = struct.unpack_from("<QI", p, 4)
    n = min(n, SAMPLES)
    out = {"id": p[2], "tsf_us": tsf}
    for i, axis in enumerate("xyz"):  # g
        out[axis] = [v / 16384 for v in struct.unpack_from(f"<{n}h", p, 16 + i * SAMPLES * 2)]
    if len(p) >= FULL_LEN:
        off = ADXL_LEN
        count = min(struct.unpack_from("<H", p, off)[0], SLOTS)
        off += 2
        axes = [struct.unpack_from(f"<{count}h", p, off + i * SLOTS * 2) for i in range(6)]
        out["lsm_accel"] = [[v / 16384 for v in a] for a in axes[:3]]  # g
        out["lsm_gyro"] = [[v / 114.28 for v in a] for a in axes[3:]]  # deg/s
        off += SLOTS * 12 + SLOTS * 4
        m = min(struct.unpack_from("<H", p, off)[0], SAMPLES)
        out["emg"] = list(struct.unpack_from(f"<{m}H", p, off + 2))  # ADC counts
    return out


def read(path):
    with open(path, "rb") as f:
        if f.read(8) != b"MRDUMP1\n":
            raise ValueError("not a .mrdump file")
        while len(head := f.read(13)) == 13:
            ns, kind, length = struct.unpack("<qBI", head)
            data = f.read(length)
            if len(data) < length:  # cut off while being written
                return
            if kind == 1:
                yield ns / 1e9, "state", json.loads(data)
            elif kind == 2:  # a whole telemetry frame as JSON (see jsonl_to_mrdump.py)
                yield ns / 1e9, "frame", json.loads(data)
            elif (sensor := packet(data)) is not None:
                yield ns / 1e9, "sensor", sensor


if __name__ == "__main__":
    counts, states, first, last = {}, 0, None, None
    for t, kind, value in read(sys.argv[1]):
        first, last = first or t, t
        if kind == "state":
            states += 1
        elif kind == "frame":
            counts[value.get("sensor_id")] = counts.get(value.get("sensor_id"), 0) + 1
        else:
            counts[value["id"]] = counts.get(value["id"], 0) + 1
    print(f"{(last or 0) - (first or 0):.1f} s, state changes: {states}, packets per sensor: {counts}")
