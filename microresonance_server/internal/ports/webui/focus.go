package webui

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"sync"
	"time"

	"server/internal/domain/probe"
	"server/internal/ports/httpapi"
)

// Время на доставку настроек излучателю и накопление свежей секунды.
const focusSettle = 2500 * time.Millisecond

type focusResult struct {
	Target    uint8              `json:"target"`
	Mode      string             `json:"mode"`
	Beam      probe.Beam         `json:"beam"`
	Predicted map[string]float64 `json:"predicted"`
	Baseline  map[string]float64 `json:"baseline"` // обе в фазе на том же уровне
	Measured  map[string]float64 `json:"measured"`
}

type focusState struct {
	mu     sync.Mutex
	gen    int // растёт при каждой новой команде и отменяет прежнюю
	busy   string
	note   string
	freq   float64
	level  float64
	paths  map[uint8]probe.Path
	floor  float64
	result *focusResult
}

func (f *focusState) cancel() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gen++
	f.busy = ""
}

func (f *focusState) view() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	paths := map[string]any{}
	for id, p := range f.paths {
		paths[strconv.Itoa(int(id))] = map[string]any{"left": polar(p.Left), "right": polar(p.Right)}
	}
	return map[string]any{"busy": f.busy, "note": f.note, "freq": f.freq, "level": f.level, "paths": paths, "result": f.result}
}

func beamTone(freq float64, b probe.Beam) driveMsg {
	return driveMsg{Preset: "manual", Tones: []httpapi.Tone{{Freq: freq, LeftLevel: b.Left, RightLevel: b.Right,
		LeftEnabled: true, RightEnabled: true, RightPhase: b.Phase}}}
}

// step применяет настройку, ждёт и возвращает свежие векторы датчиков; false — отменено.
func (s *server) step(gen int, freq float64, b probe.Beam) (map[uint8]probe.ToneStat, bool) {
	f := &s.focus
	f.mu.Lock()
	if f.gen != gen {
		f.mu.Unlock()
		return nil, false
	}
	s.apply(beamTone(freq, b))
	f.mu.Unlock()
	time.Sleep(focusSettle)
	out := map[uint8]probe.ToneStat{}
	for _, st := range s.an.Snapshot(time.Now()) {
		if st.AgeMs < 500 && len(st.Tones) == 1 {
			out[st.ID] = st.Tones[0]
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return out, f.gen == gen
}

func (s *server) measure(gen int, freq, level float64) {
	f := &s.focus
	left, ok := s.step(gen, freq, probe.Beam{Left: level})
	if !ok {
		return
	}
	f.mu.Lock()
	f.busy = "измеряю правый излучатель"
	f.mu.Unlock()
	right, ok := s.step(gen, freq, probe.Beam{Right: level})
	if !ok {
		return
	}
	paths := map[uint8]probe.Path{}
	var bestL, bestR, noise float64
	for id, l := range left {
		r, have := right[id]
		if !have {
			continue
		}
		var p probe.Path
		for ax := range p.Left {
			p.Left[ax] = l.Vector[ax] / complex(level, 0)
			p.Right[ax] = r.Vector[ax] / complex(level, 0)
		}
		paths[id] = p
		bestL, bestR = max(bestL, l.SNR), max(bestR, r.SNR)
		noise = max(noise, l.Amp/pow10(l.SNR/20))
	}
	s.step(gen, freq, probe.Beam{Left: level, Right: level})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gen != gen {
		return
	}
	f.busy, f.paths, f.floor, f.result = "", paths, noise, nil
	switch {
	case len(paths) == 0:
		f.note = "нет данных от датчиков"
	case bestL < 10 && bestR < 10:
		f.note = "ни один излучатель не слышен: проверь уровень и прижим"
	case bestL < 10:
		f.note = "ЛЕВЫЙ излучатель не слышен ни одним датчиком"
	case bestR < 10:
		f.note = "ПРАВЫЙ излучатель не слышен ни одним датчиком"
	default:
		f.note = "пути измерены"
	}
}

func (s *server) aim(gen int, target uint8, mode string) {
	f := &s.focus
	f.mu.Lock()
	paths, floor, freq, level := f.paths, f.floor, f.freq, f.level
	f.mu.Unlock()
	beam, ok := probe.Solve(paths, target, mode, level, floor)
	res := &focusResult{Target: target, Mode: mode, Beam: beam, Predicted: map[string]float64{},
		Baseline: map[string]float64{}, Measured: map[string]float64{}}
	for id, p := range paths {
		k := strconv.Itoa(int(id))
		res.Predicted[k] = probe.Predict(p, beam)
		res.Baseline[k] = probe.Predict(p, probe.Beam{Left: level, Right: level})
	}
	var got map[uint8]probe.ToneStat
	if ok {
		got, ok = s.step(gen, freq, beam)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gen != gen {
		return
	}
	f.busy = ""
	if !ok {
		f.note = "не удалось подобрать настройку"
		return
	}
	for id, t := range got {
		res.Measured[strconv.Itoa(int(id))] = t.Amp
	}
	f.result, f.note = res, "наведено"
}

func (s *server) focusAction(body *json.Decoder) error {
	var m struct {
		Action string  `json:"action"`
		Freq   float64 `json:"freq"`
		Level  float64 `json:"level"`
		Target uint8   `json:"target"`
		Mode   string  `json:"mode"`
	}
	if err := body.Decode(&m); err != nil {
		return err
	}
	f := &s.focus
	f.mu.Lock()
	defer f.mu.Unlock()
	switch m.Action {
	case "measure":
		f.gen++
		f.freq, f.level = clamp(m.Freq, 20, 1900), clamp(m.Level, 0.5, MaxSide)
		f.busy, f.note, f.result, f.paths = "измеряю левый излучатель", "", nil, nil
		go s.measure(f.gen, f.freq, f.level)
	case "aim":
		if _, ok := f.paths[m.Target]; !ok {
			return errors.New("сначала измерь пути")
		}
		f.gen++
		f.busy = "навожусь"
		go s.aim(f.gen, m.Target, m.Mode)
	default:
		return errors.New("unknown action")
	}
	return nil
}

func pow10(x float64) float64 { return math.Pow(10, x) }
