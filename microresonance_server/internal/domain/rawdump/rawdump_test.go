package rawdump

import (
	"encoding/binary"
	"os"
	"testing"
	"time"
)

func TestEveryPacketAndStateChangeIsWritten(t *testing.T) {
	state := "a"
	d := &Dumper{State: func(time.Time) []byte { return []byte(state) }}
	now := time.Unix(1000, 0)
	if err := d.Start(t.TempDir(), now); err != nil {
		t.Fatal(err)
	}
	name := d.Status(now).File
	d.Packet([]byte{1, 2, 3}, now.Add(time.Millisecond))
	state = "b"
	d.Packet([]byte{4}, now.Add(time.Second))
	d.Stop()
	d.Packet([]byte{9}, now.Add(2*time.Second)) // после остановки не пишется

	b, err := os.ReadFile(name)
	if err != nil || string(b[:8]) != magic {
		t.Fatal(err)
	}
	var got []string
	for off := 8; off < len(b); {
		n := int(binary.LittleEndian.Uint32(b[off+9:]))
		got = append(got, string(rune('0'+b[off+8]))+string(b[off+13:off+13+n]))
		off += 13 + n
	}
	want := []string{"1a", "0\x01\x02\x03", "1b", "0\x04"}
	if len(got) != len(want) {
		t.Fatalf("records %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("record %d = %q, want %q", i, got[i], want[i])
		}
	}
}
