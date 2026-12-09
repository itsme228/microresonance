package webui

// «Тест с подсказками»: пишет сырой дамп, пока на экране идут команды. Метки лежат в
// самом дампе, поэтому работает при любом излучении (тон, АМ, свип) и не трогает
// калибровку педалей. Разбор: scripts/compare_modes.py.

import (
	"encoding/json"
	"math/rand"
	"sync"
	"time"

	"server/internal/domain/rawdump"
	"server/internal/domain/signal"
)

// В половине циклов подъём идёт раньше нажима, в половине позже, порядок случаен.
// При постоянном порядке медленный уход сигнала выдаёт место в цикле, и «точность»
// получается выше случайной без единого жеста (на стенде было 49–54 %).
const (
	testCycles = 4
	testPerCyc = 4               // покой, жест, покой, другой жест
	testLead   = 3 * time.Second // приготовиться
)

func testPlan() []string {
	liftFirst := []bool{true, true, false, false}
	rand.Shuffle(len(liftFirst), func(i, j int) { liftFirst[i], liftFirst[j] = liftFirst[j], liftFirst[i] })
	plan := []string{}
	for _, l := range liftFirst {
		a, b := "press", "lift"
		if l {
			a, b = b, a
		}
		plan = append(plan, "rest", a, "rest", b)
	}
	return plan
}

type labelledTest struct {
	mu    sync.Mutex
	start time.Time // нулевое — теста нет
	plan  []string
}

func testLength() time.Duration {
	return testLead + testCycles*testPerCyc*signal.CalibPhase
}

// cue — команда, номер цикла и сколько секунд ей осталось.
func (t *labelledTest) cue(now time.Time) (string, int, float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.start.IsZero() {
		return "", 0, 0
	}
	d := now.Sub(t.start)
	if d < testLead {
		return "ready", 0, (testLead - d).Seconds()
	}
	i := int((d - testLead) / signal.CalibPhase)
	if i >= len(t.plan) {
		return "", 0, 0
	}
	left := signal.CalibPhase - (d-testLead)%signal.CalibPhase
	return t.plan[i], i / testPerCyc, left.Seconds()
}

func (t *labelledTest) view(now time.Time) map[string]any {
	cue, cycle, left := t.cue(now)
	return map[string]any{"cue": cue, "cycle": cycle, "cycles": testCycles, "left": left}
}

func (s *server) testAction(body *json.Decoder) error {
	var m struct {
		Cancel bool `json:"cancel"`
	}
	if err := body.Decode(&m); err != nil {
		return err
	}
	now := time.Now()
	if m.Cancel {
		s.test.mu.Lock()
		s.test.start = time.Time{}
		s.test.mu.Unlock()
		rawdump.Default.Stop() // записанная часть остаётся
		return nil
	}
	if cue, _, _ := s.test.cue(now); cue != "" {
		return nil
	}
	s.test.mu.Lock()
	s.test.start, s.test.plan = now, testPlan()
	s.test.mu.Unlock()
	// свежий файл на каждый тест
	rawdump.Default.Stop()
	if err := rawdump.Default.Start("data/dumps", now); err != nil {
		return err
	}
	file := rawdump.Default.Status(now).File
	time.AfterFunc(testLength()+time.Second, func() {
		if rawdump.Default.Status(time.Now()).File == file {
			rawdump.Default.Stop()
		}
	})
	return nil
}
