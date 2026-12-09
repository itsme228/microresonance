// Package motion — разметка движений по LSM6DSOX (акселерометр и гироскоп).
//
// Магнитометра на платах нет, поэтому отслеживается только направление гравитации
// в осях датчика: наклон известен абсолютно, поворот вокруг вертикали — нет.
package motion

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

const (
	startDps   = 12.0                   // начало движения
	stopDps    = 6.0                    // тише этого — покой
	stopHold   = 400 * time.Millisecond // столько покоя, чтобы закрыть событие
	startHold  = 2                      // окон подряд выше порога
	poseHold   = time.Second            // покой, после которого фиксируется поза
	poseSame   = 12.0                   // град: ближе — та же поза
	joltMaxSec = 0.6
	joltMaxDeg = 8.0
	maxEvents  = 200
	traceLen   = 1000 // ~30 с по 30 мс
	zeroDur    = 3 * time.Second
	forwardDur = 6 * time.Second
	minForward = 15.0 // град
)

type vec [3]float64

func (a vec) add(b vec) vec       { return vec{a[0] + b[0], a[1] + b[1], a[2] + b[2]} }
func (a vec) sub(b vec) vec       { return vec{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }
func (a vec) scale(k float64) vec { return vec{a[0] * k, a[1] * k, a[2] * k} }
func (a vec) dot(b vec) float64   { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func (a vec) norm() float64       { return math.Sqrt(a.dot(a)) }
func (a vec) cross(b vec) vec {
	return vec{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}
func (a vec) unit() vec {
	if n := a.norm(); n > 0 {
		return a.scale(1 / n)
	}
	return a
}

func angle(a, b vec) float64 {
	return math.Acos(math.Max(-1, math.Min(1, a.unit().dot(b.unit())))) * 180 / math.Pi
}

// Event — один отрезок активности или смена позы.
type Event struct {
	Sensor   uint8   `json:"sensor"`
	Kind     string  `json:"kind"` // move, jolt, rhythm, pose, walk
	Time     int64   `json:"time"` // unix ms начала
	StartTsf uint64  `json:"startTsf"`
	EndTsf   uint64  `json:"endTsf"` // 0 — ещё идёт
	Sec      float64 `json:"sec"`
	PeakDps  float64 `json:"peakDps"`
	TurnDeg  float64 `json:"turnDeg"` // изменение наклона от начала к концу
	Steps    int     `json:"steps,omitempty"`
	From     string  `json:"from,omitempty"`
	To       string  `json:"to,omitempty"`
}

// Pose — запомненное положение покоя.
type Pose struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	G    vec    `json:"g"`
}

// Calib — нулевая поза (G0) и направление «стопа вперёд» (Fwd).
type Calib struct {
	G0  vec `json:"g0"`
	Fwd vec `json:"fwd"`
}

type saved struct {
	Calib *Calib `json:"calib,omitempty"`
	Poses []Pose `json:"poses"`
}

type sensor struct {
	saved
	g          vec // гравитация в осях датчика
	bias       vec
	rate       float64
	last       time.Time
	lastTsf    uint64
	above      int
	quietSince time.Time
	stillSince time.Time
	open       *Event
	openG      vec
	lastStillG vec
	pose       int // ID, 0 — не определена
	turns      int // смен направления вращения внутри события
	prevW      vec
	trace      []float64

	calStep  string // "", zero, forward
	calUntil time.Time
	calSum   vec
	calN     int
	calG0    vec
	calBest  vec
	calNote  string

	counter  int // шагомер чипа; -1 — ещё не приходил
	steps    int // шагов с запуска сервера
	walk     *Event
	lastStep time.Time
	swung    time.Time // когда гироскоп последний раз видел мах ноги
	rejected int       // шагов чипа без движения по гироскопу
}

// Tracker ведёт все датчики.
type Tracker struct {
	mu      sync.Mutex
	sensors map[uint8]*sensor
	events  []Event
	path    string
	log     *os.File

	// Recording — писать ли события на диск.
	Recording func() bool
}

var Default = New()

func New() *Tracker { return &Tracker{sensors: map[uint8]*sensor{}} }

func (t *Tracker) sensor(id uint8) *sensor {
	s := t.sensors[id]
	if s == nil {
		s = &sensor{counter: -1}
		t.sensors[id] = s
	}
	return s
}

// Load читает калибровки и позы; дальше изменения пишутся туда же.
func (t *Tracker) Load(path string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.path = path
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var all map[uint8]saved
	if err := json.Unmarshal(b, &all); err != nil {
		return err
	}
	for id, v := range all {
		t.sensor(id).saved = v
	}
	return nil
}

func (t *Tracker) save() {
	if t.path == "" {
		return
	}
	all := map[uint8]saved{}
	for id, s := range t.sensors {
		all[id] = s.saved
	}
	if b, err := json.Marshal(all); err == nil {
		os.MkdirAll(filepath.Dir(t.path), 0o755)
		os.WriteFile(t.path, b, 0o644)
	}
}

func (t *Tracker) emit(e Event) {
	t.events = append(t.events, e)
	if len(t.events) > maxEvents {
		t.events = t.events[len(t.events)-maxEvents:]
	}
	if t.Recording == nil || !t.Recording() || t.path == "" {
		if t.log != nil {
			t.log.Close()
			t.log = nil
		}
		return
	}
	if t.log == nil {
		dir := filepath.Join(filepath.Dir(t.path), "motion")
		os.MkdirAll(dir, 0o755)
		t.log, _ = os.Create(filepath.Join(dir, "events_"+time.Now().Format("20060102_150405")+".jsonl"))
	}
	if t.log != nil {
		json.NewEncoder(t.log).Encode(e)
	}
}

func mean(x, y, z []float64) vec {
	var m vec
	for i, v := range [][]float64{x, y, z} {
		for _, a := range v {
			m[i] += a / float64(len(v))
		}
	}
	return m
}

// Push принимает отсчёты LSM одного пакета: ускорение в g, угловую скорость в град/с.
func (t *Tracker) Push(id uint8, ax, ay, az, gx, gy, gz []float64, tsfUs uint64, now time.Time) {
	if len(ax) == 0 || len(gx) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.step(id, t.sensor(id), mean(ax, ay, az), mean(gx, gy, gz), tsfUs, now)
}

func (t *Tracker) step(id uint8, s *sensor, acc, gyro vec, tsfUs uint64, now time.Time) {
	dt := float64(int64(tsfUs-s.lastTsf)) * 1e-6
	fresh := s.lastTsf == 0 || dt <= 0 || dt > 0.5
	s.lastTsf, s.last = tsfUs, now
	if fresh {
		s.g, s.lastStillG, s.stillSince, s.open, s.above = acc.unit(), acc.unit(), now, nil, 0
		return
	}
	w := gyro.sub(s.bias)
	s.rate = w.norm()
	if s.rate > stepDps {
		s.swung = now
	}

	// гироскоп ведёт гравитацию, акселерометр медленно поправляет
	s.g = s.g.sub(w.scale(math.Pi / 180).cross(s.g).scale(dt)).unit()
	if math.Abs(acc.norm()-1) < 0.12 {
		k := math.Min(1, dt/0.5)
		s.g = s.g.scale(1 - k).add(acc.unit().scale(k)).unit()
	}
	s.trace = append(s.trace, s.rate)
	if len(s.trace) > traceLen {
		s.trace = s.trace[len(s.trace)-traceLen:]
	}

	quiet := s.rate < stopDps
	if !quiet {
		s.stillSince = time.Time{}
	} else if s.stillSince.IsZero() {
		s.stillSince = now
	}

	if s.open == nil {
		if s.rate > startDps {
			s.above++
		} else {
			s.above = 0
		}
		if s.above >= startHold {
			s.open = &Event{Sensor: id, Kind: "move", Time: now.UnixMilli(), StartTsf: tsfUs}
			s.openG, s.turns, s.prevW, s.quietSince = s.lastStillG, 0, w, time.Time{}
		}
		if quiet {
			// смещение нуля гироскопа уточняется только в покое
			s.bias = s.bias.add(w.scale(math.Min(1, dt/3)))
		}
	}
	if e := s.open; e != nil {
		e.PeakDps = math.Max(e.PeakDps, s.rate)
		e.Sec = float64(tsfUs-e.StartTsf) * 1e-6
		if s.rate > startDps && w.dot(s.prevW) < 0 {
			s.turns++
		}
		if s.rate > startDps {
			s.prevW = w
		}
		if !quiet {
			s.quietSince = time.Time{}
		} else if s.quietSince.IsZero() {
			s.quietSince = now
		} else if now.Sub(s.quietSince) >= stopHold {
			e.EndTsf = tsfUs
			e.Sec -= now.Sub(s.quietSince).Seconds()
			e.TurnDeg = angle(s.openG, s.g)
			switch {
			case e.Sec < joltMaxSec && e.TurnDeg < joltMaxDeg:
				e.Kind = "jolt"
			case e.Sec >= 2 && s.turns >= 3:
				e.Kind = "rhythm"
			}
			t.emit(*e)
			s.open, s.above = nil, 0
		}
	}

	if s.open == nil && !s.stillSince.IsZero() && now.Sub(s.stillSince) >= poseHold {
		s.lastStillG = s.g
		t.pose(id, s, tsfUs, now)
	}
	t.calibrate(s, now)
}

// pose сопоставляет положение покоя с запомненными и отмечает смену.
func (t *Tracker) pose(id uint8, s *sensor, tsfUs uint64, now time.Time) {
	best, bestAng := 0, math.Inf(1)
	for i, p := range s.Poses {
		if a := angle(p.G, s.g); a < bestAng {
			best, bestAng = i, a
		}
	}
	// гистерезис: от текущей позы уходим только за порог
	if cur := s.find(s.pose); cur != nil && angle(cur.G, s.g) < poseSame {
		return
	}
	if bestAng >= poseSame {
		next := 1
		for _, p := range s.Poses {
			next = max(next, p.ID+1)
		}
		s.Poses = append(s.Poses, Pose{ID: next, Name: "pose " + itoa(next), G: s.g})
		best = len(s.Poses) - 1
		t.save()
	}
	was := s.find(s.pose)
	s.pose = s.Poses[best].ID
	if was != nil {
		t.emit(Event{Sensor: id, Kind: "pose", Time: now.UnixMilli(), StartTsf: tsfUs, EndTsf: tsfUs,
			TurnDeg: angle(was.G, s.g), From: was.Name, To: s.Poses[best].Name})
	}
}

func (s *sensor) find(id int) *Pose {
	for i := range s.Poses {
		if s.Poses[i].ID == id {
			return &s.Poses[i]
		}
	}
	return nil
}

// StartCalibration запускает два шага: ровная нулевая поза, затем стопа вперёд.
func (t *Tracker) StartCalibration(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range t.sensors {
		s.calStep, s.calUntil, s.calSum, s.calN, s.calNote = "zero", now.Add(zeroDur), vec{}, 0, ""
	}
}

// CancelCalibration прерывает калибровку; прежняя остаётся.
func (t *Tracker) CancelCalibration() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range t.sensors {
		s.calStep, s.calNote = "", ""
	}
}

func (t *Tracker) calibrate(s *sensor, now time.Time) {
	still := !s.stillSince.IsZero()
	switch s.calStep {
	case "zero":
		if still {
			s.calSum, s.calN = s.calSum.add(s.g), s.calN+1
		}
		if now.Before(s.calUntil) {
			return
		}
		if s.calN < 30 {
			s.calStep, s.calNote = "", "zero pose: the sensor was not still"
			return
		}
		s.calG0 = s.calSum.unit()
		s.calStep, s.calUntil, s.calBest = "forward", now.Add(forwardDur), s.calG0
	case "forward":
		if still && angle(s.calG0, s.g) > angle(s.calG0, s.calBest) {
			s.calBest = s.g
		}
		if now.Before(s.calUntil) {
			return
		}
		s.calStep = ""
		if angle(s.calG0, s.calBest) < minForward {
			s.calNote = "foot forward: tilt under 15°, not accepted"
			return
		}
		fwd := s.calBest.sub(s.calG0.scale(s.calBest.dot(s.calG0))).unit()
		s.Calib, s.calNote = &Calib{G0: s.calG0, Fwd: fwd}, "calibrated"
		t.save()
	}
}

// Rename переименовывает позу; Clear забывает позы и калибровку датчика.
func (t *Tracker) Rename(id uint8, pose int, name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if p := t.sensor(id).find(pose); p != nil && name != "" {
		p.Name = name
		t.save()
	}
}

func (t *Tracker) Clear(id uint8) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sensor(id)
	s.saved, s.pose, s.calStep, s.calNote = saved{}, 0, "", ""
	t.save()
}

