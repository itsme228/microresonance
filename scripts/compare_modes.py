#!/usr/bin/env python3
"""How well does each drive mode tell rest / lift / press apart?

Feed it raw dumps made with "Record labelled test", one per drive mode:

    scripts/compare_modes.py tone.mrdump sweep.mrdump am.mrdump

Features are complex responses: per 0.2 s at every driven tone, or per sweep pass.
Score: leave one cycle out, nearest class centroid on standardised features,
balanced accuracy. Next to it: the score that random labels reach in 95 % of tries
(prompts shuffled within each cycle). Only a score above that means anything.
It needs numpy.
"""
import sys

import numpy as np

from read_dump import read

SETTLE = 1.2  # s dropped after each prompt, the same as pedal calibration


def segments(path):
    """Per sensor: samples with absolute TSF, plus the labelled intervals."""
    state, data, spans = {}, {}, []
    for t, kind, value in read(path):
        if kind == "state":
            cue = value.get("cue", {})
            label = (cue.get("test"), cue.get("cycle"))
            if not spans or spans[-1][0] != label:
                if spans:
                    spans[-1][2] = t
                spans.append([label, t, None])
            state = value
        else:
            data.setdefault(value["id"], []).append((t, value))
    spans = [(lab, a + SETTLE, b) for lab, a, b in spans if lab[0] in ("rest", "lift", "press") and b]
    return state.get("drive", {}), data, spans


def arrays(packets):
    """Concatenate packets into (host time, TSF seconds, xyz) with a fitted rate."""
    tsf = np.array([p["tsf_us"] for _, p in packets]) * 1e-6
    step = np.diff(tsf)
    dt = np.median(step) / len(packets[0][1]["x"])
    host = np.concatenate([np.full(len(p["x"]), t) for t, p in packets])
    times = np.concatenate([s + dt * np.arange(len(p["x"])) for s, (_, p) in zip(tsf, packets)])
    xyz = np.concatenate([np.array([p["x"], p["y"], p["z"]]) for _, p in packets], axis=1)
    return host, times, xyz


def demod(x, phase):
    ref = np.sin(phase) + 1j * np.cos(phase)
    return 2 * ((x - x.mean(axis=1, keepdims=True)) * ref).mean(axis=1)


def features(drive, times, xyz):
    """List of (sample index, feature vector)."""
    out = []
    if drive.get("preset") == "chirp":
        f0, f1, period = drive["chirpF0"], drive["chirpF1"], drive["chirpMs"] / 1000
        bins = max(8, min(int(period / 0.01), int((f1 - f0) / 10) + 1))
        index = np.floor(times / period).astype(np.int64)
        expect = period / np.median(np.diff(times))
        for k in np.unique(index):
            sel = np.flatnonzero(index == k)
            if len(sel) < 0.9 * expect:
                continue
            tau = times[sel] - k * period
            phase = 2 * np.pi * np.mod(f0 * tau + 0.5 * (f1 - f0) / period * tau**2, 1)
            part = np.round(tau / period * (bins - 1)).astype(int)
            h = [demod(xyz[:, sel[part == b]], phase[part == b]) for b in range(bins) if (part == b).any()]
            if len(h) == bins:
                out.append((sel[len(sel) // 2], np.concatenate(h)))
    else:
        freqs = [t["freq"] for t in drive["tones"] if t.get("leftEnabled") or t.get("rightEnabled")]
        width = int(round(0.2 / np.median(np.diff(times))))
        for a in range(0, len(times) - width, width):
            sel = slice(a, a + width)
            h = [demod(xyz[:, sel], 2 * np.pi * np.mod(f * times[sel], 1)) for f in freqs]
            out.append((a + width // 2, np.concatenate(h)))
    return [(i, np.concatenate([v.real, v.imag])) for i, v in out]


def score(x, y, cycle):
    correct = {}
    for c in np.unique(cycle):
        train, test = cycle != c, cycle == c
        mean, std = x[train].mean(0), x[train].std(0) + 1e-6
        z = (x - mean) / std
        classes = np.unique(y[train])
        centres = np.array([z[train & (y == k)].mean(0) for k in classes])
        guess = classes[((z[test][:, None] - centres) ** 2).sum(2).argmin(1)]
        for truth, got in zip(y[test], guess):
            correct.setdefault(truth, []).append(truth == got)
    return np.mean([np.mean(v) for v in correct.values()])


def by_chance(x, y, cycle, segment, tries=200):
    """95th percentile of the score when whole prompts get shuffled labels."""
    rng = np.random.default_rng(1)
    scores = []
    for _ in range(tries):
        fake = y.copy()
        for c in np.unique(cycle):
            parts = np.unique(segment[cycle == c])
            labels = [y[segment == p][0] for p in parts]
            for p, label in zip(parts, rng.permutation(labels)):
                fake[segment == p] = label
        scores.append(score(x, fake, cycle))
    return np.percentile(scores, 95)


for path in sys.argv[1:]:
    drive, data, spans = segments(path)
    name = "sweep" if drive.get("preset") == "chirp" else f"{len(drive.get('tones', []))} tone(s)"
    print(f"{path}: {name}")
    for sensor, packets in sorted(data.items()):
        host, times, xyz = arrays(packets)
        rows = []
        for i, v in features(drive, times, xyz):
            for n, ((label, cycle), a, b) in enumerate(spans):
                if a <= host[i] < b:
                    rows.append((v, label, cycle, n))
        if len({r[1] for r in rows}) < 2:
            print(f"  sensor {sensor}: no labelled data (was it a labelled test?)")
            continue
        x, y, c, seg = (np.array([r[k] for r in rows]) for k in range(4))
        got, chance = score(x, y, c), by_chance(x, y, c, seg)
        verdict = "above chance" if got > chance else "NOT above chance"
        print(f"  sensor {sensor}: {100 * got:.0f} % (random labels reach {100 * chance:.0f} %) — {verdict}; "
              f"{len(rows)} samples of {x.shape[1]} numbers")
