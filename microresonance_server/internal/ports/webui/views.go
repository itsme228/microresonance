package webui

import (
	"math"
	"math/cmplx"
	"net/http"
	"strconv"
	"time"

	"server/internal/domain/probe"
	"server/internal/domain/signal"
)

// Экраны «Сигнал», «Динамика», «Полосы» и «Корреляция» (из прежнего окна).

func sensorID(r *http.Request) uint8 {
	id, _ := strconv.Atoi(r.URL.Query().Get("sensor"))
	return uint8(id)
}

// scope — осциллограмма (~50 мс) и спектр по осям.
func (s *server) scope(w http.ResponseWriter, r *http.Request) {
	id := sensorID(r)
	raw, rate, _ := s.an.Raw(id, 200)
	bin, amp := s.an.SpectrumAxes(id, 1200)
	writeJSON(w, map[string]any{"rate": rate, "wave": raw, "binHz": bin, "spec": amp})
}

// dynamics — история опорного тона по осям, каждое второе окно.
func (s *server) dynamics(w http.ResponseWriter, r *http.Request) {
	freq, points := s.an.History(sensorID(r))
	var mag, phase [3][]float64
	gyro, emg := []float64{}, []float64{}
	moving := []bool{}
	for i := len(points) % 2; i < len(points); i += 2 {
		p := points[i]
		for ax := 0; ax < 3; ax++ {
			mag[ax] = append(mag[ax], cmplx.Abs(p.Z[ax]))
			phase[ax] = append(phase[ax], cmplx.Phase(p.Z[ax])*180/math.Pi)
		}
		gyro, emg = append(gyro, p.Gyro), append(emg, p.EMG)
		moving = append(moving, p.Moving)
	}
	lock := []int{}
	states := probe.LockStates(points, probe.TrendBlock(s.an.Drive()))
	for i := len(points) % 2; i < len(states); i += 2 {
		lock = append(lock, states[i])
	}
	writeJSON(w, map[string]any{"freq": freq, "mag": mag, "phase": phase, "gyro": gyro, "emg": emg, "lock": lock, "moving": moving})
}

type bandView struct {
	Label string       `json:"label"`
	Lo    float64      `json:"lo"`
	Hi    float64      `json:"hi"`
	RMS   float64      `json:"rms"`
	Sec   float64      `json:"sec"` // длина показанного отрезка
	Wave  [3][]float64 `json:"wave"`
}

// shrink прореживает до n точек усреднением кусков: оно же срезает то, что на такой
// сетке дало бы ложные частоты.
func shrink(v []float64, n int) []float64 {
	if len(v) <= n {
		return v
	}
	out := make([]float64, n)
	for i := range out {
		part := v[i*len(v)/n : (i+1)*len(v)/n]
		for _, x := range part {
			out[i] += x / float64(len(part))
		}
	}
	return out
}

// bands — те же каузальные IIR-полосы, что и в прежнем окне. Фильтр прогоняется по
// ~4 с, а показывается отрезок, на котором видна форма волны данной полосы.
func (s *server) bands(w http.ResponseWriter, r *http.Request) {
	raw, rate, _ := s.an.Raw(sensorID(r), 1<<14)
	out := []bandView{}
	for _, b := range signal.BandsFilterbank {
		if rate <= 0 || len(raw[0]) < 1000 || b.LoHz >= rate/2 {
			continue
		}
		var centred [3][]float64
		for ax := range raw {
			m := 0.0
			for _, v := range raw[ax] {
				m += v / float64(len(raw[ax]))
			}
			for _, v := range raw[ax] {
				centred[ax] = append(centred[ax], v-m)
			}
		}
		f := signal.NewBandpassFilter(b.LoHz, b.HiHz, rate)
		x, y, z, sq := f.Filter(centred[0], centred[1], centred[2])
		skip := len(sq) / 8 // переходный процесс фильтра
		sum := 0.0
		for _, v := range sq[skip:] {
			sum += v
		}
		v := bandView{Label: b.Label, Lo: b.LoHz, Hi: math.Min(b.HiHz, math.Round(rate/2)), RMS: math.Sqrt(sum / float64(len(sq)-skip))}
		v.Sec = math.Max(0.1, math.Min(float64(len(sq)-skip)/rate, 100/v.Hi))
		show := min(len(sq)-skip, int(v.Sec*rate))
		for ax, src := range [][]float64{x, y, z} {
			v.Wave[ax] = shrink(src[len(src)-show:], 400)
		}
		out = append(out, v)
	}
	writeJSON(w, out)
}

// xcorr — все пары датчиков.
func (s *server) xcorr(w http.ResponseWriter, _ *http.Request) {
	type pair struct {
		A    uint8     `json:"a"`
		B    uint8     `json:"b"`
		Lag  []float64 `json:"lag"`
		Corr []float64 `json:"corr"`
	}
	sensors := s.an.Snapshot(time.Now())
	out := []pair{}
	for i, a := range sensors {
		for _, b := range sensors[i+1:] {
			if lag, c := s.an.Correlation(a.ID, b.ID, 32); c != nil {
				out = append(out, pair{a.ID, b.ID, lag, c})
			}
		}
	}
	writeJSON(w, out)
}
