package subtitles

import (
	"math"
	"slices"
	"sort"

	"nextflix/internal/platform/lineclock"
	"nextflix/internal/platform/linewords"
)

// Placing the lines of one subtitle on the file by two independent proofs: the pattern of its line
// starts and its words. The pattern's bars were measured on 458 titles whose own Turkish track was
// damaged in 5 ways (no proven or carried line over 0.5 s off) and on 1,374 subtitles of other
// titles (not one line proven).
const (
	linesMinPattern   = 0.20 // share of the subtitle the pattern must find to speak at all
	linesPatternAlone = 0.97 // placed by the pattern alone: the words are not asked...
	linesPatternOwn   = 0.80 // ...when it proves this much itself; carried lines may have an error of their own
	linesMinPlaced    = 0.80 // of the lines, for the state "proven"; foreign subtitles reached 11 %
	linesAgree        = 0.35 // seconds the two proofs may differ on a line
	linesAgreeOther   = 1.0  // the same when one of them is another track's: its language splits lines elsewhere
	linesOtherMore    = 1.05 // another track must have this much more of the pattern than the base
	linesWordsOn      = 0.5  // share of the words' lines that start with one of the base, else they are another track's
	linesMaxConflicts = 0.05 // of the lines both speak about
	linesCarryShift   = 0.30 // two proven lines this close in shift carry the lines between them
	linesCarrySpan    = 120.0
	linesCarryEdge    = 60.0 // before the first and after the last proven line
	linesMinSpan      = 0.6  // of the file's dialogue the placed lines must span (half a film is no subtitle)
)

// lineBase is what a file's own tracks say about its lines (a usable lineFilm).
type lineBase struct {
	starts  []float64
	others  [][]float64 // lineFilm.Others
	english []float64   // starts of the file's own English track
	speech  []refWindow // heard of the file so far
	doubt   []lineclock.Span
	end     float64 // of the file, 0 unknown
}

type linePlacing struct {
	cues      []liveCue // shown, by start
	how       []byte    // of each (shownProven...)
	sure      int       // of them shownProven
	total     int
	unplaced  []int // indexes of the subtitle's cues, also those past the end
	likely    []int // the same of the shownLikely ones
	pastEnd   int
	conflicts int
	pattern   float64 // shares proven by each
	words     float64
	fit       syncFit // the shifts as offset segments, for the logs and other files of the same cut
	proven    bool
	other     bool // the words are not this file's: another episode or title
	why       string
}

func (p linePlacing) share() float64 {
	if p.total == 0 {
		return 0
	}
	return float64(p.sure) / float64(p.total)
}

// alone reports whether the pattern said enough: the words are not needed.
func (p linePlacing) alone() bool {
	return p.proven && p.share() >= linesPatternAlone && p.pattern >= linesPatternOwn
}

