package probe

import (
	"math"
	"math/cmplx"
	"sort"
)

// Свип задан во времени TSF, поэтому каждый проход даёт комплексный отклик по всем
// частотам сразу, и соседние проходы можно сравнивать так же, как фазу тона.

const (
	passSec      = 0.01 // минимум на одну частотную точку, с
	passKeep     = 160  // проходов в истории
	curveSec     = 2.0  // столько секунд проходов усредняет кривая отклика
	sweepSame    = 0.8  // ниже — соседние проходы не похожи: сигнала нет
	sweepSteady  = 0.98 // ниже — отклик изменился
	sweepRefSec  = 0.3  // с чем сравниваем проход
	sweepMoveSec = 1.5
	sweepDrift   = 3.0
)

// Pass — отклик за один проход: комплексная амплитуда по частотам и осям, g.
type Pass struct {
	H      []Vec
	Moving bool
}

type sweepState struct {
	idx    int64 // номер прохода по TSF
	acc    []Vec
	n      []int
	count  int
	moving bool
	passes []Pass
}

// sweepGrid — частоты точек отклика: чем короче проход, тем их меньше.
func sweepGrid(d Drive) (bins int, step float64) {
	period := float64(d.ChirpMs) / 1000
	span := d.F1 - d.F0
	if period <= 0 || span <= 0 {
		return 0, 0
	}
	bins = max(8, min(int(period/passSec), int(span/SweepStep)+1, 400))
	return bins, span / float64(bins-1)
}

func (a *Analyzer) sweep(s *sensorState, v *[3][]float64, t0, dt float64, moving bool) {
	d := a.drive
	bins, step := sweepGrid(d)
	if bins == 0 {
		return
	}
	period := float64(d.ChirpMs) / 1000
	w := &s.swp
	for k := range v[0] {
		t := t0 + float64(k)*dt
		idx := int64(math.Floor(t / period))
		if idx != w.idx || len(w.acc) != bins {
			w.finish(period / dt)
			w.idx, w.acc, w.n, w.count, w.moving = idx, make([]Vec, bins), make([]int, bins), 0, false
		}
		tau := t - float64(idx)*period
		b := int((d.F1-d.F0)*tau/period/step + 0.5)
		if b < 0 || b >= bins {
			continue
		}
		ph := 2 * math.Pi * math.Mod(d.F0*tau+0.5*(d.F1-d.F0)/period*tau*tau, 1)
		sn, cs := math.Sincos(ph)
		for ax := 0; ax < 3; ax++ {
			w.acc[b][ax] += complex(v[ax][k]*sn, v[ax][k]*cs)
		}
		w.n[b]++
		w.count++
	}
	w.moving = w.moving || moving
}

// finish закрывает проход; неполный (начало приёма, потери) отбрасывается.
func (w *sweepState) finish(expect float64) {
	if len(w.acc) == 0 || float64(w.count) < 0.9*expect {
		return
	}
	h := make([]Vec, len(w.acc))
	for b := range h {
		for ax := 0; ax < 3 && w.n[b] > 0; ax++ {
			h[b][ax] = w.acc[b][ax] * complex(2/float64(w.n[b]), 0)
		}
	}
	w.passes = append(w.passes, Pass{H: h, Moving: w.moving})
	if len(w.passes) > passKeep {
		w.passes = w.passes[len(w.passes)-passKeep:]
	}
}

// similarity — комплексный коэффициент корреляции двух откликов.
func similarity(a, b []Vec) complex128 {
	var dot complex128
	var ea, eb float64
	for i := range a {
		for ax := 0; ax < 3; ax++ {
			dot += a[i][ax] * cmplx.Conj(b[i][ax])
			ea += real(a[i][ax] * cmplx.Conj(a[i][ax]))
			eb += real(b[i][ax] * cmplx.Conj(b[i][ax]))
		}
	}
	if ea == 0 || eb == 0 {
		return 0
	}
	return dot / complex(math.Sqrt(ea*eb), 0)
}

func meanPass(p []Pass) []Vec {
	out := make([]Vec, len(p[0].H))
	for _, x := range p {
		for b := range out {
			for ax := 0; ax < 3; ax++ {
				out[b][ax] += x.H[b][ax] / complex(float64(len(p)), 0)
			}
		}
	}
	return out
}

// SweepStates оценивает каждый проход теми же состояниями, что и тон.
func SweepStates(p []Pass, periodSec float64) (states []int, coherence []float64) {
	states, coherence = make([]int, len(p)), make([]float64, len(p))
	if periodSec <= 0 {
		return states, coherence
	}
	span := func(sec float64) int { return max(1, int(math.Round(sec/periodSec))) }
	ref, tail, need := span(sweepRefSec), span(sweepMoveSec), max(3, span(sweepDrift))
	turn := make([]int, len(p))
	lastMove := -tail - 1
	for i := range p {
		if p[i].Moving {
			lastMove = i
		}
		if i == 0 {
			continue
		}
		coherence[i] = cmplx.Abs(similarity(p[i].H, p[i-1].H))
		if coherence[i] < sweepSame {
			continue
		}
		states[i] = LockOK
		r := similarity(p[i].H, meanPass(p[max(0, i-ref):i]))
		phase := cmplx.Phase(r) * 180 / math.Pi
		if cmplx.Abs(r) >= sweepSteady && math.Abs(phase) <= lockMaxStep {
			continue
		}
		if math.Abs(phase) > lockMaxStep {
			turn[i] = int(math.Copysign(1, phase))
		}
		same := 0
		for _, t := range turn[max(0, i+1-need) : i+1] {
			if t != 0 && t == turn[i] {
				same++
			}
		}
		switch {
		case i-lastMove <= tail:
			states[i] = LockMove
		case same*10 >= need*8:
			states[i] = LockDrift
		default:
			states[i] = LockReact
		}
	}
	if len(states) > 1 {
		states[0] = states[1] // первый проход не с чем сравнить
	}
	return states, coherence
}

// Passes возвращает копию истории проходов и сетку частот.
func (a *Analyzer) Passes(id uint8) (passes []Pass, f0, step, periodSec float64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, step = sweepGrid(a.drive)
	if s := a.sensors[id]; s != nil && a.drive.Chirp {
		passes = append(passes, s.swp.passes...)
	}
	return passes, a.drive.F0, step, float64(a.drive.ChirpMs) / 1000
}

// SweepCurve — отклик датчика по частоте.
type SweepCurve struct {
	ID   uint8     `json:"id"`
	Freq []float64 `json:"freq"`
	Amp  []float64 `json:"amp"` // g по трём осям
}

// Sweep усредняет отклик по проходам последних секунд.
func (a *Analyzer) Sweep() []SweepCurve {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []SweepCurve{}
	_, step := sweepGrid(a.drive)
	for id, s := range a.sensors {
		p := s.swp.passes
		if len(p) == 0 || !a.drive.Chirp {
			continue
		}
		last := p[max(0, len(p)-max(1, int(curveSec*1000/float64(a.drive.ChirpMs)))):]
		c := SweepCurve{ID: id}
		for b, v := range meanPass(last) {
			c.Freq = append(c.Freq, a.drive.F0+float64(b)*step)
			c.Amp = append(c.Amp, v.Norm())
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
