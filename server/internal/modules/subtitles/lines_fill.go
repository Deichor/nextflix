package subtitles

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"nextflix/internal/platform/lineclock"
	"nextflix/internal/platform/linewords"
)

// No empty stretches in a proven subtitle. A line the file has in English and no Turkish line shown covers
// is filled at its own time: with a line of the same subtitle that had no place, a line of another proven Turkish
// subtitle, Claude's translation, the offline one. Turkish subtitles merge, split and shorten lines, so
// whatever looks as if its words were said already stays open: a gap of a line is better than a line twice.

const (
	fillKept                       = 0.05 // seconds a line shown may run into a gap
	fillNoRoom                     = 0.3  // share of the English line's time that a Turkish line may take of it
	fillNoStart                    = 1.0  // a Turkish line that starts this soon after the English one is its line
	fillMinCue                     = 0.5
	fillNear                       = 5.0     // seconds around a gap whose Turkish lines may hold its words
	fillNeighbor                   = 2       // such lines looked at on each side
	fillSaid                       = 0.5     // share of its words found there: it was said
	fillLong                       = 1.6     // a Turkish line this much longer than its English one, and...
	fillLonger                     = 10.     // ...by this many letters more, holds the next one too
	fillLongAlone, fillLongerAlone = 1.3, 5. // the same without a translation
	fillClose                      = 2.0     // seconds between them for that
	fillWords                      = 3       // different words lines missing in a row must have: cries and "Mm-hmm." are left out on purpose
	fillMatch                      = 0.6     // share of the English line's words an unplaced line must have
	fillMatchAt                    = 0.3     // the same for one that falls on it by the shift of a neighbour...
	fillAt                         = 0.5     // ...within this
)

const (
	fillOwn     = "own"
	fillOther   = "other"
	fillAI      = "ai"
	fillOffline = "offline"
)

// fillLine is one gap: a line of the file's base without a Turkish one.
type fillLine struct {
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
	Text    string  `json:"text"`              // English, "" for the rest of a split line
	Turkish string  `json:"tr,omitempty"`      // what is shown
	From    string  `json:"from,omitempty"`    // where that came from
	Sub     string  `json:"sub,omitempty"`     // the other subtitle
	Offline string  `json:"offline,omitempty"` // its offline translation, shown when Claude cannot
}

// lineFill is what fills a proven subtitle on one file.
type lineFill struct {
	Version int        `json:"version"`
	For     uint64     `json:"for"`   // the lines it was made for (shownSum)
	Cover   float64    `json:"cover"` // share of the file's lines whose English is known
	Missing int        `json:"missing"`
	Holes   []subHole  `json:"holes,omitempty"` // the missing lines by stretch
	Lines   []fillLine `json:"lines,omitempty"`
	Instead []int      `json:"instead,omitempty"` // lines shown that Lines stand in for, their place was only likely
}

type fillInput struct {
	key, inner, hash string
	index            int
	cues             []liveCue // of the subtitle
	at               []float64 // file time of each, -1 without a place; nil unknown
	shown            []liveCue
	likely           []int // of shown: the place is only likely
	rate             float64
}

// without is in with some of its shown lines taken out.
func (in fillInput) without(out []int) fillInput {
	if len(out) == 0 {
		return in
	}
	gone := map[float64]bool{}
	shown := in.shown
	in.shown = nil
	for k, c := range shown {
		if slices.Contains(out, k) {
			gone[c.start] = true
		} else {
			in.shown = append(in.shown, c)
		}
	}
	for _, c := range in.shown {
		delete(gone, c.start)
	}
	in.at = slices.Clone(in.at)
	for i, t := range in.at {
		if gone[t] {
			in.at[i] = -1
		}
	}
	return in
}

// lineGaps finds the lines of the base nobody says in Turkish.
type lineGaps struct {
	lines []lineText // the file's dialogue in English, by start
	tr    map[string]string
}