// placeLines places the cues on the file. words are the file's own lines in the subtitle's language
// (nil: not asked or none there); whole: they cover enough of the file to speak against a subtitle.
func placeLines(cues []liveCue, base lineBase, words []linewords.Line, whole bool) linePlacing {
	p := linePlacing{total: len(cues)}
	if len(cues) == 0 || len(base.starts) == 0 {
		p.why = "no lines"
		return p
	}
	order := make([]int, len(cues))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return cues[order[a]].start < cues[order[b]].start })
	starts := make([]float64, len(cues))
	for k, i := range order {
		starts[k] = cues[i].start
	}

	fit, track := patternFit(starts, base)
	p.pattern = fit.Share
	pattern := fit.Share >= linesMinPattern
	var by linewords.Result
	if len(words) > 0 {
		sub := make([]linewords.Line, len(cues))
		for k, i := range order {
			sub[k] = linewords.Line{Start: cues[i].start, End: cues[i].end, Text: plainText(cues[i].text)}
		}
		by = linewords.Place(sub, words)
		p.words = by.Share
		if by.Anchors == 0 && whole {
			p.other, p.why = true, "its words are not the file's"
			return p
		}
	}
	rate := by.Rate
	if pattern {
		rate = fit.Rate
	}
	if rate == 0 {
		p.why = "neither the pattern nor the words fit"
		return p
	}

	doubtful := func(t float64) bool {
		return slices.ContainsFunc(base.doubt, func(s lineclock.Span) bool { return t >= s.From && t <= s.To })
	}
	agree := linesAgree
	if track == nil && !wordsOnBase(words, base.starts) {
		track = base.starts // seen from the words the base is the other one
	}
	if track != nil {
		agree = linesAgreeOther
	}
	at := make([]float64, len(cues))
	state := make([]byte, len(cues))
	both := 0
	for k := range starts {
		a, b := pattern && fit.Lines[k].Proven, by.Anchors > 0 && by.Lines[k].State == linewords.Proven
		switch {
		case a && b:
			both++
			if math.Abs(fit.Lines[k].At-by.Lines[k].Start) > agree {
				p.conflicts++
				state[k] = lineConflict
				continue
			}
			at[k] = fit.Lines[k].At
		case a:
			at[k] = fit.Lines[k].At
		case b:
			at[k] = by.Lines[k].Start
		default:
			continue
		}
		if !doubtful(at[k]) {
			state[k] = lineAnchor
		}
	}
	if float64(p.conflicts) > linesMaxConflicts*float64(both) {
		p.why = "the pattern and the words disagree"
		return p
	}

	carryLines(starts, at, state, rate)

	var kept []int
	past, apart := make([]bool, len(cues)), make([]bool, len(cues)) // past the end; its words are in a line elsewhere
	for k := range order {
		placed := state[k] == lineAnchor || state[k] == lineCarried
		if placed && len(kept) > 0 {
			// Neighbours keep their order, lines that start together stay together
			prev := kept[len(kept)-1]
			if starts[k] == starts[prev] || at[k] < at[prev] {
				t := at[prev] + (starts[k]-starts[prev])*rate
				placed = math.Abs(t-at[k]) <= linesAgree
				at[k] = t
			}
		}
		switch {
		case placed && base.end > 0 && at[k] >= base.end:
			p.pastEnd++
			past[k] = true
		case !placed || at[k] < 0:
		default:
			kept = append(kept, k)
		}
	}
	p.fit = lineFit(kept, starts, at, rate, base.starts)
	if pattern && track != nil {
		p.fit = lineFit(kept, starts, at, rate, track)
	}
	{
		where, lines, fixed := make([]float64, len(kept)), make([]liveCue, len(kept)), make([]bool, len(kept))
		for n, k := range kept {
			where[n], lines[n], fixed[n] = at[k], cues[order[k]], pattern && fit.Lines[k].Proven || doubtful(at[k])
		}
		if !pattern {
			track = nil
		}
		var still []int
		for n, keep := range exactLines(where, lines, fixed, base.starts, track, words) {
			k := kept[n]
			if at[k] = where[n]; keep {
				still = append(still, k)
			} else {
				apart[k] = true
			}
		}
		kept = still
	}
	p.sure = len(kept)
	switch {
	case len(kept) == 0:
		p.why = "neither the pattern nor the words fit"
	case p.share() < linesMinPlaced:
		p.why = "too few lines placed"
	case at[kept[len(kept)-1]]-at[kept[0]] < linesMinSpan*(slices.Max(base.starts)-slices.Min(base.starts)):
		p.why = "it covers too little of the file"
	default:
		p.proven = true
	}
	how := make([]byte, len(cues))
	if p.proven {
		// Proven or not is said; now the lines without a proof of their own are shown too
		sub := make([]linewords.Line, len(cues))
		for k, i := range order {
			sub[k] = linewords.Line{Start: cues[i].start, End: cues[i].end, Text: plainText(cues[i].text)}
		}
		how = openLines(sub, at, kept, rate, openEvidence(base, track, sub, words))
		kept = kept[:0]
		for k := range order {
			switch end := base.end; {
			case past[k]:
			case end > 0 && at[k] >= end:
				p.pastEnd++
			case at[k] < 0 && at[k]+(sub[k].End-sub[k].Start)*rate < openShortest:
			default:
				at[k] = max(at[k], 0)
				switch {
				case apart[k]: // often the second half of a line of the file, and then in place
					how[k] = shownLikely
				case how[k] != shownProven && openCredit.MatchString(sub[k].Text):
					how[k] = shownCredit
				}
				kept = append(kept, k)
			}
		}
	}
	for n, k := range kept {
		c := cues[order[k]]
		length := c.end - c.start
		length = max(length, length*rate)
		if length <= 0 {
			length = lineNoLength
		}
		end := at[k] + length
		for _, j := range kept[n+1:] {
			if at[j] > at[k] {
				end = min(end, at[j])
				break
			}
		}
		p.cues, p.how = append(p.cues, liveCue{start: at[k], end: end, text: c.text}), append(p.how, how[k])
	}
	shown := map[int]bool{}
	for _, k := range kept {
		if shown[order[k]] = true; how[k] == shownLikely {
			p.likely = append(p.likely, order[k])
		}
	}
	for i := range cues {
		if !shown[i] {
			p.unplaced = append(p.unplaced, i)
		}
	}
	return p
}

