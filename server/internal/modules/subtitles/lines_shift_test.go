package subtitles

import (
	"context"
	"math"
	"math/rand"
	"slices"
	"testing"

	"nextflix/internal/platform/lineclock"
)

func startsOfCues(cues []liveCue) []float64 {
	out := make([]float64, len(cues))
	for i, c := range cues {
		out[i] = c.start
	}
	return out
}

// partlyLoose keeps the line times of every other stretch of 60 lines and moves those between by up to 0.9 s.
func partlyLoose(seed int64, film []liveCue) []liveCue {
	out, loose := slices.Clone(film), jittered(seed, film, 0.9)
	for i := range out {
		if i/60%2 == 1 {
			out[i] = loose[i]
		}
	}
	return out
}

// handTimed is an English track made apart from the base: most of its lines, each a few tenths later.
func handTimed(seed int64, film []liveCue) []liveCue {
	r := rand.New(rand.NewSource(seed))
	var out []liveCue
	for _, l := range film {
		if r.Float64() < .92 {
			d := .25 + r.NormFloat64()*.12
			out = append(out, liveCue{l.start + d, l.end + d, l.text})
		}
	}
	return out
}

func TestEnglishTrackTimedByHandApart(t *testing.T) {
	film := filmLines(61)
	eng := handTimed(62, film)
	base := lineclock.Track{Number: 2, Lang: "chi", Codec: "S_TEXT/UTF8", Starts: startsOfCues(film)}
	s := lineclock.Skeleton{Base: 2}
	from := func(at, by float64) []liveCue {
		return movedCues(eng, func(x float64) float64 {
			if x >= at {
				x += by
			}
			return x
		})
	}
	for _, c := range []struct {
		name string
		cues []liveCue
		want bool
	}{
		{"on the file's clock", eng, true},
		{"1.5 s late", from(0, 1.5), false},
		{"1 s early", from(0, -1), false},
		{"cut in the middle", from(2100, 1.5), false},
		{"cut near the end", from(3300, 3), false},
		{"another speed", movedCues(eng, func(x float64) float64 { return x * 1.001 }), false},
		{"another film's", filmLines(63), false},
	} {
		tracks := []lineclock.Track{base, {Number: 5, Lang: "eng", Codec: "S_TEXT/UTF8", Starts: startsOfCues(c.cues)}}
		if f := lineclock.Fit(tracks[1].Starts, base.Starts); f.Share >= linesMinPlaced {
			t.Fatalf("%s: the pattern alone takes it (%.2f)", c.name, f.Share)
		}
		got, number := englishOf(tracks, s, lineBase{starts: base.Starts, end: filmLength}, besideTracks(tracks, s, base.Starts))
		if (number == 5) != c.want || (len(got) > 0) != c.want {
			t.Errorf("%s: %d lines of track %d", c.name, len(got), number)
		}
	}
}

func TestEnglishTextOnABaseOfAnotherLanguage(t *testing.T) {
	film := filmLines(64)
	eng := handTimed(65, film)
	at := map[string]float64{}
	for _, l := range film {
		at[backwards(l.text)] = l.start
	}
	sub := movedCues(english(partlyLoose(66, film)), threeCuts)
	for _, c := range []struct {
		name string
		film *lineFilm
	}{
		{"no English track", &lineFilm{Base: startsOfCues(film)}},
		{"timed like the base, not like the English track", &lineFilm{Base: startsOfCues(film), English: startsOfCues(eng)}},
	} {
		g := newTextGather(c.film)
		fit := lineclock.Fit(startsOfCues(sub), c.film.Base)
		if fit.Share < linesTextShare || fit.Share > .6 {
			t.Fatalf("share %.2f is not between the bars", fit.Share)
		}
		if g.add("other", renderVTT(english(movedCues(filmLines(67), threeCuts)), false)) || len(g.best().lines()) != 0 {
			t.Fatalf("%s: text from another film", c.name)
		}
		if !g.add("right", renderVTT(sub, false)) {
			t.Fatalf("%s: no text", c.name)
		}
		got := g.best().lines()
		if len(got) <= fit.Proven {
			t.Errorf("%s: %d lines, no more than the %d proven ones", c.name, len(got), fit.Proven)
		}
		for _, l := range got {
			if want, ok := at[l.Text]; ok && math.Abs(l.Start-want) > 0.01 && math.Abs(l.Start-want) > linesAgree+.9 {
				t.Errorf("%s: a line at %.2f, the film has it at %.2f", c.name, l.Start, want)
			}
		}
	}
	// One timed like the English track fills that one's sheet
	g := newTextGather(&lineFilm{Base: startsOfCues(film), English: startsOfCues(eng)})
	if !g.add("right", renderVTT(english(movedCues(eng, threeCuts)), false)) || g.best().cover() < .9 || !slices.Equal(g.best().onto, startsOfCues(eng)) {
		t.Errorf("the English track's own text: cover %.2f", g.best().cover())
	}
}

