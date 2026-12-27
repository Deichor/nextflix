package linewords

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"testing"
)

// talk makes n lines of made-up words, three seconds apart on average. Common words repeat like in real speech.
func talk(seed int64, n int) []Line {
	r := rand.New(rand.NewSource(seed))
	syl := []string{"ka", "li", "mo", "şe", "rü", "ta", "ğı", "ne", "bo", "çi", "du", "va", "zö", "pe", "su", "İn"}
	word := func(k int) string {
		w := ""
		for q := 0; q < 3; q++ {
			w += syl[k%len(syl)]
			k /= len(syl)
		}
		return w
	}
	at, out := 5.0, make([]Line, n)
	for i := range out {
		text := ""
		for range 4 + r.Intn(4) {
			k := r.Intn(4000)
			if r.Intn(3) == 0 {
				k = r.Intn(30)
			}
			text += word(k) + " "
		}
		out[i] = Line{at, at + 1 + r.Float64()*1.5, text}
		at += 2 + r.Float64()*2
	}
	return out
}

// translated keeps the times and changes about a third of the words, as another translator would.
func translated(lines []Line, seed int64) []Line {
	r := rand.New(rand.NewSource(seed))
	out := slices.Clone(lines)
	for i := range out {
		if r.Intn(3) == 0 {
			out[i].Text = fmt.Sprintf("bambaşka söz%d", r.Intn(1000))
		}
	}
	return out
}

func moved(lines []Line, f func(float64) float64) []Line {
	out := slices.Clone(lines)
	for i := range out {
		out[i].Start, out[i].End = f(out[i].Start), f(out[i].End)
	}
	return out
}

// check compares placed starts with where the lines really are and returns how many have a place.
func check(t *testing.T, res Result, want []Line) int {
	t.Helper()
	if len(res.Lines) != len(want) {
		t.Fatalf("%d results for %d lines", len(res.Lines), len(want))
	}
	n, proven := 0, 0
	for i, p := range res.Lines {
		if p.State == Unplaced {
			if p.Start != 0 || p.End != 0 {
				t.Errorf("line %d has no place but times %v", i, p)
			}
			continue
		}
		n++
		if p.State == Proven {
			proven++
		}
		if math.Abs(p.Start-want[i].Start) > 0.05 {
			t.Errorf("line %d at %.2f, want %.2f", i, p.Start, want[i].Start)
		}
		if p.End <= p.Start {
			t.Errorf("line %d ends at %.2f before it starts at %.2f", i, p.End, p.Start)
		}
	}
	if proven != res.Anchors {
		t.Errorf("%d proven lines, Anchors says %d", proven, res.Anchors)
	}
	return n
}

func TestReleases(t *testing.T) {
	file := talk(1, 400)
	tests := []struct {
		name string
		move func(float64) float64
		rate float64
		min  int
	}{
		{"same", func(x float64) float64 { return x }, 1, 400},
		{"other start", func(x float64) float64 { return x + 37.2 }, 1, 400},
		{"25 fps", func(x float64) float64 { return x*23.976/25 - 4 }, 25 / 23.976, 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := Place(moved(file, tt.move), translated(file, 2))
			if n := check(t, res, file); n < tt.min {
				t.Errorf("placed %d", n)
			}
			if math.Abs(res.Rate-tt.rate) > 1e-9 || res.Share < 0.5 {
				t.Errorf("rate %.4f, share %.2f", res.Rate, res.Share)
			}
		})
	}
}

func TestFourCuts(t *testing.T) {
	file := talk(1, 400)
	end := file[len(file)-1].Start
	steps := []struct{ until, shift float64 }{{.2, 5.3}, {.45, -12.4}, {.6, -3}, {.8, -20.1}, {2, 3.7}}
	var sub, want []Line
	k, last := 0, math.Inf(-1)
	for _, l := range file {
		if l.Start > end*steps[k].until {
			k++
		}
		m := l
		m.Start, m.End = l.Start-steps[k].shift, l.End-steps[k].shift
		if m.Start < last { // the subtitle's release does not have this scene
			continue
		}
		last = m.End
		sub, want = append(sub, m), append(want, l)
	}
	if n := check(t, Place(sub, translated(file, 2)), want); n < len(sub)-20 {
		t.Errorf("placed %d of %d", n, len(sub))
	}
}

