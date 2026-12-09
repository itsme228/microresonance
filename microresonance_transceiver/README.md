# Microresonance Transceiver Firmware (ESP32-S3)

TSF-locked active acoustic emitter node for coherent probing of biological waveguides.

## Overview

The transceiver generates a phase-continuous acoustic carrier (e.g., `311 Hz` or `500 Hz`) injected into the target muscle group via bone/tissue vibration transducers. To enable lock-in phase demodulation at the receiver without any physical wire between emitter and detector, the carrier phase is synthesized directly from the 802.11 Wi-Fi **TSF (Timing Synchronization Function)** hardware timer.

### Key Engineering Features

1. **TSF-disciplined phase-continuous oscillator (`src/audio_engine.cpp`)**
   - Each DMA buffer is rendered for the moment it will actually be played; a delay-locked loop relates the I2S sample clock to the 64-bit Wi-Fi TSF clock.
   - Oscillators are steered towards the TSF phase and never jump, so there are no splice sidebands.

2. **4-wire I2S DAC output (`PCM5102A`)**, 48 kHz / 16-bit stereo, MCLK on `GPIO 15`, hard limit `±0.98 FS`, 10 ms fades.
   - Up to 8 simultaneous tones (`protocol.tones[]`), gain = `intensity × level`.
   - Linear chirp defined in TSF time (`preset: "chirp"`, optional `chirpF0`, `chirpF1`, `chirpMs`):
     `tau = tsf mod period; cycles = f0*tau + (f1-f0)*tau^2/(2*period)`.

3. **Probing Modes & HTTP Synchronization (`http_config.h/.cpp`)**
   - Supports continuous single-tone probing (`Manual`/`Stereo`), dual-frequency MIMO differential probing (`DualTone`), quadrature phase stepping (`Phase`: `0°/90°/180°/270°`), frequency sweeps (`Scan` / `Chirp`), and amplitude-modulated envelopes (`AmSine`).
   - Polls `/api/protocol` via persistent HTTP Keep-Alive and supports microsecond-scheduled `SyncTrigger` session arming (`pendingTargetTsf`).

---

## Hardware Pinout (ESP32-S3-CAM / N16R8)

| Subsystem | Interface | Signal | ESP32-S3 GPIO | Notes |
| :--- | :--- | :--- | :--- | :--- |
| **PCM5102A DAC** | I2S (4-wire) | `BCK` | `GPIO 16` | Bit Clock (APLL-locked) |
| **PCM5102A DAC** | I2S (4-wire) | `LCK / WS` | `GPIO 18` | Word Select (`44.1 kHz`) |
| **PCM5102A DAC** | I2S (4-wire) | `DIN` | `GPIO 17` | 16-bit Stereo PCM Data |
| **PCM5102A DAC** | I2S (4-wire) | `SCK / MCLK` | `GPIO 15` | External Master Clock (`I2S_USE_MCLK=1`) |
| **OLED SSD1315** | I2C | `SDA / SCL` | `GPIO 20 / 19` | Local status & parameter display |
| **Buttons K1–K4** | GPIO | `K1..K4` | `21, 47, 48, 45` | `+/-`, field select, `L/R` channel toggle |
| **AD9833 Left** | SPI | `SDATA/SCLK/FSYNC` | `35, 36, 37` | Optional auxiliary DDS exciter L |
| **AD9833 Right** | SPI | `SDATA/SCLK/FSYNC` | `10, 8, 7` | Optional auxiliary DDS exciter R |

---

## Building and Flashing

Requires [PlatformIO](https://platformio.org/). Put credentials into `include/secrets.h` (git-ignored):

```cpp
#define WIFI_SSID    "..."
#define WIFI_PASS    "..."
#define OTA_PASSWORD "..."
```

First flash over USB: `pio run -e esp32-s3-cam -t upload`.

Later over Wi-Fi (the PC connects to the board, no inbound firewall port needed). The script reads the
OTA password from `ota_password.txt` next to the repository, or from `$OTA_PASSWORD_FILE`:

```bash
pio run -e esp32-s3-cam
../scripts/ota_flash.sh <board-ip> .pio/build/esp32-s3-cam/firmware.bin
```

`GET http://<board-ip>/` returns the build time and clock lock state.
