package subtitles

import (
	"cmp"
	"context"
	"errors"
	"log"
	"math"
	"slices"
	"time"

	"nextflix/internal/platform/lineclock"
)

// A base only one track speaks for may belong to another cut: moved as a whole, or from some scene on. The
// speech tells. Every stretch counts, for each shift, how many of its lines start with the speech; and
// wherever a cut could be, the stretches behind it must together be for the one shift and against every
// other. The base is confirmed from the first to the last stretch for which that holds.
//
// A subtitle of somebody else that keeps one shift to the base does not help: 26 of the 60 films below have one,
// each with the very line times of the track, so it was made from it and shares its cuts.
//
// Measured on 60 films heard as a whole, their lines moved in 43 ways: no part with a line 1 s off or more was
// confirmed (7,740 tries each with 6, 8, 10 and 12 stretches). A shift there and back between two stretches is not seen.
const (
	heardReach   = 8.0 // seconds the lines are moved by to compare
	heardEvery   = 0.05
	heardShifts  = 2*int(heardReach/heardEvery) + 1
	heardWidth   = 0.35 // a line this far from the speech counts nothing
	heardLagLo   = -0.35
	heardLagHi   = 0.6
	heardLines   = 4    // of a stretch, for a voice
	heardNear    = 0.15 // a stretch may have its shift this far from the film's...
	heardOther   = 0.65 // ...and this far away it is another one
	heardMinimum = 4    // stretches
	heardCut     = 0.5  // how clearly those behind any cut must speak...
	heardAll     = 0.8  // ...and all together
	heardAgainst = -0.8 // one stretch against the shift
	heardDoubt   = -0.4 // two or three together
	heardOuter   = 0.2  // the outer half of the first and the last stretch
	heardSpan    = 0.5  // of the film's dialogue, for a part worth looking at
	heardCover   = 0.9  // of its lines, for a base that can be used

	heardRow       = 3                  // reads that fail in a row end a round
	heardReadsMost = 3 * syncMaxWindows // reads of a file, also when most say nothing
)

// heardPart is what the speech of a stretch says about the lines in it.
type heardPart struct {
	w     refWindow
	at    float64 // its middle
	n     int     // lines
	curve []float64
}

// hearLines holds line starts against a stretch of speech; false when it has too few of them.
func hearLines(starts []float64, w refWindow) (heardPart, bool) {
	from, to := w.Start+0.5, w.end()-0.5
	lo, _ := slices.BinarySearch(starts, from)
	hi, _ := slices.BinarySearch(starts, to)
	p := heardPart{at: (w.Start + w.end()) / 2, w: w, n: hi - lo}
	if p.n < heardLines {
		return p, false
	}
	var onsets []float64
	for _, i := range onsetFrames(w.Speech) {
		onsets = append(onsets, w.Start+float64(i)/syncRate)
	}
	p.curve = make([]float64, heardShifts)
	if len(onsets) == 0 {
		return p, true
	}
	for k := range p.curve {
		by := float64(k)*heardEvery - heardReach
		for _, x := range starts[lo:hi] {
			d := math.Abs(onsets[nearestAt(onsets, x+by)] - x - by)
			p.curve[k] += math.Max(0, 1-d/heardWidth)
		}
	}
	return p, true
}

// heardBase is what the speech says about a base.
type heardBase struct {
	ok   bool
	part lineclock.Span // confirmed
	lag  float64        // of the speech behind the lines
	why  string
}

