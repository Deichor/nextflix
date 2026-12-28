// Package lineclock finds out when the lines of a film are spoken, from the subtitle tracks of the
// file being played.
//
// One track can be made for another cut or be shifted, so a track is trusted only when tracks of
// other languages start their lines together with it all the way through (Build). Fit moves a
// subtitle that was made for another cut onto such times.
package lineclock

import (
	"math"
	"runtime"
	"slices"
	"sync"
)

// State says how far a Skeleton can be trusted. Only Confirmed may be used as the time base.
type State int

const (
	// Empty: the file has no track that follows the whole film.
	Empty State = iota
	// Refused: there are enough tracks to tell, and they do not agree.
	Refused
	// Unconfirmed: the file has one such track, or two. A stretch counts as confirmed when two other
	// tracks agree with it, so nothing in this file can confirm the base: it needs a proof from
	// outside the file.
	Unconfirmed
	// Confirmed: the tracks agree on the base.
	Confirmed
)

func (s State) String() string {
	switch s {
	case Empty:
		return "empty"
	case Refused:
		return "refused"
	case Unconfirmed:
		return "unconfirmed"
	case Confirmed:
		return "confirmed"
	}
	return "unknown"
}

// Line is a moment at which a line starts.
type Line struct {
	At    float64 // seconds
	Track int     // Track.Number it comes from
	Index int     // position in that track's Starts
	Doubt bool    // the tracks contradict each other here: do not show a line at this time
}

// Span is a stretch from its first to its last line, in seconds.
type Span struct{ From, To float64 }

// Skeleton is the time base of a file.
type Skeleton struct {
	State State

	// At most one of the three is set, so that times nobody confirmed cannot be taken for a base.
	Lines    []Line // Confirmed: the base and what the text tracks that agree with it have on top
	Pictures []Line // Confirmed, but the file has no text track: when pictures appear; the index can list them going as well
	Unproven []Line // Unconfirmed: the base's lines, text or pictures

	Doubt []Span // the stretches in doubt of whichever is set

	// How the base was judged; set in every state but Empty.
	Base      int     // Track.Number of the base
	Lang      string  // its language, two letters
	Text      bool    // it is a text track
	BaseLines int     // its lines, signs and doubled lines left out
	Voters    int     // other tracks that had a vote
	Seen      float64 // share of the base at least two voters agree with
	Seconded  float64 // share at least one voter agrees with; all there is to go by when Unconfirmed
	Doubtful  float64 // share of the base's lines in doubt
	Agree     []int   // Track.Numbers of the voters that agree and never object
	OnTime    []int   // ...of those that never object and are on the base's time all through the film; they may split its lines another way
}

const (
	window = 12 // lines judged at a time
	step   = 6

	minSeen  = .6
	maxDoubt = .05

	onTimeSeen = 3  // stretches a track must agree with the base in, spread over...
	onTimeSpan = .6 // ...this share of the film, to be on its time...
	onTimeOff  = .2 // ...with no more than this many seconds between them, in the middle of...
	onTimeMid  = 5  // ...this many stretches in a row

	// maxWork, in lines times voters, ends the search on files made to keep it busy. The heaviest of
	// 1,700 real files has 15 million.
	maxWork = 30_000_000
)

type objection struct {
	lang   string
	offset float64
}

type verdict struct {
	base           *voice
	ok             bool
	score          float64
	seen, seconded float64
	doubtful       float64
	contested      float64 // share of the base at least one voter objects to
	voters         int
	doubt          []bool
	agree, onTime  []*voice
}

// judge lets the voters judge q, stretch by stretch.
func judge(q *voice, voters []*voice) verdict {
	const (
		need    = window * .6
		gap     = window * .25
		aligned = .6
		sameOff = .5
	)
	stretches := (len(q.s) + step - 1) / step
	yes, no := make([]int, stretches), make([][]objection, stretches)
	var h ballot
	r := verdict{base: q, doubt: make([]bool, len(q.s))}
	for _, o := range voters {
		if o == q {
			continue
		}
		r.voters++
		agreed, objected, first, last := 0, 0, 0, 0
		var offsets []float64
		for g := range stretches {
			s := min(g*step, len(q.s)-window)
			w := q.s[s : s+window]
			if !o.grid.mayAlign((*[window]float64)(w)) {
				continue
			}
			v, ok := h.votes(w, o.s, gridReach)
			switch {
			case !ok || float64(v.n) < need || float64(v.n-v.next) < gap:
			case math.Abs(v.offset) <= aligned:
				yes[g]++
				if agreed++; agreed == 1 {
					first = g
				}
				last = g
				offsets = append(offsets, v.offset)
			default:
				no[g] = append(no[g], objection{o.lang, v.offset})
				objected++
			}
		}
		if objected > 0 {
			continue
		}
		if float64(agreed) >= float64(stretches)*.3 {
			r.agree = append(r.agree, o)
		}
		if agreed >= onTimeSeen && float64(last-first) >= float64(stretches)*onTimeSpan && steady(offsets) {
			r.onTime = append(r.onTime, o)
		}
	}
	// One track can be wrong by itself; two languages that name the same other offset are not.
	bad := make([]bool, stretches)
	for g, l := range no {
		for i, a := range l {
			bad[g] = bad[g] || slices.ContainsFunc(l[i+1:], func(b objection) bool {
				return a.lang != b.lang && math.Abs(a.offset-b.offset) <= sameOff
			})
		}
	}
	count := func(f func(g int) bool) float64 {
		n := 0
		for g := range stretches {
			if f(g) {
				n++
			}
		}
		return float64(n) / float64(stretches)
	}
	r.seen = count(func(g int) bool { return yes[g] > 1 })
	r.seconded = count(func(g int) bool { return yes[g] > 0 })
	r.contested = count(func(g int) bool { return len(no[g]) > 0 })
	n := 0
	for i := range r.doubt {
		g := i / step
		r.doubt[i] = bad[g] || g > 0 && bad[g-1] || g+1 < stretches && bad[g+1]
		if r.doubt[i] {
			n++
		}
	}
	r.doubtful = float64(n) / float64(len(q.s))
	r.ok = r.seen >= minSeen && r.doubtful <= maxDoubt
	r.score = r.seen - 3*r.doubtful
	if r.ok {
		r.score++
	}
	return r
}

