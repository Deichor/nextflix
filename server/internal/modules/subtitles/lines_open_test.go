package subtitles

import (
	"math"
	"slices"
	"testing"

	"nextflix/internal/platform/lineclock"
)

// openStretch is a film whose lines from..to have no proof: the base does not have them and is in doubt there.
func openStretch(seed int64, from, to int) ([]liveCue, lineBase) {
	film, base, _ := placeInputs(seed)
	a, b := film[from].start-.1, film[to-1].start+.1
	base.doubt = []lineclock.Span{{From: a, To: b}}
	base.starts = slices.DeleteFunc(base.starts, func(s float64) bool { return s >= a && s <= b })
	return film, base
}

// cutAt moves the lines from i on by d on top of 4 s.
func cutAt(film []liveCue, i int, d float64) []liveCue {
	return movedCues(film, func(x float64) float64 {
		if x >= film[i].start {
			return x + 4 + d
		}
		return x + 4
	})
}

func TestEveryLineOfAProvenSubtitleHasAPlace(t *testing.T) {
	const from, to, cut = 400, 410, 404
	film, base := openStretch(81, from, to)
	wide := slices.Clone(film) // a pause of 40 s at the cut
	for i := cut; i < len(wide); i++ {
		wide[i].start, wide[i].end = wide[i].start+40, wide[i].end+40
	}
	wideBase := base
	wideBase.starts = slices.Concat(startsOf(wide[:from]), startsOf(wide[to:]))
	wideBase.doubt = []lineclock.Span{{From: wide[from].start - .1, To: wide[to-1].start + .1}}
	inTrack, inOther, heard := base, base, base
	inTrack.english = startsOf(film)
	inOther.others = [][]float64{startsOf(film[from-20 : to+20])}
	w := refWindow{Kind: "live", Start: film[from-60].start - 1}
	w.Speech = make([]byte, int((film[to+20].start-w.Start)*syncRate))
	for _, c := range film[from-60 : to+20] {
		for i := int((c.start - w.Start) * syncRate); i < int((c.end-.4-w.Start)*syncRate) && i < len(w.Speech); i++ {
			w.Speech[i] = 1
		}
	}
	heard.speech = []refWindow{w}
	for _, c := range []struct {
		name string
		film []liveCue
		sub  []liveCue
		base lineBase
		how  []byte
	}{
		{"nearly one shift", film, cutAt(film, to, .6), base, []byte{shownNear, shownLikely}},
		{"the English track", film, cutAt(film, cut, 2.5), inTrack, []byte{shownChosen}},
		{"another track", film, cutAt(film, cut, 2.5), inOther, []byte{shownChosen, shownLikely}},
		{"speech", film, cutAt(film, cut, 2.5), heard, []byte{shownChosen, shownLikely}},
		{"only a pause", wide, cutAt(wide, cut, 2.5), wideBase, []byte{shownChosen, shownLikely}},
	} {
		p := placeLines(c.sub, c.base, nil, false)
		if !p.proven || len(p.cues) != len(film) || p.sure > len(film)-(to-from) {
			t.Errorf("%s: proven %v (%s), %d shown, %d of them proven, of %d", c.name, p.proven, p.why, len(p.cues), p.sure, len(film))
			continue
		}
		for i, l := range p.cues {
			if math.Abs(l.start-c.film[i].start) > linesAgree {
				t.Errorf("%s: line %d at %.2f, want %.2f", c.name, i, l.start, c.film[i].start)
			}
			if i >= from && i < to && !slices.Contains(c.how, p.how[i]) {
				t.Errorf("%s: line %d shown as %d", c.name, i, p.how[i])
			}
		}
	}
}

