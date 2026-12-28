package subtitles

import (
	"math"
	"regexp"
	"slices"

	"nextflix/internal/platform/linewords"
)

// A line of a proven subtitle that has no proof of its own is shown all the same, at the shift of the proven lines
// around it. Where those have two shifts the subtitle breaks once between them. Where, is told by everything known
// of the file, weighed by how much each says about the lines whose place is known.

const (
	openSame     = 1.0  // seconds: two shifts this close leave a line between them at most half of that off
	openSure     = 0.95 // chance of the shift chosen from which on the evidence decides
	openSpan     = 300.0
	openGroup    = 7   // proven lines looked at for the shift on one side
	openWithin   = 0.6 // seconds between the shifts of lines of one group
	openShortest = 0.5 // seconds a line must be on the screen at the start of the file
	openScene    = 3   // lines a scene must have for a shift of its own
	openMost     = 0.8 // of them must speak for it
	openFar      = 4.0 // seconds it may be away
	openStep     = 0.05
	openBehind   = 0.3 // seconds a line may start before the one before it when the break is between them
)

// openCredit is a line a translator added: the file has none for it, so it says nothing of a break.
var openCredit = regexp.MustCompile(`(?i)çeviri\s*:|çeviren|altyaz[ıi]|[iİ]yi seyirler|https?:|www\.|\.(com|net|org)\b|\S@\S|\b\d+x\d+|\bsezon\b.*\bbölüm\b`)

// How a line shown by a placing got its time.
const (
	shownProven = iota // by the proof, or carried between two proven lines
	shownNear          // between proven lines whose shifts are nearly the same
	shownChosen        // on one of two shifts, by evidence
	shownLikely        // on the likelier one, or far from any proven line
	shownCredit        // a translator's own line, with its neighbours
)

// count is how many lines of a placing are shown that way.
func (p linePlacing) count(how byte) (n int) {
	for _, h := range p.how {
		if h == how {
			n++
		}
	}
	return n
}

// lineEvidence is what is known of the file where a line would stand.
type lineEvidence struct {
	tracks [][]float64 // sorted starts
	like   *linewords.Likeness
	speech []refWindow
}

func openEvidence(base lineBase, track []float64, sub, words []linewords.Line) lineEvidence {
	e := lineEvidence{speech: base.speech}
	first := base.starts
	if track != nil {
		first = track
	}
	var rest []float64
	for _, o := range append([][]float64{base.starts, base.english}, base.others...) {
		rest = append(rest, o...)
	}
	for _, t := range [][]float64{first, rest} {
		t = slices.Clone(t)
		slices.Sort(t)
		e.tracks = append(e.tracks, t)
	}
	if len(words) > 0 {
		e.like = linewords.NewLikeness(sub, words)
	}
	return e
}

var (
	openStarts = []float64{0.06, 0.12, 0.2, 0.35, 0.6}
	openWords  = []float64{0, 0.001, 0.15, 0.3, 0.45, 0.6}
	openOff    = []float64{0.2, 0.5, 1, 1.5, 2.5}
	openHeard  = []float64{-0.5, -0.25, -0.05, 0.15, 0.35, 0.6, openReach}
)

const (
	openReach = 1.0 // seconds around a line where speech may begin
	openQuiet = syncRate / 10
	openAlike = 0.3 // likeness from which on the start of the line alike counts
)

const (
	openBins    = 8
	openSources = 5
)

// signs are what each source says of line i standing at start..end, as bins; -1: nothing.
func (e lineEvidence) signs(i int, start, end float64) []int {
	bin := func(v float64, edges []float64) int {
		n := 0
		for n < len(edges) && v >= edges[n] {
			n++
		}
		return n
	}
	var out []int
	for _, t := range e.tracks {
		out = append(out, bin(math.Abs(t[nearestAt(t, start)]-start), openStarts))
	}
	words, off := -1, -1
	if e.like != nil {
		like, d := e.like.At(i, start, end)
		if words = bin(like, openWords); like >= openAlike {
			off = bin(math.Abs(d), openOff)
		}
	}
	return append(out, words, off, e.heard(start))
}