// State — снимок датчика.
type State struct {
	ID      uint8     `json:"id"`
	AgeMs   int64     `json:"ageMs"`
	Rate    float64   `json:"rate"` // град/с
	Moving  bool      `json:"moving"`
	Current *Event    `json:"current,omitempty"`
	Pose    int       `json:"pose"`
	Poses   []Pose    `json:"poses"`
	Calib   bool      `json:"calibrated"`
	Forward float64   `json:"forward"` // град, стопа вперёд (+) / назад
	Side    float64   `json:"side"`    // град, вбок
	Tilt    float64   `json:"tilt"`    // град от нулевой позы
	G       vec       `json:"g"`
	Step    string    `json:"step"`
	Left    float64   `json:"left"` // с до конца шага
	Note    string    `json:"note"`
	Trace   []float64 `json:"trace"`
	Steps   int       `json:"steps"`
	Pedo    bool      `json:"pedometer"` // чип присылает счётчик
	Ignored int       `json:"ignored"`   // отброшенные шаги без движения
}

// Snapshot возвращает датчики с данными LSM и события, новые первыми.
func (t *Tracker) Snapshot(now time.Time) ([]State, []Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	states := []State{}
	for id, s := range t.sensors {
		if s.lastTsf == 0 || now.Sub(s.last) > 30*time.Second {
			continue
		}
		st := State{ID: id, AgeMs: now.Sub(s.last).Milliseconds(), Rate: s.rate, Moving: s.open != nil, Pose: s.pose,
			Poses: append([]Pose{}, s.Poses...), Calib: s.Calib != nil, G: s.g, Step: s.calStep, Note: s.calNote,
			Trace: append([]float64{}, s.trace...), Steps: s.steps, Pedo: s.counter >= 0, Ignored: s.rejected}
		if s.open != nil {
			e := *s.open
			st.Current = &e
		}
		if s.calStep != "" {
			st.Left = math.Max(0, s.calUntil.Sub(now).Seconds())
		}
		if c := s.Calib; c != nil {
			side := c.G0.cross(c.Fwd)
			up := s.g.dot(c.G0)
			st.Forward = math.Atan2(s.g.dot(c.Fwd), up) * 180 / math.Pi
			st.Side = math.Atan2(s.g.dot(side), up) * 180 / math.Pi
			st.Tilt = angle(c.G0, s.g)
		}
		states = append(states, st)
	}
	sort.Slice(states, func(i, j int) bool { return states[i].ID < states[j].ID })
	events := make([]Event, 0, len(t.events))
	for i := len(t.events) - 1; i >= 0; i-- {
		events = append(events, t.events[i])
	}
	return states, events
}