func newLineGaps(film *lineFilm, texts []lineText) *lineGaps {
	g := &lineGaps{}
	base := slices.Clone(film.Base)
	slices.Sort(base)
	for _, l := range texts {
		if len(base) == 0 || !holeDialogue(l.Text) || film.End > 0 && l.Start >= film.End || slices.ContainsFunc(film.Doubt, func(s lineclock.Span) bool {
			return l.Start >= s.From && l.Start <= s.To
		}) {
			continue
		}
		t := base[nearestAt(base, l.Start)]
		if math.Abs(t-l.Start) > linesAgree {
			continue
		}
		l.Start, l.End = t, l.End+t-l.Start
		g.lines = append(g.lines, l)
	}
	sort.SliceStable(g.lines, func(i, j int) bool { return g.lines[i].Start < g.lines[j].Start })
	for i := range g.lines[:max(0, len(g.lines)-1)] {
		if n := g.lines[i+1].Start; n > g.lines[i].Start {
			g.lines[i].End = min(g.lines[i].End, n)
		}
	}
	return g
}

func letters(s string) int { return len([]rune(plainText(s))) }

// free are the gaps by time and length alone. shown is sorted by start.
func (g *lineGaps) free(shown []liveCue) []int {
	// The English a shown line stands for, in letters
	stands := func(c liveCue) (n int) {
		for i := sort.Search(len(g.lines), func(i int) bool { return g.lines[i].Start >= c.start-linesAgree }); i < len(g.lines) && g.lines[i].Start < c.end-fillKept; i++ {
			n += letters(g.lines[i].Text)
		}
		return n
	}
	holdsMore := func(c liveCue) bool {
		long, longer := fillLong, fillLonger
		if g.tr == nil { // its words cannot be compared
			long, longer = fillLongAlone, fillLongerAlone
		}
		n := stands(c)
		return n == 0 || float64(letters(c.text)) > long*float64(n)+longer
	}
	longest := 0.0
	for _, c := range shown {
		longest = max(longest, c.end-c.start)
	}
	var out []int
	for i, l := range g.lines {
		k := sort.Search(len(shown), func(k int) bool { return shown[k].start > l.Start+linesAgree })
		covered := false
		for j := k - 1; j >= 0 && !covered && shown[j].start+longest > l.Start; j-- {
			covered = shown[j].end > l.Start+fillKept || shown[j].start >= l.Start-linesAgree
		}
		if k < len(shown) && !covered {
			n := shown[k]
			covered = n.start < l.Start+fillNoStart || l.End-n.start > fillNoRoom*(l.End-l.Start) ||
				n.start-l.End < fillClose && (i+1 == len(g.lines) || g.lines[i+1].Start >= n.start-linesAgree) && holdsMore(n)
		}
		if k > 0 && !covered {
			p := shown[k-1]
			covered = l.Start-p.end < fillClose && (i == 0 || g.lines[i-1].Start < p.end) && holdsMore(p)
		}
		if !covered {
			out = append(out, i)
		}
	}
	return out
}

// open are the gaps to fill: the free ones whose words no neighbour has, without cries and short single lines.
func (g *lineGaps) open(shown []liveCue) []int {
	var left []int
	for _, i := range g.free(shown) {
		if l := g.lines[i]; g.tr == nil || !said(g.tr[l.Text], l.Start, l.End, shown) {
			left = append(left, i)
		}
	}
	var out []int
	for a := 0; a < len(left); {
		b, words := a, map[string]bool{}
		for ; b < len(left) && left[b] == left[a]+b-a; b++ {
			for _, w := range strings.FieldsFunc(strings.ToLower(plainText(g.lines[left[b]].Text)), func(r rune) bool { return !unicode.IsLetter(r) }) {
				words[w] = true
			}
		}
		if len(words) >= fillWords && (b > a+1 || g.tr != nil) {
			out = append(out, left[a:b]...)
		}
		a = b
	}
	return out
}

// said reports whether the lines shown around from..to have the words of text already.
func said(text string, from, to float64, shown []liveCue) bool {
	words := linewords.Stems(plainText(text))
	if len(words) == 0 {
		return false
	}
	k := sort.Search(len(shown), func(k int) bool { return shown[k].start > from })
	near := map[string]bool{}
	for j := max(0, k-fillNeighbor); j < min(len(shown), k+fillNeighbor); j++ {
		if c := shown[j]; c.end > from-fillNear && c.start < to+fillNear {
			for _, w := range linewords.Stems(plainText(c.text)) {
				near[w] = true
			}
		}
	}
	n := 0
	for _, w := range words {
		if near[w] {
			n++
		}
	}
	return float64(n) >= fillSaid*float64(len(words))
}

