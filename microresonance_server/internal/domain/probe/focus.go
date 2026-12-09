package probe

import (
	"math"
	"math/cmplx"
)

// Наведение двумя излучателями на одной частоте. Для каждого датчика измерен путь
// от левого и от правого (комплексная амплитуда на 1% уровня). Волны складываются
// линейно, поэтому громкости и разность фаз можно подобрать расчётом.

// Path — отклик одного датчика на каждый излучатель по отдельности (g на 1% уровня).
type Path struct {
	Left, Right Vec
}

// Beam — настройка излучателей.
type Beam struct {
	Left  float64 `json:"left"`  // уровень, %
	Right float64 `json:"right"` // уровень, %
	Phase float64 `json:"phase"` // фаза правого относительно левого, град
}

// Predict — ожидаемая амплитуда на датчике, g.
func Predict(p Path, b Beam) float64 {
	r := cmplx.Exp(complex(0, b.Phase*math.Pi/180)) * complex(b.Right, 0)
	var v Vec
	for ax := range v {
		v[ax] = p.Left[ax]*complex(b.Left, 0) + p.Right[ax]*r
	}
	return v.Norm()
}

const (
	ModeFocus    = "focus"    // максимум на цели
	ModeNull     = "null"     // тишина на цели, остальные не гаснут
	ModeContrast = "contrast" // цель громко, остальные тихо
)

// Solve перебирает уровни (до max) и фазы. floor — шум датчика, g.
func Solve(paths map[uint8]Path, target uint8, mode string, max, floor float64) (Beam, bool) {
	tp, ok := paths[target]
	if !ok || max <= 0 {
		return Beam{}, false
	}
	var beams []Beam
	for i := 0; i <= 20; i++ {
		for j := 0; j <= 20; j++ {
			for ph := 0; ph < 360; ph += 2 {
				beams = append(beams, Beam{max * float64(i) / 20, max * float64(j) / 20, float64(ph)})
				if j == 0 {
					break
				}
			}
		}
	}
	// лучшие достижимые амплитуды — от них считаются ограничения
	best := map[uint8]float64{}
	for _, b := range beams {
		for id, p := range paths {
			best[id] = math.Max(best[id], Predict(p, b))
		}
	}
	others := func(b Beam) (loudest, keptShare float64) {
		keptShare = 1
		for id, p := range paths {
			if id == target {
				continue
			}
			a := Predict(p, b)
			loudest = math.Max(loudest, a)
			keptShare = math.Min(keptShare, a/(best[id]+1e-15))
		}
		return loudest, keptShare
	}
	var out Beam
	score := math.Inf(-1)
	for _, b := range beams {
		a := Predict(tp, b)
		var s float64
		switch mode {
		case ModeNull:
			if len(paths) > 1 {
				if _, kept := others(b); kept < 0.4 {
					continue
				}
			} else if b.Left < max {
				continue
			}
			s = -a
		case ModeContrast:
			if a < 0.5*best[target] {
				continue
			}
			loud, _ := others(b)
			s = a / (loud + floor + 1e-15)
		default:
			s = a - 1e-9*(b.Left+b.Right)
		}
		if s > score {
			out, score = b, s
		}
	}
	return out, !math.IsInf(score, -1)
}
