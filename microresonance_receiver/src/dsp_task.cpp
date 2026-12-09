/**
 * lsmTask    (Core 0, prio 3): LSM6DSOX 6-axis IMU (I2C) + analog sEMG capture.
 * sensorTask (Core 1, prio 5): ADXL355 4000 Hz SPI capture -> ring buffer.
 * dspTask    (Core 1, prio 4): ring buffer -> RawSyncPacket (0x4D58) -> WMM AC_VO UDP.
 *
 * Phase Coherence: Every window is stamped with hardware 802.11 TSF microseconds
 * back-dated by the measured DRDY ISR-to-SPI lag, matching the emitter's NCO timebase.
 */
#include "dsp_task.h"
#include "dsp_packet.h"
#include "tsf_time.h"

#include <Arduino.h>
#include <SPI.h>
#include <WiFi.h>
#include <lwip/sockets.h>
#include <lwip/netdb.h>
#include <PL_ADXL355.h>
#include <freertos/FreeRTOS.h>
#include <freertos/semphr.h>
#include <freertos/queue.h>
#include <math.h>
#include <stdarg.h>
#include <esp_task_wdt.h>
#include <string.h>

// --- ADXL355: extern from main.cpp ---
extern PL::ADXL355 adxl355;
extern const uint8_t ADXL_DRDY_PIN;
extern const uint8_t ADXL_CS_PIN;
extern uint8_t g_lsmAddr;

#ifndef HAS_EMG
#define HAS_EMG 1
#endif

// --- UDP ---
static int s_udp_sock = -1;
static uint32_t s_udpSendErrors = 0;

static bool ensureUdpReady() {
    if (WiFi.status() != WL_CONNECTED) {
        if (s_udp_sock >= 0) {
            close(s_udp_sock);
            s_udp_sock = -1;
        }
        return false;
    }
    if (s_udp_sock < 0) {
        s_udp_sock = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
        if (s_udp_sock >= 0) {
            // Enable WMM AC_VO (Voice) priority -> disables 802.11 A-MPDU frame aggregation
            // so packets are transmitted immediately without buffering up to 16 frames.
            int tos = 0xE0;
            setsockopt(s_udp_sock, IPPROTO_IP, IP_TOS, &tos, sizeof(tos));
            
            // Non-blocking socket mode to protect real-time FreeRTOS tasks
            int flags = fcntl(s_udp_sock, F_GETFL, 0);
            fcntl(s_udp_sock, F_SETFL, flags | O_NONBLOCK);
        }
    }
    return (s_udp_sock >= 0);
}

static bool sendUdpPacket(const char* host, uint16_t port, const uint8_t* data, size_t len) {
    if (!ensureUdpReady()) {
        return false;
    }
    
    struct sockaddr_in dest;
    memset(&dest, 0, sizeof(dest));
    dest.sin_family = AF_INET;
    dest.sin_port = htons(port);
    dest.sin_addr.s_addr = inet_addr(host);

    int sent = sendto(s_udp_sock, data, len, 0, (struct sockaddr*)&dest, sizeof(dest));
    if (sent != (int)len) {
        s_udpSendErrors++;
        return false;
    }
    return true;
}

static int16_t quantizeRawG(float g) {
    float q = g * DSP_RAW_Q_G;
    if (q > 32767.0f) return 32767;
    if (q < -32768.0f) return -32768;
    return (int16_t)lrintf(q);
}

// LSM6DSOX pedometer, read by lsmTask and reported by dspTask and the status page.
static volatile uint16_t s_steps = 0;
static volatile uint8_t  s_pedoEnabled = 0;  // EMB_FUNC_EN_A as read back

// --- DSP Constants ---
#define FFT_SIZE       128   // == DSP_WINDOW_SAMPLES
#define DSP_MAGIC_LOG  0x4D4Cu // MagicLog: [0x4C,0x4D,len,text]

// --------------------------------------------------------------- fw_log ------
// Writes to Serial and buffers diagnostic strings for UDP MagicLog forwarding.
// Single-writer from dspTask (no mutex required).
static char     s_fwLogBuf[2048];
static int      s_fwLogLen = 0;

