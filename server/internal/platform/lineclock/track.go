package lineclock

import (
	"regexp"
	"slices"
	"strings"
)

// Track is one subtitle track of a file. Starts are the line starts in seconds, in any order.
type Track struct {
	Number int
	Lang   string // ISO 639-2 or BCP 47, as the file has it
	Name   string
	Codec  string // Matroska codec id; S_TEXT/... tracks carry words, the others pictures
	Forced bool
	Starts []float64
}

// What a track that follows a whole film has at least, and at most.
const (
	minLines = 100
	maxLines = 20_000
)

// Tracks that show only some of the lines, or lines nobody speaks.
var partial = regexp.MustCompile(`(?i)forced|zorunlu|sign|song|commentary`)

var iso = map[string]string{
	"tur": "tr", "eng": "en", "ger": "de", "deu": "de", "fre": "fr", "fra": "fr", "spa": "es", "ita": "it",
	"por": "pt", "dut": "nl", "nld": "nl", "ara": "ar", "jpn": "ja", "kor": "ko", "chi": "zh", "zho": "zh",
	"dan": "da", "swe": "sv", "nor": "no", "nob": "no", "nb": "no", "fin": "fi", "cze": "cs", "ces": "cs",
	"hun": "hu", "rum": "ro", "ron": "ro", "rus": "ru", "gre": "el", "ell": "el", "heb": "he", "pol": "pl",
	"ind": "id", "may": "ms", "msa": "ms", "vie": "vi", "tha": "th", "hrv": "hr", "ukr": "uk", "bul": "bg",
	"fil": "fil",
}

// Lang gives the short code this package compares languages by: "tur" and "tr-TR" are both "tr".
func Lang(tag string) string {
	r := []rune(strings.ToLower(tag))
	if v, ok := iso[string(r[:min(3, len(r))])]; ok {
		return v
	}
	return string(r[:min(2, len(r))])
}

// mark is a line start and the line's position in the caller's slice.
type mark struct {
	t float64
	i int
}

// maxTime is far beyond any film; it bounds the memory a broken file can ask for.
const maxTime = 100_000

// sorted drops what cannot be a time in a film.
func sorted(starts []float64) []mark {
	m := make([]mark, 0, len(starts))
	for i, t := range starts {
		if t >= 0 && t <= maxTime {
			m = append(m, mark{t, i})
		}
	}
	slices.SortStableFunc(m, func(a, b mark) int {
		switch {
		case a.t < b.t:
			return -1
		case a.t > b.t:
			return 1
		}
		return 0
	})
	return m
}

// clean removes lines that start together and typeset signs or karaoke, which put dozens of lines
// into a few seconds. m must be sorted. Cleaning a clean track changes nothing.
func clean(m []mark) []mark {
	const together, around, crowd = .05, 5, 12
	u := make([]mark, 0, len(m))
	for i, x := range m {
		if i == 0 || x.t-m[i-1].t > together {
			u = append(u, x)
		}
	}
	out := make([]mark, 0, len(u))
	a, b := 0, 0 // u[a..b] is within 5 s of x
	for i, x := range u {
		for x.t-u[a].t > around {
			a++
		}
		b = max(b, i)
		for b < len(u)-1 && u[b+1].t-x.t <= around {
			b++
		}
		if b-a+1 <= crowd {
			out = append(out, x)
		}
	}
	return out
}

func times(m []mark) []float64 {
	t := make([]float64, len(m))
	for i, x := range m {
		t[i] = x.t
	}
	return t
}

// Clean gives the sorted starts of a track without typeset signs, karaoke and doubled lines.
func Clean(starts []float64) []float64 { return times(clean(sorted(starts))) }

type voice struct {
	number int
	lang   string
	text   bool
	marks  []mark
	s      []float64
	grid   grid
}

// voices keeps the tracks that follow the whole film, in track order.
func voices(tracks []Track, exclude []string) []*voice {
	tracks = slices.Clone(tracks)
	slices.SortStableFunc(tracks, func(a, b Track) int { return a.Number - b.Number })
	var out []*voice
	for _, t := range tracks {
		l := Lang(t.Lang)
		if t.Forced || len(t.Starts) < minLines || partial.MatchString(t.Name) || slices.Contains(exclude, l) {
			continue
		}
		m := clean(sorted(t.Starts))
		if removed := len(t.Starts) - len(m); len(m) < minLines || len(m) > maxLines || float64(len(m)) <= float64(removed)*.5 {
			continue
		}
		out = append(out, &voice{t.Number, l, strings.Contains(t.Codec, "S_TEXT"), m, times(m), nil})
	}
	return out
}

// Whole reports whether a track can follow the whole film.
func Whole(t Track) bool { return len(voices([]Track{t}, nil)) == 1 }
