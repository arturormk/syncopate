package engine

import "time"

const (
	historyLen = 600 // seconds of speed kept for the graph
	etaWindow  = 60  // seconds the ETA averages over
	etaMinimum = 8   // seconds needed before giving one
)

// meter turns a growing byte count, sampled once a second, into speeds.
type meter struct {
	last   int64
	raw    []float64 // bytes in each second
	Smooth []float64 // 3-second averages, for drawing
	Peak   float64
}

func (m *meter) sample(bytes int64, dt time.Duration) {
	v := float64(max(0, bytes-m.last)) / dt.Seconds()
	m.last = bytes
	m.raw = push(m.raw, v)
	avg := mean(m.raw, 3)
	m.Smooth = push(m.Smooth, avg)
	m.Peak = max(m.Peak, avg)
}

func push(s []float64, v float64) []float64 {
	if len(s) >= historyLen {
		copy(s, s[1:])
		s = s[:len(s)-1]
	}
	return append(s, v)
}

func mean(s []float64, n int) float64 {
	if len(s) > n {
		s = s[len(s)-n:]
	}
	if len(s) == 0 {
		return 0
	}
	var t float64
	for _, v := range s {
		t += v
	}
	return t / float64(len(s))
}

func (m *meter) speed() float64 { return mean(m.raw, 5) }

// eta estimates the time left, or returns false if there is no basis for it.
func (m *meter) eta(remaining int64) (time.Duration, bool) {
	v := mean(m.raw, etaWindow)
	if len(m.raw) < etaMinimum || v < 1 {
		return 0, false
	}
	s := float64(remaining) / v
	if s > 1e8 {
		return 0, false
	}
	return time.Duration(s * float64(time.Second)), true
}
