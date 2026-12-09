package gui

import (
	"fmt"
	"image/color"
	"math"
	"slices"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/ebitenutil"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

// Графики углов: основной диапазон [lo, lo+360] плюс зоны по 90° сверху и снизу
// (там те же углы). Переход через границу идёт непрерывно; выйдя за зону, трасса
// продолжается с другой стороны круга без вертикальной черты. Вся высота
// никогда не превышает 540°, даже если фаза вращается без остановки.

const (
	dynAngleMinSpan = 20.0 // не растягивать шум покоя на всю высоту
	dynAngleZone    = 90.0
)

// foldDeg укладывает трассу в [lo-zone, lo+360+zone]. Считает от новейшей точки
// назад; prev — где новейшая точка была в прошлом кадре (гистерезис).
// jump[i] — между i-1 и i линию не проводить.
func foldDeg(data []float64, lo, prev float64, havePrev bool) (out []float64, jump []bool) {
	n := len(data)
	out, jump = make([]float64, n), make([]bool, n)
	lowest, highest := lo-dynAngleZone, lo+360+dynAngleZone
	nearest := func(v, ref float64) float64 { return v - 360*math.Round((v-ref)/360) }

	ref := lo + 180
	if havePrev {
		ref = prev
	}
	last := nearest(data[n-1], ref)
	if last < lowest || last > highest {
		last = wrapDeg(last, lo)
	}
	out[n-1] = last
	for i := n - 2; i >= 0; i-- {
		v := nearest(data[i], out[i+1])
		switch {
		case v > highest:
			v -= 360
			jump[i+1] = true
		case v < lowest:
			v += 360
			jump[i+1] = true
		}
		out[i] = v
	}
	return out, jump
}

func wrapDeg(v, lo float64) float64 { return v - 360*math.Floor((v-lo)/360) }

func drawDynamicsAnglePlot(g *gpuGame, screen *ebiten.Image, x0, y0, w, h int, series [][]float64, clrs []color.RGBA, label string, lo float64) {
	if w < 4 || h < 4 {
		return
	}
	if g.dynAnchor == nil {
		g.dynAnchor = map[string]float64{}
	}
	pointsToShow := max(2, int(float64(w)/g.zoomX))

	traces := make([][]float64, len(series))
	jumps := make([][]bool, len(series))
	vMin, vMax := math.MaxFloat64, -math.MaxFloat64
	for i, data := range series {
		if len(data) < 2 {
			continue
		}
		key := fmt.Sprintf("%s/%d", label, i)
		prev, have := g.dynAnchor[key]
		traces[i], jumps[i] = foldDeg(data[max(0, len(data)-pointsToShow):], lo, prev, have)
		g.dynAnchor[key] = traces[i][len(traces[i])-1]
		vMin = math.Min(vMin, slices.Min(traces[i]))
		vMax = math.Max(vMax, slices.Max(traces[i]))
	}
	if vMin > vMax {
		vector.StrokeRect(screen, float32(x0), float32(y0), float32(w), float32(h), 1, clrGrd, true)
		ebitenutil.DebugPrintAt(screen, label+" (waiting...)", x0+2, y0+1)
		return
	}
	center := (vMax + vMin) / 2
	span := math.Max((vMax-vMin)*1.1, dynAngleMinSpan) / g.zoomY
	vMin, vMax = center-span/2, center+span/2

	drawH := float64(h - 2)
	toY := func(v float64) float32 {
		return float32(float64(y0+h-1) - (v-vMin)/span*drawH)
	}
	clampY := func(v float64) float32 {
		return max(float32(y0+1), min(float32(y0+h-1), toY(v)))
	}

	// Зоны за пределами основного диапазона: фон и пунктир на границе.
	zone := color.RGBA{38, 38, 58, 255}
	edge := color.RGBA{190, 190, 210, 200}
	boundary := func(v float64) {
		y := toY(v)
		for x := x0 + 1; x < x0+w-4; x += 12 {
			vector.FillRect(screen, float32(x), y, 5, 1, edge, false)
		}
		other := v + 360 // тот же угол с другого края круга
		if v > lo {
			other = v - 360
		}
		ebitenutil.DebugPrintAt(screen, fmt.Sprintf("%+.0f = %+.0f", v, other), x0+w-90, int(y)-7)
	}
	if vMax > lo+360 {
		vector.FillRect(screen, float32(x0+1), float32(y0+1), float32(w-2), clampY(lo+360)-float32(y0+1), zone, false)
	}
	if vMin < lo {
		top := clampY(lo)
		vector.FillRect(screen, float32(x0+1), top, float32(w-2), float32(y0+h-1)-top, zone, false)
	}
	for _, b := range []float64{lo, lo + 360} {
		if b > vMin && b < vMax {
			boundary(b)
		}
	}
	vector.StrokeRect(screen, float32(x0), float32(y0), float32(w), float32(h), 1, clrGrd, true)
	ebitenutil.DebugPrintAt(screen, fmt.Sprintf("%s [%.1f/%.1f]", label, vMin, vMax), x0+2, y0+1)

	for i, trace := range traces {
		for j := 1; j < len(trace); j++ {
			if jumps[i][j] {
				continue
			}
			// выход за видимую область (сильный зум) не рисуем поверх соседей
			if (trace[j] < vMin && trace[j-1] < vMin) || (trace[j] > vMax && trace[j-1] > vMax) {
				continue
			}
			step := float64(w-2) / float64(len(trace)-1)
			vector.StrokeLine(screen, float32(float64(x0+1)+float64(j-1)*step), clampY(trace[j-1]),
				float32(float64(x0+1)+float64(j)*step), clampY(trace[j]), 1.2, clrs[i], true)
		}
	}
}