func TestMissingFromSubtitle(t *testing.T) {
	file := talk(3, 400)
	var sub, want []Line
	for _, l := range file {
		if l.Start > 500 && l.Start < 590 {
			continue
		}
		want = append(want, l)
		if l.Start >= 590 {
			l.Start, l.End = l.Start-90, l.End-90
		}
		sub = append(sub, l)
	}
	if n := check(t, Place(sub, translated(file, 4)), want); n < len(sub)-15 {
		t.Errorf("placed %d of %d", n, len(sub))
	}
}

func TestMissingFromFile(t *testing.T) {
	sub := talk(3, 400)
	var file []Line
	for _, l := range sub {
		if l.Start > 500 && l.Start < 590 {
			continue
		}
		if l.Start >= 590 {
			l.Start, l.End = l.Start-90, l.End-90
		}
		file = append(file, l)
	}
	for i, p := range Place(sub, translated(file, 4)).Lines {
		if s := sub[i].Start; s > 510 && s < 580 && p.State != Unplaced {
			t.Errorf("line at %.0f is not in the file but got %v", s, p)
		}
	}
}

func TestOtherSubtitle(t *testing.T) {
	for seed := int64(10); seed < 20; seed++ {
		res := Place(talk(seed, 500), talk(seed+100, 500))
		if check(t, res, make([]Line, 500)) != 0 || res.Rate != 0 || res.Share != 0 {
			t.Errorf("seed %d: %d lines placed", seed, res.Anchors)
		}
	}
}

func TestEmpty(t *testing.T) {
	some := talk(1, 20)
	for _, in := range [][2][]Line{{nil, nil}, {some, nil}, {nil, some}, {some, {{1, 2, " "}}}, {{{1, 2, ""}}, some}} {
		res := Place(in[0], in[1])
		if len(res.Lines) != len(in[0]) || res.Anchors != 0 {
			t.Errorf("got %+v", res)
		}
	}
}

func TestOrderAndBrokenTimes(t *testing.T) {
	file := talk(5, 300)
	sub := moved(file, func(x float64) float64 { return x - 60 }) // the first lines start below zero
	want := slices.Clone(file)
	bad := []Line{{math.NaN(), 5, file[9].Text}, {math.Inf(1), math.Inf(1), "x"}, {-1e300, 1e300, "y"}}
	sub, want = append(sub, bad...), append(want, bad...)
	sub[50].End, sub[60].End, sub[70].End = math.NaN(), sub[60].Start-3, math.Inf(1) // the start still counts
	rand.New(rand.NewSource(1)).Shuffle(len(sub), func(i, j int) {
		sub[i], sub[j] = sub[j], sub[i]
		want[i], want[j] = want[j], want[i]
	})
	other := append(translated(file, 6), bad...)
	slices.Reverse(other)
	res := Place(sub, other)
	if n := check(t, res, want); n != len(file) {
		t.Errorf("placed %d of %d", n, len(file))
	}
}

func TestBeforeTheFile(t *testing.T) {
	sub := talk(5, 200)
	file := moved(sub, func(x float64) float64 { return x - 30 })
	for i, p := range Place(sub, file).Lines {
		if p.Start < 0 || (sub[i].End < 30) != (p.State == Unplaced) {
			t.Errorf("line at %.1f got %v", sub[i].Start, p)
		}
	}
}

func TestDuplicates(t *testing.T) {
	file := talk(7, 300)
	for i := 20; i < 300; i += 40 { // a chorus
		for k := range 4 {
			file[i+k].Text = file[20+k].Text
		}
	}
	var sub, want []Line
	for _, l := range file { // every line twice, as in a file with two styles
		m := l
		m.Start, m.End = l.Start+15, l.End+15
		sub, want = append(sub, m, m), append(want, l, l)
	}
	res := Place(sub, translated(file, 8))
	if n := check(t, res, want); n != len(sub) {
		t.Errorf("placed %d of %d", n, len(sub))
	}
	same := slices.Repeat([]Line{{10, 11, "aynı satır hep burada"}}, 500)
	check(t, Place(same, same), same)
}