// put adds a line to the shown ones where it has room; nil without.
func put(shown []liveCue, c liveCue) ([]liveCue, *liveCue) {
	k := sort.Search(len(shown), func(k int) bool { return shown[k].start > c.start })
	if k < len(shown) {
		c.end = min(c.end, shown[k].start)
	}
	kept := 0.0 // until when a line before it is shown
	for j := k - 1; j >= 0 && shown[j].start == shown[k-1].start; j-- {
		kept = max(kept, shown[j].end)
	}
	late := kept > c.start+fillKept
	c.start = max(c.start, kept)
	if late || c.end-c.start < fillMinCue {
		return shown, nil
	}
	return slices.Insert(shown, k, c), &c
}

// fromOwn fills gaps with the subtitle's own lines that had no place: between the placed lines around them, in
// their order, by their words.
func (g *lineGaps) fromOwn(in fillInput, shown []liveCue) ([]liveCue, []fillLine) {
	if g.tr == nil || len(in.at) != len(in.cues) {
		return shown, nil
	}
	order := make([]int, len(in.cues))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return in.cues[order[a]].start < in.cues[order[b]].start })
	var out []fillLine
	for a := 0; a < len(order); a++ {
		if in.at[order[a]] >= 0 {
			continue
		}
		b := a
		for b < len(order) && in.at[order[b]] < 0 {
			b++
		}
		from, to := 0.0, math.Inf(1)
		var shifts []float64
		if a > 0 {
			from = in.at[order[a-1]]
			shifts = append(shifts, from-in.cues[order[a-1]].start*in.rate)
		}
		if b < len(order) {
			to = in.at[order[b]]
			shifts = append(shifts, to-in.cues[order[b]].start*in.rate)
		}
		next := a
		for _, i := range g.open(shown) {
			l := g.lines[i]
			if l.Start <= from || l.Start >= to {
				continue
			}
			words := linewords.Stems(plainText(g.tr[l.Text]))
			best, bestScore, bestN := -1, 0.0, 1
			for k := next; k < b; k++ {
				for n := 1; n <= 2 && k+n <= b; n++ { // two: the subtitle split the line
					c := in.cues[order[k]]
					text := c.text
					if n == 2 {
						d := in.cues[order[k+1]]
						if (d.start-c.start)*in.rate > l.End-l.Start {
							continue
						}
						text += " " + d.text
					}
					if !holeDialogue(stripHI(c.text)) {
						continue
					}
					have := linewords.Stems(plainText(text))
					hit := 0
					for _, w := range words {
						if slices.Contains(have, w) {
							hit++
						}
					}
					if hit == 0 {
						continue
					}
					share := float64(hit) / float64(len(words))
					ok := share >= fillMatch && hit >= 2 || slices.Equal(words, have)
					ok = ok || share >= fillMatchAt && slices.ContainsFunc(shifts, func(s float64) bool {
						return math.Abs(c.start*in.rate+s-l.Start) <= fillAt
					})
					if score := 2 * float64(hit) / float64(len(words)+len(have)); ok && score > bestScore+0.01 {
						best, bestScore, bestN = k, score, n
					}
				}
			}
			if best < 0 {
				continue
			}
			first := in.cues[order[best]]
			for k := best; k < best+bestN; k++ {
				c := in.cues[order[k]]
				var got *liveCue
				at := l.Start + (c.start-first.start)*in.rate
				if shown, got = put(shown, liveCue{at, at + (c.end-c.start)*in.rate, c.text}); got == nil {
					break
				}
				f := fillLine{Start: got.start, End: got.end, Turkish: c.text, From: fillOwn}
				if k == best {
					f.Text = l.Text
				}
				out = append(out, f)
			}
			next = best + bestN
		}
		a = b
	}
	return shown, out
}

