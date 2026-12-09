# Microresonance Telemetry Server (`receiverd`)

Go-based real-time acquisition, **802.11 TSF-coherent I/Q lock-in demodulation**, emitter control, and **raw telemetry dump recorder** for the Microresonance wireless neuromuscular interface.

## Core Capabilities

- **Primary Function — Telemetry & Dump Recording:**
  - Receives packed 1460-byte `RawSyncPacket` (`0x4D58`) UDP/TCP frames from `microresonance_receiver` (`ADXL355` 4 kHz + `LSM6DSOX` IMU + `sEMG` + hardware TSF timestamps).
  - While the `REC` toggle in the tab bar is on (off by default; `-record` starts with it on), streams per-frame multi-modal lock-in + IMU + sEMG telemetry to `data/physio/physio_raw_YYYYMMDD_HHMMSS_s<sensor_id>.jsonl` (one file per sensor; the exact format analyzed by [`../scripts/analyze_session.py`](../scripts/analyze_session.py) and [`../scripts/verify_paper_claims.py`](../scripts/verify_paper_claims.py)).
  - Supports on-demand raw session dump toggling (`REC DUMP` button + custom session name on the `FFT` screen).
- **Coherent 3-Axis Lock-In Demodulation:** Real-time quadrature (`I/Q`) demodulation against the 802.11 Wi-Fi TSF clock (`internal/domain/signal/demod.go`).
- **HTTP Config & TSF Sync API (`:8080`):** Serves emitter/receiver protocol configuration and measures `X-Device-TSF` clock offsets.
- **Web interface** (default): see below.
- **5 Signal-Processing screens of the old Ebiten window (`-ui=gpu`):**
  - **`LOCK-IN`** — 3-axis lock-in magnitudes, unwrapped phases, differential phases (`Δφ_XY`, `Δφ_YZ`, `Δφ_XZ`), and per-axis FFT waterfalls.
  - **`FFT`** — Raw X/Y/Z oscillograms, FFT spectra, waterfalls, and raw session dump recorder.
  - **`DYN`** — Real-time phase/magnitude/gyro/sEMG history and polar/Lissajous orbits (`Z` key tares phase).
  - **`RAW`** — Causal time-domain IIR bandpass filterbank waveforms.
  - **`XCORR`** — Cross-correlation across sensors/axes.
  - **`CLASS`** — Foot-gesture classifier with two analog triggers per sensor (`LIFT` toes up, `PRESS` into the floor). `CALIBRATE` prompts `RELAX`/`LIFT`/`RELAX`/`PRESS` for 3 cycles; each calibrated pose adds islands in 3-axis I/Q space. The self-check figure is leave-one-cycle-out accuracy on the calibration run. Calibration is saved to `data/classifier.json`. Columns: sensor 3 = left leg, sensor 4 = right leg.
  - Right panel: **`EMITTER`** (carrier tones, levels, waveform) and **`RECEIVER`** (demodulation link, probing presets, TSF sync diagnostics).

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

Ported from the old window, one column per sensor: **Signal** (oscillogram, spectrum and a
waterfall per axis), **Dynamics** (30 s of the reference tone: amplitude, phase, axis phase
differences, gyro, sEMG, orbits; `Z` zeroes the phase), **Bands** (the causal IIR filterbank)
and **Correlation** (between sensors, on a common TSF time grid). The top of **Bands** is half of
each sensor's own sample rate, so it differs slightly between boards.

The **raw dump** switch in the header writes every sensor packet unchanged (all ADXL355 axes,
LSM6DSOX, sEMG), plus the drive and calibration cues, to `data/dumps/*.mrdump`, about 0.35 GB
per hour with two sensors. Read it with `scripts/read_dump.py`.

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

Requires Go 1.22+ (and standard X11/OpenGL dev headers on Linux for Ebiten GPU mode, for the optional `-ui=gpu` window).

```bash
cd microresonance_server
go build -o receiverd ./cmd/receiverd

# UDP ingest (:5555) + HTTP emitter/TSF API (:8080);
# web interface on http://localhost:8080/ (opens a browser; -open=false to skip)
./receiverd

# old GPU window or terminal TUI
./receiverd -ui=gpu
./receiverd -ui=tui
```
