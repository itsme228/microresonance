package probe

import (
	"math"
	"math/cmplx"
)

func fft(a []complex128) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j |= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for l := 2; l <= n; l <<= 1 {
		wl := cmplx.Exp(complex(0, -2*math.Pi/float64(l)))
		for i := 0; i < n; i += l {
			w := complex(1, 0)
			for j := 0; j < l/2; j++ {
				u, v := a[i+j], a[i+j+l/2]*w
				a[i+j], a[i+j+l/2] = u+v, u-v
				w *= wl
			}
		}
	}
}

// Spectrum — амплитудный спектр (g, по трём осям) последних ~1 с до maxHz.
func (a *Analyzer) Spectrum(id uint8, maxHz float64) (binHz float64, amp []float64) {
	a.mu.Lock()
	s := a.sensors[id]
	if s == nil || len(s.raw[0]) < rawLen {
		a.mu.Unlock()
		return 0, []float64{}
	}
	var raw [3][]float64
	for ax := range raw {
		raw[ax] = append([]float64(nil), s.raw[ax]...)
	}
	rate := s.rate
	a.mu.Unlock()

	binHz = rate / rawLen
	bins := min(int(maxHz/binHz)+1, rawLen/2)
	pow := make([]float64, bins)
	buf := make([]complex128, rawLen)
	for ax := range raw {
		m := 0.0
		for _, v := range raw[ax] {
			m += v / rawLen
		}
		for i, v := range raw[ax] {
			w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/rawLen)
			buf[i] = complex((v-m)*w, 0)
		}
		fft(buf)
		for i := range pow {
			g := cmplx.Abs(buf[i]) * 4 / rawLen
			pow[i] += g * g
		}
	}
	for i := range pow {
		pow[i] = math.Sqrt(pow[i])
	}
	return binHz, pow
}