// replaced are the lines of likely places that others stand in for: shown and lines are what is found without them.
// All between two proven lines go or none does, and only when nothing of the file is missing there then.
func (g *lineGaps) replaced(in fillInput, shown []liveCue, lines []fillLine) (out []int) {
	free := g.free(shown)
	for a := 0; a < len(in.likely); {
		b := a + 1
		for b < len(in.likely) && in.likely[b] == in.likely[b-1]+1 {
			b++
		}
		from, to := 0.0, math.Inf(1)
		if k := in.likely[a]; k > 0 {
			from = in.shown[k-1].start
		}
		if k := in.likely[b-1]; k+1 < len(in.shown) {
			to = in.shown[k+1].start
		}
		inside := func(t float64) bool { return t > from && t < to }
		n := 0
		for _, l := range lines {
			if inside(l.Start) {
				n++
			}
		}
		if 2*n > b-a && !slices.ContainsFunc(free, func(i int) bool { return inside(g.lines[i].Start) }) {
			out = append(out, in.likely[a:b]...)
		}
		a = b
	}
	return out
}

// fromOther fills gaps with the lines another subtitle, placed on the file, has at their times.
func (g *lineGaps) fromOther(name string, cues, shown []liveCue) ([]liveCue, []fillLine) {
	var out []fillLine
	gaps := map[int]bool{}
	for _, i := range g.open(shown) {
		gaps[i] = true
	}
	taken := -1
	for i := range g.lines {
		if !gaps[i] || i <= taken {
			continue
		}
		l, until := g.lines[i], math.Inf(1)
		if i+1 < len(g.lines) {
			until = g.lines[i+1].Start - linesAgree
		}
		k := sort.Search(len(cues), func(k int) bool { return cues[k].start >= l.Start-linesAgree })
		if k == len(cues) || cues[k].start > l.Start+linesAgree {
			continue
		}
		shift := l.Start - cues[k].start
		for first := true; k < len(cues) && (first || cues[k].start < until); k, first = k+1, false {
			c := cues[k]
			// Lines it covers must all be gaps, or it says one that is shown
			last := i
			for last+1 < len(g.lines) && g.lines[last+1].Start < c.end-linesAgree {
				last++
			}
			clean := true
			for j := i; j <= last; j++ {
				clean = clean && gaps[j]
			}
			if text := stripHI(c.text); !clean || !holeDialogue(text) || said(text, c.start, c.end, shown) {
				break
			} else {
				c.text = text
			}
			var got *liveCue
			if shown, got = put(shown, liveCue{c.start + shift, c.end + shift, c.text}); got == nil {
				break
			}
			f := fillLine{Start: got.start, End: got.end, Turkish: c.text, From: fillOther, Sub: name}
			if first {
				f.Text = l.Text
			}
			out = append(out, f)
			taken = max(taken, last)
		}
	}
	return shown, out
}

// knownFill is what fills the result of key, nil when it was not looked for yet.
func (y *syncer) knownFill(key string) *lineFill {
	k := y.lines
	k.mu.Lock()
	defer k.mu.Unlock()
	if f, ok := k.fills[key]; ok {
		return f
	}
	var out *lineFill
	if b, ok := y.svc.files.read(linesKind, "fill|"+key, ".json", 0); ok {
		var f lineFill
		if json.Unmarshal(b, &f) == nil && f.Version == linesVersion {
			out = &f
		}
	}
	k.keepFill(key, out)
	return out
}

// fillFor is knownFill when it was made for these very lines: a result made again has others.
func (y *syncer) fillFor(in fillInput) *lineFill {
	if f := y.knownFill(in.key); f != nil && f.For == shownSum(in.shown) {
		return f
	}
	return nil
}

func shownSum(shown []liveCue) uint64 {
	h := fnv.New64a()
	h.Write(renderVTT(shown, false))
	return h.Sum64()
}

func (k *linesKeeper) keepFill(key string, f *lineFill) {
	if len(k.fills) >= 200 {
		clear(k.fills)
	}
	k.fills[key] = f
}

// saveFill keeps f; one made with too little English only until the next start.
func (y *syncer) saveFill(key string, f *lineFill) {
	y.lines.mu.Lock()
	y.lines.keepFill(key, f)
	y.lines.mu.Unlock()
	if f.Cover >= linesTextEnough {
		y.writeLines("fill|"+key, f)
	}
}

