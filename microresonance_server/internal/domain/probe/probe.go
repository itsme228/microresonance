// Package probe — многотональный lock-in по TSF и метрики качества каждого датчика.
//
// Для сигнала A·sin(ωt+θ), где t — время TSF, комплексная амплитуда равна A·e^{jθ};
// поэтому фаза, добавленная на излучателе, прибавляется к измеренной один к одному.
package probe

import (
	"math"
	"math/cmplx"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ringLen     = 134        // ~4 с окон по 30 мс
	integrate   = 33         // ~1 с когерентного накопления
	noiseOffset = 23.0       // Гц: где оцениваем шум рядом с тоном
	rawLen      = 4096       // отсчётов для спектра
	rawKeep     = 4 * rawLen // ~4 с сырого сигнала для полос
	histLen     = 1000       // ~30 с истории опорного тона
	ClipLevel   = 1.95       // g, диапазон датчика ±2 g
	SweepStep   = 10.0       // Гц
)

// Drive — что сейчас излучается.
type Drive struct {
	Tones   []float64
	AMHz    float64 // >0: Tones = несущая, нижняя и верхняя боковые АМ-синуса
	Chirp   bool
	F0, F1  float64
	ChirpMs int
}

// Vec — комплексная амплитуда по трём осям, g.
type Vec [3]complex128

func (v Vec) Norm() float64 {
	s := 0.0
	for _, c := range v {
		s += real(c)*real(c) + imag(c)*imag(c)
	}
	return math.Sqrt(s)
}

func (v Vec) Dominant() int {
	best := 0
	for i := 1; i < 3; i++ {
		if cmplx.Abs(v[i]) > cmplx.Abs(v[best]) {
			best = i
		}
	}
	return best
}

type window struct {
	z, noise []Vec
	peak     float64
	gyro     float64
}

type sensorState struct {
	last    time.Time
	lastTsf uint64
	rate    float64
	ring    []window
	raw     [3][]float64
	rawEnd  float64 // TSF (с) сразу после последнего отсчёта raw
	lost    []time.Time
	hist    []HistPoint
	emg     float64
	moving  bool   // по гироскопу
	dc      []Vec3 // постоянная составляющая последних окон: наклон и ускорения
	dcLSM   []Vec3 // то же от акселерометра LSM6DSOX

	sweepAcc []Vec
	sweepN   []int
}

// Analyzer накапливает окна всех датчиков.
type Analyzer struct {
	mu      sync.Mutex
	driveFn func() Drive
	drive   Drive
	key     string
	sensors map[uint8]*sensorState
	tx      TxStatus
	moved   time.Time // когда любой из датчиков последний раз двигался
}

// Default — анализатор, который наполняет приёмник UDP.
var Default = New()

func New() *Analyzer { return &Analyzer{sensors: map[uint8]*sensorState{}} }

func (a *Analyzer) SetDriveFunc(f func() Drive) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.driveFn = f
}

func driveKey(d Drive) string {
	var b strings.Builder
	for _, f := range d.Tones {
		b.WriteString(strconv.FormatFloat(f, 'f', 3, 64) + ",")
	}
	if d.AMHz > 0 {
		b.WriteString("am")
	}
	if d.Chirp {
		b.WriteString("chirp" + strconv.FormatFloat(d.F0, 'f', 1, 64) + "-" + strconv.FormatFloat(d.F1, 'f', 1, 64) + "/" + strconv.Itoa(d.ChirpMs))
	}
	return b.String()
}

// lockin возвращает комплексную амплитуду на частоте f; v уже без постоянной составляющей.
func lockin(v *[3][]float64, t0, dt, f float64) Vec {
	var out Vec
	n := len(v[0])
	step := cmplx.Exp(complex(0, 2*math.Pi*f*dt))
	ph := cmplx.Exp(complex(0, 2*math.Pi*math.Mod(f*t0, 1)))
	var i, q [3]float64
	for k := 0; k < n; k++ {
		s, c := imag(ph), real(ph)
		for ax := 0; ax < 3; ax++ {
			i[ax] += v[ax][k] * s
			q[ax] += v[ax][k] * c
		}
		ph *= step
	}
	for ax := 0; ax < 3; ax++ {
		out[ax] = complex(2*i[ax]/float64(n), 2*q[ax]/float64(n))
	}
	return out
}

// noiseFreq — ближайшая к тону частота, на которой не излучается ничего.
func noiseFreq(f float64, tones []float64) float64 {
	for k := 0.0; k < 8; k++ {
		for _, n := range []float64{f + noiseOffset + 14*k, f - noiseOffset - 14*k} {
			free := true
			for _, t := range tones {
				free = free && math.Abs(t-n) >= 12
			}
			if free {
				return n
			}
		}
	}
	return f + noiseOffset
}

