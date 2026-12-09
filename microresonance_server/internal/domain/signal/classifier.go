package signal

import (
	"encoding/json"
	"errors"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Классификатор жестов стопы по 3-осевому TSF lock-in: два «курка» на датчик,
// LIFT (носок вверх) и PRESS (давить в пол).
//
// Признак — вектор [Ix,Qx,Iy,Qy,Iz,Qz] несущей. Калибровка идёт по подсказкам
// (метки не зависят от самого сигнала): для каждой позы получаются островки
// REST / LIFT / PRESS. Курок — положение текущей точки на отрезке REST→жест;
// срабатывает только жест ближайшего отрезка.

// IQ — квадратуры несущей по трём осям.
type IQ [6]float64

const (
	CalibCycles = 3
	CalibPhase  = 3500 * time.Millisecond
	CalibSettle = 1200 * time.Millisecond // начало фазы не берём: переход
	clsSmoothN  = 5                       // ~150 мс
	clsTrailN   = 200
	clsDeadZone = 0.15
	// PRESS подтверждается ~150 мс: при опускании стопы после подъёма точка
	// на мгновение пролетает через его область.
	clsPressHoldN = 5
	clsUnknownAt  = 3.0 // расстояние до отрезка в долях его длины
)

// Жесты (индексы курков).
const (
	Lift  = 0
	Press = 1
)

const (
	CueRest  = "rest"
	CueLift  = "lift"
	CuePress = "press"
)

// порядок фаз одного цикла
var calibSeq = [...]string{CueRest, CueLift, CueRest, CuePress}

func cueClass(cue string) int {
	switch cue {
	case CueLift:
		return Lift
	case CuePress:
		return Press
	}
	return -1 // покой
}

// LockinIQ демодулирует окно ADXL на частоте freq с опорой на TSF.
func LockinIQ(x, y, z []float64, tsfUs uint64, freq, rate float64) IQ {
	var out IQ
	if freq <= 0 || rate <= 0 {
		return out
	}
	for axis, v := range [][]float64{x, y, z} {
		if len(v) == 0 {
			continue
		}
		mean := 0.0
		for _, s := range v {
			mean += s
		}
		mean /= float64(len(v))
		var i, q float64
		for n, s := range v {
			t := (float64(tsfUs) + float64(n)*1e6/rate) / 1e6
			ph := 2 * math.Pi * math.Mod(freq*t, 1)
			i += (s - mean) * math.Sin(ph)
			q += (s - mean) * math.Cos(ph)
		}
		out[2*axis] = 2 * i / float64(len(v))
		out[2*axis+1] = 2 * q / float64(len(v))
	}
	return out
}

type clsSample struct {
	v     IQ
	cycle int
	class int // -1 покой, Lift, Press
}

// Pose — островки одной откалиброванной позы.
type Pose struct {
	Rests    []IQ          `json:"rests"` // покой может «садиться» в разные точки
	Acts     [2]IQ         `json:"acts"`  // Lift, Press
	Samples  []IslandPoint `json:"samples,omitempty"`
	Accuracy float64       `json:"accuracy,omitempty"` // leave-one-cycle-out, 0..1
}

type IslandPoint struct {
	V     IQ  `json:"v"`
	Class int `json:"c"`
}

// Calibration — то, что сохраняется на диск.
type Calibration struct {
	Freq  float64 `json:"freq"`
	Poses []Pose  `json:"poses"`
}

type clsSensor struct {
	freq   float64
	recent []IQ
	trail  []IQ
	calib  Calibration

	calStart time.Time // zero — калибровка не идёт
	cal      []clsSample

	trigger  [2]float64
	pressWin []float64
	unknown  bool
	last     time.Time
}

// ClassifierView — копия состояния для интерфейса.
type ClassifierView struct {
	Current IQ
	Trail   []IQ
	Poses   []Pose
	Trigger [2]float64
	Unknown bool
	// StaleFreq: калибровка снята на другой несущей и не используется.
	StaleFreq float64

	Calibrating bool
	Cue         string
	CueLeft     time.Duration
	Cycle       int
}

type Classifier struct {
	mu      sync.Mutex
	sensors map[uint8]*clsSensor
	path    string // "" — без сохранения
}

func NewClassifier() *Classifier { return &Classifier{sensors: map[uint8]*clsSensor{}} }

// Triggers — общий классификатор сервера.
var Triggers = NewClassifier()

// Load читает калибровку и запоминает путь для сохранения.
func (c *Classifier) Load(path string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.path = path
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var all map[uint8]Calibration
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	for id, cal := range all {
		c.sensor(id).calib = cal
	}
	return nil
}

func (c *Classifier) saveLocked() {
	if c.path == "" {
		return
	}
	all := map[uint8]Calibration{}
	for id, s := range c.sensors {
		if len(s.calib.Poses) > 0 {
			all[id] = s.calib
		}
	}
	data, err := json.Marshal(all)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(c.path), 0755)
	}
	if err == nil {
		err = os.WriteFile(c.path, data, 0644)
	}
	if err != nil {
		log.Printf("[CLASS] save calibration: %v", err)
	}
}

