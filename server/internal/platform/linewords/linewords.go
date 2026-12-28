// Package linewords places the lines of a Turkish subtitle, timed for some other release, on the playing file. It
// compares them with the file's own lines in Turkish words (a machine translation is enough): a line is proven when it
// shares rare words with a line of the file and its neighbours name the same time shift.
package linewords

import (
	"math"
	"slices"
	"strings"
	"unicode"
)

type Line struct {
	Start, End float64 // seconds
	Text       string
}

type State uint8

const (
	Unplaced State = iota // no place in the file; Start and End are zero
	Carried               // placed by the shift of the proven lines around it
	Proven                // placed by its own words and its neighbours
)

type Placed struct {
	Start, End float64
	State      State
}

type Result struct {
	Lines   []Placed // one per subtitle line, in the order given
	Rate    float64  // file time per subtitle time, 0 when nothing is placed
	Share   float64  // proven lines / all lines
	Anchors int      // proven lines
	Refused bool     // too few lines had a place: not this file's subtitle, no line is placed
}

const (
	stemLen     = 5
	minCosine   = 0.35
	minWeight   = 12.0 // squared idf of the shared words
	fullWeight  = 40.0
	maxPlaces   = 50  // a line that fits more places than this says nothing (real subtitles stay near 20)
	sameShift   = 0.4 // seconds between lines that support each other
	supportSpan = 180.0
	minSupport  = 3 // other lines
	binSize     = 0.25
	changeCost  = 2.5 // what a new shift has to earn
	trackReach  = 0.6
	medianReach = 4 // proven lines looked at on each side
	medianSpan  = 240.0
	bridgeShift = 0.35  // proven lines this close in shift carry everything between them
	bridgeSpan  = 120.0 // and lie this close in time
	edgeSpan    = 60.0  // how far a single proven line carries
	// Subtitles of neighbouring episodes placed up to 11 % of their lines (a recap, the title song), right ones 95 %
	minPlaced = 0.5
	noLength  = 2.0 // for a line whose own end is broken
	maxTime   = 360000.0
)

var rates = []float64{1, 25 / 23.976, 23.976 / 25, 24 / 23.976, 23.976 / 24, 25.0 / 24, 24.0 / 25}

type pair struct {
	sub, file int
	score     float64
	at        float64 // start in the subtitle
	shift     float64
}

type anchor struct {
	sub   int
	shift float64
}

// Place finds the file time of every subtitle line it can. A subtitle of something else comes back with
// every line Unplaced, also when it shares a recap or a song with the file (Refused).
func Place(sub, file []Line) Result {
	res := Result{Lines: make([]Placed, len(sub))}
	order := byStart(sub)
	fileOrder := slices.DeleteFunc(byStart(file), func(i int) bool { return strings.TrimSpace(file[i].Text) == "" })
	if len(order) == 0 || len(fileOrder) == 0 {
		return res
	}
	s, f := pick(sub, order), pick(file, fileOrder)
	for i, l := range s {
		if !(l.End > l.Start && l.End <= maxTime) {
			s[i].End = l.Start + noLength
		}
	}

	pairs := candidates(s, f)
	best, rate := track{}, 0.0
	for _, r := range rates {
		if t, ok := follow(supported(pairs, s, f, r), len(s)); ok && (rate == 0 || t.score > best.score) {
			best, rate = t, r
		}
	}
	if rate == 0 {
		return res
	}
	anchors := settle(best, s)
	if len(anchors) == 0 {
		return res
	}
	placed := carry(anchors, s, rate)
	n := 0
	for _, p := range placed {
		if p.State != Unplaced {
			n++
		}
	}
	if float64(n) < minPlaced*float64(len(s)) {
		res.Refused = true
		return res
	}
	setEnds(placed, s, rate)
	for i, p := range placed {
		res.Lines[order[i]] = p
		if p.State == Proven {
			res.Anchors++
		}
	}
	res.Rate, res.Share = rate, float64(res.Anchors)/float64(len(sub))
	return res
}

// byStart returns the indexes of the lines with a sane start, in time order.
func byStart(lines []Line) []int {
	var out []int
	for i, l := range lines {
		if math.Abs(l.Start) <= maxTime {
			out = append(out, i)
		}
	}
	slices.SortStableFunc(out, func(a, b int) int { return compare(lines[a].Start, lines[b].Start) })
	return out
}

func pick(lines []Line, order []int) []Line {
	out := make([]Line, len(order))
	for i, o := range order {
		out[i] = lines[o]
	}
	return out
}