static void fw_log(const char* fmt, ...) {
    char tmp[320];
    va_list ap;
    va_start(ap, fmt);
    vsnprintf(tmp, sizeof(tmp), fmt, ap);
    va_end(ap);
    Serial.print(tmp);
    int n = strlen(tmp);
    int rem = (int)sizeof(s_fwLogBuf) - s_fwLogLen - 1;
    if (rem > 0 && n > 0) {
        int copy = (n < rem) ? n : rem;
        memcpy(s_fwLogBuf + s_fwLogLen, tmp, copy);
        s_fwLogLen += copy;
        s_fwLogBuf[s_fwLogLen] = '\0';
    }
}

// Flushes buffered diagnostic logs as UDP MagicLog packets.
static void flushFwLogs(WiFiClient* cl, SemaphoreHandle_t mu) {
    (void)cl;
    (void)mu;
    if (s_fwLogLen <= 0) {
        return;
    }
    uint8_t pkt[3 + 240];
    int off = 0;
    while (off < s_fwLogLen) {
        int chunk = s_fwLogLen - off;
        if (chunk > 240) chunk = 240;
        pkt[0] = 0x4C;
        pkt[1] = 0x4D;
        pkt[2] = (uint8_t)chunk;
        memcpy(pkt + 3, s_fwLogBuf + off, (size_t)chunk);
        sendUdpPacket("192.168.200.10", 5555, pkt, (size_t)(3 + chunk));
        off += chunk;
    }
    s_fwLogLen = 0;
    s_fwLogBuf[0] = '\0';
}

// --- Multi-buffer ring between sensorTask, lsmTask, and dspTask ---

static constexpr int kSampleBufCount = 8;
static SensorSample s_bufs[kSampleBufCount][DSP_WINDOW_SAMPLES];

static int16_t  s_lsmAccelBufX[kSampleBufCount][DSP_LSM_SLOTS];
static int16_t  s_lsmAccelBufY[kSampleBufCount][DSP_LSM_SLOTS];
static int16_t  s_lsmAccelBufZ[kSampleBufCount][DSP_LSM_SLOTS];
static int16_t  s_lsmGyroBufX[kSampleBufCount][DSP_LSM_SLOTS];
static int16_t  s_lsmGyroBufY[kSampleBufCount][DSP_LSM_SLOTS];
static int16_t  s_lsmGyroBufZ[kSampleBufCount][DSP_LSM_SLOTS];
static uint32_t s_lsmTsBuf[kSampleBufCount][DSP_LSM_SLOTS];
static volatile uint16_t s_lsmCnt[kSampleBufCount];
static volatile int g_active_ab = 0;

// EMG buffer — populated by lsmTask on Core 0 to avoid SAR ADC spikes during SPI capture on Core 1
static uint16_t s_emgBufLsm[kSampleBufCount][DSP_RAW_SAMPLES];
static volatile uint16_t s_emgCnt[kSampleBufCount];

#include <Wire.h>

static QueueHandle_t s_ready_queue;
static QueueHandle_t s_drdy_queue;
static volatile uint32_t s_lastDrdyMonoUs = 0;
static volatile uint32_t s_drdyDrops = 0;

// --- Runtime configuration (populated by dspTaskStart) ---
static DspTaskConfig s_cfg;

// --- Diagnostic counters ---
static volatile uint32_t s_dspRuntimeUs  = 0;  // duration of last computeAndSend (us)
static volatile uint32_t s_bufOverruns   = 0;  // dropped windows
static volatile uint32_t s_pktsTotal     = 0;  // total processed windows
static uint32_t s_lastProfileOverruns    = 0;
static volatile uint32_t s_rawSentTotal  = 0;
static uint64_t          s_lastRawSendTsfUs = 0;
static uint32_t          s_lastRawSendMonoUs = 0;
static volatile uint32_t s_staleDropTotal = 0;

// ------------------------------------------------------------------ helpers --

void IRAM_ATTR drdy_isr() {
    uint32_t monoUs = (uint32_t)esp_timer_get_time();
    s_lastDrdyMonoUs = monoUs;
    BaseType_t xHigherPriorityTaskWoken = pdFALSE;
    if (xQueueSendFromISR(s_drdy_queue, &monoUs, &xHigherPriorityTaskWoken) != pdTRUE) {
        s_drdyDrops++;
    }
    if (xHigherPriorityTaskWoken) {
        portYIELD_FROM_ISR();
    }
}