// The words stand at the times of the file's English track, the pattern at those of the base, half a second apart.
func TestWordsOfAnotherTrackThanTheBase(t *testing.T) {
	film, base, words := placeInputs(68)
	sub := movedCues(partlyLoose(69, film), threeCuts)
	for i := range words {
		words[i].Start += .5
		words[i].End += .5
	}
	p := placeLines(sub, base, words, true)
	if !p.proven || p.conflicts > 0 {
		t.Fatalf("proven %v, %d conflicts: %s", p.proven, p.conflicts, p.why)
	}
	for i := range words {
		words[i].Start += .8 // too far to be another track's
	}
	if p = placeLines(sub, base, words, true); p.proven {
		t.Error("proven though the words are 1.3 s away")
	}
}

func TestShiftsBreakWhereTheLinesDo(t *testing.T) {
	film := filmLines(70)
	starts := startsOfCues(film)
	raw := make([]float64, len(starts))
	var kept []int
	at := make([]float64, len(starts))
	const cut = 300
	for i, s := range starts {
		if raw[i] = s - 10; i >= cut {
			raw[i] = s - 7
		}
		if i < cut-40 || i > cut+30 { // the lines around the cut are not proven
			kept, at[i] = append(kept, i), s
		}
	}
	f := lineFit(kept, raw, at, 1, starts)
	if len(f.Segments) != 2 {
		t.Fatalf("offsets %s", offsetsText(f))
	}
	for i := range raw {
		if d := math.Abs(f.mapTime(raw[i]) - starts[i]); d > .01 {
			t.Errorf("line %d is %.2f s off (cut at %d)", i, d, cut)
		}
	}
}

func TestClearShiftsBeatTheSpeech(t *testing.T) {
	film := filmLines(71)
	sub := movedCues(partlyLoose(72, film), threeCuts)
	want := map[string]float64{}
	for i, l := range film {
		if i/60%2 == 0 {
			want[l.text] = l.start
		}
	}
	for _, ahead := range []bool{false, true} {
		h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, func(cfg *Config) { cfg.Translator = nil })
		var said []span
		for _, l := range film {
			said = append(said, span{l.start + .3, l.end})
		}
		h.svc.sync.read = readTruth(said, new(int))
		inner := h.turkish(t, "1|a|2|7|1", sub)
		if ahead {
			if _, err := h.svc.PreTime(context.Background(), wrapSyncID(inner, syncHash, 1)); err != nil {
				t.Fatal(err)
			}
			h.idle(t)
			if m := h.meta(t, inner); m == nil || m.Pre || m.LineShifts != linesVersion {
				t.Fatalf("pre-timed: %+v", m)
			}
		} else {
			h.settle(t, inner)
		}
		a := h.ask(t, inner) // the episode's first answer when timed ahead
		if a.Sync != syncStateLive || a.Proven == provenYes || a.Proven == provenPart {
			t.Fatalf("ahead %v: sync %q, proven %q", ahead, a.Sync, a.Proven)
		}
		m := h.meta(t, inner)
		if m.State != syncStateSynced || m.Lines != nil || m.LineShifts != linesVersion {
			t.Fatalf("ahead %v: %+v", ahead, m)
		}
		for i, c := range vttCues(a.VTT) {
			if x, ok := want[c.text]; ok && math.Abs(c.start-x) > .1 {
				t.Errorf("ahead %v: line %d at %.2f, want %.2f", ahead, i, c.start, x)
			}
		}
		h.idle(t)
		if a = h.ask(t, inner); a.Proven != provenNo && a.Proven != provenChecking {
			t.Errorf("ahead %v: at the end proven %q", ahead, a.Proven)
		}
		// Known again after a restart, dropped once the words speak against them
		y, key := h.svc.sync, mustKey(t, inner)
		y.lines.mu.Lock()
		clear(y.lines.shifts)
		y.lines.mu.Unlock()
		if _, ok := y.shiftsOf(key); !ok {
			t.Error("not known from the result")
		}
		y.keepShifts(key, nil)
		if _, ok := y.shiftsOf(key); ok {
			t.Error("kept though taken back")
		}
	}
}

func TestShiftsThatAreNotClear(t *testing.T) {
	film, base, _ := placeInputs(73)
	f := &lineFilm{Base: base.starts}
	clearSub := movedCues(partlyLoose(74, film), threeCuts)
	p := placeLines(clearSub, base, nil, false)
	if p.proven || clearShifts(p, f) == nil {
		t.Fatalf("proven %v, pattern %.2f: want clear shifts", p.proven, p.pattern)
	}
	if clearShifts(p, &lineFilm{Base: base.starts, Doubt: []lineclock.Span{{From: 100, To: 200}}}) != nil {
		t.Error("shifts of a file whose own times are in doubt")
	}
	for _, c := range []struct {
		name string
		sub  []liveCue
	}{
		{"another film's", movedCues(filmLines(75), threeCuts)},
		{"loose times all over", jittered(76, film, 0.9)},
		{"a third of the film", film[:len(film)/3]},
	} {
		if p := placeLines(c.sub, base, nil, false); clearShifts(p, f) != nil {
			t.Errorf("%s: shifts %s from a pattern of %.2f", c.name, offsetsText(p.fit), p.pattern)
		}
	}
}
