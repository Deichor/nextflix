package lineclock

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// speech makes the line starts of a film; the same seed makes the same film.
func speech(seed uint64, n int) []float64 {
	r := rand.New(rand.NewPCG(seed, 1))
	t, out := 30., make([]float64, n)
	for i := range out {
		t += 1 + r.ExpFloat64()*3
		out[i] = t
	}
	return out
}

// translated keeps most lines, a few hundredths of a second away, as another language has them.
func translated(seed uint64, s []float64) []float64 {
	r := rand.New(rand.NewPCG(seed, 2))
	var out []float64
	for _, t := range s {
		if r.Float64() < .9 {
			out = append(out, t+r.Float64()*.06-.03)
		}
	}
	return out
}

func moved(s []float64, by float64) []float64 {
	out := make([]float64, len(s))
	for i, t := range s {
		out[i] = t + by
	}
	return out
}

func text(n int, lang string, s []float64) Track {
	return Track{Number: n, Lang: lang, Codec: "S_TEXT/UTF8", Starts: s}
}

func check(t *testing.T, s Skeleton, want State) {
	t.Helper()
	if s.State != want {
		t.Fatalf("state %s, want %s: %+v", s.State, want, struct {
			Voters                   int
			Seen, Seconded, Doubtful float64
		}{s.Voters, s.Seen, s.Seconded, s.Doubtful})
	}
	if (s.Lines != nil) != (want == Confirmed && s.Text) || (s.Pictures != nil) != (want == Confirmed && !s.Text) ||
		(s.Unproven != nil) != (want == Unconfirmed) {
		t.Fatalf("%s with %d lines, %d pictures, %d unproven", want, len(s.Lines), len(s.Pictures), len(s.Unproven))
	}
}

func TestAgreeingTracksMakeABase(t *testing.T) {
	film := speech(1, 1200)
	en := slices.Delete(slices.Clone(film), 600, 610) // a song only the others translate
	de, fr := translated(2, film), translated(3, film)
	slices.Reverse(de) // the order of the index does not matter
	tracks := []Track{
		text(7, "fre", fr), text(3, "eng", en), text(5, "de-DE", de),
		{Number: 1, Lang: "eng", Name: "Signs & Songs", Codec: "S_TEXT/ASS", Starts: moved(film, 40)},
		{Number: 2, Lang: "spa", Forced: true, Codec: "S_TEXT/UTF8", Starts: moved(film, 40)},
	}
	s := Build(tracks)
	check(t, s, Confirmed)
	if s.Base != 3 || s.Lang != "en" || s.BaseLines != 1190 || s.Voters != 2 || !slices.Equal(s.Agree, []int{5, 7}) {
		t.Fatalf("base %d %s, %d lines, %d voters, agree %v", s.Base, s.Lang, s.BaseLines, s.Voters, s.Agree)
	}
	starts := map[int][]float64{3: en, 5: de, 7: fr}
	added := 0
	for i, l := range s.Lines {
		if i > 0 && l.At < s.Lines[i-1].At {
			t.Fatal("not sorted")
		}
		if starts[l.Track][l.Index] != l.At {
			t.Fatalf("line %d does not come from track %d line %d", i, l.Track, l.Index)
		}
		if l.Track != 3 {
			added++
		}
	}
	if added < 7 || added > 12 || len(s.Doubt) > 0 {
		t.Fatalf("%d lines added, doubt %v", added, s.Doubt)
	}
}

func TestTracksOnTheBasesTime(t *testing.T) {
	film := speech(4, 1200)
	var split []float64 // other lines but for a few scenes
	for i, x := range film {
		if i%200 > 30 && i%2 == 0 {
			x += .9
		}
		split = append(split, x)
	}
	drifting := make([]float64, len(film))
	for i, x := range film {
		drifting[i] = x + .45*float64(i)/float64(len(film))
	}
	s := Build([]Track{text(2, "eng", film), text(3, "ger", translated(5, film)), text(4, "fre", translated(6, film)),
		text(5, "ita", split), text(6, "pol", moved(translated(7, film), .3)), text(7, "rum", drifting)})
	check(t, s, Confirmed)
	if !slices.Equal(s.OnTime, []int{3, 4, 5}) || !slices.Contains(s.Agree, 6) || slices.Contains(s.Agree, 5) {
		t.Fatalf("base %d, on time %v, agree %v", s.Base, s.OnTime, s.Agree)
	}
}

