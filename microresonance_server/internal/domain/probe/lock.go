package probe

import (
	"math"
	"math/cmplx"
)

// Состояния захвата опорного тона.
const (
	LockOff   = -1 // оценивать нечего
	LockNone  = 0  // сигнала нет: в фазе случайные числа
	LockDrift = 1  // сигнал есть, но фаза меняется (движение или уход)
	LockOK    = 2
)

const (
	lockMinSNR  = 15.0 // дБ за один отрезок; у чистого шума около 0
	lockMaxStep = 5.0  // град между соседними отрезками по ~0.25 с
)

func blockMean(h []HistPoint, noise bool) Vec {
	var m Vec
	total := 0.0
	for i, p := range h {
		v := p.Z
		if noise {
			v = p.Noise
		}
		k := 0.5 - 0.5*math.Cos(2*math.Pi*(float64(i)+0.5)/float64(len(h)))
		for ax := range m {
			m[ax] += v[ax] * complex(k, 0)
		}
		total += k
	}
	for ax := range m {
		m[ax] /= complex(total, 0)
	}
	return m
}

// LockStates оценивает каждое окно истории по отрезку из blk окон, который им кончается.
func LockStates(h []HistPoint, blk int) []int {
	out := make([]int, len(h))
	for i := range h {
		if i+1 < blk {
			continue // LockNone, пока не накопился отрезок
		}
		cur := blockMean(h[i+1-blk:i+1], false)
		// шум одного отрезка сам случаен: усредняем мощность по нескольким
		power, n := 0.0, 0
		for end := i + 1; end >= blk && n < 4; end -= blk {
			v := blockMean(h[end-blk:end], true).Norm()
			power += v * v
			n++
		}
		if cur.Norm() <= math.Sqrt(power/float64(n))*math.Pow(10, lockMinSNR/20) {
			continue
		}
		out[i] = LockOK
		if i+1 >= 2*blk {
			ax := cur.Dominant()
			prev := blockMean(h[i+1-2*blk:i+1-blk], false)[ax]
			if math.Abs(cmplx.Phase(cur[ax]*cmplx.Conj(prev)))*180/math.Pi > lockMaxStep {
				out[i] = LockDrift
			}
		}
	}
	return out
}

// TrendBlock — длина отрезка для опорного тона при таком излучении.
func TrendBlock(d Drive) int { return trendBlock(0, d.Tones) }

// Drive — что анализатор сейчас считает излучаемым.
func (a *Analyzer) Drive() Drive {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.drive
}
