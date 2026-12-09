package probe

import (
	"strconv"
	"strings"
	"time"
)

// TxStatus — состояние излучателя из его строки [TX].
type TxStatus struct {
	AgeMs int64   `json:"ageMs"`
	Lock  bool    `json:"lock"`
	Rate  float64 `json:"rate"`
	ErrUs float64 `json:"errUs"`
	at    time.Time
}

func (a *Analyzer) TxLog(line string, now time.Time) {
	if !strings.HasPrefix(line, "[TX]") {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tx.at = now
	for _, f := range strings.Fields(line) {
		k, v, ok := strings.Cut(f, "=")
		if !ok {
			continue
		}
		switch k {
		case "lock":
			a.tx.Lock = v == "1"
		case "fs":
			a.tx.Rate, _ = strconv.ParseFloat(v, 64)
		case "err":
			a.tx.ErrUs, _ = strconv.ParseFloat(strings.TrimSuffix(v, "us"), 64)
		}
	}
}

func (a *Analyzer) Tx(now time.Time) TxStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.tx
	t.AgeMs = -1
	if !t.at.IsZero() {
		t.AgeMs = now.Sub(t.at).Milliseconds()
	}
	return t
}