// heard is how long after start somebody begins to speak; -1 where nothing was heard.
func (e lineEvidence) heard(start float64) int {
	for _, w := range e.speech {
		if start < w.Start+openReach || start > w.end()-openReach {
			continue
		}
		at, best := int((start-w.Start)*syncRate), math.Inf(1)
		quiet := 0
		for i := at - int(openReach*syncRate); i < at+int(openReach*syncRate); i++ {
			if w.Speech[i] == 0 {
				quiet++
				continue
			}
			if d := float64(i-at) / syncRate; quiet >= openQuiet && math.Abs(d) < math.Abs(best) {
				best = d
			}
			quiet = 0
		}
		for n, edge := range openHeard {
			if best < edge {
				return n
			}
		}
		return len(openHeard)
	}
	return -1
}

// openLines gives the lines without a proof a place, in at, from the kept ones: the proven. It returns how each got
// its own.
func openLines(sub []linewords.Line, at []float64, kept []int, rate float64, e lineEvidence) (how []byte) {
	starts, lengths := make([]float64, len(sub)), make([]float64, len(sub))
	for k, l := range sub {
		starts[k], lengths[k] = l.Start, max(l.End-l.Start, 0)
	}
	how = make([]byte, len(starts))
	if len(kept) == 0 {
		return how
	}
	shift := func(k int) float64 { return at[k] - starts[k]*rate }
	// side is the shift of the proven lines from kept[n] on in one direction
	var side func(n, step int, again bool) float64
	side = func(n, step int, again bool) float64 {
		s := shift(kept[n])
		var group []float64
		m := n
		for ; m >= 0 && m < len(kept) && len(group) < openGroup && math.Abs(shift(kept[m])-s) <= openWithin; m += step {
			group = append(group, shift(kept[m]))
		}
		if len(group) == 1 && again && m >= 0 && m < len(kept) { // one line of its own
			if o := side(m, step, false); m+2*step >= 0 && m+2*step < len(kept) &&
				math.Abs(shift(kept[m+step])-o) <= openWithin && math.Abs(shift(kept[m+2*step])-o) <= openWithin {
				return o
			}
		}
		return median(group)
	}
	fit := e.learned(starts, lengths, kept, rate, func(n int) float64 { return side(n, -1, true) })

	for n := -1; n < len(kept); n++ {
		from, to := 0, len(starts)
		if n >= 0 {
			from = kept[n] + 1
		}
		if n+1 < len(kept) {
			to = kept[n+1]
		}
		if from >= to {
			continue
		}
		if n < 0 || n+1 == len(kept) {
			s := 0.0
			if n < 0 {
				s = side(0, 1, true)
			} else {
				s = side(n, -1, true)
			}
			for k := from; k < to; k++ {
				at[k], how[k] = starts[k]*rate+s, shownLikely
			}
			continue
		}
		says := func(k int, s float64) float64 {
			if openCredit.MatchString(sub[k].Text) {
				return 0
			}
			return fit(k, s)
		}
		// stand puts the lines i..j on a shift. A scene between two cuts can have one of its own: then they fit neither
		// side, and the file may tell theirs.
		stand := func(i, j int, s float64, as byte) {
			if i >= j {
				return
			}
			sum := func(s float64) (v float64) {
				for k := i; k < j; k++ {
					v += says(k, s)
				}
				return v
			}
			here := sum(s)
			if here < openFits {
				as = shownLikely
				if j-i >= openScene {
					best, most := s, here+openFree
					for d := -openFar; d <= openFar; d += openStep {
						if math.Abs(d) < openSame {
							continue
						}
						own := 0
						for k := i; k < j; k++ {
							if says(k, s+d) > 0 {
								own++
							}
						}
						if v := sum(s + d); v > most && float64(own) >= openMost*float64(j-i) {
							best, most = s+d, v
						}
					}
					s = best
				}
			}
			for k := i; k < j; k++ {
				at[k], how[k] = starts[k]*rate+s, max(how[k], as)
			}
		}
		a, b := side(n, -1, true), side(n+1, 1, true)
		if math.Abs(a-b) <= openSame {
			as := byte(shownNear)
			if starts[to]-starts[from-1] > openSpan {
				as = shownLikely
			}
			stand(from, to, (a+b)/2, as)
			continue
		}
		cut, on := breakBetween(starts, lengths, from, to, a, b, rate, func(k int) float64 {
			return says(k, a) - says(k, b)
		})
		for k := from; k < to; k++ {
			p := on[k-from]
			if k >= cut {
				p = 1 - p
			}
			if how[k] = shownChosen; p < openSure {
				how[k] = shownLikely
			}
		}
		stand(from, cut, a, shownChosen)
		stand(cut, to, b, shownChosen)
	}
	// In order, and never past the proven line that follows
	next := math.Inf(1)
	for k := len(starts) - 1; k >= 0; k-- {
		if how[k] == shownProven && slices.Contains(kept, k) {
			next = at[k]
			continue
		}
		at[k] = min(at[k], next)
		next = at[k]
	}
	prev := math.Inf(-1)
	for k := range starts {
		if how[k] == shownProven && slices.Contains(kept, k) {
			prev = at[k]
			continue
		}
		at[k] = max(at[k], prev)
		prev = at[k]
	}
	return how
}

