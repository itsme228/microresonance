package webui

// Свип: отклонение каждого прохода от опоры сразу на всех частотах.

import (
	"encoding/json"
	"math"
	"math/cmplx"
	"net/http"
	"sync"

	"server/internal/domain/probe"
)

// sweepRef — опоры, зафиксированные кнопкой Zero.
type sweepRef struct {
	mu  sync.Mutex
	ref map[uint8][]probe.Vec
}

func meanResponse(p []probe.Pass) []probe.Vec {
	if len(p) == 0 {
		return nil
	}
	out := make([]probe.Vec, len(p[0].H))
	for _, x := range p {
		for b := range out {
			for ax := range out[b] {
				out[b][ax] += x.H[b][ax] / complex(float64(len(p)), 0)
			}
		}
	}
	return out
}

// get возвращает зафиксированную опору, если она подходит к нынешней сетке частот.
func (r *sweepRef) get(id uint8, bins int) []probe.Vec {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v := r.ref[id]; len(v) == bins {
		return v
	}
	return nil
}

type passRow struct {
	State int       `json:"state"`
	Amp   []float64 `json:"amp"`   // дБ относительно опоры
	Phase []float64 `json:"phase"` // град относительно опоры
}

// relative сравнивает проходы с опорой на сильнейшей оси опоры в каждой точке.
// weak — точки, где опора слабая: отклонения там в основном шум.
func relative(p []probe.Pass, ref []probe.Vec) (rows []passRow, weak []bool) {
	axis := make([]int, len(ref))
	top := 0.0
	for b, v := range ref {
		axis[b] = v.Dominant()
		top = math.Max(top, v.Norm())
	}
	for _, v := range ref {
		weak = append(weak, v.Norm() < 0.05*top)
	}
	for _, x := range p {
		row := passRow{Amp: make([]float64, len(ref)), Phase: make([]float64, len(ref))}
		for b := range ref {
			now, base := x.H[b][axis[b]], ref[b][axis[b]]
			row.Amp[b] = 20 * math.Log10((cmplx.Abs(now)+1e-9)/(cmplx.Abs(base)+1e-9))
			row.Phase[b] = cmplx.Phase(now*cmplx.Conj(base)) * 180 / math.Pi
		}
		rows = append(rows, row)
	}
	return rows, weak
}

func (s *server) passes(w http.ResponseWriter, r *http.Request) {
	id := sensorID(r)
	passes, f0, step, period := s.an.Passes(id)
	rows, weak, zeroed := []passRow{}, []bool{}, false
	if len(passes) > 0 {
		ref := s.ref.get(id, len(passes[0].H))
		if zeroed = ref != nil; !zeroed {
			ref = meanResponse(passes)
		}
		rows, weak = relative(passes, ref)
		states, _ := probe.SweepStates(passes, period)
		for i := range rows {
			rows[i].State = states[i]
		}
	}
	writeJSON(w, map[string]any{"f0": f0, "step": step, "period": period, "rows": rows, "weak": weak, "zeroed": zeroed})
}

// zero принимает последнюю секунду за опору; reset возвращает среднее по истории.
func (s *server) zero(body *json.Decoder) error {
	var m struct {
		Reset bool `json:"reset"`
	}
	if err := body.Decode(&m); err != nil {
		return err
	}
	s.ref.mu.Lock()
	defer s.ref.mu.Unlock()
	s.ref.ref = map[uint8][]probe.Vec{}
	if m.Reset {
		return nil
	}
	for _, id := range []uint8{2, 3, 4} {
		p, _, _, period := s.an.Passes(id)
		if len(p) > 0 {
			s.ref.ref[id] = meanResponse(p[max(0, len(p)-max(1, int(1/period))):])
		}
	}
	return nil
}
