package gui

import (
	"fmt"
	"image/color"
	"math"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/ebitenutil"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

func (g *gpuGame) drawToneMarkers(screen *ebiten.Image, freqs []float64, x0, y0, w, h int, fMinPlot, fMax float64, logFreq bool) {
	if w <= 0 || h <= 0 || fMax <= fMinPlot {
		return
	}
	logMin, logMax := math.Log10(fMinPlot), math.Log10(fMax)
	for _, f := range freqs {
		if f < fMinPlot || f > fMax {
			continue
		}
		var t float64
		if logFreq {
			t = (math.Log10(f) - logMin) / (logMax - logMin)
		} else {
			t = (f - fMinPlot) / (fMax - fMinPlot)
		}
		if t < 0 || t > 1 {
			continue
		}
		px := x0 + int(t*float64(w-1))
		marker := color.RGBA{255, 220, 80, 220}
		dashedVLine(screen, px, y0, h, marker)
		ebitenutil.DebugPrintAt(screen, fmt.Sprintf("%.0f", f), px-10, y0+2)
	}
}

// dashedVLine — редкий пунктир, чтобы под маркером был виден водопад.
func dashedVLine(screen *ebiten.Image, x, y0, h int, clr color.RGBA) {
	const dash, gap = 3, 9
	for y := y0; y < y0+h; y += dash + gap {
		vector.FillRect(screen, float32(x), float32(y), 1, float32(min(dash, y0+h-y)), clr, false)
	}
}
