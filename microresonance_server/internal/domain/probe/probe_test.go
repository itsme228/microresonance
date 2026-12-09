package probe

import (
	"math"
	"math/cmplx"
	"math/rand"
	"testing"
	"time"
)

// feed шлёт n окон сигнала с заданными тонами на ось Z.
func feed(a *Analyzer, rate float64, n int, tones map[float64][2]float64) {
	noise := rand.New(rand.NewSource(1)) // повторяемый шум
	tsf := 1234567.0e3
	now := time.Now()
	for w := 0; w < n; w++ {
		var x, y, z [120]float64
		for k := range z {
			t := tsf*1e-6 + float64(k)/rate
			for f, p := range tones {
				z[k] += p[0] * math.Sin(2*math.Pi*math.Mod(f*t, 1)+p[1])
			}
			z[k] += 1 + 0.0005*noise.NormFloat64() // гравитация и шум
		}
		a.Push(3, x[:], y[:], z[:], uint64(math.Round(tsf)), 0, now)
		tsf += 120 / rate * 1e6
	}
}

func TestSeparatesTonesWithRealSampleRate(t *testing.T) {
	a := New()
	a.SetDriveFunc(func() Drive { return Drive{Tones: []float64{300, 304}} })
	feed(a, 4036, 134, map[float64][2]float64{300: {0.010, 0.5}, 304: {0.004, -1}})
	s := a.Snapshot(time.Now())[0]
	if math.Abs(s.Rate-4036) > 3 {
		t.Fatalf("rate %v", s.Rate)
	}
	for i, want := range [][2]float64{{0.010, 0.5}, {0.004, -1}} {
		got := s.Tones[i]
		if math.Abs(got.Amp-want[0]) > 0.0007 {
			t.Errorf("tone %d amp %v want %v", i, got.Amp, want[0])
		}
		if math.Abs(got.Phase-want[1]*180/math.Pi) > 8 {
			t.Errorf("tone %d phase %v want %v", i, got.Phase, want[1]*180/math.Pi)
		}
	}
	if s.Tones[0].SNR < 25 || math.Abs(s.Tones[0].Drift) > 6 {
		t.Errorf("snr %v drift %v", s.Tones[0].SNR, s.Tones[0].Drift)
	}
	bin, amp := a.Spectrum(3, 600)
	if p := amp[int(300/bin+0.5)]; p < 0.004 {
		t.Errorf("spectrum peak %v", p)
	}
}

func TestSolveFocusNullContrast(t *testing.T) {
	e := func(m, deg float64) complex128 { return cmplx.Rect(m, deg*math.Pi/180) }
	paths := map[uint8]Path{
		3: {Left: Vec{0, 0, e(0.010, 0)}, Right: Vec{0, 0, e(0.010, 90)}},
		4: {Left: Vec{e(0.008, 0), 0, 0}, Right: Vec{e(0.008, -90), 0, 0}},
	}
	f, ok := Solve(paths, 3, ModeFocus, 20, 1e-4)
	if !ok || math.Abs(f.Phase-270) > 2 || f.Left != 20 || f.Right != 20 {
		t.Fatalf("focus %+v", f)
	}
	// в этой геометрии фаза 270° усиливает 3-й и гасит... проверяем обе цели
	n, ok := Solve(paths, 4, ModeNull, 20, 1e-4)
	if !ok || Predict(paths[4], n) > 0.1*Predict(paths[3], n) {
		t.Fatalf("null %+v: %v vs %v", n, Predict(paths[4], n), Predict(paths[3], n))
	}
	c, ok := Solve(paths, 3, ModeContrast, 20, 1e-4)
	if !ok || Predict(paths[3], c) < 10*Predict(paths[4], c) {
		t.Fatalf("contrast %+v", c)
	}
}

// Шум не должен зависеть от силы несущей: иначе С/Ш упирается в потолок.
func TestSNRFollowsCarrierStrength(t *testing.T) {
	snr := func(amp float64) float64 {
		a := New()
		a.SetDriveFunc(func() Drive { return Drive{Tones: []float64{266.7}} })
		feed(a, 4009, 134, map[float64][2]float64{266.7: {amp, 0.3}})
		return a.Snapshot(time.Now())[0].Tones[0].SNR
	}
	weak, strong := snr(0.005), snr(0.200)
	if strong-weak < 18 {
		t.Fatalf("32 dB stronger carrier gave snr %.1f -> %.1f", weak, strong)
	}
}

// Слабый тон рядом с сильным не должен «вращаться» из-за протечки соседа.
func TestNoFalseDriftNextToStrongTone(t *testing.T) {
	a := New()
	a.SetDriveFunc(func() Drive { return Drive{Tones: []float64{266.7, 270.7}} })
	feed(a, 4009, 134, map[float64][2]float64{266.7: {0.240, 0.3}, 270.7: {0.027, 1.2}})
	weak := a.Snapshot(time.Now())[0].Tones[1]
	if math.Abs(weak.Drift) > 3 || math.Abs(weak.Amp-0.027) > 0.002 {
		t.Fatalf("drift %v amp %v", weak.Drift, weak.Amp)
	}
}

