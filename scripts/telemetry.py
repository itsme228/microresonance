"""One loader for every telemetry format the analysis scripts understand.

    from telemetry import load_frames
    frames = load_frames(path)          # list of dicts in the old physio_raw frame layout

Accepted inputs:
  * ``*.jsonl``   - the old per-frame log (one JSON frame per line).
  * ``*.mrdump``  - the binary dump. It may hold
        - frame records (type 2): the same frames as in jsonl, stored losslessly
          (this is what ``jsonl_to_mrdump.py`` writes), or
        - raw sensor packets (type 0): they are demodulated here, one frame per
          packet (~30 ms), at the first enabled tone of the recorded drive.
    Frame records win when a file has both.

For raw packets only the fields that can be computed from them are filled
(f1, adxl_*p, d_xy/d_yz/d_xz, emg_tail, lsm_* tails, snr); the rest (bpm, hrv,
hard_lock ...) are zero, as in a frame without that information.
"""
import json
import sys
from pathlib import Path

import numpy as np

sys.path.insert(0, str(Path(__file__).resolve().parent))
from read_dump import SAMPLES, read  # noqa: E402

NOISE_OFFSETS_HZ = (-120, -90, -60, 60, 90, 120)


def load_frames(path, sensor=None):
    """Frames of one sensor (default: the one with the most data) as a list of dicts."""
    path = Path(path)
    if not path.is_file():
        raise FileNotFoundError(f"Telemetry file not found: {path}")
    if path.suffix == ".mrdump":
        frames = _from_mrdump(path, sensor)
    else:
        frames = _from_jsonl(path, sensor)
    if not frames:
        raise ValueError(f"No valid records found in {path}")
    return frames


def _from_jsonl(path, sensor):
    frames = []
    with path.open("r", encoding="utf-8") as f:
        for n, line in enumerate(f, 1):
            if not line.strip():
                continue
            try:
                frames.append(json.loads(line))
            except json.JSONDecodeError as exc:
                raise ValueError(f"Invalid JSON on line {n} of {path}: {exc}") from exc
    return _pick(frames, sensor)


def _pick(frames, sensor):
    ids = {}
    for fr in frames:
        ids[fr.get("sensor_id")] = ids.get(fr.get("sensor_id"), 0) + 1
    if len(ids) <= 1 and sensor is None:
        return frames
    if sensor is None:
        sensor = max(ids, key=ids.get)
    return [fr for fr in frames if fr.get("sensor_id") == sensor]


def _from_mrdump(path, sensor):
    frames, packets, tone = [], {}, None
    for _, kind, value in read(path):
        if kind == "frame":
            frames.append(value)
        elif kind == "state":
            tones = [t for t in value.get("drive", {}).get("tones", []) if t.get("freq")]
            on = [t for t in tones if t.get("leftEnabled", True) or t.get("rightEnabled", True)]
            tone = (on or tones or [{"freq": tone or 266.7}])[0]["freq"]
        else:
            packets.setdefault(value["id"], []).append((value, tone))
    if frames:
        return _pick(frames, sensor)
    if not packets:
        return []
    if sensor is None:
        sensor = max(packets, key=lambda i: len(packets[i]))
    return [_demodulate(p, f or 266.7) for p, f in packets.get(sensor, [])]


def _demodulate(p, freq):
    n = len(p["z"])
    dt = 1.0 / 4000.0
    t = p["tsf_us"] * 1e-6 + dt * np.arange(n)
    ref = np.sin(2 * np.pi * np.mod(freq * t, 1)) + 1j * np.cos(2 * np.pi * np.mod(freq * t, 1))
    w = np.hanning(n)

    def dem(axis, f=None):
        x = np.asarray(p[axis]) - np.mean(p[axis])
        r = ref if f is None else (
            np.sin(2 * np.pi * np.mod(f * t, 1)) + 1j * np.cos(2 * np.pi * np.mod(f * t, 1)))
        return 2 * np.sum(x * w * r) / np.sum(w)

    zx, zy, zz = dem("x"), dem("y"), dem("z")
    deg = lambda z: float(np.degrees(np.angle(z)) % 360)  # noqa: E731
    noise = np.sqrt(np.mean([abs(dem("z", freq + o)) ** 2 for o in NOISE_OFFSETS_HZ]))
    wrap = lambda a: float((a + 180) % 360 - 180)  # noqa: E731
    fr = {
        "tsf_us": p["tsf_us"], "sensor_id": p["id"],
        "f1": {"freq": freq, "phase": deg(zz), "mag": float(abs(zz)),
               "snr": float(20 * np.log10(abs(zz) / noise)) if noise > 0 and abs(zz) > 0 else 0.0},
        "d_xy": wrap(deg(zx) - deg(zy)), "d_yz": wrap(deg(zy) - deg(zz)),
        "d_xz": wrap(deg(zx) - deg(zz)),
        "adxl_xp": deg(zx), "adxl_yp": deg(zy), "adxl_zp": deg(zz),
        "hard_lock": False,
    }
    if "emg" in p:
        fr["emg_tail"] = p["emg"][-32:]
    for k, axis in enumerate("xyz"):
        if "lsm_accel" in p:
            fr[f"lsm_accel_{axis}_tail"] = p["lsm_accel"][k]
            fr[f"lsm_gyro_{axis}_tail"] = p["lsm_gyro"][k]
    return fr


if __name__ == "__main__":
    fr = load_frames(sys.argv[1])
    print(f"{len(fr)} frames, first keys: {sorted(fr[0])[:8]}")
