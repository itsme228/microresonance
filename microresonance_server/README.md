# Microresonance Telemetry Server (`receiverd`)

Go-based real-time acquisition, **802.11 TSF-coherent I/Q lock-in demodulation**, emitter control, and **raw telemetry dump recorder** for the Microresonance wireless neuromuscular interface.

## Core Capabilities

- **Ingest:** packed 1460-byte `RawSyncPacket` (`0x4D58`) UDP/TCP frames from `microresonance_receiver`
  (`ADXL355` 4 kHz + `LSM6DSOX` + `sEMG` + TSF timestamps).
- **Coherent 3-axis lock-in** against the Wi-Fi TSF clock.
- **HTTP config & TSF sync API (`:8080`)** for the emitter and receivers.
- **Web interface** on the same port: see below.
- **Recording:** the raw dump switch (every packet, lossless). `-record` additionally streams the
  per-frame JSONL used by [`../scripts/analyze_session.py`](../scripts/analyze_session.py) to
  `data/physio/`.

## Pedal classifier

Two analog triggers per sensor, `LIFT` (toes up) and `PRESS` (into the floor), on a single tone.
`Calibrate` prompts relax / lift / relax / press for 3 cycles; each calibrated pose adds islands in
3-axis I/Q space, and `Stop calibration` keeps the previous ones. The self-check figure is
leave-one-cycle-out accuracy on the calibration run and can be optimistic (fixed prompt order).
Saved to `data/classifier.json`. Sensor 3 is the left leg, sensor 4 the right
(`LEFT_LEG` / `RIGHT_LEG` in `internal/ports/webui/static/app.js`).

> **Note:** Earlier unfinished/experimental prototypes (glyph discovery, alphabet clustering, ML trainer, semantic meaning/bindings, VR WebSocket, multi-sensor tomography) are intentionally excluded from `main` and archived on the `wip/experimental-server-archive` branch.

## Web interface

`http://<server>:8080/`, also from a phone in the same network. There is no authentication:
anyone in that network can change the output, as with `/api/protocol`.

Drive modes: single tone (with right-channel phase), up to 8 mixed tones, beats (left `f`,
right `f+Δ`), AM sine (carrier plus two sidebands; per sensor the received modulation depth,
envelope delay and sideband asymmetry), MIMO (a frequency per exciter), aiming, chirp sweep. `STOP` mutes the emitter.
The levels of one channel are scaled down so that their sum stays below 98 %.

Per sensor: amplitude per axis, phase, phase drift and jitter, signal/noise, headroom to the
±2 g limit, measured sample rate, lost packets, gyro motion, pedal calibration and triggers.
Plus emitter clock lock, spectrum and the frequency response of the sweep.

**Aiming** measures the path from each exciter to each sensor, then searches the levels and
right-channel phase to boost, cancel, or maximise the contrast at a chosen sensor, and
measures the result. It steers only to places where a sensor is. It cannot focus on an
arbitrary point inside the body, and phase has little effect when one path is much weaker
than the other.

The header chip of the emitter only means the board answers and its clock is synchronised.
Whether the wave arrives is shown per sensor: **no signal**; **lock** (signal well above noise,
phase steady); **movement** (phase changes while the gyroscope or either accelerometer (ADXL355,
LSM6DSOX) of any sensor shows motion) and **pose change**;
**reaction** (a short phase change with a still sensor, e.g. a muscle tensing); **drift** (the
phase keeps moving one way for over 3 s with a still sensor, the only alarm of these).
The Dynamics plots are shaded accordingly and do not draw the phase of noise; pedal triggers
are forced to zero without a signal.

## Signal screens

One column per sensor: **Signal** (oscillogram, spectrum and a
waterfall per axis), **Dynamics** (30 s of the reference tone: amplitude, phase, axis phase
differences, gyro, sEMG, orbits; `Z` zeroes the phase), **Bands** (the causal IIR filterbank)
and **Correlation** (between sensors, on a common TSF time grid). The top of **Bands** is half of
each sensor's own sample rate, so it differs slightly between boards.

The **raw dump** switch in the header writes every sensor packet unchanged (all ADXL355 axes,
LSM6DSOX, sEMG), plus the drive and calibration cues, to `data/dumps/*.mrdump`, about 0.35 GB
per hour with two sensors. Format: `MRDUMP1` header, then records `[int64 unix_ns][uint8 type][uint32 length][data]`
(0 = UDP packet, 1 = drive/calibration state JSON, 2 = a ready telemetry frame as JSON). It replaced the old
`data/physio/*.jsonl` frame logs. Read it with `scripts/read_dump.py`; old jsonl files convert with
`scripts/jsonl_to_mrdump.py`, and the analysis scripts accept both through `scripts/telemetry.py`.

## Sweep

Passes from 100 ms (10 frequencies per pass) up. Every pass is a complex response on all its
frequencies, so lock is judged by how well neighbouring passes match. On the **Dynamics** tab a
sweep shows the change against a reference on every frequency at once: the current profile and
time × frequency maps of level and phase. `Z` takes the present state as the reference. A delay
common to all frequencies (mostly clock jitter between boards) is removed from the phase by default;
the button on the card shows it again.

**Record labelled test** writes a raw dump while prompting rest / lift / press in a shuffled
order. `scripts/compare_modes.py dump1 dump2 …` scores how well each drive mode separates them
and what random labels would score.

## Motion screen

Uses only the LSM6DSOX (accelerometer and gyroscope), separately from the vibration signal.
The boards have no magnetometer, so only tilt is shown, not heading; with one sensor per
shin the thighs are not visible. It marks the start and end of movements (move, jolt,
repetitions), remembers rest poses (click one to rename it), and shows walking from the
chip's pedometer. A chip step is counted only if the gyroscope saw the leg swing.
Calibration is two steps: hold still, then put the feet forward and hold.
While the raw dump runs, events also go to `data/motion/*.jsonl` with the same TSF times.

## Build & Run

Requires Go 1.22+.

```bash
cd microresonance_server
go build -o receiverd ./cmd/receiverd

# UDP ingest (:5555) + HTTP emitter/TSF API (:8080);
# web interface on http://localhost:8080/ (opens a browser; -open=false to skip)
./receiverd

# terminal TUI instead of the web interface
./receiverd -ui=tui
```