// fillOf is the stored result of a provider subtitle as fillLines takes it.
func (y *syncer) fillOf(inner, hash string, index int) fillInput {
	in := fillInput{hash: hash, index: index}
	key, err := syncKey(inner, hash, index)
	if _, lang, _, bad := decodeID(inner); err != nil || bad != nil || lang != linesLang {
		return in
	}
	in.inner = servedBy(inner, y.meta(key))
	if in.key, err = syncKey(in.inner, hash, index); err != nil {
		return in
	}
	m := y.meta(in.key)
	b, ok := y.svc.files.read("synced", in.key, ".vtt", 0)
	if m == nil || m.Lines == nil || m.stale() || m.State != syncStateProven || !ok {
		in.key = ""
		return in
	}
	in.shown, in.rate = vttCues(b), m.Fit.Scale
	source, _, ref, _ := decodeID(in.inner)
	base, ok := y.svc.files.read(source, source+"|"+ref, ".vtt", 0)
	if !ok {
		return in
	}
	in.cues = vttCues(capBrokenCues(base))
	left := map[int]bool{}
	for _, i := range m.Lines.Unplaced {
		left[i] = true
	}
	if len(in.cues)-len(left) != len(in.shown) {
		return in
	}
	// The placed lines are stored in the subtitle's own order
	order := make([]int, 0, len(in.shown))
	in.at = make([]float64, len(in.cues))
	for i := range in.cues {
		if in.at[i] = -1; !left[i] {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return in.cues[order[a]].start < in.cues[order[b]].start })
	for k, i := range order {
		if in.at[i] = in.shown[k].start; slices.Contains(m.Lines.Likely, i) {
			in.likely = append(in.likely, k)
		}
	}
	return in
}

// startFill looks for what fills a proven subtitle, once per result.
func (y *syncer) startFill(in fillInput, pre bool) {
	key := "fill|" + in.key
	if in.key == "" || y.fillFor(in) != nil {
		return
	}
	if t, ok := y.lastTry(key); ok && time.Since(t.at) < syncRetryAfter {
		return
	}
	y.startLinesJob("line"+key, key, in.inner, in.hash, in.index, pre, func(ctx context.Context) (linesTry, error) {
		f, err := y.fillLines(ctx, in)
		if err != nil {
			return linesTry{speech: -1}, err
		}
		y.saveFill(in.key, f)
		return linesTry{done: true}, nil
	})
}

