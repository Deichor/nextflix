package lineclock

import "math"

// grid answers cheaply, for the many windows of tracks that have nothing to do with each other, that
// no offset can bring 8 of the 12 lines together with the track. Bit k says that a line may have a
// partner when it is moved into cell k or k+1; cells are as wide as bin and start at -gridPad.
type grid []uint64

const (
	gridReach = 90 // seconds, the reach of votes this stands in for
	gridCells = gridReach*10 + 4
	gridPad   = gridCells + 1
)

func cell(t float64) int { return int(math.Floor(t/bin)) + gridPad }

func newGrid(s []float64) grid {
	const slack = tol + 1e-6
	g := make(grid, cell(s[len(s)-1])/64+2)
	for _, t := range s {
		for k := cell(t-slack) - 1; k <= cell(t+slack); k++ {
			g[k/64] |= 1 << (k % 64)
		}
	}
	return g
}

func (g grid) mayAlign(w *[window]float64) bool {
	var word, shift [window]int
	for i, x := range w {
		k := cell(x) - gridCells
		word[i], shift[i] = k/64, k%64
	}
	for j := range (2*gridCells + 63) / 64 {
		var a, b, c, d uint64 // the digits of 64 binary counters, one per offset
		for i := range w {
			k := word[i] + j
			if k+1 >= len(g) {
				continue
			}
			v := g[k]>>shift[i] | g[k+1]<<(64-shift[i])
			a, v = a^v, a&v
			b, v = b^v, b&v
			c, v = c^v, c&v
			d |= v
		}
		if d != 0 {
			return true
		}
	}
	return false
}
