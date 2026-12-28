package subtitles

import (
	"math"
	"slices"

	"nextflix/internal/platform/linewords"
)

// A subtitle timed by hand has an error of its own on every line, which the shift of its neighbours
// keeps. Where it is known which line of the file a line says, it starts with that one. Subtitles made
// on the file's own times are left alone: where such a line starts elsewhere, its translator meant it to.

const (
	exactOn    = 0.12 // seconds between a line and the one it says when both have the file's time
	exactOwn   = 0.75 // share of such lines, of those within exactLost: the subtitle has the file's times
	exactKnown = 10   // lines needed to tell
	exactTaken = 0.2  // seconds around a line of the file in which another one shown takes it
	exactRoom  = 0.3  // a line is moved only where it stays this long
	exactSame  = 0.8  // likeness of a line that is that one and no more: two lines made one have less
	exactLost  = 1.0  // seconds: a line this far from the one it says has no proof there
	exactReach = 0.7  // a line without known words belongs to the only free line of the file within this
)

// exactLines moves the placed lines (their file times are at, in order) to the starts of the file's lines
// they say. fixed ones stay. It returns which are proven there: one that says a line far from its place, and
// cannot be moved there, is not.
func exactLines(at []float64, cues []liveCue, fixed []bool, base, track []float64, words []linewords.Line) []bool {
	keep := slices.Repeat([]bool{true}, len(at))
	if len(base) == 0 || len(words) == 0 {
		return keep
	}
	base = slices.Clone(base)
	slices.Sort(base)
	onLine := func(t float64) (float64, bool) {
		b := base[nearestAt(base, t)]
		return b, math.Abs(b-t) <= linesAgree
	}
	onTrack := func(t float64) bool { return len(track) > 0 && math.Abs(track[nearestAt(track, t)]-t) <= exactOn }
	sub, done := make([]linewords.Line, len(at)), slices.Clone(fixed)
	for i, t := range at {
		sub[i] = linewords.Line{Start: t, End: t + cues[i].end - cues[i].start, Text: plainText(cues[i].text)}
		done[i] = done[i] || i > 0 && t == at[i-1] || i+1 < len(at) && t == at[i+1]
	}
	said := linewords.Said(sub, words)
	want, sure := make([]float64, len(at)), make([]bool, len(at)) // the start of the line it says
	known, right := 0, 0
	for i, m := range said {
		if m.File < 0 || done[i] {
			continue
		}
		want[i], sure[i] = words[m.File].Start, true
		if b, ok := onLine(want[i]); ok {
			want[i] = b
		}
		if d := math.Abs(want[i] - at[i]); d <= exactLost {
			if known++; d <= exactOn || onTrack(at[i]) {
				right++
			}
		}
		// The second half of a line it splits stays where it is
		sure[i] = i == 0 || said[i-1].File != m.File
	}
	if known < exactKnown || float64(right) >= exactOwn*float64(known) {
		return keep
	}

	for i, t := range at {
		if onTrack(t) {
			done[i], sure[i] = true, false
		}
	}
	next := func(i, step int) int { // the line shown before or after i, -1 without one
		for i += step; i >= 0 && i < len(at); i += step {
			if keep[i] {
				return i
			}
		}
		return -1
	}
	fits := func(i int, t float64) bool {
		a, b := next(i, -1), next(i, 1)
		return (a < 0 || t >= at[a]+exactRoom) && (b < 0 || t <= at[b]-exactRoom)
	}
	near := func(i int, t float64) bool { return i >= 0 && math.Abs(at[i]-t) <= linesAgree }
	// both reports whether line i can also say a line before the one it was matched with
	both := func(i int) bool {
		return said[i].Score < exactSame && slices.ContainsFunc(words, func(l linewords.Line) bool {
			return l.Start >= at[i]-exactLost && l.Start < want[i]-exactRoom && !near(next(i, -1), l.Start)
		})
	}
	// begins: it stands on a line of the file it shares words with, and the far one it is more like is its second half
	begins := func(i int) bool {
		if math.Abs(want[i]-at[i]) <= exactLost {
			return false
		}
		mine := linewords.Stems(sub[i].Text)
		return slices.ContainsFunc(words, func(l linewords.Line) bool {
			return math.Abs(l.Start-at[i]) <= linesAgree && slices.ContainsFunc(linewords.Stems(l.Text), func(w string) bool { return slices.Contains(mine, w) })
		})
	}
	// split: it is in place, on a line of the file whose words it shares with the one it was matched with
	split := func(i int) (on, turned bool) {
		b, ok := onLine(at[i])
		// Two lines whose halves another language says the other way round are both in place
		return ok && b != want[i], near(next(i, -1), want[i]) || near(next(i, 1), want[i])
	}
	move := func() {
		for again := true; again; { // a line may have to wait until the next one has moved on
			again = false
			for i := range at {
				if !sure[i] || !keep[i] || !fits(i, want[i]) || begins(i) {
					continue
				}
				if on, turned := split(i); !both(i) && !(on && (turned || said[i].Score < exactSame)) {
					at[i], done[i], sure[i], again = want[i], true, false, true
				}
			}
		}
	}
	move()
	for i := range at {
		if on, turned := split(i); sure[i] && !both(i) && !on && !turned && !begins(i) && math.Abs(want[i]-at[i]) > exactLost {
			keep[i] = false
		}
	}
	move()
	for i, t := range at {
		if done[i] || !keep[i] || said[i].File >= 0 {
			continue
		}
		free, only := 0, 0.0
		for k, _ := slices.BinarySearch(base, t-exactReach); k < len(base) && base[k] <= t+exactReach; k++ {
			taken := false
			for j := range at {
				taken = taken || j != i && keep[j] && math.Abs(at[j]-base[k]) <= exactTaken
			}
			if !taken {
				free, only = free+1, base[k]
			}
		}
		if free == 1 && fits(i, only) {
			at[i] = only
		}
	}
	return keep
}
