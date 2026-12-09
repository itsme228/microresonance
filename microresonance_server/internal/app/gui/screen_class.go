package gui

import (
	"fmt"
	"image/color"
	"math"
	"slices"
	"time"

	"server/internal/domain/signal"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/ebitenutil"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

type classButton struct {
	id    uint8
	clear bool
	rect  uiRect
}

var (
	clsRest = color.RGBA{70, 150, 255, 255}
	clsActs = [2]color.RGBA{{255, 90, 70, 255}, {90, 220, 110, 255}} // Lift, Press
)

var clsActNames = [2]string{"LIFT", "PRESS"}

// датчики ног: левая колонка — левая нога
const leftLegSensor, rightLegSensor = 4, 3

func legOrder(ids []uint8) []uint8 {
	rank := func(id uint8) int {
		switch id {
		case leftLegSensor:
			return 0
		case rightLegSensor:
			return 1
		}
		return 2
	}
	out := slices.Clone(ids)
	slices.SortStableFunc(out, func(a, b uint8) int { return rank(a) - rank(b) })
	return out
}

func clsColor(class int) color.RGBA {
	if class < 0 {
		return clsRest
	}
	return clsActs[class]
}

// bigText печатает ASCII-строку с увеличением (DebugPrint сам по себе мелкий).
func (g *gpuGame) bigText(screen *ebiten.Image, s string, x, y int, scale float64, tint color.RGBA) {
	if g.classTextImg == nil {
		g.classTextImg = ebiten.NewImage(240, 16)
	}
	g.classTextImg.Clear()
	ebitenutil.DebugPrintAt(g.classTextImg, s, 0, 0)
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Scale(scale, scale)
	op.GeoM.Translate(float64(x), float64(y))
	op.ColorScale.ScaleWithColor(tint)
	screen.DrawImage(g.classTextImg, op)
}

// DrawClassScreen — по колонке на датчик: курок, состояние, островки.
func DrawClassScreen(g *gpuGame, screen *ebiten.Image, w, h int) {
	top := headerH + mainTabRowH + 6
	ids := legOrder(g.buf.ListSensors())
	g.classButtons = g.classButtons[:0]
	if len(ids) == 0 {
		ebitenutil.DebugPrintAt(screen, "no sensors", 12, top)
		return
	}
	colW := (w - 8) / len(ids)
	now := time.Now()
	for i, id := range ids {
		g.drawClassColumn(screen, id, signal.Triggers.View(id, now), 4+i*colW, top, colW-6, h-top-6)
	}
}

func (g *gpuGame) drawClassColumn(screen *ebiten.Image, id uint8, v signal.ClassifierView, x, y, w, h int) {
	vector.StrokeRect(screen, float32(x), float32(y), float32(w), float32(h), 1, clrGrid, true)
	g.bigText(screen, fmt.Sprintf("S%d", id), x+8, y+4, 2, color.RGBA{255, 255, 255, 255})

	button := func(r uiRect, label string, clear bool) {
		vector.FillRect(screen, float32(r.x), float32(r.y), float32(r.w), float32(r.h), clrBtn, true)
		vector.StrokeRect(screen, float32(r.x), float32(r.y), float32(r.w), float32(r.h), 1, clrGrid, true)
		ebitenutil.DebugPrintAt(screen, label, r.x+8, r.y+4)
		g.classButtons = append(g.classButtons, classButton{id: id, clear: clear, rect: r})
	}
	button(uiRect{x + 52, y + 8, 106, 24}, "CALIBRATE", false)
	button(uiRect{x + 164, y + 8, 54, 24}, "CLEAR", true)

	switch id {
	case leftLegSensor:
		ebitenutil.DebugPrintAt(screen, "LEFT LEG", x+226, y+12)
	case rightLegSensor:
		ebitenutil.DebugPrintAt(screen, "RIGHT LEG", x+226, y+12)
	}

	// Подсказка калибровки или состояние.
	stateY := y + 40
	switch {
	case v.Calibrating:
		cue, tint := "RELAX", clsRest
		switch v.Cue {
		case signal.CueLift:
			cue, tint = "LIFT", clsActs[signal.Lift]
		case signal.CuePress:
			cue, tint = "PRESS", clsActs[signal.Press]
		}
		g.bigText(screen, fmt.Sprintf("%s %.0f", cue, math.Ceil(v.CueLeft.Seconds())), x+8, stateY, 4, tint)
		ebitenutil.DebugPrintAt(screen, fmt.Sprintf("cycle %d/%d", v.Cycle+1, signal.CalibCycles), x+8, stateY+64)
	case len(v.Poses) == 0:
		ebitenutil.DebugPrintAt(screen, "NOT CALIBRATED - triggers stay at 0", x+8, stateY+14)
		ebitenutil.DebugPrintAt(screen, "press CALIBRATE and follow the prompts (42 s)", x+8, stateY+30)
	case v.StaleFreq != 0:
		ebitenutil.DebugPrintAt(screen, fmt.Sprintf("calibrated at %.0f Hz - recalibrate", v.StaleFreq), x+8, stateY+20)
	case v.Unknown:
		g.bigText(screen, "NEW POSE?", x+8, stateY, 3, color.RGBA{255, 210, 60, 255})
		ebitenutil.DebugPrintAt(screen, "calibrate again to add this pose", x+8, stateY+64)
	case v.Trigger[signal.Lift] > 0.5:
		g.bigText(screen, "LIFT", x+8, stateY, 4, clsActs[signal.Lift])
	case v.Trigger[signal.Press] > 0.5:
		g.bigText(screen, "PRESS", x+8, stateY, 4, clsActs[signal.Press])
	default:
		g.bigText(screen, "RELAXED", x+8, stateY, 4, clsRest)
	}

	// Курки.
	barY := stateY + 80
	barW := w - 16
	for act, val := range v.Trigger {
		by := barY + act*28
		vector.StrokeRect(screen, float32(x+8), float32(by), float32(barW), 22, 1, clrGrid, true)
		vector.FillRect(screen, float32(x+9), float32(by+1), float32(float64(barW-2)*val), 20, clsActs[act], true)
		ebitenutil.DebugPrintAt(screen, fmt.Sprintf("%-5s %3.0f%%", clsActNames[act], val*100), x+12, by+4)
	}

	infoY := barY + 58
	for i, pose := range v.Poses {
		if i == 3 {
			break
		}
		text := fmt.Sprintf("pose %d: from recording", i+1)
		if pose.Accuracy > 0 {
			text = fmt.Sprintf("pose %d: self-check %.0f%%", i+1, pose.Accuracy*100)
			if pose.Accuracy < 0.8 {
				text += "  WEAK: CLEAR and recalibrate"
			}
		}
		ebitenutil.DebugPrintAt(screen, text, x+8, infoY)
		infoY += 14
	}

	// Островки: две главные оси калибровочных точек (без калибровки — живого следа).
	py := barY + 104
	side := min(w-16, y+h-py-8)
	if side < 60 {
		return
	}
	px := x + (w-side)/2
	vector.StrokeRect(screen, float32(px), float32(py), float32(side), float32(side), 1, clrGrid, true)

	var cloud []signal.IQ
	for _, pose := range v.Poses {
		for _, p := range pose.Samples {
			cloud = append(cloud, p.V)
		}
	}
	if len(cloud) == 0 {
		cloud = v.Trail
	}
	if len(cloud) < 3 {
		return
	}
	center, a1, a2 := signal.Projection2D(cloud)
	span := 1e-4 // g; чтобы шум покоя не растягивался на весь график
	for _, p := range append(cloud, v.Current) {
		u, q := signal.Project(p, center, a1, a2)
		span = math.Max(span, math.Max(math.Abs(u), math.Abs(q)))
	}
	scale := float64(side) / 2 * 0.9 / span
	at := func(p signal.IQ) (float32, float32) {
		u, q := signal.Project(p, center, a1, a2)
		return float32(float64(px) + float64(side)/2 + u*scale), float32(float64(py) + float64(side)/2 - q*scale)
	}
	for _, pose := range v.Poses {
		for _, p := range pose.Samples {
			c := clsColor(p.Class)
			c.A = 150
			cx, cy := at(p.V)
			vector.FillCircle(screen, cx, cy, 2, c, true)
		}
	}
	for i, p := range v.Trail {
		if i < len(v.Trail)-40 {
			continue
		}
		cx, cy := at(p)
		vector.FillCircle(screen, cx, cy, 1.5, color.RGBA{200, 200, 200, 120}, true)
	}
	mark := func(p signal.IQ, class int, label string) {
		cx, cy := at(p)
		vector.StrokeCircle(screen, cx, cy, 8, 2, clsColor(class), true)
		ebitenutil.DebugPrintAt(screen, label, int(cx)+9, int(cy)-8)
	}
	for _, pose := range v.Poses {
		for _, r := range pose.Rests {
			mark(r, -1, "R")
		}
		mark(pose.Acts[signal.Lift], signal.Lift, "LIFT")
		mark(pose.Acts[signal.Press], signal.Press, "PRESS")
	}
	cx, cy := at(v.Current)
	vector.FillCircle(screen, cx, cy, 6, color.RGBA{255, 255, 255, 255}, true)
}
