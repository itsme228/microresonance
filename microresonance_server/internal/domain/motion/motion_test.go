package motion

import (
	"math"
	"testing"
	"time"
)

// sim ведёт датчик, вращая гравитацию вокруг оси X.
type sim struct {
	t     *Tracker
	now   time.Time
	tsf   uint64
	angle float64
}

func newSim() *sim { return &sim{t: New(), now: time.Unix(1000, 0), tsf: 1} }

func (s *sim) run(sec, dps float64) {
	for i := 0; i < int(sec/0.03); i++ {
		s.angle += dps * 0.03
		s.now = s.now.Add(30 * time.Millisecond)
		s.tsf += 30000
		a := s.angle * math.Pi / 180
		// dg/dt = −ω×g: при ω по +X гравитация из +Z уходит в +Y
		s.t.Push(3, []float64{0}, []float64{math.Sin(a)}, []float64{math.Cos(a)},
			[]float64{dps}, []float64{0}, []float64{0}, s.tsf, s.now)
	}
}

func TestMoveHasStartEndAndPoseChange(t *testing.T) {
	s := newSim()
	s.run(2, 0)
	s.run(1, 30)
	s.run(2, 0)
	st, ev := s.t.Snapshot(s.now)
	if len(ev) != 2 || ev[1].Kind != "move" || ev[0].Kind != "pose" {
		t.Fatalf("events %+v", ev)
	}
	if m := ev[1]; m.EndTsf <= m.StartTsf || math.Abs(m.Sec-1) > 0.15 || math.Abs(m.TurnDeg-30) > 3 {
		t.Fatalf("move %+v", m)
	}
	if len(st[0].Poses) != 2 || st[0].Moving {
		t.Fatalf("state %+v", st[0])
	}
}

func TestStillSensorStaysQuiet(t *testing.T) {
	s := newSim()
	s.run(20, 0)
	if _, ev := s.t.Snapshot(s.now); len(ev) != 0 {
		t.Fatalf("events %+v", ev)
	}
}

func TestTwoStepCalibration(t *testing.T) {
	s := newSim()
	s.run(2, 0)
	s.t.StartCalibration(s.now)
	s.run(3.2, 0)
	s.run(1, 30)
	s.run(6, 0)
	st, _ := s.t.Snapshot(s.now)
	if !st[0].Calib || math.Abs(st[0].Forward-30) > 3 || math.Abs(st[0].Side) > 2 {
		t.Fatalf("calib=%v forward=%.1f side=%.1f note=%q", st[0].Calib, st[0].Forward, st[0].Side, st[0].Note)
	}
}

func TestPedometerWalkSegment(t *testing.T) {
	tr := New()
	now := time.Unix(1000, 0)
	tr.sensor(3).swung = now.Add(2 * time.Second) // нога машет на 2–4 секунде
	for i, n := range []int{0, 0, 10, 12, 14, 14, 14, 14, 14} {
		tr.IMULog("[IMU] id=3 steps="+itoa(n), now.Add(time.Duration(i)*time.Second))
	}
	_, ev := tr.Snapshot(now)
	if len(ev) != 1 || ev[0].Kind != "walk" || ev[0].Steps != 14 {
		t.Fatalf("events %+v", ev)
	}
}

func TestStepsWithoutMotionAreIgnored(t *testing.T) {
	s := newSim()
	s.run(2, 0)
	s.t.IMULog("[IMU] id=3 steps=0", s.now)
	s.t.IMULog("[IMU] id=3 steps=22", s.now.Add(time.Second))
	st, ev := s.t.Snapshot(s.now)
	if st[0].Steps != 0 || st[0].Ignored != 22 || len(ev) != 0 {
		t.Fatalf("steps=%d ignored=%d events=%+v", st[0].Steps, st[0].Ignored, ev)
	}
}