func TestDisagreement(t *testing.T) {
	film := speech(1, 1200)
	// The base has a scene the others do not: from line 1170 on everything of theirs is 20 s earlier.
	late := func(seed uint64, from int) []float64 {
		return translated(seed, append(slices.Clone(film[:from]), moved(film[from:], -20)...))
	}
	en := text(1, "eng", film)

	s := Build([]Track{en, text(2, "ger", late(2, 1170)), text(3, "fre", late(3, 1170)), text(4, "ita", translated(4, film)), text(5, "por", translated(5, film))})
	check(t, s, Confirmed)
	if len(s.Doubt) != 1 || s.Doubt[0].From > film[1175] || s.Doubt[0].To < film[1195] || s.Doubt[0].From < film[1140] {
		t.Fatalf("doubt %v, want from about %v to %v", s.Doubt, film[1170], film[1199])
	}
	for _, l := range s.Lines {
		if in := l.At >= s.Doubt[0].From && l.At <= s.Doubt[0].To; in != l.Doubt {
			t.Fatalf("line at %v: doubt %v, in the stretch %v", l.At, l.Doubt, in)
		}
	}

	// One track alone cannot cast doubt.
	s = Build([]Track{en, text(2, "ger", late(2, 1170)), text(3, "fre", translated(3, film)), text(4, "ita", translated(4, film))})
	check(t, s, Confirmed)
	if len(s.Doubt) > 0 || slices.Contains(s.Agree, 2) {
		t.Fatalf("doubt %v, agree %v", s.Doubt, s.Agree)
	}

	check(t, Build([]Track{en, text(2, "ger", speech(2, 1200)), text(3, "fre", speech(3, 1200))}), Refused)
}

func TestTooFewTracksAreNotConfirmed(t *testing.T) {
	film := speech(1, 800)
	s := Build([]Track{text(4, "eng", film)})
	check(t, s, Unconfirmed)
	if s.Voters != 0 || s.Seconded != 0 || len(s.Unproven) != 800 {
		t.Fatalf("%+v", s)
	}
	s = Build([]Track{text(4, "eng", film), text(5, "ger", translated(2, film))})
	check(t, s, Unconfirmed)
	if s.Voters != 1 || s.Seconded < .9 || s.Seen != 0 {
		t.Fatalf("voters %d seconded %v seen %v", s.Voters, s.Seconded, s.Seen)
	}
	check(t, Build([]Track{text(4, "eng", film), text(5, "ger", moved(translated(2, film), 7))}), Refused)
	check(t, Build(nil), Empty)
	check(t, Build([]Track{text(1, "eng", film[:99])}), Empty)
	// The language the skeleton is for has no say.
	check(t, Build([]Track{text(1, "eng", film), text(2, "tur", film), text(3, "ger", film)}, "tr"), Unconfirmed)
}

func TestPicturesOnly(t *testing.T) {
	film := speech(1, 800)
	var tracks []Track
	for i, l := range []string{"eng", "ger", "fre"} {
		tracks = append(tracks, Track{Number: i, Lang: l, Codec: "S_HDMV/PGS", Starts: translated(uint64(i), film)})
	}
	s := Build(tracks)
	check(t, s, Confirmed)
	// With one text track in the file, that one is the base.
	s = Build(append(tracks, text(9, "ita", translated(9, film))))
	check(t, s, Confirmed)
	if s.Base != 9 {
		t.Fatalf("base %d", s.Base)
	}
}

func TestCleanRemovesSigns(t *testing.T) {
	film := speech(1, 300)
	s := append(slices.Clone(film), film[10]+.02, math.NaN(), math.Inf(1), -4)
	sign := film[299] + 20
	for i := range 40 {
		s = append(s, sign+float64(i)*.1)
	}
	if got := Clean(s); !slices.Equal(got, film) {
		t.Fatalf("%d lines left of %d", len(got), len(film))
	}
}

