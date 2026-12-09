#include "audio_engine.h"
#include "config.h"
#include "tsf_time.h"

#include <Arduino.h>
#include <driver/i2s_std.h>
#include <esp_timer.h>
#include <freertos/FreeRTOS.h>
#include <freertos/queue.h>
#include <freertos/task.h>
#include <math.h>
#include <string.h>

namespace audio {
namespace {

constexpr int    kFrames = 240;  // 5 ms per DMA buffer
constexpr int    kDesc = 4;
constexpr int    kLutBits = 12;
constexpr double kNominalUs = 1e6 / kSampleRate;
constexpr float  kRampStep = 1.0f / (0.010f * kSampleRate);  // 10 ms fade
constexpr double kChirpFadeUs = 5000.0;

struct Event {
    int16_t* buf;
    uint32_t seq;  // buffers completed so far
    int64_t  us;   // esp_timer at completion
};

i2s_chan_handle_t s_chan;
QueueHandle_t     s_queue;
volatile uint32_t s_seq = 0;
volatile uint32_t s_late = 0;
float             s_lut[(1 << kLutBits) + 1];

portMUX_TYPE  s_mux = portMUX_INITIALIZER_UNLOCKED;
Params        s_next = {};
volatile bool s_stopped = false;
Stats         s_stats = {};

// sample clock model: tsf(frame) = t0 + (frame - n0) * T
struct Clock {
    bool    valid = false;
    int64_t n0 = 0;
    double  t0 = 0, T = kNominalUs;
    double  age = 0;  // seconds since last resync
    float   errSq = 0;
    uint32_t resyncs = 0;
    double at(int64_t n) const { return t0 + (double)(n - n0) * T; }
} s_clk;

struct Voice {
    double   freq = 0;
    uint32_t phi = 0;
    float    gL = 0, gR = 0;
    uint32_t offL = 0, offR = 0;  // phase offsets, slewed to avoid clicks
} s_voice[kMaxTones];

float s_chirpL = 0, s_chirpR = 0;

bool IRAM_ATTR onSent(i2s_chan_handle_t, i2s_event_data_t* e, void*) {
    Event ev{static_cast<int16_t*>(e->dma_buf), ++s_seq, esp_timer_get_time()};
    BaseType_t woken = pdFALSE;
    if (xQueueSendFromISR(s_queue, &ev, &woken) != pdTRUE) s_late++;
    return woken == pdTRUE;
}

inline double frac(double v) { return v - floor(v); }
inline uint32_t toPhase(double cycles) { return (uint32_t)(uint64_t)(frac(cycles) * 4294967296.0); }

inline float wave(uint8_t kind, uint32_t phi) {
    if (kind == 2) return phi < 0x80000000u ? 1.0f : -1.0f;
    if (kind == 1) {
        float t = phi * (1.0f / 4294967296.0f);
        return t < 0.5f ? t * 4.0f - 1.0f : 3.0f - t * 4.0f;
    }
    uint32_t i = phi >> (32 - kLutBits);
    float f = (phi << kLutBits) * (1.0f / 4294967296.0f);
    return s_lut[i] + (s_lut[i + 1] - s_lut[i]) * f;
}

inline void approach(float& v, float target) {
    if (v < target) v = fminf(target, v + kRampStep);
    else if (v > target) v = fmaxf(target, v - kRampStep);
}

void updateClock(const Event& ev) {
    uint64_t tsf = tsfNowUs();
    int64_t now = esp_timer_get_time();
    bool locked = tsf != 0;
    double atEvent = (double)(locked ? tsf : (uint64_t)now) - (double)(now - ev.us);
    int64_t n = (int64_t)ev.seq * kFrames;

    double err = s_clk.valid ? atEvent - s_clk.at(n) : 0;
    if (!s_clk.valid || fabs(err) > 3000.0) {  // first lock, reconnect or TSF jump
        s_clk.resyncs += s_clk.valid;
        s_clk.valid = true;
        s_clk.n0 = n;
        s_clk.t0 = atEvent;
        s_clk.age = 0;
        s_clk.errSq = 0;
    } else if (n > s_clk.n0) {
        double frames = (double)(n - s_clk.n0);
        double dt = frames * s_clk.T * 1e-6;
        s_clk.age += dt;
        double bw = s_clk.age < 5.0 ? 1.0 : (s_clk.age < 20.0 ? 0.3 : 0.08);  // Hz
        double w = 2.0 * M_PI * bw * dt;
        s_clk.t0 = s_clk.at(n) + 1.414 * w * err;
        s_clk.T += w * w * err / frames;
        s_clk.T = fmin(fmax(s_clk.T, kNominalUs * 0.998), kNominalUs * 1.002);
        s_clk.n0 = n;
        s_clk.errSq += 0.01f * ((float)(err * err) - s_clk.errSq);
    }
    portENTER_CRITICAL(&s_mux);
    s_stats.tsfLocked = locked && s_clk.age > 5.0;
    s_stats.sampleRate = 1e6 / s_clk.T;
    s_stats.errRmsUs = sqrtf(s_clk.errSq);
    s_stats.resyncs = s_clk.resyncs;
    s_stats.late = s_late;
    portEXIT_CRITICAL(&s_mux);
}

// Fill one buffer whose first frame plays at frame index n.
void render(const Params& p, int64_t n, int16_t* out) {
    static float mixL[kFrames], mixR[kFrames];
    memset(mixL, 0, sizeof(mixL));
    memset(mixR, 0, sizeof(mixR));
    const double tStart = s_clk.at(n);
    const uint32_t offL = toPhase(p.phaseL), offR = toPhase(p.phaseR);

    for (int v = 0; v < kMaxTones; v++) {
        Voice& vc = s_voice[v];
        double want = (!p.chirp && v < p.count) ? p.tones[v].freq : 0.0;
        float tgtL = want > 0 ? p.tones[v].gainL : 0.0f;
        float tgtR = want > 0 ? p.tones[v].gainR : 0.0f;
        if (want != vc.freq) {
            if (vc.gL <= 0 && vc.gR <= 0) {  // silent: safe to retune
                vc.freq = want;
                vc.phi = toPhase(want * tStart * 1e-6);
            } else {
                tgtL = tgtR = 0;  // fade out first
            }
        }
        if (vc.freq <= 0 || (tgtL <= 0 && tgtR <= 0 && vc.gL <= 0 && vc.gR <= 0)) {
            if (vc.freq > 0) vc.phi = toPhase(vc.freq * s_clk.at(n + kFrames) * 1e-6);
            continue;
        }
        // steer the oscillator so that it meets the TSF phase; never jump
        double perFrame = vc.freq * s_clk.T * 1e-6;
        double predicted = vc.phi / 4294967296.0 + perFrame * kFrames;
        double err = frac(vc.freq * s_clk.at(n + kFrames) * 1e-6) - frac(predicted);
        err -= floor(err + 0.5);
        uint32_t inc = (uint32_t)((perFrame + 0.1 * err / kFrames) * 4294967296.0);
        // phase offsets move the short way round, spread over this buffer
        uint32_t wantL = offL + (v < p.count ? toPhase(p.tones[v].phaseL) : 0);
        uint32_t wantR = offR + (v < p.count ? toPhase(p.tones[v].phaseR) : 0);
        if (vc.gL <= 0 && vc.gR <= 0) { vc.offL = wantL; vc.offR = wantR; }
        uint32_t stepL = (uint32_t)((int32_t)(wantL - vc.offL) / kFrames);
        uint32_t stepR = (uint32_t)((int32_t)(wantR - vc.offR) / kFrames);
        uint32_t phi = vc.phi;
        for (int i = 0; i < kFrames; i++, phi += inc) {
            vc.offL += stepL;
            vc.offR += stepR;
            approach(vc.gL, tgtL);
            approach(vc.gR, tgtR);
            mixL[i] += vc.gL * wave(p.waveL, phi + vc.offL);
            mixR[i] += vc.gR * wave(p.waveR, phi + vc.offR);
        }
        vc.offL = wantL;
        vc.offR = wantR;
        vc.phi = phi;
    }

    if (p.chirp && p.chirpMs >= 20) {
        const double period = p.chirpMs * 1000.0;
        const double slope = (p.chirpF1 - p.chirpF0) / (period * 1e-6);  // Hz/s
        double tau = fmod(tStart, period);
        int i = 0;
        while (i < kFrames) {
            int run = (int)ceil((period - tau) / s_clk.T);
            if (run > kFrames - i) run = kFrames - i;
            if (run < 1) run = 1;
            double s = tau * 1e-6, dt = s_clk.T * 1e-6;
            // 64-bit fixed point: phase and its increment advance quadratically
            const double k = 18446744073709551616.0;
            uint64_t phi = (uint64_t)(frac(p.chirpF0 * s + 0.5 * slope * s * s) * k);
            uint64_t inc = (uint64_t)((p.chirpF0 * dt + slope * (s * dt + 0.5 * dt * dt)) * k);
            int64_t  dinc = (int64_t)(slope * dt * dt * k);
            for (int j = 0; j < run; j++, i++, phi += inc, inc += (uint64_t)dinc) {
                double t = tau + j * s_clk.T;
                float edge = (float)fmin(1.0, fmax(0.0, fmin(t, period - t) / kChirpFadeUs));
                approach(s_chirpL, p.chirpGainL);
                approach(s_chirpR, p.chirpGainR);
                uint32_t ph = (uint32_t)(phi >> 32);
                mixL[i] += edge * s_chirpL * wave(0, ph + offL);
                mixR[i] += edge * s_chirpR * wave(0, ph + offR);
            }
            tau += run * s_clk.T;
            if (tau >= period) tau -= period;
        }
    } else {
        s_chirpL = s_chirpR = 0;
    }

    float e0 = 0, e1 = 0;
    bool env = p.envHz > 0 && p.envDepth > 0;
    if (env) {
        e0 = cosf((float)(frac(p.envHz * tStart * 1e-6) * 2.0 * M_PI));
        e1 = cosf((float)(frac(p.envHz * s_clk.at(n + kFrames) * 1e-6) * 2.0 * M_PI));
    }
    for (int i = 0; i < kFrames; i++) {
        float l = mixL[i], r = mixR[i];
        if (env) {
            float e = (e0 + (e1 - e0) * i / kFrames) * p.envDepth;
            l *= 1.0f + e;
            r *= p.envCounter ? 1.0f - e : 1.0f + e;
        }
        l = fminf(0.98f, fmaxf(-0.98f, l));
        r = fminf(0.98f, fmaxf(-0.98f, r));
#if I2S_SWAP_LR
        out[2 * i] = (int16_t)lrintf(r * 32767.0f);
        out[2 * i + 1] = (int16_t)lrintf(l * 32767.0f);
#else
        out[2 * i] = (int16_t)lrintf(l * 32767.0f);
        out[2 * i + 1] = (int16_t)lrintf(r * 32767.0f);
#endif
    }
}

void task(void*) {
    static Params p;
    Event ev;
    for (;;) {
        if (xQueueReceive(s_queue, &ev, portMAX_DELAY) != pdTRUE) continue;
        updateClock(ev);
        if (s_seq - ev.seq >= kDesc - 1) s_late++;
        portENTER_CRITICAL(&s_mux);
        p = s_next;
        portEXIT_CRITICAL(&s_mux);
        if (s_stopped) {
            memset(ev.buf, 0, kFrames * 4);
            continue;
        }
        // the buffer just finished is played again after the other kDesc-1 buffers
        render(p, ((int64_t)ev.seq + kDesc - 1) * kFrames, ev.buf);
    }
}

} // namespace

bool begin() {
    for (int i = 0; i <= (1 << kLutBits); i++) s_lut[i] = sinf((float)(2.0 * M_PI * i / (1 << kLutBits)));
    s_queue = xQueueCreate(kDesc, sizeof(Event));

    i2s_chan_config_t chan = I2S_CHANNEL_DEFAULT_CONFIG(I2S_NUM_0, I2S_ROLE_MASTER);
    chan.dma_desc_num = kDesc;
    chan.dma_frame_num = kFrames;
    if (i2s_new_channel(&chan, &s_chan, nullptr) != ESP_OK) return false;

    i2s_std_config_t cfg = {};
    cfg.clk_cfg = I2S_STD_CLK_DEFAULT_CONFIG(kSampleRate);
    cfg.slot_cfg = I2S_STD_PHILIPS_SLOT_DEFAULT_CONFIG(I2S_DATA_BIT_WIDTH_16BIT, I2S_SLOT_MODE_STEREO);
    cfg.gpio_cfg.mclk = I2S_USE_MCLK ? (gpio_num_t)I2S_SCK_GPIO : I2S_GPIO_UNUSED;
    cfg.gpio_cfg.bclk = (gpio_num_t)I2S_BCK_GPIO;
    cfg.gpio_cfg.ws = (gpio_num_t)I2S_LCK_GPIO;
    cfg.gpio_cfg.dout = (gpio_num_t)I2S_DIN_GPIO;
    cfg.gpio_cfg.din = I2S_GPIO_UNUSED;
    if (i2s_channel_init_std_mode(s_chan, &cfg) != ESP_OK) return false;

    i2s_event_callbacks_t cb = {};
    cb.on_sent = onSent;
    if (i2s_channel_register_event_callback(s_chan, &cb, nullptr) != ESP_OK) return false;

    xTaskCreatePinnedToCore(task, "audio", 6144, nullptr, configMAX_PRIORITIES - 2, nullptr, AUDIO_TASK_CORE);
    return i2s_channel_enable(s_chan) == ESP_OK;
}

void set(const Params& p) {
    portENTER_CRITICAL(&s_mux);
    s_next = p;
    portEXIT_CRITICAL(&s_mux);
}

void stop() { s_stopped = true; }

Stats stats() {
    portENTER_CRITICAL(&s_mux);
    Stats s = s_stats;
    portEXIT_CRITICAL(&s_mux);
    return s;
}

} // namespace audio