// Глубина и задержка огибающей восстанавливаются из несущей и двух боковых.
func TestEnvelopeDepthAndDelay(t *testing.T) {
	const fc, fm, depth, delay = 266.7, 20.0, 0.6, 0.004
	a := New()
	a.SetDriveFunc(func() Drive { return Drive{Tones: []float64{fc, fc - fm, fc + fm}, AMHz: fm} })
	lag := 2 * math.Pi * fm * delay
	feed(a, 4009, 134, map[float64][2]float64{
		fc:      {0.2, 0.7},
		fc - fm: {0.1 * depth, 0.7 + math.Pi/2 + lag},
		fc + fm: {0.1 * depth, 0.7 - math.Pi/2 - lag},
	})
	am := a.Snapshot(time.Now())[0].AM
	if am == nil || math.Abs(am.Depth-depth) > 0.02 || math.Abs(am.Delay-delay*1000) > 0.2 || math.Abs(am.Asym) > 0.3 {
		t.Fatalf("am = %+v", am)
	}
}

// Один и тот же тон с задержкой 1 мс на втором датчике даёт пик на лаге +1 мс.
func TestCorrelationFindsLag(t *testing.T) {
	a := New()
	const f, delay = 100.0, 0.001
	for w := 0; w < 60; w++ {
		for id, d := range map[uint8]float64{3: 0, 4: delay} {
			x := make([]float64, 120)
			zero := make([]float64, 120)
			t0 := 10 + float64(w)*0.03
			for i := range x {
				x[i] = 0.1 * math.Sin(2*math.Pi*f*(t0+float64(i)/4000-d))
			}
			a.Push(id, x, zero, zero, uint64(t0*1e6+0.5), 0, time.Now())
		}
	}
	lag, c := a.Correlation(3, 4, 3)
	best := 0
	for i := range c {
		if c[i] > c[best] {
			best = i
		}
	}
	if len(c) == 0 || math.Abs(lag[best]-1) > 0.3 || c[best] < 0.95 {
		t.Fatalf("lag %v corr %v", lag[best], c[best])
	}
}

// Захват есть на тоне, пропадает без сигнала и отличает плывущую фазу.
func TestLockStateFollowsSignal(t *testing.T) {
	state := func(freq, amp float64) SensorStat {
		a := New()
		a.SetDriveFunc(func() Drive { return Drive{Tones: []float64{266.7}} })
		feed(a, 4009, 134, map[float64][2]float64{freq: {amp, 0.3}})
		return a.Snapshot(time.Now())[0]
	}
	if s := state(266.7, 0.05); s.Lock != LockOK || s.Losses != 0 {
		t.Errorf("steady tone: lock %d losses %d", s.Lock, s.Losses)
	}
	if s := state(266.7, 0); s.Lock != LockNone {
		t.Errorf("noise only: lock %d", s.Lock)
	}
	// 0.2 Гц мимо опорной — это 72 °/с без остановки
	if s := state(266.9, 0.05); s.Lock != LockDrift {
		t.Errorf("rotating phase: lock %d", s.Lock)
	}
}

// Одно и то же вращение фазы — это уход в покое и реакция, если датчик движется.
func TestPhaseChangeWithMotionIsNotDrift(t *testing.T) {
	h := make([]HistPoint, 300)
	for i := range h {
		z := cmplx.Rect(0.05, float64(i)*0.04) // ~76 °/с
		h[i] = HistPoint{Z: Vec{0, 0, z}, Noise: Vec{0, 0, 1e-5}}
	}
	if s := LockStates(h, 8); s[40] != LockReact || s[299] != LockDrift {
		t.Errorf("still: early %d late %d", s[40], s[299])
	}
	for i := 200; i < 240; i++ {
		h[i].Moving = true
	}
	if s := LockStates(h, 8); s[220] != LockMove || s[270] != LockMove || s[299] != LockDrift {
		t.Errorf("moving: during %d tail %d after %d", s[220], s[270], s[299])
	}
}

