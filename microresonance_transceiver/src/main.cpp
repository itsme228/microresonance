/**
 * ESP32-S3-CAM (N16R8) — TSF-locked active acoustic probe emitter.
 * PCM5102A via I2S (see audio_engine), SSD1315 OLED, buttons K1-K4,
 * configuration from GET /api/protocol, firmware updates over Wi-Fi (ota_http.h).
 */
#include <Arduino.h>
#include <WiFi.h>
#include <WiFiUdp.h>

#include "audio_engine.h"
#include "config.h"
#include "http_config.h"
#include "ota_http.h"
#include "tx_state.h"
#include "ui_menu.h"

namespace {
tx::TxState state;
tx::UiState ui;
tx::ProtocolRuntime proto = tx::defaultProtocolRuntime();
bool     haveConfig = false;  // stay silent until the server has spoken
uint32_t sequenceStartMs = 0;
tx::Preset lastPreset = tx::Preset::Manual;

float clamp01(float v) { return v < 0 ? 0 : (v > 1 ? 1 : v); }

audio::Params buildParams(uint32_t nowMs) {
    audio::Params p = {};
    if (proto.preset != lastPreset) {
        lastPreset = proto.preset;
        sequenceStartMs = nowMs;
    }
    uint32_t elapsed = nowMs - sequenceStartMs;

    bool running = haveConfig && !proto.panicStop && proto.preset != tx::Preset::Baseline;
    if (proto.preset == tx::Preset::Scan || proto.preset == tx::Preset::Chirp ||
        proto.preset == tx::Preset::AmSine || proto.preset == tx::Preset::Burst) {
        running = running && proto.sessionRunning;
    }
    if (proto.preset == tx::Preset::Burst) {
        int seg = max(1, proto.burstOnMs + proto.burstOffMs);
        int series = proto.burstCount * seg;
        uint32_t t = elapsed % (uint32_t)max(1, series + proto.burstPauseMs);
        running = running && t < (uint32_t)series && (int)(t % seg) < proto.burstOnMs;
    }

    bool useL = running && !proto.muteLeft && proto.channel != tx::ChannelSel::R;
    bool useR = running && !proto.muteRight && proto.channel != tx::ChannelSel::L;
    float gainL = useL ? clamp01(proto.intensity / 100.0f) : 0.0f;
    float gainR = useR ? clamp01(proto.intensityR / 100.0f) : 0.0f;

    int phaseOffset = proto.phaseOffset;
    if (proto.preset == tx::Preset::Phase && proto.windowMs > 0) {
        phaseOffset = 90 * (int)((elapsed / proto.windowMs) % 4);
    }
    p.phaseL = state.left.phaseDeg / 360.0f;
    p.phaseR = phaseOffset / 360.0f;
    p.waveL = (uint8_t)state.left.wave;
    p.waveR = (uint8_t)state.right.wave;

    if (proto.preset == tx::Preset::AmSine) {
        p.envHz = proto.amFreqHz;
        p.envDepth = proto.amDepthPct / 100.0f;
    } else if (proto.probingMode[0] != '\0') {
        p.envHz = proto.envFreqHz;
        p.envDepth = proto.envDepth;
        p.envCounter = proto.envCounterPhase;
    }

    if (proto.preset == tx::Preset::Chirp) {
        p.chirp = true;
        p.chirpF0 = proto.chirpF0 > 0 ? proto.chirpF0 : proto.frequency;
        p.chirpF1 = proto.chirpF1 > 0 ? proto.chirpF1 : p.chirpF0 + max(100.0, (double)proto.freqStep * 20.0);
        p.chirpMs = proto.chirpMs > 0 ? proto.chirpMs : (uint32_t)max(1000, proto.windowMs);
        float level = proto.toneCount > 0 ? 1.0f : 0.0f;
        p.chirpGainL = gainL * (level ? proto.tones[0].gainL : 1.0f);
        p.chirpGainR = gainR * (level ? proto.tones[0].gainR : 1.0f);
        return p;
    }

    if (proto.preset == tx::Preset::Scan && proto.windowMs > 0) {
        double f = proto.frequency + proto.freqStep * (double)(elapsed / proto.windowMs);
        p.tones[0] = {min((double)FREQ_MAX_HZ, f), gainL, gainR, 0, 0};
        p.count = 1;
    } else if (proto.preset == tx::Preset::DualTone) {
        p.tones[0] = {proto.frequency, gainL, 0, 0, 0};
        p.tones[1] = {proto.frequency + proto.freqStep, 0, gainR, 0, 0};
        p.count = 2;
    } else if (proto.toneCount > 0) {
        for (int i = 0; i < proto.toneCount; i++) {
            p.tones[i] = {proto.tones[i].freq, gainL * proto.tones[i].gainL, gainR * proto.tones[i].gainR,
                          proto.tones[i].phaseL, proto.tones[i].phaseR};
        }
        p.count = proto.toneCount;
    } else {
        p.tones[0] = {proto.frequency, gainL, gainR, 0, 0};
        p.count = 1;
    }
    return p;
}

// Status line for the server log (UDP MagicLog packet, every 2 s).
void reportStatus(uint32_t nowMs) {
    static uint32_t last = 0;
    static WiFiUDP udp;
    if (nowMs - last < 2000 || WiFi.status() != WL_CONNECTED) return;
    last = nowMs;
    audio::Stats s = audio::stats();
    char pkt[200];
    int n = snprintf(pkt + 3, sizeof(pkt) - 3,
                     "[TX] build=" __DATE__ " " __TIME__ " lock=%d fs=%.2f err=%.1fus resync=%u late=%u f=%.3f\n",
                     (int)s.tsfLocked, s.sampleRate, s.errRmsUs, (unsigned)s.resyncs, (unsigned)s.late,
                     proto.toneCount > 0 ? proto.tones[0].freq : proto.frequency);
    n = min(n, (int)sizeof(pkt) - 4);
    pkt[0] = 0x4C;
    pkt[1] = 0x4D;
    pkt[2] = (char)n;
    udp.beginPacket(HTTP_SERVER_HOST, SERVER_UDP_PORT);
    udp.write((const uint8_t*)pkt, n + 3);
    udp.endPacket();
}

String statusLine() {
    audio::Stats st = audio::stats();
    char line[160];
    snprintf(line, sizeof(line), "mr-emitter build " __DATE__ " " __TIME__ " lock=%d fs=%.2f err=%.1fus uptime=%lus\n",
             (int)st.tsfLocked, st.sampleRate, st.errRmsUs, (unsigned long)(millis() / 1000));
    return String(line);
}

void quietForUpdate() {
    audio::stop();
    delay(50);  // let the zeroed DMA buffers go out
}
} // namespace

void setup() {
    pinMode(2, OUTPUT);
    digitalWrite(2, LOW);

    Serial.begin(115200);
    if (!audio::begin()) Serial.println("[I2S] ERROR begin failed");
    tx::uiInit();
    tx::httpConfigInit();
    state.clamp();
    ui.dirty = true;
}

void loop() {
    ota::service(OTA_PASSWORD, statusLine, quietForUpdate);
    tx::uiPollButtons(state, ui);
    if (tx::httpConfigPoll(state, proto)) {
        haveConfig = true;
        ui.dirty = true;
    }
    uint32_t now = millis();
    audio::set(buildParams(now));
    reportStatus(now);

    if (tx::uiApiNeedsRedraw()) ui.dirty = true;
    tx::uiDrawMenu(state, ui, proto);
    delay(2);
}