// ------------------------------------------------------------------- FFT r2 --
// Radix-2 Cooley-Tukey in-place FFT (n is a power of 2).
static void fft_r2(float* re, float* im, int n) {
    for (int i = 1, j = 0; i < n; i++) {
        int bit = n >> 1;
        for (; j & bit; bit >>= 1) j ^= bit;
        j ^= bit;
        if (i < j) {
            float t; t=re[i]; re[i]=re[j]; re[j]=t;
                     t=im[i]; im[i]=im[j]; im[j]=t;
        }
    }
    for (int len = 2; len <= n; len <<= 1) {
        float ang = -(float)M_PI * 2.0f / len;
        float wRe = cosf(ang), wIm = sinf(ang);
        for (int i = 0; i < n; i += len) {
            float uRe = 1.0f, uIm = 0.0f;
            for (int j = 0; j < len/2; j++) {
                int a = i+j, b = i+j+len/2;
                float bRe = re[b]*uRe - im[b]*uIm;
                float bIm = re[b]*uIm + im[b]*uRe;
                re[b] = re[a]-bRe; im[b] = im[a]-bIm;
                re[a] = re[a]+bRe; im[a] = im[a]+bIm;
                float t = uRe*wRe - uIm*wIm;
                uIm  = uRe*wIm + uIm*wRe;
                uRe  = t;
            }
        }
    }
}

// --------------------------------------------------------- spectrum compute --
// Logarithmically binned spectrum from FFT magnitude -> 32 bands (0-255).
static void fillSpectrum(const float* mag, int half, float fs, DspPacket* out) {
    float bands[DSP_SPEC_BANDS] = {};
    float nyq = fs * 0.5f;
    float logNyq = logf(nyq / 1.0f + 1.0f);

    for (int i = 1; i < half; i++) {
        float freq = (float)i * fs / (float)(half * 2);
        int band = (int)(logf(freq + 1.0f) / logNyq * DSP_SPEC_BANDS);
        if (band < 0) band = 0;
        if (band >= DSP_SPEC_BANDS) band = DSP_SPEC_BANDS-1;
        if (mag[i] > bands[band]) bands[band] = mag[i];
    }
    float mx = 1e-12f;
    for (int i = 0; i < DSP_SPEC_BANDS; i++) if (bands[i] > mx) mx = bands[i];
    for (int i = 0; i < DSP_SPEC_BANDS; i++)
        out->spectrum[i] = (uint8_t)(bands[i] / mx * 255.0f + 0.5f);
}

// ------------------------------------------------------- DSP core (dspTask) --
static float s_fftRe[FFT_SIZE];
static float s_fftIm[FFT_SIZE];