// hearBase judges the lines of a base, sorted, by the speech known of the file.
func hearBase(starts []float64, speech []refWindow) heardBase {
	var parts []heardPart
	for _, w := range speech {
		if p, ok := hearLines(starts, w); ok {
			parts = append(parts, p)
		}
	}
	slices.SortFunc(parts, func(a, b heardPart) int { return cmp.Compare(a.at, b.at) })
	m := len(parts)
	if m < heardMinimum {
		return heardBase{why: "too little speech with lines"}
	}
	// sums[i] is the first i stretches together
	sums, lines := make([][]float64, m+1), make([]int, m+1)
	sums[0] = make([]float64, heardShifts)
	for i, p := range parts {
		lines[i+1], sums[i+1] = lines[i]+p.n, make([]float64, heardShifts)
		for k, v := range p.curve {
			sums[i+1][k] = sums[i][k] + v
		}
	}
	best := 0
	for k, v := range sums[m] {
		if v > sums[m][best]+1e-9 {
			best = k
		}
	}
	out := heardBase{lag: float64(best)*heardEvery - heardReach}
	if out.lag < heardLagLo-1e-9 || out.lag > heardLagHi+1e-9 {
		out.why = "the speech is elsewhere"
		return out
	}

	near, other := int(math.Round(heardNear/heardEvery)), int(math.Round(heardOther/heardEvery))
	here := make([]float64, m+1)
	for i, p := range parts {
		here[i+1] = here[i] + slices.Max(p.curve[max(0, best-near):min(heardShifts, best+near+1)])
	}
	elsewhere := func(curve []float64) (most float64) {
		for k, v := range curve {
			if k <= best-other || k >= best+other {
				most = max(most, v)
			}
		}
		return most
	}
	// clearly is how much more stretches i to j are for the shift than for any other, by the noise of their lines
	diff := make([]float64, heardShifts)
	clearly := func(i, j int) float64 {
		for k := range diff {
			diff[k] = sums[j+1][k] - sums[i][k]
		}
		return (here[j+1] - here[i] - elsewhere(diff)) / math.Sqrt(float64(lines[j+1]-lines[i]))
	}
	a, b := 0, m-1
	for cut := true; cut && b-a+1 >= heardMinimum; {
		cut = false
		for i := b; i > a && !cut; i-- {
			if clearly(i, b) < heardCut {
				b, cut = b-1, true
			}
		}
		for j := a; j < b && !cut; j++ {
			if clearly(a, j) < heardCut {
				a, cut = a+1, true
			}
		}
	}
	if b-a+1 < heardMinimum || clearly(a, b) < heardAll {
		out.why = "the speech is not clearly for it"
		return out
	}
	for i := a; i <= b; i++ {
		for n := range 3 {
			if j := i + n; j <= b && (n == 0 && clearly(i, i) <= heardAgainst || n > 0 && clearly(i, j) <= heardDoubt) {
				out.why = "a stretch of the speech is against it"
				return out
			}
		}
	}
	// A cut may lie in the outermost stretches: their outer half says itself which side it is on
	outer := func(w refWindow) bool {
		p, ok := hearLines(starts, w)
		if !ok {
			return false
		}
		return (slices.Max(p.curve[max(0, best-near):min(heardShifts, best+near+1)])-elsewhere(p.curve))/math.Sqrt(float64(p.n)) >= heardOuter
	}
	first, last := parts[a].w, parts[b].w
	half := len(first.Speech) / 2
	if out.part.From = first.end(); outer(refWindow{Start: first.Start, Speech: first.Speech[:half]}) {
		out.part.From = parts[a].at
	}
	half = len(last.Speech) / 2
	if out.part.To = last.Start; outer(refWindow{Start: last.Start + float64(half)/syncRate, Speech: last.Speech[half:]}) {
		out.part.To = parts[b].at
	}
	if out.part.To-out.part.From < heardSpan*(starts[len(starts)-1]-starts[0]) {
		out.why = "the speech is clearly for too small a part"
		return out
	}
	out.ok = true
	return out
}

// Stretches of speech read for the check.
const (
	heardReads    = 10   // when the byte budget allows them and two more (hearMore)...
	heardFewer    = 8    // ...less when not...
	heardMinReads = 6    // ...and the fewest that say something about the whole film
	heardEdge     = 8    // lines the outermost stretches must have
	heardSlack    = 75.0 // seconds a stretch may move to where more is said
	heardPlenty   = 20   // more lines are no better
)

