/**
 * Phase-continuous I2S tone/chirp generator disciplined to the Wi-Fi TSF clock.
 *
 * Every DMA buffer is filled for the exact moment it will be played. The sample
 * clock is related to TSF by a slow delay-locked loop, so the output is locked to
 * TSF without phase steps at buffer boundaries.
 */
#ifndef AUDIO_ENGINE_H
#define AUDIO_ENGINE_H

#include <cstdint>

namespace audio {

constexpr int kMaxTones = 8;
constexpr int kSampleRate = 48000;

struct Tone {
    double freq;
    float  gainL, gainR;  // 0..1
    float  phaseL, phaseR;  // per-tone phase of each exciter, cycles (for beam steering)
};

struct Params {
    Tone     tones[kMaxTones];
    int      count;
    float    phaseL, phaseR;  // static channel phase, cycles
    uint8_t  waveL, waveR;    // 0 sine, 1 triangle, 2 square
    float    envHz, envDepth; // amplitude envelope, envHz <= 0 disables
    bool     envCounter;      // right envelope in counter-phase
    // Linear chirp, defined in TSF time so a receiver can rebuild the reference:
    // tau = tsf mod period; cycles(tau) = f0*tau + (f1-f0)*tau^2 / (2*period)
    bool     chirp;
    double   chirpF0, chirpF1;
    uint32_t chirpMs;
    float    chirpGainL, chirpGainR;
};

struct Stats {
    bool     tsfLocked;
    double   sampleRate;  // measured against TSF
    float    errRmsUs;    // clock loop residual
    uint32_t resyncs, late;
};

bool  begin();
void  set(const Params& p);
void  stop();
Stats stats();

} // namespace audio

#endif