// Nothing tells where in an even row of lines the cut is, or that a scene there moved by itself: shown, not claimed.
func TestLinesOnlyLikelyAreCounted(t *testing.T) {
	const from, to = 400, 412
	film, base := openStretch(82, from, to)
	at := film[from-1].start
	for i := from; i < to; i++ {
		film[i].start = at + (film[to].start-at)*float64(i-from+1)/float64(to-from+1)
		film[i].end = film[i].start + 1
	}
	p := placeLines(cutAt(film, from+5, 1.8), base, nil, false)
	if !p.proven || len(p.cues) != len(film) || p.count(shownLikely) < (to-from)/2 || len(p.likely) != p.count(shownLikely) {
		t.Errorf("even lines: proven %v, %d shown, %d likely", p.proven, len(p.cues), p.count(shownLikely))
	}
	film, base = openStretch(83, from, to)
	base.english = startsOf(film)
	sub := cutAt(film, from+1, 3)
	for i := to - 1; i < len(sub); i++ {
		sub[i].start, sub[i].end = sub[i].start+3, sub[i].end+3
	}
	p = placeLines(sub, base, nil, false)
	for i := from + 1; p.proven && i < to-1; i++ {
		if math.Abs(p.cues[i].start-film[i].start) > linesAgree && p.how[i] != shownLikely {
			t.Errorf("a scene of its own: line %d is %.2f s off and shown as %d", i, p.cues[i].start-film[i].start, p.how[i])
		}
	}
}

func TestCreditsDecideNoBreak(t *testing.T) {
	const from, to, cut = 400, 410, 404
	film, base := openStretch(84, from, to)
	base.english = startsOf(film)
	for i := cut; i < len(film); i++ {
		film[i].start, film[i].end = film[i].start+12, film[i].end+12
	}
	for _, s := range [][]float64{base.starts, base.english} {
		for i := range s {
			if s[i] > film[cut-1].start+.1 {
				s[i] += 12
			}
		}
	}
	base.doubt[0].To += 12
	sub := cutAt(film, cut, 2.5)
	var credits []liveCue
	for i, s := range []string{"Dizi 1x02", "Çeviri: birisi", "birisi@ornek.org", "İyi seyirler..."} {
		at := sub[cut-1].end + .5 + 2*float64(i)
		credits = append(credits, liveCue{at, at + 1.8, s})
	}
	p := placeLines(slices.Insert(sub, cut, credits...), base, nil, false)
	if !p.proven || len(p.cues) != len(film)+4 || p.count(shownCredit) != 4 {
		t.Fatalf("proven %v (%s), %d shown, %d credits", p.proven, p.why, len(p.cues), p.count(shownCredit))
	}
	for i, l := range slices.Delete(slices.Clone(p.cues), cut, cut+4) {
		if math.Abs(l.start-film[i].start) > linesAgree {
			t.Errorf("line %d at %.2f, want %.2f", i, l.start, film[i].start)
		}
	}
}

// What is not proven by the lines with a proof of their own gets nothing more.
func TestOpenLinesProveNothing(t *testing.T) {
	film, base, _ := placeInputs(85)
	other := filmLines(86)
	mixed := slices.Concat(film[:len(film)*3/4], slices.DeleteFunc(slices.Clone(other), func(c liveCue) bool { return c.start <= film[len(film)*3/4-1].end }))
	if p := placeLines(mixed, base, nil, false); p.proven || p.sure != len(p.cues) || p.share() >= linesMinPlaced {
		t.Errorf("three quarters: proven %v, %d shown, %d of them proven, of %d", p.proven, len(p.cues), p.sure, p.total)
	}
	if p := placeLines(other, base, nil, false); p.proven || p.sure != len(p.cues) {
		t.Errorf("another film: proven %v, %d shown", p.proven, len(p.cues))
	}
	// Lines of the subtitle's longer beginning and end are not in the file
	sub := cutAt(film, 0, 0)
	sub = slices.Insert(sub, 0, liveCue{.5, 2, "önce"})
	base.end = film[len(film)-1].end
	sub = append(sub, liveCue{base.end + 20, base.end + 22, "sonra"})
	p := placeLines(sub, base, nil, false)
	if want := []int{0, len(sub) - 1}; !p.proven || !slices.Equal(p.unplaced, want) || p.pastEnd != 1 {
		t.Errorf("proven %v, not shown %v, want %v, %d past the end", p.proven, p.unplaced, want, p.pastEnd)
	}
}