const (
	lineOpen = iota
	lineAnchor
	lineCarried
	lineConflict
)

// carryLines gives the open lines around proven ones, the anchors, the shift of those.
func carryLines(starts, at []float64, state []byte, rate float64) {
	shift := func(k int) float64 { return at[k] - starts[k]*rate }
	put := func(from, to int, by float64, ok func(k int) bool) {
		for k := from; k < to; k++ {
			if state[k] == lineOpen && ok(k) {
				at[k], state[k] = starts[k]*rate+by, lineCarried
			}
		}
	}
	always := func(int) bool { return true }
	last := -1
	for k := range starts {
		if state[k] != lineAnchor {
			continue
		}
		if last < 0 {
			put(0, k, shift(k), func(i int) bool { return starts[k]-starts[i] <= linesCarryEdge })
		} else if a, b := shift(last), shift(k); math.Abs(a-b) <= linesCarryShift && starts[k]-starts[last] <= linesCarrySpan {
			put(last+1, k, (a+b)/2, always)
		}
		last = k
	}
	if last >= 0 {
		put(last+1, len(starts), shift(last), func(i int) bool { return starts[i]-starts[last] <= linesCarryEdge })
	}
}

func wordsOnBase(words []linewords.Line, base []float64) bool {
	starts := make([]float64, len(words))
	for i, w := range words {
		starts[i] = w.Start
	}
	slices.Sort(starts)
	base = slices.Clone(base)
	slices.Sort(base)
	return shareOn(starts, base, exactOn) >= linesWordsOn
}

// patternFit fits a subtitle on the base or, where more of it is found, on a track that is on its time: a
// translation has the lines of the track it was made from. track is that one, nil for the base.
func patternFit(starts []float64, base lineBase) (fit lineclock.Fitted, track []float64) {
	fit = lineclock.Fit(starts, base.starts)
	for _, o := range base.others {
		if fit.Share >= linesPatternAlone {
			break
		}
		if f := lineclock.Fit(starts, o); f.Share > fit.Share*linesOtherMore {
			fit, track = f, o
		}
	}
	return fit, track
}

const lineNoLength = 2.0 // seconds, for a cue whose own end is broken

// lineFit sums the placed lines up as offsets: a new segment where the shift leaves the one before. Between the
// last line on a shift and the first on the next it breaks where most open lines start with one of the track, at
// the longest pause of those places: that left 1 % of all lines over 1 s off instead of 4 %.
func lineFit(kept []int, starts, at []float64, rate float64, track []float64) syncFit {
	track = slices.Clone(track)
	slices.Sort(track)
	on := func(k int, shift float64) int {
		if t := starts[k]*rate + shift; math.Abs(track[nearestAt(track, t)]-t) <= exactOn {
			return 1
		}
		return 0
	}
	breakAt := func(last, next int, a, b float64) float64 {
		score, best, pause, at := 0, -1, 0.0, next
		for k := last + 1; k < next; k++ {
			score += on(k, b)
		}
		for k := last + 1; k <= next; k++ {
			if gap := starts[k] - starts[k-1]; score > best || score == best && gap > pause {
				best, pause, at = score, gap, k
			}
			score += on(k, a) - on(k, b)
		}
		return starts[at] * rate
	}
	last := -1
	f := syncFit{Scale: rate}
	var shifts []float64
	flush := func() {
		if n := len(f.Segments); n > 0 {
			f.Segments[n-1].Offset = median(shifts)
		}
		shifts = shifts[:0]
	}
	first := 0.0
	for _, k := range kept {
		u := starts[k] * rate
		s := at[k] - u
		if len(f.Segments) == 0 || math.Abs(s-first) > linesCarryShift {
			flush()
			from := 0.0
			if n := len(f.Segments); n > 0 {
				from = breakAt(last, k, f.Segments[n-1].Offset, s)
			}
			f.Segments = append(f.Segments, syncSegment{From: from})
			first = s
		}
		shifts, last = append(shifts, s), k
	}
	flush()
	return f
}
