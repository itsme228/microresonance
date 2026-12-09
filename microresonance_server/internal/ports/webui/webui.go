// Package webui — веб-интерфейс и его API поверх того же HTTP-сервера, что опрашивают платы.
package webui

import (
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"math"
	"math/cmplx"
	"net/http"
	"strconv"
	"strings"
	"time"

	"server/internal/domain/motion"
	"server/internal/domain/probe"
	"server/internal/domain/rawdump"
	"server/internal/domain/signal"
	"server/internal/ports/httpapi"
)

//go:embed static
var static embed.FS

// MaxSide — сумма уровней всех тонов одного излучателя не должна резаться на ЦАП.
const MaxSide = 98.0

type server struct {
	store *httpapi.ConfigStore
	an    *probe.Analyzer
	cls   *signal.Classifier
	focus focusState
	test  labelledTest
	ref   sweepRef
}

// DriveFrom переводит протокол в то, что анализатору ждать от датчиков.
func DriveFrom(p httpapi.ProtocolConfig) probe.Drive {
	if p.Preset == "chirp" {
		return probe.Drive{Chirp: true, F0: p.ChirpF0, F1: p.ChirpF1, ChirpMs: p.ChirpMs}
	}
	d := probe.Drive{}
	for _, t := range p.Tones {
		if (t.LeftEnabled || t.RightEnabled) && t.Freq > 0 {
			d.Tones = append(d.Tones, t.Freq)
		}
	}
	d.AMHz = amFreq(p.Tones)
	return d
}

// amFreq узнаёт АМ-синус по тонам: несущая, затем боковые на ±fm равной громкости
// с фазами +90° и 270° относительно неё. Иначе 0.
func amFreq(t []httpapi.Tone) float64 {
	if len(t) != 3 {
		return 0
	}
	c, l, u := t[0], t[1], t[2]
	fm := u.Freq - c.Freq
	near := func(a, b float64) bool { return math.Abs(a-b) < 0.02 }
	if fm <= 0 || !near(c.Freq-l.Freq, fm) || !near(l.LeftLevel, u.LeftLevel) || !near(l.RightLevel, u.RightLevel) {
		return 0
	}
	if !near(l.LeftPhase-c.LeftPhase, 90) || !near(u.LeftPhase-c.LeftPhase, 270) {
		return 0
	}
	return math.Round(fm*100) / 100
}

// Register вешает интерфейс на "/" и его API на /api/….
func Register(mux *http.ServeMux, store *httpapi.ConfigStore) {
	s := &server{store: store, an: probe.Default, cls: signal.Triggers}
	s.an.SetDriveFunc(func() probe.Drive { return DriveFrom(store.GetProtocol()) })
	files, _ := fs.Sub(static, "static")
	mux.Handle("/", http.FileServer(http.FS(files)))
	mux.HandleFunc("GET /api/live", s.live)
	mux.HandleFunc("GET /api/spectrum", s.spectrum)
	mux.HandleFunc("GET /api/passes", s.passes)
	mux.HandleFunc("POST /api/test", s.post(s.testAction))
	mux.HandleFunc("POST /api/zero", s.post(s.zero))
	mux.HandleFunc("GET /api/scope", s.scope)
	mux.HandleFunc("GET /api/dynamics", s.dynamics)
	mux.HandleFunc("GET /api/bands", s.bands)
	mux.HandleFunc("GET /api/xcorr", s.xcorr)
	mux.HandleFunc("POST /api/drive", s.post(s.drive))
	mux.HandleFunc("POST /api/classifier", s.post(s.classifier))
	mux.HandleFunc("POST /api/focus", s.post(s.focusAction))

	motion.Default.Recording = rawdump.Default.Active
	rawdump.Default.State = s.dumpState
	mux.HandleFunc("POST /api/dump", s.post(s.dump))
	if err := motion.Default.Load("data/motion.json"); err != nil {
		log.Printf("[motion] %v", err)
	}
	mux.HandleFunc("GET /api/motion", s.motion)
	mux.HandleFunc("POST /api/motion", s.post(s.motionAction))
}

func writeJSON(w http.ResponseWriter, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(b)
}

// post принимает только application/json: чужая страница в браузере не сможет
// отправить такой запрос без разрешения сервера (CORS preflight).
func (s *server) post(h func(body *json.Decoder) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "want application/json", http.StatusUnsupportedMediaType)
			return
		}
		if err := h(json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	}
}

type driveMsg struct {
	Preset  string         `json:"preset"`
	Tones   []httpapi.Tone `json:"tones"`
	ChirpF0 float64        `json:"chirpF0"`
	ChirpF1 float64        `json:"chirpF1"`
	ChirpMs int            `json:"chirpMs"`
	Stop    bool           `json:"stop"`
}

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