func TestShort(t *testing.T) {
	file := talk(9, 400)
	for _, n := range []int{1, 2, 3, 5, 12} {
		want := file[100 : 100+n]
		check(t, Place(moved(want, func(x float64) float64 { return x + 8 }), file), want)
	}
	want := file[100:112]
	if n := check(t, Place(want, file), want); n != 12 {
		t.Errorf("placed %d of 12", n)
	}
}

func TestEnds(t *testing.T) {
	file := talk(11, 100)
	sub := slices.Clone(file)
	sub[40].End = sub[41].Start + 1  // runs over the next line
	sub[60].Start = sub[61].Start    // two lines at once
	sub[60].End = sub[61].Start + .5 //
	res := Place(sub, file)
	if p := res.Lines[40]; math.Abs(p.End-res.Lines[41].Start) > 1e-9 {
		t.Errorf("line 40 ends at %.2f, line 41 starts at %.2f", p.End, res.Lines[41].Start)
	}
	if p := res.Lines[60]; p.End-p.Start < .4 {
		t.Errorf("line 60 was cut to %.2f s", p.End-p.Start)
	}
}

func TestStems(t *testing.T) {
	tests := map[string][]string{
		"IŞIK Işık ışık":            {"ışık"},
		"İSTANBUL'da istanbul’un":   {"istan"},
		"I\u0307yi g\u0306 KÂR kar": {"iyi", "ğ", "kar"},
		"- Saat 10'da, 5'10!":       {"saat", "10", "5"},
		"… ♪ '":                     nil,
	}
	for in, want := range tests {
		if got := stems(in); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A subtitle made of a few lines over and over pairs almost everything with everything.
func BenchmarkRepeated(b *testing.B) {
	film, few := talk(1, 3000), talk(2, 61)
	for i := range film {
		film[i].Text = few[i%len(few)].Text
	}
	b.ReportAllocs()
	for b.Loop() {
		Place(film, film)
	}
}

func BenchmarkFilm(b *testing.B) {
	film := talk(1, 3000)
	file := translated(film, 2)
	b.ReportAllocs()
	for b.Loop() {
		Place(film, file)
	}
}

func TestOnlyRecapShared(t *testing.T) {
	file := talk(1, 400)
	sub := append(slices.Clone(file[:40]), moved(talk(77, 360), func(t float64) float64 { return t + file[40].Start })...)
	res := Place(sub, translated(file, 2))
	if !res.Refused || res.Anchors != 0 {
		t.Fatalf("refused %v, anchors %d", res.Refused, res.Anchors)
	}
	for i, p := range res.Lines {
		if p.State != Unplaced {
			t.Fatalf("line %d placed", i)
		}
	}
}

func TestLongGapNotCarried(t *testing.T) {
	file := talk(3, 400)
	other := talk(99, 400)
	sub := slices.Clone(file)
	from, to := 150, 150
	for ; to < len(sub) && sub[to].Start-sub[from-1].Start < bridgeSpan+20; to++ {
		sub[to].Text = other[to].Text
	}
	res := Place(sub, translated(file, 4))
	if res.Refused {
		t.Fatal("refused")
	}
	for i := from; i < to; i++ {
		if res.Lines[i].State != Unplaced {
			t.Fatalf("line %d of %d..%d carried across the gap", i, from, to)
		}
	}
}

func TestSaid(t *testing.T) {
	file := talk(3, 400)
	sub := moved(file, func(x float64) float64 { return x + .6 })
	sub[50].Text = "zzz qqq xxx"
	right := 0
	for i, m := range Said(sub, file) {
		switch {
		case m.File == i && m.Score >= .5:
			right++
		case m.File >= 0 && file[m.File].Text != file[i].Text:
			t.Errorf("line %d is taken for %d", i, m.File)
		case i == 50 && m.File >= 0:
			t.Error("words nobody says have a line")
		}
	}
	if right < len(file)*8/10 {
		t.Errorf("%d of %d lines known", right, len(file))
	}
	for _, m := range Said(sub, moved(file, func(x float64) float64 { return x + 60 })) {
		if m.File >= 0 {
			t.Fatal("a line a minute away")
		}
	}
	if len(Said(nil, file)) != 0 || Said(sub[:1], nil)[0].File >= 0 {
		t.Error("nothing to compare")
	}
}