static void computeAndSend(const SensorSample* w, int n, int ab) {
    if (n < 64) return;

    float freq = 311.0f;
    if (s_cfg.demod_freq_hz) freq = *s_cfg.demod_freq_hz;
    uint64_t tsf0  = w[0].tsf_us;

    const char* server_ip = "192.168.200.10";
    uint16_t server_port = 5555;

    static RawSyncPacket rpkt;
    memset(&rpkt, 0, sizeof(rpkt));
    rpkt.magic          = DSP_MAGIC_RAW;
    rpkt.sensor_id      = s_cfg.sensor_id;
    rpkt.tsf_us         = tsf0;
    
    rpkt.window_samples = (uint32_t)n;
    rpkt.lsm_samples = s_lsmCnt[ab];
    uint16_t emgCnt = s_emgCnt[ab];
    if (emgCnt > DSP_RAW_SAMPLES) emgCnt = DSP_RAW_SAMPLES;
    rpkt.emg_samples = emgCnt;

    for (int i = 0; i < n && i < DSP_RAW_SAMPLES; i++) {
        rpkt.raw_x[i] = quantizeRawG(w[i].x);
        rpkt.raw_y[i] = quantizeRawG(w[i].y);
        rpkt.raw_z[i] = quantizeRawG(w[i].z);
        rpkt.emg[i] = (i < emgCnt) ? s_emgBufLsm[ab][i] : 0;
    }
    for (int i = 0; i < rpkt.lsm_samples && i < DSP_LSM_SLOTS; i++) {
        rpkt.lsm_accel_x[i] = s_lsmAccelBufX[ab][i];
        rpkt.lsm_accel_y[i] = s_lsmAccelBufY[ab][i];
        rpkt.lsm_accel_z[i] = s_lsmAccelBufZ[ab][i];
        rpkt.lsm_gyro_x[i] = s_lsmGyroBufX[ab][i];
        rpkt.lsm_gyro_y[i] = s_lsmGyroBufY[ab][i];
        rpkt.lsm_gyro_z[i] = s_lsmGyroBufZ[ab][i];
        rpkt.lsm_ts[i] = s_lsmTsBuf[ab][i];
    }

    if (!sendUdpPacket(server_ip, server_port, (const uint8_t*)&rpkt, RAW_SYNC_PACKET_LEN)) {
        static uint32_t s_lastUdpErrMs = 0;
        uint32_t nowMs = (uint32_t)(esp_timer_get_time() / 1000);
        if (nowMs - s_lastUdpErrMs >= 1000) {
            s_lastUdpErrMs = nowMs;
            Serial.printf("[UDP-RAW] send failed err_count=%u wifi=%d heap=%u\n",
                s_udpSendErrors, (int)WiFi.status(), ESP.getFreeHeap());
        }
    } else {
        static uint32_t s_lastRawLogMs = 0;
        uint32_t nowMs = (uint32_t)(esp_timer_get_time() / 1000);
        if (nowMs - s_lastRawLogMs >= 5000) {
            s_lastRawLogMs = nowMs;
            Serial.printf("[UDP-RAW] sent magic=0x%04X sensor=%d tsf=%llu samples=%d\n",
                rpkt.magic, rpkt.sensor_id, (unsigned long long)rpkt.tsf_us, (int)rpkt.window_samples);
        }
        static uint32_t s_lastStepMs = 0;
        if (nowMs - s_lastStepMs >= 1000) {
            s_lastStepMs = nowMs;
            uint8_t msg[64];
            int len = snprintf((char*)msg + 3, sizeof(msg) - 3, "[IMU] id=%d steps=%u", (int)rpkt.sensor_id, (unsigned)s_steps);
            msg[0] = 0x4C;
            msg[1] = 0x4D;
            msg[2] = (uint8_t)len;
            sendUdpPacket("192.168.200.10", 5555, msg, (size_t)(3 + len));
        }
        s_rawSentTotal++;
        s_lastRawSendTsfUs = tsf0;
        s_lastRawSendMonoUs = (uint32_t)(esp_timer_get_time() / 1000);
    }
}

// ------------------------------------------------------------- sensorTask ---
static volatile uint32_t s_spiRuntimeUs = 0;
static volatile uint32_t s_tsfStampLagUs = 0;
static volatile uint32_t s_tsfStampJitterUs = 0;
static volatile uint32_t s_isrToSpiLagUs = 0;

// LSM6DSOX built-in pedometer. Its counter lives in the embedded-functions
// register bank, so it is read by lsmTask, the only user of the I2C bus.

static void lsmWrite(uint8_t reg, uint8_t value) {
    Wire.beginTransmission(g_lsmAddr);
    Wire.write(reg);
    Wire.write(value);
    Wire.endTransmission();
}

static int lsmReadByte(uint8_t reg) {
    Wire.beginTransmission(g_lsmAddr);
    Wire.write(reg);
    if (Wire.endTransmission(false) != 0 || Wire.requestFrom((uint16_t)g_lsmAddr, (uint8_t)1, true) != 1) return -1;
    return Wire.read();
}

static void pedometerRead() {
    lsmWrite(0x01, 0x80);  // FUNC_CFG_ACCESS: embedded bank
    int lo = lsmReadByte(0x62), hi = lsmReadByte(0x63), en = lsmReadByte(0x04);
    lsmWrite(0x01, 0x00);  // back to the main bank
    if (lo >= 0 && hi >= 0) s_steps = (uint16_t)(lo | (hi << 8));
    if (en >= 0) s_pedoEnabled = (uint8_t)en;
}

