package mkvindex

import (
	"math"
	"slices"
	"strings"
)

// Blu-ray subtitles go away by a second, empty picture, and nearly every index without line lengths
// lists that one as a line too. Measured on 12,000 real tracks: 98 % list both, and no text track
// passes for one that does.
const (
	pictureSame   = .0015 // seconds: entries this close are one picture
	pictureNext   = .3    // a picture followed this soon by the next one went away
	picturePause  = 8.    // after this long without a change nothing was on the screen
	picturePauses = 8     // pauses needed to tell
	pictureGone   = .8    // share of them that must start with a picture going away
)

// pairPictures makes one line of a picture coming and going, when the track lists both.
func pairPictures(t *Track) {
	if strings.HasPrefix(t.Codec, "S_TEXT") || slices.ContainsFunc(t.Lines, func(l Line) bool { return l.End != UnknownEnd }) {
		return
	}
	in := slices.Clone(t.Lines)
	slices.SortStableFunc(in, func(a, b Line) int {
		switch {
		case a.Start < b.Start:
			return -1
		case a.Start > b.Start:
			return 1
		}
		return 0
	})
	in = slices.CompactFunc(in, func(a, b Line) bool { return math.Abs(b.Start-a.Start) <= pictureSame })
	var out []Line
	shown, pauses, gone := false, 0, 0
	for i, l := range in {
		if i > 0 && l.Start-in[i-1].Start > picturePause {
			if pauses++; !shown {
				gone++
			}
			shown = false
		}
		if shown {
			out[len(out)-1].End = l.Start
			shown = false
			continue
		}
		if i+1 < len(in) && in[i+1].Start-l.Start < pictureNext {
			continue // one going away that the count got out of step with
		}
		out = append(out, l)
		shown = true
	}
	if pauses >= picturePauses && float64(gone) >= pictureGone*float64(pauses) {
		t.Lines = out
	}
}