// hearingCount is how many stretches the plan has when the byte budget allows limit of them.
func hearingCount(limit int) int { return min(limit, max(heardFewer, min(heardReads, limit-2))) }

// hearingPlan are the starts of the stretches to read, so that with the known ones n of them, with
// lines in each, spread from the first line to the last. The outermost come first: the base is only
// confirmed between them.
func hearingPlan(starts []float64, known []refWindow, duration float64, n int) []float64 {
	if n < 2 || len(starts) < heardEdge {
		return nil
	}
	lines := func(at float64) int {
		lo, _ := slices.BinarySearch(starts, at+0.5)
		hi, _ := slices.BinarySearch(starts, at+syncWindowLen-0.5)
		return hi - lo
	}
	end := math.Max(0, duration-syncWindowLen)
	first := math.Max(0, starts[0]-syncWindowLen/2)
	for first < end && lines(first) < heardEdge {
		first++
	}
	last := math.Min(end, starts[len(starts)-1]-syncWindowLen/2)
	for last > first && lines(last) < heardEdge {
		last--
	}
	step := (last - first) / float64(n-1)
	if step < syncWindowLen {
		return nil // the played audio has as much soon
	}
	free := make([]bool, n)
	for i := range free {
		free[i] = true
	}
	for _, w := range known {
		if lines(w.Start) < heardLines || len(w.Speech) < int(syncWindowLen*syncRate)/2 {
			continue
		}
		i := min(n-1, max(0, int(math.Round((w.Start-first)/step))))
		if d := math.Abs(w.Start - first - float64(i)*step); d <= syncWindowLen/2 || i > 0 && i < n-1 {
			free[i] = false
		}
	}
	var out []float64
	for _, i := range plannedOrder(n) {
		if !free[i] {
			continue
		}
		goal := math.Floor(first + float64(i)*step)
		best := goal
		if i > 0 && i < n-1 {
			for d := 5.0; d <= math.Min(heardSlack, (step-syncWindowLen)/2); d += 5 {
				for _, at := range []float64{goal - d, goal + d} {
					if min(lines(at), heardPlenty) > min(lines(best), heardPlenty) {
						best = at
					}
				}
			}
		}
		if lines(best) >= heardLines {
			out = append(out, best)
		}
	}
	return out
}

// plannedOrder is 0 to n-1, the outermost first.
func plannedOrder(n int) []int {
	out := []int{0, n - 1}
	for i := 1; i < n-1; i++ {
		out = append(out, i)
	}
	return out
}

// heardShare is the share of the lines in the confirmed part.
func heardShare(starts []float64, part lineclock.Span) float64 {
	lo, _ := slices.BinarySearch(starts, part.From)
	hi, _ := slices.BinarySearch(starts, part.To)
	return float64(hi-lo) / float64(len(starts))
}

// hearMore is where another stretch helps most after the plan: beyond the confirmed part, on the
// side with more lines left, else in the widest gap. asked: places read before, whatever that gave.
func hearMore(starts []float64, known []refWindow, asked []float64, duration float64, h heardBase) (float64, bool) {
	from, to := 0.0, duration
	if h.ok {
		lo, _ := slices.BinarySearch(starts, h.part.From)
		hi, _ := slices.BinarySearch(starts, h.part.To)
		if lo > len(starts)-hi {
			to = h.part.From
		} else {
			from = h.part.To
		}
	}
	best, most := 0.0, -1.0
	for at := from; at <= math.Min(to, duration-syncWindowLen); at += 10 {
		lo, _ := slices.BinarySearch(starts, at+0.5)
		hi, _ := slices.BinarySearch(starts, at+syncWindowLen-0.5)
		if hi-lo < heardEdge {
			continue
		}
		away := math.Inf(1)
		for _, w := range known {
			away = min(away, math.Abs(w.Start-at))
		}
		for _, t := range asked {
			away = min(away, math.Abs(t-at))
		}
		if away < syncWindowLen {
			continue
		}
		v := float64(min(hi-lo, heardPlenty))
		if !h.ok {
			v = away
		}
		if v > most {
			best, most = at, v
		}
	}
	return best, most >= 0
}

