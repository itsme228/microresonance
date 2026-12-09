package signal

import (
	"os"
	"testing"
	"time"
)

func TestPhysioRecordingToggle(t *testing.T) {
	physioDir = t.TempDir()
	files := func() []os.DirEntry { e, _ := os.ReadDir(physioDir); return e }

	LogPhysioMetrics(PhysioMetricsDump{})
	time.Sleep(20 * time.Millisecond)
	if IsPhysioRecording() || len(files()) != 0 {
		t.Fatal("recording must be off by default")
	}
	SetPhysioRecording(true)
	LogPhysioMetrics(PhysioMetricsDump{SensorID: 3})
	LogPhysioMetrics(PhysioMetricsDump{SensorID: 4})
	time.Sleep(50 * time.Millisecond)
	SetPhysioRecording(false)
	f := files()
	if len(f) != 2 {
		t.Fatalf("want one file per sensor, got %d", len(f))
	}
	for _, e := range f {
		if i, _ := e.Info(); i.Size() == 0 {
			t.Fatal("nothing written")
		}
	}
}
