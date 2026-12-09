// Package rawdump пишет все пакеты датчиков без потерь вместе с тем, что излучалось.
//
// Формат .mrdump: строка "MRDUMP1\n", затем записи
// [int64 unix_ns][uint8 тип][uint32 длина][данные], всё little-endian.
// Тип 0 — UDP-пакет как пришёл, тип 1 — JSON-пометка о состоянии (излучение, подсказки).
// Тип 2 сервер не пишет: это готовый кадр в JSON (так scripts/jsonl_to_mrdump.py хранит старые jsonl-логи).
// Читалка: scripts/read_dump.py.
package rawdump

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	magic      = "MRDUMP1\n"
	typePacket = 0
	typeState  = 1
	stateEvery = 100 * time.Millisecond
	maxBytes   = 4 << 30 // ~10 ч с двумя датчиками; защита от забытого тумблера
)

// Status — что показать в интерфейсе.
type Status struct {
	Active bool    `json:"active"`
	File   string  `json:"file"`
	MB     float64 `json:"mb"`
	Sec    float64 `json:"sec"`
}

// Dumper — один текущий файл.
type Dumper struct {
	mu      sync.Mutex
	file    *os.File
	w       *bufio.Writer
	started time.Time
	size    int64
	checked time.Time
	flushed time.Time
	last    []byte

	// State возвращает пометку; она пишется при каждом изменении.
	State func(now time.Time) []byte
}

var Default = &Dumper{}

// Start открывает новый файл в dir.
func (d *Dumper) Start(dir string, now time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.file != nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(dir, "raw_"+now.Format("20060102_150405")+".mrdump"))
	if err != nil {
		return err
	}
	d.file, d.w = f, bufio.NewWriterSize(f, 1<<16)
	d.started, d.size, d.checked, d.last = now, int64(len(magic)), time.Time{}, nil
	d.w.WriteString(magic)
	d.state(now)
	log.Printf("[dump] %s", f.Name())
	return nil
}

// Stop дописывает и закрывает файл.
func (d *Dumper) Stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.close()
}

func (d *Dumper) close() {
	if d.file == nil {
		return
	}
	if err := d.w.Flush(); err != nil {
		log.Printf("[dump] %v", err)
	}
	d.file.Close()
	d.file, d.w = nil, nil
}

func (d *Dumper) record(kind byte, data []byte, now time.Time) {
	var h [13]byte
	binary.LittleEndian.PutUint64(h[0:], uint64(now.UnixNano()))
	h[8] = kind
	binary.LittleEndian.PutUint32(h[9:], uint32(len(data)))
	d.w.Write(h[:])
	if _, err := d.w.Write(data); err != nil { // ошибка bufio «залипает»
		log.Printf("[dump] write: %v", err)
		d.close()
		return
	}
	d.size += int64(len(h) + len(data))
}

func (d *Dumper) state(now time.Time) {
	if d.State == nil || now.Sub(d.checked) < stateEvery {
		return
	}
	d.checked = now
	if s := d.State(now); !bytes.Equal(s, d.last) {
		d.last = s
		d.record(typeState, s, now)
	}
}

// Packet записывает пакет, если дамп включён.
func (d *Dumper) Packet(p []byte, now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.file == nil {
		return
	}
	d.state(now)
	if d.file != nil {
		d.record(typePacket, p, now)
	}
	// раз в секунду на диск: при Ctrl+C теряется не больше этого
	if d.file != nil && now.Sub(d.flushed) >= time.Second {
		d.flushed = now
		d.w.Flush()
	}
	if d.size >= maxBytes {
		log.Printf("[dump] size limit reached")
		d.close()
	}
}

func (d *Dumper) Active() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.file != nil
}

func (d *Dumper) Status(now time.Time) Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.file == nil {
		return Status{}
	}
	return Status{Active: true, File: d.file.Name(), MB: float64(d.size) / 1e6, Sec: now.Sub(d.started).Seconds()}
}