func compare(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Letters written as base + combining mark, after lower-casing.
var compose = strings.NewReplacer("ı\u0307", "i", "i\u0307", "i", "g\u0306", "ğ", "s\u0327", "ş", "c\u0327", "ç",
	"o\u0308", "ö", "u\u0308", "ü", "a\u0302", "a", "â", "a")

// Stems are the words Place compares a line by.
func Stems(text string) []string { return stems(text) }

// stems returns the distinct words of a line without what follows an apostrophe (Turkish case endings), cut to a few
// letters.
func stems(text string) []string {
	r := []rune(compose.Replace(strings.ToLowerSpecial(unicode.TurkishCase, text)))
	word := func(c rune) bool { return unicode.IsLetter(c) || unicode.IsNumber(c) }
	var out []string
	for i := 0; i < len(r); {
		if (r[i] == '\'' || r[i] == '’') && i+1 < len(r) && unicode.IsLetter(r[i+1]) {
			for i++; i < len(r) && unicode.IsLetter(r[i]); i++ {
			}
			continue
		}
		if !word(r[i]) {
			i++
			continue
		}
		from := i
		for ; i < len(r) && word(r[i]); i++ {
		}
		if w := string(r[from:min(i, from+stemLen)]); !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// candidates pairs subtitle lines with file lines that share enough rare words.
func candidates(sub, file []Line) []pair {
	subWords, fileWords := make([][]string, len(sub)), make([][]string, len(file))
	seen, where := map[string]int{}, map[string][]int{}
	for i, l := range file {
		fileWords[i] = stems(l.Text)
		for _, w := range fileWords[i] {
			seen[w]++
			where[w] = append(where[w], i)
		}
	}
	for i, l := range sub {
		subWords[i] = stems(l.Text)
		for _, w := range subWords[i] {
			seen[w]++
		}
	}
	weight := make(map[string]float64, len(seen))
	for w, n := range seen {
		idf := math.Log(float64(len(sub)+len(file)) / float64(n))
		weight[w] = idf * idf
	}
	length := func(words []string) float64 {
		sum := 0.0
		for _, w := range words {
			sum += weight[w]
		}
		return math.Sqrt(sum)
	}
	fileLen := make([]float64, len(file))
	for i, w := range fileWords {
		fileLen[i] = length(w)
	}

	var out []pair
	shared := make([]float64, len(file))
	var hit []int
	for i, words := range subWords {
		for _, w := range words {
			for _, j := range where[w] {
				if shared[j] == 0 {
					hit = append(hit, j)
				}
				shared[j] += weight[w]
			}
		}
		l, first := length(words), len(out)
		for _, j := range hit {
			if v := shared[j]; v >= minWeight {
				if cos := v / (l * fileLen[j]); cos >= minCosine {
					out = append(out, pair{sub: i, file: j, score: min(1, cos) * min(1, v/fullWeight)})
				}
			}
			shared[j] = 0
		}
		hit = hit[:0]
		if len(out)-first > maxPlaces {
			out = out[:first]
		}
	}
	return out
}

// supported keeps the pairs whose time shift other lines near them name too, by shift.
func supported(pairs []pair, sub, file []Line, rate float64) []pair {
	ps := slices.Clone(pairs)
	for i := range ps {
		p := &ps[i]
		p.at = sub[p.sub].Start
		p.shift = file[p.file].Start - p.at*rate
	}
	slices.SortStableFunc(ps, func(a, b pair) int { return compare(a.shift, b.shift) })

	var out []pair
	counted := make([]int, len(sub))
	lo := 0
	for a, p := range ps {
		for p.shift-ps[lo].shift > sameShift {
			lo++
		}
		lines, sum := 0, 0.0
		enough := func() bool { return lines >= minSupport && sum >= 1 }
		for b := lo; b < len(ps) && ps[b].shift-p.shift <= sameShift && !enough(); b++ {
			o := ps[b]
			if o.sub == p.sub || counted[o.sub] == a+1 || math.Abs(o.at-p.at) > supportSpan {
				continue
			}
			counted[o.sub] = a + 1
			lines++
			sum += o.score
		}
		if enough() {
			out = append(out, p)
		}
	}
	return out
}

type track struct {
	score float64
	shift []float64 // per subtitle line
	pairs [][]pair  // per subtitle line
}

// follow finds the best path of shifts through the lines, where a new shift has to pay for itself.
func follow(pairs []pair, lines int) (track, bool) {
	if len(pairs) == 0 {
		return track{}, false
	}
	t := track{shift: make([]float64, lines), pairs: make([][]pair, lines)}
	var bins []int
	index := map[int]int{}
	for _, p := range pairs {
		t.pairs[p.sub] = append(t.pairs[p.sub], p)
		if b := bin(p.shift); len(bins) == 0 || bins[len(bins)-1] != b {
			index[b] = len(bins)
			bins = append(bins, b)
		}
	}
	score := make([]float64, len(bins))
	from := make([]int, lines) // the shift a jump at this line comes from
	words := (len(bins) + 63) / 64
	jumped := make([]uint64, lines*words)
	for i := range lines {
		m := top(score)
		from[i] = m
		floor := score[m] - changeCost
		row := jumped[i*words : (i+1)*words]
		for q, v := range score {
			if floor > v {
				score[q] = floor
				row[q/64] |= 1 << (q % 64)
			}
		}
		for _, p := range t.pairs[i] {
			for d := -1; d <= 1; d++ {
				if q, ok := index[bin(p.shift)+d]; ok {
					if d == 0 {
						score[q] += p.score
					} else {
						score[q] += p.score * 0.7
					}
				}
			}
		}
	}
	q := top(score)
	t.score = score[q]
	for i := lines - 1; i >= 0; i-- {
		t.shift[i] = float64(bins[q]) * binSize
		if jumped[i*words+q/64]&(1<<(q%64)) != 0 {
			q = from[i]
		}
	}
	return t, true
}

func bin(shift float64) int { return int(math.Floor(shift/binSize + 0.5)) }

func top(v []float64) int {
	m := 0
	for i := range v {
		if v[i] > v[m] {
			m = i
		}
	}
	return m
}

// settle takes the best pair of every line on the track and replaces its shift by the median of its neighbours'.
func settle(t track, sub []Line) []anchor {
	var on []anchor
	for i, ps := range t.pairs {
		best := -1
		for k, p := range ps {
			if math.Abs(p.shift-t.shift[i]) <= trackReach && (best < 0 || p.score > ps[best].score) {
				best = k
			}
		}
		if best >= 0 {
			on = append(on, anchor{i, ps[best].shift})
		}
	}
	var out []anchor
	for k, a := range on {
		var near []float64
		for _, o := range on[max(0, k-medianReach):min(len(on), k+medianReach+1)] {
			if math.Abs(o.shift-a.shift) <= trackReach && math.Abs(sub[o.sub].Start-sub[a.sub].Start) <= medianSpan {
				near = append(near, o.shift)
			}
		}
		if len(near) >= 3 {
			slices.Sort(near)
			out = append(out, anchor{a.sub, near[len(near)/2]})
		}
	}
	return out
}

// carry places the proven lines, and the others where the proven lines around them agree.
func carry(anchors []anchor, sub []Line, rate float64) []Placed {
	out := make([]Placed, len(sub))
	put := func(i int, shift float64, s State) {
		start, end := sub[i].Start*rate+shift, sub[i].End*rate+shift
		if end > 0 { // otherwise it is over before the file begins
			out[i] = Placed{Start: start, End: end, State: s}
		}
	}
	edge := func(from, to int, a anchor) {
		for i := from; i < to; i++ {
			if math.Abs(sub[i].Start-sub[a.sub].Start) <= edgeSpan {
				put(i, a.shift, Carried)
			}
		}
	}
	edge(0, anchors[0].sub, anchors[0])
	for k, a := range anchors {
		put(a.sub, a.shift, Proven)
		if k+1 == len(anchors) {
			edge(a.sub+1, len(sub), a)
			break
		}
		b := anchors[k+1]
		if math.Abs(a.shift-b.shift) > bridgeShift || sub[b.sub].Start-sub[a.sub].Start > bridgeSpan {
			continue
		}
		for i := a.sub + 1; i < b.sub; i++ {
			put(i, a.shift+(b.shift-a.shift)*float64(i-a.sub)/float64(b.sub-a.sub), Carried)
		}
	}
	return out
}

// setEnds cuts a line at the start of the next one. Lines that start together in the subtitle stay together.
func setEnds(placed []Placed, sub []Line, rate float64) {
	var order []int
	for i, p := range placed {
		if p.State != Unplaced {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return compare(placed[a].Start, placed[b].Start) })
	for k, i := range order {
		p := &placed[i]
		for _, n := range order[k+1:] {
			if placed[n].Start >= p.End {
				break
			}
			if sub[n].Start != sub[i].Start && placed[n].Start > p.Start {
				p.End = placed[n].Start
				break
			}
		}
		p.Start = max(0, p.Start)
	}
}

const (
	saidReach  = 15.0 // seconds around a line's place where its words are looked for
	saidCosine = 0.5
	saidWeight = 20.0
	saidClear  = 0.75 // of its likeness no other line there may reach
)

// Match is the line of the file that says the same as a subtitle line; File is -1 without one.
type Match struct {
	File  int
	Score float64 // likeness, 1 for the same words
}

// Said finds the file line of every subtitle line that stands about where it belongs (sub in file time). A
// line that is as much like a second one there has none.
func Said(sub, file []Line) []Match {
	out := make([]Match, len(sub))
	at := byStart(file)
	words, mine, bag := weighed(sub, file)
	length := func(words []string) float64 {
		sum := 0.0
		for _, w := range words {
			sum += bag[w]
		}
		return math.Sqrt(sum)
	}
	for i, l := range sub {
		out[i].File = -1
		second, own := 0.0, length(mine[i])
		from, _ := slices.BinarySearchFunc(at, l.Start-saidReach, func(j int, t float64) int { return compare(file[j].Start, t) })
		for _, j := range at[from:] {
			if file[j].Start > l.Start+saidReach {
				break
			}
			shared := 0.0
			for _, w := range words[j] {
				if slices.Contains(mine[i], w) {
					shared += bag[w]
				}
			}
			if shared < saidWeight {
				continue
			}
			if v := shared / (own * length(words[j])); v > out[i].Score {
				out[i], second = Match{j, v}, out[i].Score
			} else {
				second = max(second, v)
			}
		}
		if out[i].Score < saidCosine || second >= saidClear*out[i].Score {
			out[i] = Match{File: -1}
		}
	}
	return out
}

// Likeness tells how alike a subtitle line and the file are where the line would stand.
type Likeness struct {
	file       []Line
	at         []int // of file, by start
	longest    float64
	words, sub [][]string
	bag        map[string]float64
}

func NewLikeness(sub, file []Line) *Likeness {
	l := &Likeness{file: file, at: byStart(file)}
	l.words, l.sub, l.bag = weighed(sub, file)
	for _, f := range file {
		l.longest = max(l.longest, min(f.End-f.Start, likeLong))
	}
	return l
}

const (
	likeNear = 0.5  // seconds a line of the file may lie outside the subtitle line
	likeLong = 15.0 // no line is shown longer
)

// At is the likeness of subtitle line i, shown from start to end, to the lines the file has then: to the closest one
// or to all together. -1: the line or the file has no words there. off is how long after start the closest one starts.
func (l *Likeness) At(i int, start, end float64) (like, off float64) {
	mine := l.sub[i]
	if len(mine) == 0 {
		return -1, 0
	}
	cosine := func(theirs []string) float64 {
		shared, a, b := 0.0, 0.0, 0.0
		for _, w := range mine {
			a += l.bag[w]
		}
		for _, w := range theirs {
			if b += l.bag[w]; slices.Contains(mine, w) {
				shared += l.bag[w]
			}
		}
		if shared == 0 {
			return 0
		}
		return shared / math.Sqrt(a*b)
	}
	best := -1.0
	var all []string
	from, _ := slices.BinarySearchFunc(l.at, start-l.longest-likeNear, func(j int, t float64) int { return compare(l.file[j].Start, t) })
	for _, j := range l.at[from:] {
		f := l.file[j]
		if f.Start > end+likeNear {
			break
		}
		if f.End < start-likeNear || len(l.words[j]) == 0 {
			continue
		}
		if c := cosine(l.words[j]); c > best {
			best, off = c, f.Start-start
		}
		for _, w := range l.words[j] {
			if !slices.Contains(all, w) {
				all = append(all, w)
			}
		}
	}
	if len(all) > 0 {
		best = max(best, cosine(all))
	}
	return best, off
}

// weighed are the words of both and the weight of each word: rare ones say more.
func weighed(sub, file []Line) (words, mine [][]string, bag map[string]float64) {
	words, mine, bag = make([][]string, len(file)), make([][]string, len(sub)), map[string]float64{}
	for i, l := range file {
		words[i] = stems(l.Text)
	}
	for i, l := range sub {
		mine[i] = stems(l.Text)
	}
	for _, ls := range [][][]string{words, mine} {
		for _, l := range ls {
			for _, w := range l {
				bag[w]++
			}
		}
	}
	for w, n := range bag {
		idf := math.Log(float64(len(sub)+len(file)) / n)
		bag[w] = idf * idf
	}
	return words, mine, bag
}
