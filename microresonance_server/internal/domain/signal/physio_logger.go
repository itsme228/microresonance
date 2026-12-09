package signal

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sync"
	"time"
)

type MimoFreqStats struct {
	Freq  float32 `json:"freq"`
	Phase float32 `json:"phase"`
	Mag   float32 `json:"mag"`
	SNR   float32 `json:"snr"`
}

type PhysioMetricsDump struct {
	TSFUs     uint64 `json:"tsf_us"`
	SensorID  uint8  `json:"sensor_id"`
	Label     string `json:"label,omitempty"`
	Recording bool   `json:"recording,omitempty"`

	// Primary Carrier (F1)
	F1 MimoFreqStats `json:"f1"`

	// MIMO (F2) if active
	F2      MimoFreqStats `json:"f2,omitempty"`
	DPhiBeat float32       `json:"d_phi_beat,omitempty"`

	// Bio-metrics
	BPM float64 `json:"bpm"`
	HRV float64 `json:"hrv"`

	// DSP Metrics
	ApEn     float64 `json:"ap_en"`
	PhaseVel float64 `json:"phase_vel"`
	HardLock bool    `json:"hard_lock"`

	// Классификатор: квадратуры [Ix,Qx,Iy,Qy,Iz,Qz] и подсказка калибровки
	IQ  []float64 `json:"iq,omitempty"`
	Cue string    `json:"cue,omitempty"`

	// System Health
	JitterUs  float64 `json:"jitter_us"`
	DriftRate float64 `json:"drift_rate"`

	// Raw Data (tails or samples)
	EmgTail       []float64 `json:"emg_tail,omitempty"`
	LsmAccelXTail []float64 `json:"lsm_accel_x_tail,omitempty"`
	LsmAccelYTail []float64 `json:"lsm_accel_y_tail,omitempty"`
	LsmAccelZTail []float64 `json:"lsm_accel_z_tail,omitempty"`
	LsmGyroXTail  []float64 `json:"lsm_gyro_x_tail,omitempty"`
	LsmGyroYTail  []float64 `json:"lsm_gyro_y_tail,omitempty"`
	LsmGyroZTail  []float64 `json:"lsm_gyro_z_tail,omitempty"`
}

// PhysioLogger пишет телеметрию в JSONL только пока включена запись,
// по отдельному файлу на каждый sensor_id.
type PhysioLogger struct {
	ch    chan PhysioMetricsDump
	mu    sync.Mutex
	stamp string // метка сессии; "" — запись выключена
	files map[uint8]*os.File
}

var globalPhysioLogger *PhysioLogger

type VoiceState struct {
	IsRecording bool
	StartTSF    uint64
	EndTSF      uint64
	AudioFile   string
}

var globalVoiceState VoiceState

func ToggleVoiceRecording() bool {
	if globalVoiceState.IsRecording {
		globalVoiceState.IsRecording = false
		globalVoiceState.EndTSF = 0 // To be filled by next packet
		log.Printf("[VOICE] Stopped recording")
		return false
	}
	globalVoiceState.IsRecording = true
	log.Printf("[VOICE] Started recording (Sync marked in JSON)")
	return true
}

func IsVoiceRecording() bool {
	return globalVoiceState.IsRecording
}

var physioDir = "data/physio"

func init() {
	globalPhysioLogger = &PhysioLogger{
		ch: make(chan PhysioMetricsDump, 8192),
	}
	go globalPhysioLogger.run()
}

// SetPhysioRecording включает (новая сессия) или выключает запись телеметрии.
// Файл датчика создаётся при первом его кадре.
func SetPhysioRecording(on bool) {
	l := globalPhysioLogger
	l.mu.Lock()
	defer l.mu.Unlock()
	if on == (l.stamp != "") {
		return
	}
	if !on {
		for _, f := range l.files {
			_ = f.Close()
		}
		log.Printf("[PHYSIO_LOG] stopped session %s", l.stamp)
		l.stamp, l.files = "", nil
		return
	}
	if err := os.MkdirAll(physioDir, 0755); err != nil {
		log.Printf("[PHYSIO_LOG] failed to create dir: %v", err)
		return
	}
	l.stamp = time.Now().Format("20060102_150405")
	l.files = map[uint8]*os.File{}
	log.Printf("[PHYSIO_LOG] recording session %s", l.stamp)
}

func IsPhysioRecording() bool {
	l := globalPhysioLogger
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stamp != ""
}

func (l *PhysioLogger) write(r PhysioMetricsDump) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stamp == "" {
		return nil
	}
	f := l.files[r.SensorID]
	if f == nil {
		name := fmt.Sprintf("%s/physio_raw_%s_s%d.jsonl", physioDir, l.stamp, r.SensorID)
		var err error
		f, err = os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			return err
		}
		l.files[r.SensorID] = f
	}
	return json.NewEncoder(f).Encode(r)
}

func (l *PhysioLogger) run() {
	for r := range l.ch {
		if err := l.write(r); err != nil {
			log.Printf("[PHYSIO_LOG] write error: %v", err)
		}
	}
}

func LogPhysioMetrics(r PhysioMetricsDump) {
	select {
	case globalPhysioLogger.ch <- r:
	default:
	}
}
