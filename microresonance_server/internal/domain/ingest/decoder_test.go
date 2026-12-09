package ingest

import (
	"encoding/binary"
	"testing"
)

func TestDecodeRawPacketLengths(t *testing.T) {
	for _, n := range []int{DspRawAdxlLen, DspRawPacketLen} {
		p := make([]byte, n)
		binary.LittleEndian.PutUint16(p, MagicDspRaw)
		p[2] = 3
		binary.LittleEndian.PutUint32(p[12:], DspRawSamples)
		binary.LittleEndian.PutUint16(p[16:], 16384)
		r, err := DecodeDspPacket(p)
		if err != nil {
			t.Fatalf("len %d: %v", n, err)
		}
		if r.SensorID != 3 || len(r.RawZ) != DspRawSamples || r.RawX[0] != 1 {
			t.Fatalf("len %d: bad decode", n)
		}
		if n == DspRawAdxlLen && (r.Emg != nil || r.LsmGyroX != nil) {
			t.Fatal("short packet must have no IMU/sEMG")
		}
	}
}