func (c *Classifier) sensor(id uint8) *clsSensor {
	s := c.sensors[id]
	if s == nil {
		s = &clsSensor{}
		c.sensors[id] = s
	}
	return s
}

// cueAt возвращает фазу калибровки; done — все циклы пройдены.
func cueAt(elapsed time.Duration) (cue string, cycle int, into time.Duration, done bool) {
	n := int(elapsed / CalibPhase)
	if n >= len(calibSeq)*CalibCycles {
		return "", 0, 0, true
	}
	return calibSeq[n%len(calibSeq)], n / len(calibSeq), elapsed % CalibPhase, false
}

func (c *Classifier) StartCalibration(id uint8, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sensor(id)
	s.calStart, s.cal = now, nil
}

// CancelCalibration прерывает калибровку; прежние островки остаются.
func (c *Classifier) CancelCalibration(id uint8) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sensor(id)
	s.cal, s.calStart = nil, time.Time{}
}

// Clear удаляет островки и отменяет калибровку.
func (c *Classifier) Clear(id uint8) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sensor(id)
	s.calib, s.cal, s.calStart = Calibration{}, nil, time.Time{}
	s.trigger, s.unknown = [2]float64{}, false
	c.saveLocked()
}

// Cue — текущая подсказка калибровки ("" вне калибровки).
func (c *Classifier) Cue(id uint8, now time.Time) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sensors[id]
	if s == nil || s.calStart.IsZero() {
		return ""
	}
	cue, _, _, _ := cueAt(now.Sub(s.calStart))
	return cue
}

// Push добавляет очередное окно датчика.
func (c *Classifier) Push(id uint8, v IQ, freq float64, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sensor(id)
	if s.freq != 0 && !sameFreq(s.freq, freq) { // несущую сменили на ходу
		s.recent, s.trail, s.cal, s.calStart = nil, nil, nil, time.Time{}
	}
	s.freq = freq
	s.last = now
	s.recent = append(s.recent, v)
	if len(s.recent) > clsSmoothN {
		s.recent = s.recent[1:]
	}
	cur := mean(s.recent)
	s.trail = append(s.trail, cur)
	if len(s.trail) > clsTrailN {
		s.trail = s.trail[1:]
	}

	if !s.calStart.IsZero() {
		cue, cycle, into, done := cueAt(now.Sub(s.calStart))
		if done {
			if pose, ok := buildPose(s.cal); ok {
				if !sameFreq(s.calib.Freq, freq) {
					s.calib = Calibration{Freq: freq}
				}
				s.calib.Poses = append(s.calib.Poses, pose)
				c.saveLocked()
			}
			s.calStart, s.cal = time.Time{}, nil
		} else if into >= CalibSettle {
			s.cal = append(s.cal, clsSample{v: cur, cycle: cycle, class: cueClass(cue)})
		}
	}

	if len(s.calib.Poses) == 0 || !sameFreq(s.calib.Freq, freq) {
		s.trigger, s.unknown = [2]float64{}, false
		return
	}
	s.trigger, s.unknown = classify(s.calib.Poses, cur)
	s.pressWin = append(s.pressWin, s.trigger[Press])
	if len(s.pressWin) > clsPressHoldN {
		s.pressWin = s.pressWin[1:]
	}
	if len(s.pressWin) < clsPressHoldN {
		s.trigger[Press] = 0
	} else {
		s.trigger[Press] = slices.Min(s.pressWin)
	}
}

func (c *Classifier) View(id uint8, now time.Time) ClassifierView {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sensor(id)
	v := ClassifierView{
		Current: mean(s.recent),
		Trail:   append([]IQ(nil), s.trail...),
		Poses:   append([]Pose(nil), s.calib.Poses...),
		Trigger: s.trigger,
		Unknown: s.unknown,
	}
	if len(v.Poses) > 0 && s.freq != 0 && !sameFreq(s.calib.Freq, s.freq) {
		v.StaleFreq = s.calib.Freq
	}
	if now.Sub(s.last) > time.Second { // датчик замолчал
		v.Trigger = [2]float64{}
	}
	if !s.calStart.IsZero() {
		cue, cycle, into, done := cueAt(now.Sub(s.calStart))
		if !done {
			v.Calibrating, v.Cue, v.Cycle, v.CueLeft = true, cue, cycle, CalibPhase-into
		}
	}
	return v
}