func (y *syncer) fillLines(ctx context.Context, in fillInput) (*lineFill, error) {
	start := time.Now()
	film, err := y.lineFilm(ctx, in.hash, in.index)
	if err != nil {
		return nil, err
	}
	texts := y.lineTexts(ctx, in.hash, in.index, film)
	if len(texts.Lines) == 0 {
		return nil, errors.New("no English text to find its gaps with")
	}
	fk := syncFileKey(in.hash, in.index)
	g := newLineGaps(film, texts.Lines)
	sorted := func(in fillInput) []liveCue {
		shown := slices.Clone(in.shown)
		sort.SliceStable(shown, func(i, j int) bool { return shown[i].start < shown[j].start })
		return shown
	}
	if free := g.free(sorted(in.without(in.likely))); len(free) > 0 && y.svc.cfg.Translator != nil {
		lines := make([]lineText, len(free))
		for k, i := range free {
			lines[k] = g.lines[i]
		}
		if turkish, err := y.translateLines(ctx, fk, y.svc.cfg.Translator, lines); err == nil {
			g.tr = map[string]string{}
			for k, l := range lines {
				g.tr[l.Text] = turkish[k]
			}
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	f := &lineFill{Version: linesVersion, For: shownSum(in.shown), Cover: texts.Cover}
	alts := y.alternatives(in.hash, in.index, in.inner)
	slices.SortStableFunc(alts, func(a, b string) int {
		return cmp.Compare(y.patternOf(b, in.hash, in.index), y.patternOf(a, in.hash, in.index))
	})
	found := func(in fillInput) ([]liveCue, []fillLine, error) {
		shown, lines := g.fromOwn(in, sorted(in))
		for _, alt := range alts {
			if len(g.open(shown)) == 0 {
				break
			}
			cues, err := y.provenCues(ctx, in.hash, in.index, film, alt)
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if o := y.fillOf(alt, in.hash, in.index); o.key != "" && len(o.likely) > 0 {
				cues = o.without(o.likely).shown
			}
			if err == nil && cues != nil {
				var got []fillLine
				shown, got = g.fromOther(shortSubID(alt), cues, shown)
				lines = append(lines, got...)
			}
		}
		return shown, lines, nil
	}
	if len(in.likely) > 0 {
		shown, lines, err := found(in.without(in.likely))
		if err != nil {
			return nil, err
		}
		f.Instead = g.replaced(in, shown, lines)
	}
	in = in.without(f.Instead)
	missing := g.open(sorted(in))
	f.Missing, f.Holes = len(missing), g.stretches(missing, sorted(in))
	shown, lines, err := found(in)
	if err != nil {
		return nil, err
	}
	f.Lines = lines
	turkish := len(f.Lines)
	for _, i := range g.open(shown) {
		l := g.lines[i]
		c := liveCue{start: l.Start, end: l.End}
		if c.end-c.start < fillMinCue {
			c.end = c.start + fillMinCue
		}
		var room *liveCue
		if shown, room = put(shown, c); room != nil {
			f.Lines = append(f.Lines, fillLine{Start: room.start, End: room.end, Text: l.Text, Offline: g.tr[l.Text]})
		}
	}
	sort.SliceStable(f.Lines, func(i, j int) bool { return f.Lines[i].Start < f.Lines[j].Start })
	log.Printf("subtitles: lines of %s on %s:%d: %d of the file's %d lines missing in %d stretches, %d Turkish lines found for them, %d to translate (%s) id=%s",
		shortSubID(in.inner), in.hash[:8], in.index, f.Missing, len(g.lines), len(f.Holes), turkish, len(f.Lines)-turkish,
		time.Since(start).Round(100*time.Millisecond), syncLogID(in.inner, in.hash, in.index))
	return f, nil
}

// stretches sums gaps up by the pauses of the subtitle they are in.
func (g *lineGaps) stretches(gaps []int, shown []liveCue) []subHole {
	var out []subHole
	last := -2
	for _, i := range gaps {
		l := g.lines[i]
		if n := len(out); i == last+1 && out[n-1].To >= l.Start {
			out[n-1].Lines++
			out[n-1].Last = l.End
		} else {
			h := subHole{First: l.Start, Last: l.End, To: math.MaxFloat32, Lines: 1}
			if k := sort.Search(len(shown), func(k int) bool { return shown[k].start > l.Start }); k < len(shown) {
				h.To = shown[k].start
			}
			for _, c := range shown {
				if c.start <= l.Start {
					h.From = max(h.From, c.end)
				}
			}
			out = append(out, h)
		}
		last = i
	}
	for i := range out {
		out[i].To = min(out[i].To, out[i].Last+holeEdge)
	}
	return out
}

// provenCues are the lines of another provider subtitle on the file, nil when they are not proven.
func (y *syncer) provenCues(ctx context.Context, hash string, index int, film *lineFilm, alt string) ([]liveCue, error) {
	key, err := syncKey(alt, hash, index)
	if err != nil {
		return nil, err
	}
	if y.keptLines(key) {
		if y.meta(key).State != syncStateProven {
			return nil, nil
		}
		b, _ := y.svc.files.read("synced", key, ".vtt", 0)
		return vttCues(b), nil
	}
	if t, ok := y.lastTry(key); ok && (t.final || time.Since(t.at) < syncRetryAfter) {
		return nil, nil
	}
	base, err := y.svc.File(ctx, alt)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	_, lang, _, _ := decodeID(alt)
	p, _ := y.placeSub(ctx, hash, index, film, base, lang == linesLang, nil)
	if !p.proven {
		logLines(alt, hash, index, "not proven: "+p.why, p, start)
		if lang != linesLang && ctx.Err() == nil {
			y.noteTry(key, linesTry{final: true, speech: -1}) // the file's lines do not change
		}
		return nil, ctx.Err()
	}
	y.storeLines(key, alt, hash, index, base, syncMeta{State: syncStateProven}, p, start)
	return p.cues, nil
}

// withFill serves a proven subtitle with its gaps filled. Turkish lines found stand; the rest is translated by
// Claude, nearest to the player first, or offline when that is off or gave none.
func (s *Service) withFill(ctx context.Context, a FileAnswer, in fillInput, t float64) FileAnswer {
	y := s.sync
	if in.key == "" {
		return a
	}
	f := y.fillFor(in)
	if f == nil {
		y.startFill(in, false)
		if y.svc.flights.running("linefill|" + in.key) {
			a.VTT, a.Partial = renderVTT(vttCues(a.VTT), true), true
			return a
		}
		if f = y.fillFor(in); f == nil {
			a.unsettled = true
			return a
		}
	}
	var open []int
	var ask []liveCue
	lines := slices.Clone(f.Lines)
	shown := slices.Clone(in.without(f.Instead).shown)
	for i, l := range lines {
		if l.From == fillOwn || l.From == fillOther {
			shown = append(shown, liveCue{l.Start, l.End, l.Turkish})
		} else {
			lines[i].Turkish, lines[i].From = "", ""
			open = append(open, i)
			ask = append(ask, liveCue{l.Start, l.End, l.Text})
		}
	}
	sort.SliceStable(shown, func(i, j int) bool { return shown[i].start < shown[j].start })
	turkish := slices.Clone(shown)
	filled := len(lines) - len(open)
	pending, near := false, false
	if len(open) > 0 {
		st := s.settings.get()
		l, ok := aiLanguage(linesLang)
		ai := make([]holeText, len(ask))
		if key := s.aiKey(st); ok && st.AITranslateEnabled && key != "" {
			ai, pending, near = s.translateFill(ctx, in, shown, ask, l, key, t)
		} else {
			for i := range ai {
				ai[i].none = true
			}
		}
		for k, i := range open {
			l := &lines[i]
			switch {
			case ai[k].text != "" && !said(ai[k].text, l.Start, l.End, turkish):
				l.Turkish, l.From = ai[k].text, fillAI
			case ai[k].none && l.Offline != "":
				l.Turkish, l.From = l.Offline, fillOffline
			default:
				continue
			}
			shown = append(shown, liveCue{l.Start, l.End, l.Turkish})
			filled++
		}
	}
	if !pending && !slices.Equal(lines, f.Lines) {
		kept := *f
		kept.Lines = lines
		y.saveFill(in.key, &kept)
	}
	if f.Missing > 0 {
		a.Holes = fmt.Sprintf("%d holes, %d lines, %d filled", len(f.Holes), f.Missing, filled)
	}
	var big []subHole // what the list knows of: a scene, not a line
	for _, h := range f.Holes {
		if h.Lines >= holeMinLines {
			big = append(big, h)
		}
	}
	if old := y.holeState(in.key); old == nil && len(big) > 0 || old != nil && !sameHoles(old.Holes, big) {
		y.storeHoles(in.key, holeState{Ref: "lines", Holes: big, Filled: filled})
	}
	a.Partial = a.Partial || pending
	a.VTT = renderVTT(shown, a.Partial)
	if near {
		a.VTT = noteTranslating(a.VTT)
	}
	return a
}

func (s *Service) translateFill(ctx context.Context, in fillInput, shown, ask []liveCue, l AILanguage, apiKey string, t float64) ([]holeText, bool, bool) {
	fk := syncFileKey(in.hash, in.index)
	var texts lineTexts // the scene around the gaps
	if b, ok := s.files.read(linesKind, "text|"+fk, ".json", 0); ok {
		_ = json.Unmarshal(b, &texts)
	}
	ref := make([]liveCue, len(texts.Lines))
	for i, x := range texts.Lines {
		ref[i] = liveCue{x.Start, x.End, x.Text}
	}
	holes := make([]subHole, len(ask))
	for i, c := range ask {
		holes[i] = subHole{From: c.start, To: c.end, First: c.start, Last: c.end}
	}
	return s.translateHoles(ctx, "lines|"+fk+"|"+l.Code+"|"+holeJobKind, shown, ref, ask, holes, in.hash, in.index, l, apiKey, t)
}
