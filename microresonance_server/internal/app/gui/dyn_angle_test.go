package gui

import (
	"math"
	"testing"
)

func continuous(t *testing.T, tr []float64, jump []bool) {
	t.Helper()
	for i := 1; i < len(tr); i++ {
		if !jump[i] && math.Abs(tr[i]-tr[i-1]) > 15 {
			t.Fatalf("line across the plot at %d: %v -> %v", i, tr[i-1], tr[i])
		}
	}
}

func TestFoldDegSmallChangeAtBoundary(t *testing.T) {
	tr, jump := foldDeg([]float64{176, 178, 179, -179, -177, 179, -178}, -180, 0, false)
	continuous(t, tr, jump)
	for i := range jump {
		if jump[i] {
			t.Fatal("no break expected")
		}
	}
	// следующий кадр по ту сторону границы не переносит трассу на оборот
	next, _ := foldDeg([]float64{-179, -177, -176}, -180, tr[len(tr)-1], true)
	if math.Abs(next[2]-tr[len(tr)-1]) > 10 {
		t.Fatalf("flipped: %v -> %v", tr[len(tr)-1], next[2])
	}
}

func TestFoldDegEndlessRotationStaysBounded(t *testing.T) {
	data := make([]float64, 2000) // 20 оборотов
	for i := range data {
		data[i] = wrapDeg(float64(i)*3.6, 0)
	}
	tr, jump := foldDeg(data, 0, 0, false)
	continuous(t, tr, jump)
	for _, v := range tr {
		if v < -dynAngleZone || v > 360+dynAngleZone {
			t.Fatalf("out of range: %v", v)
		}
	}
}