static void lsmTask(void* arg) {
    Serial.println("[lsmTask] started on Core 0");
    uint32_t lastPedoMs = 0;
    for (;;) {
        if (millis() - lastPedoMs >= 1000) {
            lastPedoMs = millis();
            pedometerRead();
        }

        // Snapshot active ring buffer index once per iteration
        int ab = g_active_ab;

        // EMG: analog input on GPIO1 is sampled here on Core 0, NOT in sensorTask on Core 1
        // (SAR ADC conversions draw current spikes on the 3.3V rail that couple into ADXL355)
        uint16_t ec = s_emgCnt[ab];
        if (HAS_EMG && ec < DSP_RAW_SAMPLES) {
            s_emgBufLsm[ab][ec] = (uint16_t)analogRead(1);
            s_emgCnt[ab] = ec + 1;
        }

        // LSM6DSOX: poll when hardware DRDY (GPIO6) is HIGH
        if (digitalRead(6) == HIGH) {
            uint16_t lc = s_lsmCnt[ab];
            if (lc < DSP_LSM_SLOTS) {
                Wire.beginTransmission(g_lsmAddr);
                Wire.write(0x22); // OUTX_L_G
                if (Wire.endTransmission(false) == 0) {
                    Wire.requestFrom((uint16_t)g_lsmAddr, (uint8_t)12, true);
                    if (Wire.available() == 12) {
                        s_lsmGyroBufX[ab][lc] = Wire.read() | (Wire.read() << 8);
                        s_lsmGyroBufY[ab][lc] = Wire.read() | (Wire.read() << 8);
                        s_lsmGyroBufZ[ab][lc] = Wire.read() | (Wire.read() << 8);
                        s_lsmAccelBufX[ab][lc] = Wire.read() | (Wire.read() << 8);
                        s_lsmAccelBufY[ab][lc] = Wire.read() | (Wire.read() << 8);
                        s_lsmAccelBufZ[ab][lc] = Wire.read() | (Wire.read() << 8);

                        Wire.beginTransmission(g_lsmAddr);
                        Wire.write(0x40); // TIMESTAMP0
                        if (Wire.endTransmission(false) == 0) {
                            Wire.requestFrom((uint16_t)g_lsmAddr, (uint8_t)3, true);
                            if (Wire.available() == 3) {
                                s_lsmTsBuf[ab][lc] = Wire.read() | (Wire.read() << 8) | (Wire.read() << 16);
                            }
                        }
                        s_lsmCnt[ab] = lc + 1;
                    }
                }
            }
        }
        delay(1);
    }
}

// ADXL355 is drained through its FIFO (32 samples deep), so a late task loses
// nothing. Timestamps come from a sample clock fitted to the DRDY interrupts:
// tsf(n) = t0 + (n - n0) * T.
static constexpr uint8_t kRegFifoEntries = 0x05;
static constexpr uint8_t kRegFifoData = 0x11;
static constexpr float   kGPerLsb = 3.9e-6f;  // +-2 g range

static volatile uint32_t s_fifoOverflows = 0;
static volatile uint32_t s_clockResyncs = 0;
static volatile float    s_sampleRate = 4000.0f;
static volatile float    s_clockErrUs = 0.0f;

static void adxlRead(uint8_t reg, uint8_t* buf, size_t len) {
    SPI.beginTransaction(SPISettings(8000000, MSBFIRST, SPI_MODE0));
    digitalWrite(ADXL_CS_PIN, LOW);
    SPI.transfer((uint8_t)((reg << 1) | 1));
    SPI.transferBytes(nullptr, buf, len);
    digitalWrite(ADXL_CS_PIN, HIGH);
    SPI.endTransaction();
}

static float adxlValue(const uint8_t* b) {
    int32_t v = ((int32_t)b[0] << 12) | ((int32_t)b[1] << 4) | (b[2] >> 4);
    if (v & 0x80000) v -= 0x100000;
    return v * kGPerLsb;
}