func TestFit(t *testing.T) {
	base := speech(1, 900)
	// The other cut lacks 60 s after line 400 and runs at PAL speed.
	const pal = 24. / 25
	sub := make([]float64, 0, len(base))
	for i, x := range base {
		if i >= 400 {
			x -= 60
		}
		sub = append(sub, x*pal+3)
	}
	slices.Reverse(sub)
	f := Fit(sub, base)
	// A neighbouring speed fits as well: the offsets of the lines take up the difference.
	if math.Abs(f.Rate-1/pal) > .0011 || f.Proven < 850 || f.Share < .9 {
		t.Fatalf("rate %v proven %d share %v", f.Rate, f.Proven, f.Share)
	}
	n := 0
	for i, l := range f.Lines {
		if !l.Proven {
			continue
		}
		n++
		if want := base[len(base)-1-i]; math.Abs(l.At-want) > tol {
			t.Fatalf("line %d at %v, want %v", i, l.At, want)
		}
	}
	if n != f.Proven {
		t.Fatalf("%d proven, %d said", n, f.Proven)
	}

	if f := Fit(speech(5, 900), base); f.Proven > 0 {
		t.Fatalf("a subtitle of another film: %d lines proven", f.Proven)
	}
	for _, f := range []Fitted{Fit(nil, base), Fit(base, nil), Fit(base[:5], base), Fit([]float64{math.NaN()}, base)} {
		if f.Proven > 0 || f.Share > 0 {
			t.Fatalf("%+v", f)
		}
	}
}

func TestOwnFit(t *testing.T) {
	film := speech(1, 600)
	others := [][]float64{translated(2, film), translated(3, film)}
	if _, share := OwnFit(translated(4, film), others); share < .95 {
		t.Errorf("own track: %v", share)
	}
	if _, share := OwnFit(moved(film, 5), others); share > 0 {
		t.Errorf("shifted track: %v", share)
	}
	half := append(slices.Clone(film[:300]), moved(film[300:], 5)...)
	ok, _ := OwnFit(half, others)
	if !ok[100] || ok[400] {
		t.Errorf("half a track: %v %v", ok[100], ok[400])
	}
	if ok, share := OwnFit([]float64{1, 2}, others); len(ok) != 2 || share != 0 {
		t.Errorf("two lines: %v %v", ok, share)
	}
}

func TestSpeed(t *testing.T) {
	langs := make([]string, 40)
	for i := range langs {
		langs[i] = string([]rune{'a' + rune(i%26), 'a' + rune(i/26)})
	}
	film := speech(1, 1500)
	for name, track := range map[string]func(i int) []float64{
		"all agree":   func(i int) []float64 { return translated(uint64(i), film) },
		"none agrees": func(i int) []float64 { return speech(uint64(i), 1500) },
		// Two halves of the file against each other: every candidate has to be judged in full.
		"two cuts": func(i int) []float64 { return moved(translated(uint64(i), film), float64(i%2*9)) },
	} {
		var tracks []Track
		for i, l := range langs {
			tracks = append(tracks, text(i, l, track(i)))
		}
		start := time.Now()
		s := Build(tracks)
		took := time.Since(start)
		t.Logf("%s: %s in %v", name, s.State, took)
		if took > 3*time.Second { // far above what it takes, for slow machines
			t.Errorf("%s took %v", name, took)
		}
	}
}

func FuzzTimes(f *testing.F) {
	f.Add(uint64(1), 200, 1., 0.)
	f.Add(uint64(2), 300, 0., 5.)
	f.Add(uint64(3), 400, 1e6, -1e9)
	f.Fuzz(func(t *testing.T, seed uint64, n int, speed, shift float64) {
		n = min(max(n, 0), 2000)
		a, b := speech(seed, n), speech(seed+1, n)
		for i := range b {
			b[i] = a[i]*speed + shift
		}
		Build([]Track{text(1, "a", a), text(2, "b", b), text(3, "c", b), text(4, "d", a)})
		Fit(a, b)
		Fit(b, a)
		OwnFit(b, [][]float64{a, nil})
	})
}
