package vision

import "math"

// OneEuroFilter implements the classic open-source 1€ Filter
// (Géry Casiez, Nicolas Roussel, Daniel Vogel — ACM CHI 2012):
// adaptive low-pass filtering that eliminates jitter during slow/static poses
// while eliminating lag during fast hand throws.
type OneEuroFilter struct {
	MinCutoff float64 // Hz — lower = smoother when still (typical: 1.2..2.0)
	Beta      float64 // speed coefficient — higher = less lag on fast moves (typical: 0.05..0.15)
	DCutoff   float64 // Hz — derivative smoothing cutoff (typical: 1.0)

	init bool
	x    float64
	dx   float64
}

// NewOneEuroFilter creates a configured 1€ Filter.
func NewOneEuroFilter(minCutoff, beta, dCutoff float64) *OneEuroFilter {
	if minCutoff <= 0 {
		minCutoff = 1.6
	}
	if dCutoff <= 0 {
		dCutoff = 1.0
	}
	return &OneEuroFilter{
		MinCutoff: minCutoff,
		Beta:      beta,
		DCutoff:   dCutoff,
	}
}

// Reset clears filter state (call when hand disappears or orientation changes).
func (f *OneEuroFilter) Reset() {
	f.init = false
	f.x = 0
	f.dx = 0
}

// Filter updates the filter with sample v and elapsed time dt (seconds).
func (f *OneEuroFilter) Filter(v, dt float64) float64 {
	if !f.init || dt <= 0 || dt > 0.5 {
		f.init = true
		f.x = v
		f.dx = 0
		return v
	}
	aD := euroAlpha(f.DCutoff, dt)
	dxRaw := (v - f.x) / dt
	f.dx = f.dx + aD*(dxRaw-f.dx)

	cutoff := f.MinCutoff + f.Beta*math.Abs(f.dx)
	a := euroAlpha(cutoff, dt)
	f.x = f.x + a*(v-f.x)
	return f.x
}

func euroAlpha(cutoff, dt float64) float64 {
	tau := 1.0 / (2.0 * math.Pi * cutoff)
	return 1.0 / (1.0 + tau/dt)
}