// hearingStarts are the stretches the timing reference of a file with an unconfirmed base is read at: at least as
// many as those of windowStarts, so the timing by the speech has no less. nil: those.
func (y *syncer) hearingStarts(hash string, index int, duration float64, limit int, usual []float64) []float64 {
	f := y.knownFilm(syncFileKey(hash, index))
	if f == nil || f.usable() || len(f.Track) == 0 {
		return nil
	}
	if out := hearingPlan(f.trackStarts(), nil, duration, hearingCount(limit)); len(out) >= len(usual) {
		return out
	}
	return nil
}

// ownFromIndex are the lines of the own track of a file with an unconfirmed base: only the speech has to be read.
func (y *syncer) ownFromIndex(hash string, index int, p mediaProbe) []span {
	f := y.knownFilm(syncFileKey(hash, index))
	if p.OwnSub < 0 || p.Audio < 0 || f == nil {
		return nil
	}
	return f.trackSpans()
}

type spareReadKey struct{}

func hearingFlight(fk string) string { return "linesheard|" + fk }

// readHearing reads more speech for the check of an unconfirmed base, where it helps most, until the base is
// confirmed or the byte budget of the file is used up. A file too dear for the timing reads, but for no fewer than
// heardMinReads, is read only where the playing streams leave room. It reports whether it read any. The
// stretches do not count as windows of the timing.
func (y *syncer) readHearing(ctx context.Context, hash string, index int, f *lineFilm) bool {
	for range 2 { // a job joined as it was cut goes on with this one's time
		mine := false
		call := y.svc.flights.start(hearingFlight(syncFileKey(hash, index)), func() (any, error) {
			mine = true
			n := 0
			err := guardTiming(func() (err error) {
				n, err = y.hearFile(ctx, hash, index, f.trackStarts())
				return err
			})
			return n > 0, err
		})
		select {
		case <-call.done:
		case <-ctx.Done():
			return false
		}
		if read, _ := call.val.(bool); read || mine || call.err == nil {
			return read
		}
	}
	return false
}

