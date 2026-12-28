package subtitles

import (
	"cmp"
	"math"
	"math/rand"
	"slices"
	"testing"

	"nextflix/internal/platform/linewords"
)

func exactInputs(film []liveCue) (base []float64, words []linewords.Line) {
	for _, l := range film {
		base = append(base, l.start)
		words = append(words, linewords.Line{Start: l.start, End: l.end, Text: l.text})
	}
	return base, words
}

func startsOf(cues []liveCue) []float64 {
	out := make([]float64, len(cues))
	for i, c := range cues {
		out[i] = c.start
	}
	return out
}

func TestHandTimedLinesTakeTheFilesTimes(t *testing.T) {
	film := filmLines(51)
	base, words := exactInputs(film)
	r := rand.New(rand.NewSource(1))
	sub := slices.Clone(film)
	for i := range sub {
		d := .1 + r.Float64()*.5
		sub[i].start, sub[i].end = sub[i].start+d, sub[i].end+d
	}
	at := startsOf(sub)
	keep := exactLines(at, sub, make([]bool, len(sub)), base, nil, words)
	exact := 0
	for i := range at {
		if !keep[i] {
			t.Errorf("line %d is gone", i)
		}
		if i > 0 && at[i] <= at[i-1] {
			t.Errorf("line %d is not after the one before", i)
		}
		if math.Abs(at[i]-film[i].start) < .001 {
			exact++
		}
	}
	if share := float64(exact) / float64(len(film)); share < .97 {
		t.Errorf("%.2f of the lines start with the file's", share)
	}
}

func TestExactLinesLeavesAlone(t *testing.T) {
	film := filmLines(52)
	base, words := exactInputs(film)
	same := func(name string, at []float64, cues []liveCue, fixed []bool, words []linewords.Line) {
		t.Helper()
		before := slices.Clone(at)
		if keep := exactLines(at, cues, fixed, base, nil, words); slices.Contains(keep, false) || !slices.Equal(at, before) {
			t.Errorf("%s: moved", name)
		}
	}
	// Made on the file's own times: where it starts elsewhere, that is meant
	own := slices.Clone(film)
	for i := range own {
		if i%7 == 0 {
			own[i].start += .6
		}
	}
	same("the file's own times", startsOf(own), own, make([]bool, len(own)), words)
	loose := movedCues(film, func(x float64) float64 { return x + .4 })
	same("no words", startsOf(loose), loose, make([]bool, len(loose)), nil)
	same("proven by the pattern", startsOf(loose), loose, slices.Repeat([]bool{true}, len(loose)), words)
}

// A translation with the lines of another track of the file has that track's times, which are as good as the base's.
func TestLinesOfAnotherTrackAreLeftAlone(t *testing.T) {
	film := filmLines(54)
	base, words := exactInputs(film)
	r := rand.New(rand.NewSource(2))
	other := slices.Clone(film)
	for i := range other {
		if i%3 == 0 {
			other[i].start += (.3 + r.Float64()*.4) * float64(1-2*r.Intn(2))
		}
	}
	slices.SortStableFunc(other, func(a, b liveCue) int { return cmp.Compare(a.start, b.start) })
	sub := movedCues(other, func(x float64) float64 { return x + 7 })
	off := func(b lineBase) (n int) {
		p := placeLines(sub, b, words, true)
		if !p.proven || len(p.cues) < len(sub)*98/100 {
			t.Fatalf("%d lines of %d placed: %s", len(p.cues), len(sub), p.why)
		}
		for _, c := range p.cues {
			if !slices.ContainsFunc(other, func(l liveCue) bool { return l.text == c.text && math.Abs(l.start-c.start) < .1 }) {
				n++
			}
		}
		return n
	}
	if n := off(lineBase{starts: base, others: [][]float64{startsOf(other)}, end: filmLength}); n > 0 {
		t.Errorf("%d lines are not at the track's times", n)
	}
	// Timed by hand, it matches no track: the base's times are taken
	hand := jittered(3, sub, .5)
	p := placeLines(hand, lineBase{starts: base, others: [][]float64{startsOf(other)}, end: filmLength}, words, true)
	on := 0
	for _, c := range p.cues {
		if slices.ContainsFunc(film, func(l liveCue) bool { return l.text == c.text && math.Abs(l.start-c.start) < .001 }) {
			on++
		}
	}
	if !p.proven || on < len(film)*85/100 {
		t.Errorf("%d of %d lines at the file's times, proven %v", on, len(film), p.proven)
	}
}

func TestExactLinesKeepsHalvesAndDropsTheLost(t *testing.T) {
	film := filmLines(53)
	base, words := exactInputs(film)
	var sub []liveCue
	var from []int
	for i, l := range film {
		l.start, l.end = l.start+.3, l.end+.3
		switch {
		case i == 200: // in two halves
			half := (l.start + l.end) / 2
			sub = append(sub, liveCue{l.start, half, l.text}, liveCue{half, l.end, l.text})
			from = append(from, i, i)
			continue
		case i == 300: // shown four lines late
			continue
		case i == 304:
			lost := film[300]
			sub, from = append(sub, liveCue{film[303].start + .75, film[303].start + 1.05, lost.text}), append(from, 300)
		}
		sub, from = append(sub, l), append(from, i)
	}
	at := startsOf(sub)
	before := slices.Clone(at)
	keep := exactLines(at, sub, make([]bool, len(sub)), base, nil, words)
	for k, i := range from {
		switch {
		case i == 300:
			if keep[k] {
				t.Errorf("the line far from its place is shown at %.2f", at[k])
			}
		case !keep[k]:
			t.Errorf("line %d is gone", i)
		case k > 0 && from[k-1] == i && i == 200:
			if at[k] != before[k] {
				t.Error("the second half moved")
			}
		}
	}
	for k := range at {
		if k > 0 && keep[k] && keep[k-1] && at[k] <= at[k-1] {
			t.Errorf("out of order at %d", k)
		}
	}
}