// Push принимает одно сырое окно (g). gyro — СКО угловой скорости в окне.
func (a *Analyzer) Push(id uint8, x, y, z []float64, tsfUs uint64, gyro float64, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.driveFn != nil {
		d := a.driveFn()
		if k := driveKey(d); k != a.key {
			a.key, a.drive = k, d
			for _, s := range a.sensors {
				s.ring, s.hist, s.sweepAcc, s.sweepN = nil, nil, nil, nil
			}
		}
	}
	n := len(x)
	if n < 32 || len(y) != n || len(z) != n {
		return
	}
	s := a.sensors[id]
	if s == nil {
		s = &sensorState{rate: 4000}
		a.sensors[id] = s
	}
	// фактическая частота опроса: по расстоянию между метками соседних окон
	if d := float64(tsfUs) - float64(s.lastTsf); s.lastTsf != 0 && d > 0 {
		nominal := float64(n) / s.rate * 1e6
		switch {
		case d > 0.9*nominal && d < 1.1*nominal:
			s.rate += 0.02 * (float64(n)*1e6/d - s.rate)
		case d > 1.5*nominal && d < 100*nominal:
			for i := 0; i < int(d/nominal+0.5)-1; i++ {
				s.lost = append(s.lost, now)
			}
		}
	}
	s.lastTsf, s.last = tsfUs, now
	for len(s.lost) > 0 && now.Sub(s.lost[0]) > 10*time.Second {
		s.lost = s.lost[1:]
	}

	w := window{gyro: gyro}
	var v [3][]float64
	var dc Vec3
	for ax, src := range [][]float64{x, y, z} {
		m := 0.0
		for _, val := range src {
			m += val
			w.peak = math.Max(w.peak, math.Abs(val))
		}
		m /= float64(n)
		dc[ax] = m
		v[ax] = make([]float64, n)
		for k, val := range src {
			v[ax][k] = val - m
		}
		s.raw[ax] = append(s.raw[ax], src...)
		if over := len(s.raw[ax]) - rawKeep; over > 0 {
			s.raw[ax] = s.raw[ax][over:]
		}
	}

	t0, dt := float64(tsfUs)*1e-6, 1/s.rate
	s.rawEnd = t0 + float64(n)*dt
	if a.drive.Chirp {
		a.sweep(s, &v, t0, dt)
	} else {
		for _, f := range a.drive.Tones {
			w.z = append(w.z, lockin(&v, t0, dt, f))
			w.noise = append(w.noise, lockin(&v, t0, dt, noiseFreq(f, a.drive.Tones)))
		}
	}
	// тело общее: движение любого датчика объясняет изменения фазы и на остальных
	if s.dc = append(s.dc, dc); len(s.dc) > dcSpan {
		s.dc = s.dc[1:]
	}
	if s.moving || accelMoved(s.dc, accelStep) || accelMoved(s.dcLSM, lsmStep) {
		a.moved = now
	}
	h := HistPoint{Gyro: gyro, EMG: s.emg, Moving: !a.moved.IsZero() && now.Sub(a.moved) < 150*time.Millisecond}
	if len(w.z) > 0 {
		h.Z, h.Noise = w.z[0], w.noise[0]
	}
	s.hist = append(s.hist, h)
	if len(s.hist) > histLen {
		s.hist = s.hist[len(s.hist)-histLen:]
	}
	s.ring = append(s.ring, w)
	if len(s.ring) > ringLen {
		s.ring = s.ring[len(s.ring)-ringLen:]
	}
}

func (a *Analyzer) sweep(s *sensorState, v *[3][]float64, t0, dt float64) {
	d := a.drive
	period := float64(d.ChirpMs) / 1000
	bins := int((d.F1-d.F0)/SweepStep) + 1
	if period <= 0 || bins <= 1 || bins > 2000 {
		return
	}
	if len(s.sweepAcc) != bins {
		s.sweepAcc, s.sweepN = make([]Vec, bins), make([]int, bins)
	}
	for k := range v[0] {
		tau := math.Mod(t0+float64(k)*dt, period)
		f := d.F0 + (d.F1-d.F0)*tau/period
		b := int((f-d.F0)/SweepStep + 0.5)
		if b < 0 || b >= bins {
			continue
		}
		ph := 2 * math.Pi * math.Mod(d.F0*tau+0.5*(d.F1-d.F0)/period*tau*tau, 1)
		sn, cs := math.Sincos(ph)
		for ax := 0; ax < 3; ax++ {
			s.sweepAcc[b][ax] += complex(v[ax][k]*sn, v[ax][k]*cs)
		}
		s.sweepN[b]++
	}
}

