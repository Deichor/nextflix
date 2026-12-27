package lineclock

import (
	"math"
	"slices"
)

// Speeds a release can have against another: film, PAL and 24 fps transfers. Tried in this order.
var rates = func() [7]float64 {
	film, pal, ntsc := 23.976, 25., 1.001
	return [...]float64{1, pal / film, film / pal, pal / 24, 24 / pal, ntsc, 1 / ntsc}
}()

// same is how close two starts are when they are the same line.
const same = .15

// Moved is where one line of the subtitle starts on the file. At means nothing unless Proven.
type Moved struct {
	At     float64
	Proven bool
}

// Fitted is the result of Fit.
type Fitted struct {
	Lines  []Moved // one per line of the subtitle, in the order it was given
	Proven int     // how many of them are proven
	// Rate is the speed change; lengths of lines have to be multiplied by it.
	Rate float64
	// Share is the part of the subtitle whose pattern was found in the base, 0 when nothing fits.
	Share float64
}

type proofLine struct {
	t      float64 // at the new speed
	offset float64
	ok     bool
}

// proof finds the offset of every line of a against b. A line has one when it and the two lines on
// each side of it have partners in b at one offset that clearly beats every other offset.
func proof(a, b []float64) (lines []proofLine, rate, share float64) {
	const (
		window     = 16
		need       = window * .75
		gap        = window * .3
		reach      = 240
		side       = 2
		probe      = 32
		step       = 3
		sameOffset = .25
	)
	var h ballot
	certain := func(w []float64) (vote, bool) {
		v, ok := h.votes(w, b, reach)
		return v, ok && float64(v.n) >= need && float64(v.n-v.next) >= gap
	}
	x := make([]float64, len(a))
	for _, r := range rates {
		for i, t := range a {
			x[i] = t * r
		}
		found := false
		for i := 0; i+window <= len(x) && !found; i += probe {
			_, found = certain(x[i : i+window])
		}
		if !found {
			continue
		}
		got := make([][]float64, len(x))
		for i := 0; i+window <= len(x); i += step {
			v, ok := certain(x[i : i+window])
			if !ok {
				continue
			}
			var m [window]bool
			for k := range m {
				m[k] = math.Abs(near(b, x[i+k]+v.offset)) <= tol
			}
			for k := range m {
				g := m[k]
				for d := 1; d <= side && g; d++ {
					if k-d >= 0 {
						g = m[k-d]
					} else {
						g = i == 0
					}
					if k+d < window {
						g = g && m[k+d]
					} else {
						g = g && i+window >= len(x)
					}
				}
				if g {
					got[i+k] = append(got[i+k], v.offset)
				}
			}
		}
		p, n := make([]proofLine, len(x)), 0
		for k, t := range x {
			p[k].t = t
			if o := got[k]; len(o) > 0 && slices.Max(o)-slices.Min(o) < sameOffset {
				p[k].offset, p[k].ok = median(o), true
				n++
			}
		}
		s := float64(n) / float64(len(x))
		if lines == nil || s > share*1.05 {
			lines, rate, share = p, r, s
		}
		if r == 1 && s > .8 {
			break
		}
	}
	return lines, rate, share
}

// place moves the line that starts at t (already at the new speed). It is proven only when the lines
// right before and after it, and the line itself when p has it, are proven and agree. j is the first
// line of p not before t.
func place(p []proofLine, j int, t float64) (float64, bool) {
	const (
		agree    = .3
		farApart = 60 // neighbours further apart than this say nothing about what is between them
		edge     = 8
	)
	var before, self, after *proofLine
	if j > 0 {
		before = &p[j-1]
	}
	if j < len(p) && math.Abs(p[j].t-t) <= same {
		self = &p[j]
		j++
	}
	if j < len(p) {
		after = &p[j]
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, z := range []*proofLine{before, self, after} {
		if z == nil {
			continue
		}
		if !z.ok {
			return 0, false
		}
		lo, hi = min(lo, z.offset), max(hi, z.offset)
	}
	switch {
	case hi-lo > agree:
		return 0, false
	case self != nil:
		return t + self.offset, true
	case before == nil && after == nil:
		return 0, false
	case before == nil:
		return t + after.offset, math.Abs(after.t-t) <= edge
	case after == nil:
		return t + before.offset, math.Abs(before.t-t) <= edge
	case after.t-before.t > farApart:
		return 0, false
	}
	return t + (before.offset+after.offset)/2, true
}

// Fit moves the lines of a subtitle made for another cut of the film onto the file. base holds line
// starts of the file in the same language as sub: only two versions of the same translation share a
// line pattern. It knows nothing about the base, so the base must come from a confirmed skeleton or
// from a track that agrees with it. Lines are proven one by one; the others must not be shown.
func Fit(sub, base []float64) Fitted {
	in := sorted(sub)
	out := Fitted{Lines: make([]Moved, len(sub))}
	p, rate, share := proof(times(clean(in)), Clean(base))
	if p == nil {
		return out
	}
	out.Rate, out.Share = rate, share
	j := 0
	for _, x := range in {
		t := x.t * rate
		for j < len(p) && p[j].t < t-same {
			j++
		}
		if at, ok := place(p, j, t); ok {
			out.Lines[x.i] = Moved{at, true}
			out.Proven++
		}
	}
	return out
}

// OwnFit tells, line by line, whether a track really belongs to the file it is in: the stretch around
// the line starts together with the lines of another track of the file, and at no other offset nearly
// as well. share is the part of the lines that do.
func OwnFit(track []float64, others [][]float64) (ok []bool, share float64) {
	const (
		window = 12
		step   = 4
		need   = window * .5
		gap    = window * .25
		reach  = 240
	)
	in := sorted(track)
	kept := clean(in)
	s := times(kept)
	good := make([]bool, len(s))
	var h ballot
	for _, o := range others {
		b := Clean(o)
		bad, seen := make([]bool, len(s)), make([]bool, len(s))
		for i := 0; i < len(s) && len(s) >= window; i += step {
			a := min(i, len(s)-window)
			w := s[a : a+window]
			here := partners(w, b, 0, .25)
			v, _ := h.votes(w, b, reach)
			elsewhere := v.next
			if math.Abs(v.offset) > .6 {
				elsewhere = v.n
			}
			yes := float64(here) >= need && float64(here) >= float64(elsewhere)+gap
			for k := a; k < a+window; k++ {
				seen[k] = true
				bad[k] = bad[k] || !yes
			}
		}
		for k := range good {
			good[k] = good[k] || seen[k] && !bad[k]
		}
	}
	// A line that clean removed goes with the kept lines around it.
	ok = make([]bool, len(track))
	n, k := 0, 0
	for _, x := range in {
		for k < len(kept) && kept[k].t < x.t {
			k++
		}
		if k < len(kept) && kept[k].i == x.i {
			ok[x.i] = good[k]
		} else {
			ok[x.i] = len(kept) > 0 && (k == 0 || good[k-1]) && (k == len(kept) || good[k])
		}
		if ok[x.i] {
			n++
		}
	}
	if len(track) > 0 {
		share = float64(n) / float64(len(track))
	}
	return ok, share
}
