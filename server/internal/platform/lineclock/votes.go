package lineclock

import (
	"math"
	"slices"
	"sort"
)

const (
	tol = .12 // a line has a partner when one starts this close
	bin = .1
)

// near is the signed distance from y to the closest time in b, +Inf when b is empty.
func near(b []float64, y float64) float64 {
	return nearest(b, sort.SearchFloat64s(b, y), y)
}

// nearest is near when k, the first of b not before y, is known.
func nearest(b []float64, k int, y float64) float64 {
	r := math.Inf(1)
	if k > 0 {
		r = b[k-1] - y
	}
	if k < len(b) && math.Abs(b[k]-y) < math.Abs(r) {
		r = b[k] - y
	}
	return r
}

func median(a []float64) float64 {
	slices.Sort(a)
	return a[len(a)/2]
}

type vote struct {
	offset float64
	n      int // lines of the window with a partner at offset
	next   int // the same for the best offset more than half a second away
}

// ballot is the scratch space of votes. The judging of a file calls it hundreds of thousands of
// times, so it reuses its histogram and resets only the bins it filled.
type ballot struct {
	hist   []int32
	filled []int32
	near   []float64
}

// votes looks for the offset, up to reach seconds, at which most lines of the window w have a
// partner in b. Both are sorted. false when nothing is in reach.
func (h *ballot) votes(w, b []float64, reach float64) (vote, bool) {
	zero := int(reach/bin) + 3 // the bin of offset 0, with room for rounding and for both neighbours
	if len(h.hist) < 2*zero+1 {
		h.hist = make([]int32, 2*zero+1)
		h.filled = make([]int32, 2*zero+2)
	}
	hist, filled := h.hist, h.filled
	n, lo := 0, 0
	for i, x := range w {
		if i == 0 {
			lo = sort.SearchFloat64s(b, x-reach)
		}
		for lo < len(b) && b[lo] < x-reach {
			lo++
		}
		for _, y := range b[lo:] {
			if y > x+reach {
				break
			}
			k := int(math.Floor((y-x)/bin+.5)) + zero
			// Written so that the compiler needs no branch for it: half of them would be mispredicted.
			had := hist[k]
			filled[n] = int32(k)
			if had == 0 {
				n++
			}
			hist[k] = had + 1
		}
	}
	filled = filled[:n]
	if n == 0 {
		return vote{}, false
	}
	at := func(k int32) int32 { return hist[k-1] + hist[k] + hist[k+1] }
	best, top := int32(0), int32(0)
	for _, k := range filled {
		if v := at(k); v > best || v == best && k < top {
			best, top = v, k
		}
	}
	next := int32(0)
	for _, k := range filled {
		if k < top-5 || k > top+5 {
			next = max(next, at(k))
		}
	}
	for _, k := range filled {
		hist[k] = 0
	}
	c := float64(float64(int(top)-zero) * bin)
	h.near = append(h.near[:0], 0)
	distances(w, b, c, func(d float64) {
		if math.Abs(d) <= .16 {
			h.near = append(h.near, d)
		}
	})
	o := median(h.near) + c
	return vote{o, partners(w, b, o, tol), int(next)}, true
}

// partners counts the lines of w that start within d of a line of b once moved by o.
func partners(w, b []float64, o, d float64) int {
	n := 0
	distances(w, b, o, func(x float64) {
		if math.Abs(x) <= d {
			n++
		}
	})
	return n
}

// distances calls f with near(b, x+o) for every x of the sorted w.
func distances(w, b []float64, o float64, f func(float64)) {
	if len(w) == 0 {
		return
	}
	k := sort.SearchFloat64s(b, w[0]+o)
	for _, x := range w {
		y := x + o
		for k < len(b) && b[k] < y {
			k++
		}
		f(nearest(b, k, y))
	}
}