// sanitize ограничивает частоты и уровни; сторону с суммой выше MaxSide ужимает целиком.
func sanitize(tones []httpapi.Tone) []httpapi.Tone {
	if len(tones) > 8 {
		tones = tones[:8]
	}
	out := make([]httpapi.Tone, 0, len(tones))
	var sumL, sumR float64
	for _, t := range tones {
		t.Freq = clamp(t.Freq, 20, 1900)
		t.LeftLevel, t.RightLevel = clamp(t.LeftLevel, 0, 100), clamp(t.RightLevel, 0, 100)
		t.LeftPhase = math.Mod(math.Mod(t.LeftPhase, 360)+360, 360)
		t.RightPhase = math.Mod(math.Mod(t.RightPhase, 360)+360, 360)
		if t.LeftEnabled {
			sumL += t.LeftLevel
		}
		if t.RightEnabled {
			sumR += t.RightLevel
		}
		out = append(out, t)
	}
	for i := range out {
		if sumL > MaxSide {
			out[i].LeftLevel *= MaxSide / sumL
		}
		if sumR > MaxSide {
			out[i].RightLevel *= MaxSide / sumR
		}
	}
	return out
}

func (s *server) apply(m driveMsg) {
	p := s.store.GetProtocol()
	if len(m.Tones) > 0 {
		p.Tones = sanitize(m.Tones)
		p.Frequency = p.Tones[0].Freq
	}
	p.Preset, p.SessionState = "manual", "idle"
	if m.Preset == "chirp" {
		p.Preset, p.SessionState = "chirp", "running"
		p.ChirpF0 = clamp(m.ChirpF0, 20, 1800)
		p.ChirpF1 = clamp(m.ChirpF1, p.ChirpF0+50, 1900)
		p.ChirpMs = int(clamp(float64(m.ChirpMs), 100, 60000))
	}
	p.PanicStop = m.Stop
	p.Mode, p.Channel, p.Linked, p.ReceiverLinked = "stereo", "Both", true, true
	p.PhaseOffset, p.PhaseL, p.FreqStep, p.ProbingMode = 0, 0, 0, ""
	s.store.SetProtocol(p)
}

func (s *server) drive(body *json.Decoder) error {
	var m driveMsg
	if err := body.Decode(&m); err != nil {
		return err
	}
	s.focus.cancel()
	s.apply(m)
	return nil
}

func (s *server) classifier(body *json.Decoder) error {
	var m struct {
		Sensor uint8  `json:"sensor"`
		Action string `json:"action"`
	}
	if err := body.Decode(&m); err != nil {
		return err
	}
	switch m.Action {
	case "calibrate":
		s.cls.StartCalibration(m.Sensor, time.Now())
	case "cancel":
		s.cls.CancelCalibration(m.Sensor)
	case "clear":
		s.cls.Clear(m.Sensor)
	}
	return nil
}

type point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	C int     `json:"c"`
}

type classView struct {
	Lift        float64 `json:"lift"`
	Press       float64 `json:"press"`
	Unknown     bool    `json:"unknown"`
	Calibrated  bool    `json:"calibrated"`
	StaleFreq   float64 `json:"staleFreq"`
	Accuracy    float64 `json:"accuracy"`
	Calibrating bool    `json:"calibrating"`
	Cue         string  `json:"cue"`
	CueLeft     float64 `json:"cueLeft"`
	Cycle       int     `json:"cycle"`
	Cycles      int     `json:"cycles"`
	Islands     []point `json:"islands"`
	Trail       []point `json:"trail"`
}

func (s *server) classView(id uint8, now time.Time) classView {
	v := s.cls.View(id, now)
	out := classView{Lift: v.Trigger[signal.Lift], Press: v.Trigger[signal.Press], Unknown: v.Unknown,
		Calibrated: len(v.Poses) > 0, StaleFreq: v.StaleFreq, Calibrating: v.Calibrating, Cue: v.Cue,
		CueLeft: v.CueLeft.Seconds(), Cycle: v.Cycle, Cycles: signal.CalibCycles, Islands: []point{}, Trail: []point{}}
	var all []signal.IQ
	for _, p := range v.Poses {
		for _, sm := range p.Samples {
			all = append(all, sm.V)
		}
		out.Accuracy += p.Accuracy / float64(len(v.Poses))
	}
	trail := v.Trail
	if len(trail) > 60 {
		trail = trail[len(trail)-60:]
	}
	basis := all
	if len(basis) < 3 {
		basis = trail
	}
	if len(basis) < 3 {
		return out
	}
	c, a1, a2 := signal.Projection2D(basis)
	for _, p := range v.Poses {
		for _, sm := range p.Samples {
			x, y := signal.Project(sm.V, c, a1, a2)
			out.Islands = append(out.Islands, point{x, y, sm.Class})
		}
	}
	for _, q := range trail {
		x, y := signal.Project(q, c, a1, a2)
		out.Trail = append(out.Trail, point{X: x, Y: y})
	}
	return out
}

