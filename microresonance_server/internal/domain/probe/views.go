package probe

import "math"

// HistPoint — одно окно истории: опорный (первый) тон, движение и sEMG.
type HistPoint struct {
	Z      Vec
	Noise  Vec // то же на пустой частоте рядом
	Gyro   float64
	Moving bool    // гироскоп или акселерометр любого датчика видит движение
	EMG    float64 // СКО в отсчётах АЦП; 0 — датчика нет
}

// MarkMoving запоминает, движется ли датчик, для следующего окна истории.
func (a *Analyzer) MarkMoving(id uint8, moving bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sensors[id]; s != nil {
		s.moving = moving
	}
}

// PushEMG запоминает размах sEMG последнего пакета.
func (a *Analyzer) PushEMG(id uint8, emg []float64) {
	if len(emg) < 2 {
		return
	}
	mean, sq := 0.0, 0.0
	for _, v := range emg {
		mean += v / float64(len(emg))
	}
	for _, v := range emg {
		sq += (v - mean) * (v - mean) / float64(len(emg))
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sensors[id]; s != nil {
		s.emg = math.Sqrt(sq)
	}
}

// History возвращает копию истории опорного тона и его частоту.
func (a *Analyzer) History(id uint8) (freq float64, points []HistPoint) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.drive.Tones) > 0 {
		freq = a.drive.Tones[0]
	}
	if s := a.sensors[id]; s != nil {
		points = append(points, s.hist...)
	}
	return freq, points
}

// Raw — копия последних n отсчётов (g), частота опроса и TSF конца в секундах.
func (a *Analyzer) Raw(id uint8, n int) (raw [3][]float64, rate, end float64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sensors[id]
	if s == nil {
		return raw, 0, 0
	}
	for ax := range raw {
		from := max(0, len(s.raw[ax])-n)
		raw[ax] = append([]float64(nil), s.raw[ax][from:]...)
	}
	return raw, s.rate, s.rawEnd
}

// Correlation — нормированная корреляция сильнейших осей двух датчиков на общей
// сетке времени TSF. Положительный лаг: сигнал B отстаёт от A.
func (a *Analyzer) Correlation(idA, idB uint8, maxLagMs float64) (lagMs, corr []float64) {
	const fs, n = 4000.0, 2048
	ra, rateA, endA := a.Raw(idA, rawLen)
	rb, rateB, endB := a.Raw(idB, rawLen)
	maxLag := int(maxLagMs * fs / 1000)
	end := math.Min(endA, endB)
	start := end - float64(n)/fs
	grid := func(raw [3][]float64, rate, rawEnd float64, from float64, count int) []float64 {
		best, bestVar := 0, -1.0
		for ax := range raw {
			m, v := 0.0, 0.0
			for _, x := range raw[ax] {
				m += x / float64(len(raw[ax]))
			}
			for _, x := range raw[ax] {
				v += (x - m) * (x - m)
			}
			if v > bestVar {
				best, bestVar = ax, v
			}
		}
		src := raw[best]
		first := rawEnd - float64(len(src))/rate
		out := make([]float64, count)
		for i := range out {
			p := (from + float64(i)/fs - first) * rate
			k := int(math.Floor(p))
			if k < 0 || k+1 >= len(src) {
				return nil
			}
			out[i] = src[k] + (src[k+1]-src[k])*(p-float64(k))
		}
		return out
	}
	if rateA <= 0 || rateB <= 0 {
		return nil, nil
	}
	margin := float64(maxLag) / fs
	x := grid(ra, rateA, endA, start-margin, n)
	y := grid(rb, rateB, endB, start-2*margin, n+2*maxLag)
	if x == nil || y == nil {
		return nil, nil
	}
	norm := func(v []float64) ([]float64, float64) {
		m := 0.0
		for _, s := range v {
			m += s / float64(len(v))
		}
		out, e := make([]float64, len(v)), 0.0
		for i, s := range v {
			out[i] = s - m
			e += out[i] * out[i]
		}
		return out, math.Sqrt(e)
	}
	xn, ex := norm(x)
	for lag := -maxLag; lag <= maxLag; lag++ {
		yn, ey := norm(y[maxLag+lag : maxLag+lag+n])
		dot := 0.0
		for i := range xn {
			dot += xn[i] * yn[i]
		}
		lagMs = append(lagMs, float64(lag)/fs*1000)
		corr = append(corr, dot/(ex*ey+1e-12))
	}
	return lagMs, corr
}