// Акселерометр тоже считается: наклон одного датчика помечает движением и соседний,
// а вибрация излучателя в неподвижном состоянии — нет.
func TestAccelerometerMotionOnEitherSensor(t *testing.T) {
	a := New()
	a.SetDriveFunc(func() Drive { return Drive{Tones: []float64{266.7}} })
	push := func(id uint8, w int, tilt float64) {
		x, y, z := make([]float64, 120), make([]float64, 120), make([]float64, 120)
		for k := range z {
			sec := 10 + float64(w)*0.03 + float64(k)/4000
			x[k] = tilt
			z[k] = 1 + 0.4*math.Sin(2*math.Pi*266.7*sec)
		}
		a.Push(id, x, y, z, uint64(10e6+float64(w)*30000), 0, time.Unix(100, 0).Add(time.Duration(w)*30*time.Millisecond))
	}
	moving := func(id uint8) int {
		_, h := a.History(id)
		n := 0
		for _, p := range h {
			if p.Moving {
				n++
			}
		}
		return n
	}
	for w := 0; w < 60; w++ {
		push(3, w, 0)
		push(4, w, 0)
	}
	if moving(3) != 0 || moving(4) != 0 {
		t.Fatalf("still but moving: %d %d", moving(3), moving(4))
	}
	for w := 60; w < 80; w++ {
		push(3, w, 0.01*float64(w-59)) // наклоняется только третий
		push(4, w, 0)
	}
	if moving(3) == 0 || moving(4) == 0 {
		t.Fatalf("motion missed: %d %d", moving(3), moving(4))
	}
}

// Второй акселерометр платы тоже даёт движение, но его шум порог не пробивает.
func TestSecondAccelerometerCounts(t *testing.T) {
	run := func(step float64) int {
		a := New()
		a.SetDriveFunc(func() Drive { return Drive{Tones: []float64{266.7}} })
		zero, one := make([]float64, 120), make([]float64, 120)
		for i := range one {
			one[i] = 1
		}
		for w := 0; w < 60; w++ {
			x := 0.0
			if w >= 30 && w < 45 {
				x = step
			}
			a.PushLSMAccel(3, []float64{x}, []float64{0}, []float64{1})
			a.Push(3, zero, zero, one, uint64(10e6+float64(w)*30000), 0, time.Unix(100, 0).Add(time.Duration(w)*30*time.Millisecond))
		}
		_, h := a.History(3)
		n := 0
		for _, p := range h {
			if p.Moving {
				n++
			}
		}
		return n
	}
	if n := run(0.046); n != 0 {
		t.Errorf("measured noise level counted as motion: %d", n)
	}
	if n := run(0.2); n == 0 {
		t.Error("real step missed")
	}
}

// Короткий свип: проходы повторяются — захват; без сигнала — нет; отклик верен.
func TestShortSweepLocks(t *testing.T) {
	run := func(amp float64) (SensorStat, []SweepCurve) {
		a := New()
		d := Drive{Chirp: true, F0: 100, F1: 800, ChirpMs: 200}
		a.SetDriveFunc(func() Drive { return d })
		zero := make([]float64, 120)
		for w := 0; w < 120; w++ {
			t0 := 50 + float64(w)*0.03
			z := make([]float64, 120)
			for k := range z {
				tau := math.Mod(t0+float64(k)/4000, 0.2)
				z[k] = 1 + amp*math.Sin(2*math.Pi*math.Mod(100*tau+0.5*700/0.2*tau*tau, 1)+0.8) + 0.001*math.Sin(float64(w*120+k)*12.9898)*math.Sin(float64(w+k*k)*4.1414)
			}
			a.Push(3, zero, zero, z, uint64(math.Round(t0*1e6)), 0, time.Unix(100, 0))
		}
		return a.Snapshot(time.Unix(100, 0))[0], a.Sweep()
	}
	s, c := run(0.05)
	if s.Lock != LockOK || s.Coherence < 0.99 {
		t.Errorf("sweep: lock %d coherence %.3f", s.Lock, s.Coherence)
	}
	if mid := c[0].Amp[len(c[0].Amp)/2]; math.Abs(mid-0.05) > 0.005 {
		t.Errorf("response %v want 0.05", mid)
	}
	if s, _ := run(0); s.Lock != LockNone {
		t.Errorf("noise: lock %d coherence %.3f", s.Lock, s.Coherence)
	}
}

// Тряска при движении не должна выглядеть пропажей сигнала, а пропажа в покое — должна.
func TestLockSurvivesMovementNoise(t *testing.T) {
	h := []HistPoint{}
	add := func(n int, signal, noise float64, moving bool) {
		for i := 0; i < n; i++ {
			h = append(h, HistPoint{Z: Vec{complex(signal, 0)}, Noise: Vec{complex(noise, 0)}, Moving: moving})
		}
	}
	add(100, 0.005, 0.0002, false)
	add(60, 0.004, 0.003, true)
	if s := LockStates(h, 8); s[len(s)-1] != LockMove {
		t.Errorf("movement noise: state %d", s[len(s)-1])
	}
	// долгая тряска без различимого сигнала — уже не захват
	add(150, 0.004, 0.003, true)
	if s := LockStates(h, 8); s[len(s)-1] != LockNone {
		t.Errorf("endless movement noise: state %d", s[len(s)-1])
	}
	add(100, 0.005, 0.0002, false)
	add(60, 0.0001, 0.0002, false)
	if s := LockStates(h, 8); s[len(s)-1] != LockNone {
		t.Errorf("signal gone at rest: state %d", s[len(s)-1])
	}
}
