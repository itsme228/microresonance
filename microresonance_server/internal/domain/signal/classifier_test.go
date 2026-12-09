package signal

import (
	"math"
	"math/rand"
	"path/filepath"
	"testing"
	"time"
)

// синтетическое окно: несущая 400 Гц с заданной фазой по трём осям
func window(tsf uint64, phase float64, rng *rand.Rand) IQ {
	x := make([]float64, 120)
	for n := range x {
		t := (float64(tsf) + float64(n)*250) / 1e6
		x[n] = 1 + 0.003*math.Sin(2*math.Pi*400*t+phase) + 0.0002*rng.NormFloat64()
	}
	return LockinIQ(x, x, x, tsf, 400, 4000)
}

func TestClassifierTwoTriggersAndPersistence(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	path := filepath.Join(t.TempDir(), "classifier.json")
	c := NewClassifier()
	if err := c.Load(path); err != nil {
		t.Fatal(err)
	}
	now, tsf := time.Unix(1000, 0), uint64(5_000_000)
	step := func(phase float64) {
		c.Push(3, window(tsf, phase, rng), 400, now)
		now, tsf = now.Add(30*time.Millisecond), tsf+30000
	}
	phases := map[string]float64{CueRest: 0.5, CueLift: 1.7, CuePress: 5.6}
	c.StartCalibration(3, now)
	for c.View(3, now).Calibrating {
		step(phases[c.Cue(3, now)])
	}
	step(0.5)
	if v := c.View(3, now); len(v.Poses) != 1 || v.Poses[0].Accuracy < 0.98 {
		t.Fatalf("poses=%d", len(v.Poses))
	}
	check := func(phase, lift, press float64) {
		t.Helper()
		for i := 0; i < 10; i++ {
			step(phase)
		}
		got := c.View(3, now)
		if math.Abs(got.Trigger[Lift]-lift) > 0.2 || math.Abs(got.Trigger[Press]-press) > 0.2 || got.Unknown {
			t.Fatalf("phase %.1f: trigger=%.2f unknown=%v", phase, got.Trigger, got.Unknown)
		}
	}
	check(0.5, 0, 0)
	check(1.7, 1, 0)
	check(5.6, 0, 1)
	check(1.1, 0.4, 0)

	// перезапуск сервера: калибровка читается с диска
	c = NewClassifier()
	if err := c.Load(path); err != nil {
		t.Fatal(err)
	}
	check(1.7, 1, 0)
	// другая несущая: не используется, но и не стирается
	c.Push(3, IQ{}, 500, now)
	if v := c.View(3, now); v.StaleFreq != 400 || v.Trigger != [2]float64{} {
		t.Fatalf("stale=%v", v.StaleFreq)
	}
}