func (s *server) live(w http.ResponseWriter, _ *http.Request) {
	now := time.Now()
	p := s.store.GetProtocol()
	sensors := s.an.Snapshot(now)
	classes := map[string]classView{}
	poses := map[string]string{} // недавние смены позы по гироскопу
	for _, st := range sensors {
		c := s.classView(st.ID, now)
		if st.Lock == probe.LockNone || st.AgeMs > 1000 {
			c.Lift, c.Press = 0, 0 // без сигнала курок не должен нажиматься
		}
		if p.Preset == "chirp" {
			c.Lift, c.Press = 0, 0 // классификатор педалей работает только на тоне
		}
		classes[strconv.Itoa(int(st.ID))] = c
		if p := motion.Default.NewPose(st.ID, now, 4*time.Second); p != "" {
			poses[strconv.Itoa(int(st.ID))] = p
		}
	}
	out := map[string]any{
		"drive": driveMsg{Preset: p.Preset, Tones: p.Tones, ChirpF0: p.ChirpF0, ChirpF1: p.ChirpF1, ChirpMs: p.ChirpMs, Stop: p.PanicStop},
		"tx":    s.an.Tx(now), "sensors": sensors, "class": classes, "newPose": poses,
		"focus": s.focus.view(), "dump": rawdump.Default.Status(now), "test": s.test.view(now),
	}
	if p.Preset == "chirp" {
		out["sweep"] = s.an.Sweep()
	}
	writeJSON(w, out)
}

func (s *server) spectrum(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.URL.Query().Get("sensor"))
	bin, amp := s.an.Spectrum(uint8(id), 1200)
	writeJSON(w, map[string]any{"binHz": bin, "amp": amp})
}

// polar — вектор амплитуд для расчётов в браузере: [модуль, фаза°] по осям.
func polar(v probe.Vec) [3][2]float64 {
	var out [3][2]float64
	for i, c := range v {
		out[i] = [2]float64{cmplx.Abs(c), cmplx.Phase(c) * 180 / math.Pi}
	}
	return out
}

func (s *server) motion(w http.ResponseWriter, _ *http.Request) {
	sensors, events := motion.Default.Snapshot(time.Now())
	if len(events) > 40 {
		events = events[:40]
	}
	writeJSON(w, map[string]any{"sensors": sensors, "events": events})
}

func (s *server) motionAction(body *json.Decoder) error {
	var m struct {
		Action string `json:"action"`
		Sensor uint8  `json:"sensor"`
		Pose   int    `json:"pose"`
		Name   string `json:"name"`
	}
	if err := body.Decode(&m); err != nil {
		return err
	}
	switch m.Action {
	case "cancel":
		motion.Default.CancelCalibration()
	case "calibrate":
		motion.Default.StartCalibration(time.Now())
	case "rename":
		if r := []rune(m.Name); len(r) > 40 {
			m.Name = string(r[:40])
		}
		motion.Default.Rename(m.Sensor, m.Pose, m.Name)
	case "clear":
		motion.Default.Clear(m.Sensor)
	}
	return nil
}

// dumpState — пометка в сыром дампе: что излучается и что просят сделать калибровки.
func (s *server) dumpState(now time.Time) []byte {
	p := s.store.GetProtocol()
	cues := map[string]string{}
	for _, id := range []uint8{2, 3, 4} {
		if cue := s.cls.Cue(id, now); cue != "" {
			cues[strconv.Itoa(int(id))] = cue
		}
	}
	if cue, cycle, _ := s.test.cue(now); cue != "" {
		cues["test"] = cue
		cues["cycle"] = strconv.Itoa(cycle)
	}
	b, err := json.Marshal(map[string]any{"cue": cues, "drive": driveMsg{Preset: p.Preset, Tones: p.Tones,
		ChirpF0: p.ChirpF0, ChirpF1: p.ChirpF1, ChirpMs: p.ChirpMs, Stop: p.PanicStop}})
	if err != nil {
		return []byte("{}")
	}
	return b
}

func (s *server) dump(body *json.Decoder) error {
	var m struct {
		On bool `json:"on"`
	}
	if err := body.Decode(&m); err != nil {
		return err
	}
	if m.On {
		return rawdump.Default.Start("data/dumps", time.Now())
	}
	rawdump.Default.Stop()
	return nil
}