// breakBetween finds the first line on shift b of the open lines from..to, and the chance of each to be on a. favour
// says how much the evidence prefers a for a line.
func breakBetween(starts, lengths []float64, from, to int, a, b, rate float64, favour func(k int) float64) (cut int, onA []float64) {
	n := to - from
	score := make([]float64, n+1) // of a break before line from+j
	sum := 0.0
	for j := 0; j <= n; j++ {
		k := from + j
		pause := max(0, starts[k]-starts[k-1]-lengths[k-1]) * rate
		score[j] = sum + openPause*math.Log(pause+0.1)
		if over := a - b - pause - openBehind; over > 0 { // the line before it would still be on the screen
			score[j] -= openOver * over
		}
		if j < n {
			sum += favour(k)
		}
	}
	best := slices.Max(score)
	total := 0.0
	for j := range score {
		if score[j] == best && cut == 0 {
			cut = from + j
		}
		score[j] = math.Exp(score[j] - best)
		total += score[j]
	}
	onA = make([]float64, n)
	left := total
	for j := range onA {
		left -= score[j]
		onA[j] = min(1, max(0, left/total))
	}
	return cut, onA
}

var (
	openFits  = 3.0  // evidence (log odds) that lines are in place, against anywhere else
	openFree  = 12.0 // more evidence another shift needs than the shifts around the lines
	openPause = 1.0
	openOver  = 3.0
	openTrust = 0.8
)

// learned weighs every source by the lines whose place is known: how often it says what it says where they are, and
// a second or more away. The result tells how much the evidence is for a line at a shift.
func (e lineEvidence) learned(starts, lengths []float64, kept []int, rate float64, shift func(n int) float64) func(k int, s float64) float64 {
	var right, wrong [openSources][openBins]float64
	add := func(to *[openSources][openBins]float64, signs []int) {
		for s, v := range signs {
			if v >= 0 {
				to[s][v]++
			}
		}
	}
	for n, k := range kept {
		t := starts[k]*rate + shift(n)
		add(&right, e.signs(k, t, t+lengths[k]*rate))
		for _, d := range []float64{-3.7, -2.9, -2.1, -1.3, 1.3, 2.1, 2.9, 3.7} {
			add(&wrong, e.signs(k, t+d, t+d+lengths[k]*rate))
		}
	}
	var weight [openSources][openBins]float64
	for s := range weight {
		r, w := 0.0, 0.0
		for v := range weight[s] {
			r, w = r+right[s][v], w+wrong[s][v]+1
		}
		for v := range weight[s] {
			usual := (wrong[s][v] + 1) / w
			weight[s][v] = math.Log((right[s][v]/usual + openBins) / (r + openBins)) // 0 with nothing to learn from
		}
	}
	return func(k int, s float64) float64 {
		sum, t := 0.0, starts[k]*rate+s
		for n, v := range e.signs(k, t, t+lengths[k]*rate) {
			if v >= 0 {
				sum += weight[n][v]
			}
		}
		return sum * openTrust
	}
}