// steady reports whether a track with these offsets, stretch after stretch, stays on the base's time.
func steady(offsets []float64) bool {
	n := min(onTimeMid, len(offsets))
	for i := range len(offsets) - n + 1 {
		if math.Abs(median(slices.Clone(offsets[i:i+n]))) > onTimeOff {
			return false
		}
	}
	return true
}

// pick judges the candidates, English and long ones first, and takes the best. One text and one
// picture track per language have a vote: a second one is usually a copy.
func pick(candidates, all []*voice) verdict {
	var voters []*voice
	for _, v := range all {
		if !slices.ContainsFunc(voters, func(o *voice) bool { return o.lang == v.lang && o.text == v.text }) {
			v.grid = newGrid(v.s)
			voters = append(voters, v)
		}
	}
	candidates = slices.Clone(candidates)
	slices.SortStableFunc(candidates, func(a, b *voice) int {
		if en := a.lang == "en"; en != (b.lang == "en") {
			if en {
				return -1
			}
			return 1
		}
		return len(b.s) - len(a.s)
	})
	enough := func(r verdict) bool { return r.ok && r.seen >= .9 && r.doubtful == 0 }
	// Nearly always the first candidate settles it.
	best := judge(candidates[0], voters)
	work := len(voters) * len(candidates[0].s)
	for rest := candidates[1:]; len(rest) > 0 && !enough(best) && work < maxWork; {
		some := rest[:min(len(rest), runtime.GOMAXPROCS(0), 8)]
		rest = rest[len(some):]
		verdicts := make([]verdict, len(some))
		var wg sync.WaitGroup
		for i, q := range some {
			work += len(voters) * len(q.s)
			wg.Go(func() { verdicts[i] = judge(q, voters) })
		}
		wg.Wait()
		for _, r := range verdicts {
			if r.score > best.score {
				best = r
			}
			if enough(r) {
				return best
			}
		}
	}
	return best
}

// Build makes the skeleton of a file from its subtitle tracks (other tracks must not be passed).
// Tracks in the languages of exclude, two letters each, get no say: a track that is to be checked
// against the skeleton must not have helped to make it.
func Build(tracks []Track, exclude ...string) Skeleton {
	all := voices(tracks, exclude)
	if len(all) == 0 {
		return Skeleton{}
	}
	text := slices.DeleteFunc(slices.Clone(all), func(v *voice) bool { return !v.text })
	candidates := text
	if len(text) == 0 {
		candidates = all
	}
	b := pick(candidates, all)
	s := Skeleton{
		Base: b.base.number, Lang: b.base.lang, Text: b.base.text, BaseLines: len(b.base.s),
		Voters: b.voters, Seen: b.seen, Seconded: b.seconded, Doubtful: b.doubtful,
	}
	for _, v := range b.agree {
		s.Agree = append(s.Agree, v.number)
	}
	for _, v := range b.onTime {
		s.OnTime = append(s.OnTime, v.number)
	}
	lines := make([]Line, len(b.base.marks))
	for i, m := range b.base.marks {
		lines[i] = Line{m.t, b.base.number, m.i, b.doubt[i]}
	}
	switch {
	case b.ok && b.base.text:
		s.State = Confirmed
		s.Lines = union(lines, b.agree)
		s.Doubt = spans(s.Lines)
	case b.ok:
		s.State = Confirmed
		s.Pictures = lines
		s.Doubt = spans(lines)
	case b.voters < 2 && b.contested <= maxDoubt:
		s.State = Unconfirmed
		s.Unproven = lines
	default:
		s.State = Refused
	}
	return s
}

// union adds the lines of the agreeing text tracks that start at moments the base has nothing for.
func union(lines []Line, agree []*voice) []Line {
	const apart = 2
	agree = slices.DeleteFunc(slices.Clone(agree), func(v *voice) bool { return !v.text })
	slices.SortStableFunc(agree, func(a, b *voice) int { return len(b.s) - len(a.s) })
	for _, v := range agree {
		have := make([]float64, len(lines))
		for i, l := range lines {
			have[i] = l.At
		}
		merged, k := make([]Line, 0, len(lines)), 0
		for _, m := range v.marks {
			if math.Abs(near(have, m.t)) <= apart {
				continue
			}
			for k < len(lines) && lines[k].At < m.t {
				merged = append(merged, lines[k])
				k++
			}
			doubt := k > 0 && lines[k-1].Doubt || k < len(lines) && lines[k].Doubt
			merged = append(merged, Line{m.t, v.number, m.i, doubt})
		}
		lines = append(merged, lines[k:]...)
	}
	return lines
}

func spans(lines []Line) []Span {
	var out []Span
	open := false
	for _, l := range lines {
		switch {
		case l.Doubt && open:
			out[len(out)-1].To = l.At
		case l.Doubt:
			out = append(out, Span{l.At, l.At})
		}
		open = l.Doubt
	}
	return out
}