// meanVec — когерентное среднее с окном Ханна: без него несущая «протекает» на
// соседние частоты (около −30 дБ) и завышает оценку шума.
func meanVec(ws []window, tone int, noise bool) Vec {
	var m Vec
	total := 0.0
	for i, w := range ws {
		src := w.z
		if noise {
			src = w.noise
		}
		if tone >= len(src) {
			continue
		}
		k := 0.5 - 0.5*math.Cos(2*math.Pi*(float64(i)+0.5)/float64(len(ws)))
		for ax := range m {
			m[ax] += src[tone][ax] * complex(k, 0)
		}
		total += k
	}
	if total > 0 {
		for ax := range m {
			m[ax] /= complex(total, 0)
		}
	}
	return m
}

func tail(ws []window, n int) []window {
	if len(ws) > n {
		return ws[len(ws)-n:]
	}
	return ws
}

// ToneStat — всё, что известно о тоне на датчике.
type ToneStat struct {
	Freq   float64    `json:"freq"`
	Amp    float64    `json:"amp"`    // g, по трём осям
	Axis   [3]float64 `json:"axis"`   // g
	Phase  float64    `json:"phase"`  // град, на самой сильной оси
	Main   int        `json:"main"`   // самая сильная ось
	SNR    float64    `json:"snr"`    // дБ
	Drift  float64    `json:"drift"`  // град/с
	Jitter float64    `json:"jitter"` // СКО фазы вокруг тренда, град
	Vector Vec        `json:"-"`      // комплексные амплитуды
}

// AMStat — огибающая АМ-синуса, какой она дошла до датчика (ось сильнейшей несущей).
type AMStat struct {
	Mod   float64 `json:"mod"`   // Гц
	Depth float64 `json:"depth"` // глубина модуляции на приёме, 1 = 100 %
	Delay float64 `json:"delay"` // задержка огибающей, мс; однозначна в пределах ±период/2
	Asym  float64 `json:"asym"`  // верхняя боковая к нижней, дБ: наклон отклика
	SNR   float64 `json:"snr"`   // дБ, слабейшей боковой
}

// envelope: для боковых l, u и несущей c комплексная огибающая равна u/c + conj(l/c);
// у неискажённого m·sin(ωm·t) это −j·m.
func envelope(mod float64, tones []ToneStat) *AMStat {
	c, l, u := tones[0], tones[1], tones[2]
	ax := c.Main
	if cmplx.Abs(c.Vector[ax]) == 0 {
		return nil
	}
	lo, up := l.Vector[ax]/c.Vector[ax], u.Vector[ax]/c.Vector[ax]
	e := (up + cmplx.Conj(lo)) * 1i
	return &AMStat{Mod: mod, Depth: cmplx.Abs(e), Delay: -cmplx.Phase(e) / (2 * math.Pi * mod) * 1000,
		Asym: 20 * math.Log10((cmplx.Abs(up)+1e-12)/(cmplx.Abs(lo)+1e-12)), SNR: math.Min(l.SNR, u.SNR)}
}

// SensorStat — снимок датчика.
type SensorStat struct {
	ID     uint8      `json:"id"`
	AgeMs  int64      `json:"ageMs"`
	Rate   float64    `json:"rate"`
	Lost   int        `json:"lost"` // пакетов за 10 с
	Peak   float64    `json:"peak"` // g за 1 с, включая гравитацию
	Clip   bool       `json:"clip"`
	Motion float64    `json:"motion"` // СКО гироскопа за 1 с
	Tones  []ToneStat `json:"tones"`
	AM     *AMStat    `json:"am,omitempty"`
	Trace  []float64  `json:"trace"` // амплитуда первого тона по окнам: видны биения

	// захват опорного тона прямо сейчас (последние ~0.25 с)
	Lock    int     `json:"lock"`    // одно из Lock…; LockOff — нет тона (свип)
	LockSec float64 `json:"lockSec"` // сколько секунд в этом состоянии
	Losses  int     `json:"losses"`  // сколько раз сигнал пропадал за историю (~30 с)
}

