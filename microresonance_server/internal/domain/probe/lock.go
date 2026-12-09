package probe

import (
	"math"
	"math/cmplx"
)

// Состояния захвата опорного тона.
const (
	LockOff   = -1 // оценивать нечего
	LockNone  = 0  // сигнала нет: в фазе случайные числа
	LockDrift = 1  // фаза долго ползёт в одну сторону, а датчик неподвижен: уход
	LockOK    = 2
	LockMove  = 3 // фаза меняется вместе с движением по гироскопу
	LockReact = 4 // фаза коротко изменилась без движения: например, напряглась мышца
)

const (
	lockMinSNR  = 15.0 // дБ за один отрезок, чтобы захватить; у чистого шума около 0
	lockKeepSNR = 10.0 // дБ, чтобы удержать: слабый сигнал у порога не должен мигать
	lockMaxStep = 5.0  // град между соседними отрезками по ~0.25 с
	moveTail    = 50   // окон (~1.5 с) после движения тело ещё «успокаивается»
	moveHold    = 66   // окон (~2 с): дольше без чистого сигнала не верим, что он есть
	driftSpan   = 100  // окон (~3 с) непрерывного изменения, чтобы назвать это уходом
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
	turn := make([]int, len(h)) // куда ушла фаза: +1, −1 или 0, если стоит
	lastMove := -moveTail - 1
	quiet := 0.0 // мощность шума в покое
	unseen := 0  // окон подряд захват держится только на слове
	over := func(level, power, db float64) bool { return level > math.Sqrt(power)*math.Pow(10, db/20) }
	for i := range h {
		if h[i].Moving {
			lastMove = i
		}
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
		power /= float64(n)
		moved := i-lastMove <= moveTail
		switch {
		case quiet == 0:
			quiet = power
		case !moved:
			quiet += 0.02 * (power - quiet)
		}
		need := lockMinSNR
		held := i > 0 && out[i-1] != LockNone
		if held {
			need = lockKeepSNR
		}
		if !over(cur.Norm(), power, need) {
			// тряска при движении поднимает шум на контрольной частоте: пока сигнал
			// заметно выше шума покоя, захваченную волну не считаем пропавшей
			if moved && held && unseen < moveHold && over(cur.Norm(), quiet, lockKeepSNR) {
				out[i] = LockMove
				unseen++
			}
			continue
		}
		unseen = 0
		out[i] = LockOK
		if i+1 < 2*blk {
			continue
		}
		ax := cur.Dominant()
		prev := blockMean(h[i+1-2*blk:i+1-blk], false)[ax]
		step := cmplx.Phase(cur[ax]*cmplx.Conj(prev)) * 180 / math.Pi
		if math.Abs(step) <= lockMaxStep {
			continue
		}
		turn[i] = 1
		if step < 0 {
			turn[i] = -1
		}
		switch {
		case moved:
			out[i] = LockMove
		case steady(turn[max(0, i+1-driftSpan):i+1], turn[i]):
			out[i] = LockDrift
		default:
			out[i] = LockReact
		}
	}
	return out
}

// steady — почти весь отрезок фаза шла в одну и ту же сторону.
func steady(turn []int, dir int) bool {
	same := 0
	for _, t := range turn {
		if t == dir {
			same++
		}
	}
	return len(turn) == driftSpan && same*10 >= driftSpan*8
}

// TrendBlock — длина отрезка для опорного тона при таком излучении.
func TrendBlock(d Drive) int { return trendBlock(0, d.Tones) }

// Drive — что анализатор сейчас считает излучаемым.
func (a *Analyzer) Drive() Drive {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.drive
}

// Vec3 — вещественный вектор по трём осям, g.
type Vec3 [3]float64

const (
	dcSpan    = 12 // окон (~0.36 с)
	dcAverage = 4  // окон в каждом из сравниваемых краёв: гасит вибрацию излучателя
	// g: изменение наклона или ускорение, считающееся движением. У LSM6DSOX порог выше:
	// он опрашивается реже, и вибрация просачивается ложными низкими частотами (в покое
	// измерено до 46 mg против 8 mg у ADXL355).
	accelStep = 0.03
	lsmStep   = 0.08
)

// accelMoved сравнивает среднее ускорение в начале и в конце отрезка.
func accelMoved(dc []Vec3, threshold float64) bool {
	if len(dc) < dcSpan {
		return false
	}
	sum := 0.0
	for ax := 0; ax < 3; ax++ {
		d := 0.0
		for i := 0; i < dcAverage; i++ {
			d += (dc[len(dc)-1-i][ax] - dc[i][ax]) / dcAverage
		}
		sum += d * d
	}
	return sum > threshold*threshold
}

// PushLSMAccel добавляет ускорение второго акселерометра платы (отсчёты одного пакета, g).
func (a *Analyzer) PushLSMAccel(id uint8, x, y, z []float64) {
	if len(x) == 0 || len(y) != len(x) || len(z) != len(x) {
		return
	}
	var m Vec3
	for ax, src := range [][]float64{x, y, z} {
		for _, v := range src {
			m[ax] += v / float64(len(src))
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sensors[id]; s != nil {
		if s.dcLSM = append(s.dcLSM, m); len(s.dcLSM) > dcSpan {
			s.dcLSM = s.dcLSM[1:]
		}
	}
}