func itoa(n int) string { return strconv.Itoa(n) }

// walkPause — столько без новых шагов, чтобы закрыть отрезок ходьбы.
const walkPause = 3 * time.Second

// Шагу чипа верим, только если голень в это время двигалась: на стенде шагомер
// насчитал 22 шага у неподвижного датчика.
const (
	stepDps    = 30.0
	stepWindow = 3 * time.Second
)

// IMULog разбирает строку приёмника «[IMU] id=3 steps=12» со счётчиком шагомера
// LSM6DSOX. Приходит раз в секунду. Чип начинает считать не с первого шага (подавляет
// случайные толчки), поэтому начало отрезка ходьбы запаздывает.
func (t *Tracker) IMULog(line string, now time.Time) {
	var id uint8
	var n int
	if _, err := fmt.Sscanf(line, "[IMU] id=%d steps=%d", &id, &n); err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sensor(id)
	delta := 0
	if s.counter >= 0 && n > s.counter { // меньше прежнего — плата перезагрузилась
		delta = n - s.counter
	}
	s.counter = n
	if delta > 0 && now.Sub(s.swung) > stepWindow {
		s.rejected, delta = s.rejected+delta, 0
	}
	if delta > 0 {
		s.steps += delta
		if s.walk == nil {
			s.walk = &Event{Sensor: id, Kind: "walk", Time: now.UnixMilli(), StartTsf: s.lastTsf}
		}
		s.walk.Steps += delta
		s.walk.EndTsf, s.lastStep = s.lastTsf, now
		s.walk.Sec = float64(now.UnixMilli()-s.walk.Time) / 1000
	} else if s.walk != nil && now.Sub(s.lastStep) >= walkPause {
		t.emit(*s.walk)
		s.walk = nil
	}
}

// Moving — вращается ли датчик сейчас (или событие движения ещё не закрыто).
func (t *Tracker) Moving(id uint8) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sensors[id]
	return s != nil && (s.open != nil || s.rate > stopDps)
}

// NewPose возвращает «откуда → куда», если поза сменилась не раньше чем since назад.
func (t *Tracker) NewPose(id uint8, now time.Time, since time.Duration) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := len(t.events) - 1; i >= 0; i-- {
		e := t.events[i]
		if now.UnixMilli()-e.Time > since.Milliseconds() {
			break
		}
		if e.Sensor == id && e.Kind == "pose" {
			return e.From + " → " + e.To
		}
	}
	return ""
}