static void sensorTask(void* /*arg*/) {
    int ab  = 0;  // active ring buffer slot
    int cnt = 0;
    int64_t n = 0;         // samples taken out of the FIFO
    bool    valid = false;
    int64_t n0 = 0;
    double  t0 = 0, T = 250.0, age = 0;
    int     outliers = 0;
    Serial.println("[sensorTask] started on Core 1");

    for (;;) {
        uint32_t monoDrdyUs = 0;
        xQueueReceive(s_drdy_queue, &monoDrdyUs, pdMS_TO_TICKS(10));
        xQueueReset(s_drdy_queue);

        uint32_t isrUs = s_lastDrdyMonoUs;  // read before the FIFO level
        uint8_t entries = 0;
        adxlRead(kRegFifoEntries, &entries, 1);
        entries &= 0x7F;
        if (entries >= 96) {  // overflow: samples were lost
            s_fifoOverflows++;
            valid = false;
            cnt = 0;
        }
        if (entries > 96) entries = 96;

        uint32_t tSpi0 = (uint32_t)esp_timer_get_time();
        int got = 0;
        for (int left = entries; left >= 3;) {
            uint8_t b[9];
            adxlRead(kRegFifoData, b, 3);
            left--;
            if (b[2] & 0x02) break;       // empty
            if (!(b[2] & 0x01)) continue; // not an X word: realign
            adxlRead(kRegFifoData, b + 3, 6);
            left -= 2;

            SensorSample& s = s_bufs[ab][cnt];
            s.x = adxlValue(b);
            s.y = adxlValue(b + 3);
            s.z = adxlValue(b + 6);
            s.tsf_us = valid ? (uint64_t)(t0 + (double)(n - n0) * T) : 0;
            n++;
            got++;

            if (!valid) continue;  // keep nothing until the clock is known

            uint64_t tgt = *s_cfg.target_tsf_us;
            if (tgt != 0) {  // SyncTrigger armed: hold until the target TSF
                if (s.tsf_us < tgt) {
                    cnt = 0;
                    continue;
                }
                *s_cfg.target_tsf_us = 0;
            }

            if (++cnt >= DSP_WINDOW_SAMPLES) {
                int readyBuf = ab;
                ab  = (ab + 1) % kSampleBufCount;
                cnt = 0;
                // Reset counters for the next buffer slot BEFORE publishing g_active_ab
                // so lsmTask on Core 0 never observes stale counts on the new slot.
                s_lsmCnt[ab] = 0;
                s_emgCnt[ab] = 0;
                g_active_ab = ab;
                if (xQueueSend(s_ready_queue, &readyBuf, 0) != pdTRUE) {
                    int droppedBuf = 0;
                    if (xQueueReceive(s_ready_queue, &droppedBuf, 0) == pdTRUE) s_staleDropTotal++;
                    if (xQueueSend(s_ready_queue, &readyBuf, 0) != pdTRUE) s_bufOverruns++;
                }
            }
        }
        if (got == 0) continue;
        s_spiRuntimeUs = ((uint32_t)esp_timer_get_time() - tSpi0) / got;

        // newest sample taken <-> latest DRDY interrupt
        uint64_t tsfNow = tsfNowUs();
        uint32_t monoNow = (uint32_t)esp_timer_get_time();
        if (tsfNow == 0) {
            valid = false;
            continue;
        }
        uint32_t ageUs = monoNow - isrUs;
        s_isrToSpiLagUs = ageUs;
        double measured = (double)tsfNow - (double)ageUs;
        int64_t last = n - 1;
        double err = valid ? measured - (t0 + (double)(last - n0) * T) : 0;

        bool resync = !valid || fabs(err) > 5000.0 || outliers > 400;
        if (resync) {
            s_clockResyncs += valid;
            valid = true;
            n0 = last;
            t0 = measured;
            age = 0;
            outliers = 0;
            cnt = 0;
        } else if (age > 5.0 && fabs(err) > 120.0) {
            outliers++;  // a DRDY arrived between the two reads, or the ISR was late
        } else if (last > n0) {
            outliers = 0;
            double frames = (double)(last - n0);
            double dt = frames * T * 1e-6;
            age += dt;
            double bw = age < 5.0 ? 1.0 : 0.1;  // Hz
            double w = 2.0 * M_PI * bw * dt;
            t0 = t0 + frames * T + 1.414 * w * err;
            T += w * w * err / frames;
            T = fmin(fmax(T, 240.0), 260.0);
            n0 = last;
            s_clockErrUs = s_clockErrUs + 0.01f * ((float)fabs(err) - s_clockErrUs);
            s_sampleRate = (float)(1e6 / T);
        }
    }
}