func (a *Analyzer) stat(id uint8, s *sensorState, now time.Time) SensorStat {
	st := SensorStat{ID: id, AgeMs: now.Sub(s.last).Milliseconds(), Rate: s.rate, Lost: len(s.lost), Tones: []ToneStat{}, Trace: []float64{}}
	recent := tail(s.ring, integrate)
	for _, w := range recent {
		st.Peak = math.Max(st.Peak, w.peak)
		st.Motion += w.gyro / float64(len(recent))
	}
	st.Clip = st.Peak >= ClipLevel
	st.Lock = LockOff
	if a.drive.Chirp {
		return st
	}
	if states := LockStates(s.hist, trendBlock(0, a.drive.Tones)); len(states) > 0 {
		last := len(states) - 1
		st.Lock = states[last]
		for i := last; i >= 0 && states[i] == st.Lock; i-- {
			st.LockSec += 120 / s.rate
		}
		for i := 1; i < len(states); i++ {
			if states[i] == LockNone && states[i-1] != LockNone {
				st.Losses++
			}
		}
	}
	for t, f := range a.drive.Tones {
		m := meanVec(recent, t, false)
		ts := ToneStat{Freq: f, Amp: m.Norm(), Vector: m, Main: m.Dominant()}
		for ax := range ts.Axis {
			ts.Axis[ax] = cmplx.Abs(m[ax])
		}
		ts.Phase = cmplx.Phase(m[ts.Main]) * 180 / math.Pi
		// шум: средний квадрат по независимым секундным отрезкам
		sum, blocks := 0.0, 0
		for end := len(s.ring); end >= integrate; end -= integrate {
			n := meanVec(s.ring[end-integrate:end], t, true).Norm()
			sum += n * n
			blocks++
		}
		if blocks > 0 && sum > 0 {
			ts.SNR = 20 * math.Log10(ts.Amp/math.Sqrt(sum/float64(blocks))+1e-12)
		}
		ts.Drift, ts.Jitter = phaseTrend(s.ring, t, ts.Main, s.rate, trendBlock(t, a.drive.Tones))
		st.Tones = append(st.Tones, ts)
	}
	if a.drive.AMHz > 0 && len(st.Tones) == 3 {
		st.AM = envelope(a.drive.AMHz, st.Tones)
	}
	for _, w := range s.ring {
		if len(w.z) > 0 {
			st.Trace = append(st.Trace, w.z[0].Norm())
		}
	}
	return st
}

// trendBlock — длина отрезка (в окнах), достаточная, чтобы отделить соседний тон.
func trendBlock(tone int, tones []float64) int {
	blk := 8
	for i, f := range tones {
		if d := math.Abs(f - tones[tone]); i != tone && d > 0 {
			blk = max(blk, int(math.Ceil(2.5/(d*0.03))))
		}
	}
	return min(blk, ringLen/3)
}

func phaseTrend(ring []window, tone, axis int, rate float64, blk int) (drift, jitter float64) {
	var xs, ys []float64
	prev, shift := 0.0, 0.0
	for i := 0; i+blk <= len(ring); i += blk / 2 {
		m := meanVec(ring[i:i+blk], tone, false)
		p := cmplx.Phase(m[axis]) * 180 / math.Pi
		if len(ys) > 0 {
			if p-prev > 180 {
				shift -= 360
			} else if p-prev < -180 {
				shift += 360
			}
		}
		prev = p
		xs = append(xs, float64(i)*120/rate)
		ys = append(ys, p+shift)
	}
	n := float64(len(xs))
	if n < 3 {
		return 0, 0
	}
	var sx, sy, sxx, sxy float64
	for i := range xs {
		sx += xs[i]
		sy += ys[i]
		sxx += xs[i] * xs[i]
		sxy += xs[i] * ys[i]
	}
	drift = (n*sxy - sx*sy) / (n*sxx - sx*sx)
	off := (sy - drift*sx) / n
	for i := range xs {
		d := ys[i] - off - drift*xs[i]
		jitter += d * d / n
	}
	return drift, math.Sqrt(jitter)
}

// Snapshot возвращает все датчики по возрастанию номера.
func (a *Analyzer) Snapshot(now time.Time) []SensorStat {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []SensorStat{}
	for id, s := range a.sensors {
		if now.Sub(s.last) < 30*time.Second {
			out = append(out, a.stat(id, s, now))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// SweepCurve — отклик датчика по частоте, накопленный по чирпу.
type SweepCurve struct {
	ID   uint8     `json:"id"`
	Freq []float64 `json:"freq"`
	Amp  []float64 `json:"amp"` // g по трём осям
}

func (a *Analyzer) Sweep() []SweepCurve {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []SweepCurve{}
	for id, s := range a.sensors {
		if len(s.sweepAcc) == 0 {
			continue
		}
		c := SweepCurve{ID: id}
		for b, v := range s.sweepAcc {
			if s.sweepN[b] == 0 {
				continue
			}
			c.Freq = append(c.Freq, a.drive.F0+float64(b)*SweepStep)
			c.Amp = append(c.Amp, 2*v.Norm()/float64(s.sweepN[b]))
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