// sameFreq: слайдер частоты выдаёт значения вида 500.00000000000006.
func sameFreq(a, b float64) bool { return math.Abs(a-b) < 0.5 }

// classify проецирует точку на ближайший отрезок REST→жест.
func classify(poses []Pose, p IQ) (trigger [2]float64, unknown bool) {
	best, bestT, bestRel, bestAct := math.Inf(1), 0.0, 0.0, 0
	for _, pose := range poses {
		for _, rest := range pose.Rests {
			for act, target := range pose.Acts {
				if target == (IQ{}) {
					continue // жест в этой позе не откалиброван
				}
				axis := sub(target, rest)
				l2 := dot(axis, axis)
				if l2 == 0 {
					continue
				}
				t := math.Max(0, math.Min(1, dot(sub(p, rest), axis)/l2))
				var near IQ
				for i := range near {
					near[i] = rest[i] + t*axis[i]
				}
				d := sub(p, near)
				if d2 := dot(d, d); d2 < best {
					best, bestT, bestAct, bestRel = d2, t, act, math.Sqrt(d2/l2)
				}
			}
		}
	}
	if math.IsInf(best, 1) {
		return trigger, false
	}
	if bestRel > clsUnknownAt {
		return trigger, true // совсем другая поза — курки отпущены
	}
	trigger[bestAct] = math.Max(0, (bestT-clsDeadZone)/(1-clsDeadZone))
	return trigger, false
}

func buildPose(samples []clsSample) (Pose, bool) {
	centers := func(skipCycle int) (c [3]IQ, ok bool) {
		var by [3][]IQ
		for _, s := range samples {
			if s.cycle != skipCycle {
				by[s.class+1] = append(by[s.class+1], s.v)
			}
		}
		for i := range by {
			if len(by[i]) == 0 {
				return c, false
			}
			c[i] = mean(by[i])
		}
		return c, true
	}
	all, ok := centers(-1)
	if !ok {
		return Pose{}, false
	}
	pose := Pose{Rests: []IQ{all[0]}, Acts: [2]IQ{all[1], all[2]}}
	hit, total := 0, 0
	for _, s := range samples {
		pose.Samples = append(pose.Samples, IslandPoint{V: s.v, Class: s.class})
		c, ok := centers(s.cycle)
		if !ok {
			continue
		}
		near, best := 0, math.Inf(1)
		for i := range c {
			d := sub(s.v, c[i])
			if d2 := dot(d, d); d2 < best {
				near, best = i, d2
			}
		}
		total++
		if near-1 == s.class {
			hit++
		}
	}
	if total > 0 {
		pose.Accuracy = float64(hit) / float64(total)
	}
	return pose, true
}

func mean(v []IQ) IQ {
	var m IQ
	if len(v) == 0 {
		return m
	}
	for _, x := range v {
		for i := range m {
			m[i] += x[i]
		}
	}
	for i := range m {
		m[i] /= float64(len(v))
	}
	return m
}

func sub(a, b IQ) IQ {
	for i := range a {
		a[i] -= b[i]
	}
	return a
}

func dot(a, b IQ) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

// Projection2D — две главные оси облака точек (для графика островков).
func Projection2D(points []IQ) (center, ax1, ax2 IQ) {
	center = mean(points)
	principal := func(ortho *IQ) IQ {
		v := IQ{1, 0.7, 0.5, 0.3, 0.2, 0.1}
		for it := 0; it < 40; it++ {
			var next IQ
			for _, p := range points {
				d := sub(p, center)
				k := dot(d, v)
				for i := range next {
					next[i] += k * d[i]
				}
			}
			if ortho != nil {
				k := dot(next, *ortho)
				for i := range next {
					next[i] -= k * ortho[i]
				}
			}
			n := math.Sqrt(dot(next, next))
			if n < 1e-18 {
				break
			}
			for i := range next {
				v[i] = next[i] / n
			}
		}
		return v
	}
	ax1 = principal(nil)
	ax2 = principal(&ax1)
	return center, ax1, ax2
}

// Project возвращает координаты точки в осях Projection2D.
func Project(p, center, ax1, ax2 IQ) (float64, float64) {
	d := sub(p, center)
	return dot(d, ax1), dot(d, ax2)
}