// -------------------------------------------------------------- dspTask ----
static void dspTask(void* /*arg*/) {
    Serial.println("[dspTask] started on Core 0");
    static uint32_t s_lastDiagMs    = 0;
    static uint32_t s_lastLogSendMs = 0;
    
    uint32_t totalDspUs = 0;
    uint32_t dspCount = 0;

    for (;;) {
        int readyBuf = 0;
        if (xQueueReceive(s_ready_queue, &readyBuf, portMAX_DELAY) == pdTRUE) {
            int latestBuf = readyBuf;
            while (xQueueReceive(s_ready_queue, &latestBuf, 0) == pdTRUE) {
                readyBuf = latestBuf;
                s_staleDropTotal++;
            }

            uint32_t t0 = (uint32_t)esp_timer_get_time();
            computeAndSend(s_bufs[readyBuf], DSP_WINDOW_SAMPLES, readyBuf);
            uint32_t t1 = (uint32_t)esp_timer_get_time();
            
            s_dspRuntimeUs = (t1 - t0);
            totalDspUs += s_dspRuntimeUs;
            dspCount++;
            s_pktsTotal++;

            uint32_t nowMs = (uint32_t)(esp_timer_get_time() / 1000);

            // Periodic diagnostics every 10 seconds
            if (nowMs - s_lastDiagMs >= 10000) {
                s_lastDiagMs = nowMs;
                uint64_t tsf_now = tsfNowUs();
                fw_log("[DIAG] pkts=%u raw_sent=%u stale_drop=%u over=%u drdy_drop=%u dsp_us=%u spi_us=%u drdy_to_spi_us=%u tsf_lag_us=%u tsf_span_us=%u mode=RAW tsf=%.3fs\n",
                    s_pktsTotal, s_rawSentTotal, s_staleDropTotal, s_bufOverruns, s_drdyDrops, s_dspRuntimeUs,
                    s_spiRuntimeUs, s_isrToSpiLagUs, s_tsfStampLagUs, s_tsfStampJitterUs, (double)tsf_now * 1e-6);
            }

            if (nowMs - s_lastLogSendMs >= 1000) {
                s_lastLogSendMs = nowMs;
                flushFwLogs(nullptr, nullptr);
            }
        }
    }
}

// ----------------------------------------------------------- public API -----
void dspTaskStart(const DspTaskConfig& cfg) {
    s_cfg     = cfg;
    s_ready_queue = xQueueCreate(kSampleBufCount, sizeof(int));
    s_drdy_queue = xQueueCreate(256, sizeof(uint32_t));

    pinMode(ADXL_DRDY_PIN, INPUT);
    attachInterrupt(digitalPinToInterrupt(ADXL_DRDY_PIN), drdy_isr, RISING);

    // Pin ADXL355 capture and UDP dispatch to App Core (1) away from Wi-Fi / ADC activity on Core 0.
    xTaskCreatePinnedToCore(lsmTask, "lsmTask", 4096, NULL, 3, NULL, 0);
    xTaskCreatePinnedToCore(sensorTask, "sensorTask", 4096, nullptr, 5, nullptr, 1);
    xTaskCreatePinnedToCore(dspTask,    "dspTask",    12288, nullptr, 4, nullptr, 1);
}

String dspStatus() {
    char line[120];
    snprintf(line, sizeof(line), "fs=%.2f clock_err=%.1fus resync=%u fifo_over=%u pkts=%u",
             s_sampleRate, s_clockErrUs, (unsigned)s_clockResyncs, (unsigned)s_fifoOverflows, (unsigned)s_pktsTotal);
    return String(line) + " steps=" + String((unsigned)s_steps) + " pedo=0x" + String(s_pedoEnabled, HEX);
}