// hearFile is readHearing's job: it returns the stretches it read. No place is read twice, whatever came back. One that
// cannot be read is asked once more when another could be (a source that just started is slow), and again later.
func (y *syncer) hearFile(ctx context.Context, hash string, index int, starts []float64) (n int, err error) {
	fk := syncFileKey(hash, index)
	st, release := y.refState(fk)
	defer release()
	began, bytes := time.Now(), int64(0)
	var failed, open []float64 // places without an answer, those of them to be asked again
	row := 0
	defer func() {
		if n > 0 {
			log.Printf("subtitles: speech of %s:%d for its base: %d more stretches, %d MB read in %s", hash[:8], index, n, bytes>>20,
				time.Since(began).Round(100*time.Millisecond))
		}
		if len(failed) == 0 {
			return
		}
		y.askSpeech(fk, func(asked []float64) []float64 {
			return slices.DeleteFunc(asked, func(at float64) bool { return slices.Contains(failed, at) })
		})
		if ctx.Err() == nil {
			y.mu.Lock()
			y.failed[heardFailed(fk)] = time.Now()
			y.mu.Unlock()
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		st.mu.Lock() // waits for a reference that is being read
		known := y.loadRef(fk, st)
		var r syncRef
		if known {
			r = *st.ref
		}
		st.mu.Unlock()
		limit := min(r.Probe.maxWindows(), syncMaxWindows)
		if !known || r.Probe.Audio < 0 || limit < heardMinReads || y.recentlyFailed(heardFailed(fk)) {
			return n, nil
		}
		speech := y.speechOf(hash, index, r)
		asked, had := y.askSpeech(fk, nil), 0
		reads := max(len(asked), len(r.Speech))
		for _, w := range slices.Concat(r.Speech, r.Windows) {
			if w.Kind != "audio" {
				continue
			}
			asked = append(asked, w.Start)
			if tells(starts, w) {
				had++
			}
		}
		near := func(at float64) bool {
			return slices.ContainsFunc(asked, func(t float64) bool { return math.Abs(t-at) < syncWindowLen/2 })
		}
		plan := slices.DeleteFunc(hearingPlan(starts, speech, r.Probe.Duration, hearingCount(limit)), near)
		h := hearBase(starts, speech)
		if len(plan) == 0 && len(open) == 0 && h.ok && heardShare(starts, h.part) >= heardCover || had >= syncMaxWindows || reads >= heardReadsMost ||
			r.bytesRead()+y.lostBytes(fk, 0)+int64(r.Probe.Bitrate*syncWindowLen)+syncWindowExtra > syncByteBudget {
			return n, nil
		}
		at := 0.0
		if len(open) > 0 {
			at, open = open[0], open[1:]
		} else if len(plan) > 0 {
			at = plan[0]
		} else if more, ok := hearMore(starts, speech, asked, r.Probe.Duration, h); ok {
			at = more
		} else {
			return n, nil
		}
		rctx := context.WithValue(ctx, patientReadKey{}, true)
		if limit < syncMinWindows {
			rctx = context.WithValue(rctx, spareReadKey{}, hash)
		}
		if !y.waitLine(rctx, hash) {
			return n, ctx.Err()
		}
		select {
		case y.sem <- struct{}{}:
		case <-ctx.Done():
			return n, ctx.Err()
		}
		p := r.Probe
		p.OwnSub = -1
		w, err := y.readOne(rctx, torrFileURL(y.svc.cfg.TorrServerURL, hash, index), p, at)
		<-y.sem
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		y.askSpeech(fk, func(asked []float64) []float64 { return append(asked, at) })
		if err != nil {
			y.lostBytes(fk, w.Read)
			log.Printf("subtitles: speech of %s:%d for its base: %v", hash[:8], index, err)
			if row++; !slices.Contains(failed, at) {
				failed = append(failed, at)
			}
			if row >= heardRow || errors.Is(err, errFilePlays) {
				return n, nil
			}
			continue
		}
		if row = 0; n == 0 {
			open = slices.Clone(failed)
		}
		failed = slices.DeleteFunc(failed, func(t float64) bool { return t == at })
		st.mu.Lock()
		kept := y.loadRef(fk, st)
		if kept {
			c := *st.ref
			c.Speech = append(slices.Clone(c.Speech), w)
			y.saveRef(fk, st, c)
		}
		st.mu.Unlock()
		if !kept {
			return n, nil
		}
		n, bytes = n+1, bytes+w.Read
	}
}

// lostBytes is what the failed reads of a file's speech took, with more added: it counts against syncByteBudget too.
func (y *syncer) lostBytes(fk string, more int64) int64 {
	y.lines.mu.Lock()
	defer y.lines.mu.Unlock()
	if more > 0 {
		if len(y.lines.lost) > 1000 {
			clear(y.lines.lost)
		}
		y.lines.lost[fk] += more
	}
	return y.lines.lost[fk]
}

// tells reports whether a stretch says anything about the lines: it has some, and speech.
func tells(starts []float64, w refWindow) bool {
	p, ok := hearLines(starts, w)
	return ok && slices.Max(p.curve) > 0
}

// heardFailed is the key of a file whose speech could not be read for its base.
func heardFailed(fk string) string { return fk + "|heard" }

// askSpeech is where the speech of a file was asked for its base, after change (nil: none).
func (y *syncer) askSpeech(fk string, change func([]float64) []float64) []float64 {
	y.lines.mu.Lock()
	defer y.lines.mu.Unlock()
	asked := slices.Clone(y.lines.asked[fk])
	if change != nil {
		if asked = change(asked); len(y.lines.asked) > 1000 {
			clear(y.lines.asked)
		}
		y.lines.asked[fk] = slices.Clone(asked)
	}
	return asked
}
