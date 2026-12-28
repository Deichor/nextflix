package subtitles

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"nextflix/internal/platform/linewords"
)

// What an answer says about the proof (X-Subtitle-Proven).
const (
	provenYes      = "yes"
	provenPart     = "part" // its lines have the file's times, but some of those are not confirmed
	provenChecking = "checking"
	provenNo       = "no"
)

// fitProven is fitOf's answer for a subtitle whose lines are proven.
const fitProven = 2

// linesMeta is how the lines of a proven result were placed. The unplaced ones are not shown; Near, Chosen, Likely
// and Credits are shown without a proof of their own (lines_open.go).
type linesMeta struct {
	Version   int     `json:"version"`
	Total     int     `json:"total"`
	Unplaced  []int   `json:"unplaced,omitempty"` // indexes of the cues of the subtitle whose lines are served
	PastEnd   int     `json:"past_end,omitempty"` // of them: past the end of the file
	Near      int     `json:"near,omitempty"`
	Chosen    int     `json:"chosen,omitempty"`
	Likely    []int   `json:"likely,omitempty"` // indexes of cues, as Unplaced
	Credits   int     `json:"credits,omitempty"`
	Conflicts int     `json:"conflicts,omitempty"`
	Pattern   float64 `json:"pattern"` // shares proven by each
	Words     float64 `json:"words"`
}

// keptLines reports a result made by the proof of its lines, by this version and with its cues.
func (y *syncer) keptLines(key string) bool {
	m := y.meta(key)
	return m != nil && m.Lines != nil && !m.stale() && y.svc.files.has("synced", key, ".vtt")
}

func linesFlight(key string) string { return "linesub|" + key }

// startLines starts the proof of a subtitle's lines in the background, once per result, unless it
// has one or its last job says that there is nothing new to try.
func (y *syncer) startLines(inner, hash string, index int, base []byte, pre bool) {
	key, ok := y.linesWanted(inner, hash, index)
	if !ok {
		return
	}
	y.startLinesJob(linesFlight(key), key, inner, hash, index, pre, func(ctx context.Context) (linesTry, error) {
		t, err := y.proveLines(ctx, inner, hash, index, base)
		if t.done = y.keptLines(key); t.done {
			y.startFill(y.fillOf(inner, hash, index), pre)
		}
		return t, err
	})
}

// startLinesJob runs a job of the proof in the background under its flight key and notes how it went.
func (y *syncer) startLinesJob(flight, key, id, hash string, index int, pre bool, job func(context.Context) (linesTry, error)) {
	y.svc.flights.start(flight, func() (any, error) {
		limit := syncJobLimit
		if pre {
			limit = syncPreJobLimit
		}
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		ctx = y.withLineBudget(ctx)
		if pre {
			ctx = context.WithValue(ctx, preTimingKey{}, &preTiming{hash: hash, index: index, cancel: cancel})
		}
		t := linesTry{speech: -1}
		err := guardTiming(func() (err error) {
			t, err = job(ctx)
			return err
		})
		if err != nil && ctx.Err() == nil && !errors.Is(err, errLinesFailed) {
			log.Printf("subtitles: lines of %s on %s:%d: %v id=%s", shortSubID(id), hash[:8], index, err, syncLogID(id, hash, index))
		}
		if t.done || pre && ctx.Err() != nil { // no room or no time before the file played: its first request tries again
			return nil, err
		}
		y.noteTry(key, t)
		return nil, err
	})
}

func (y *syncer) noteTry(key string, t linesTry) {
	t.at = time.Now()
	y.lines.mu.Lock()
	defer y.lines.mu.Unlock()
	if len(y.lines.tried) > 5000 {
		clear(y.lines.tried)
	}
	y.lines.tried[key] = t
}

// lastTry is the job of a result that ended without one, false when none ran.
func (y *syncer) lastTry(key string) (linesTry, bool) {
	y.lines.mu.Lock()
	defer y.lines.mu.Unlock()
	t, ok := y.lines.tried[key]
	return t, ok
}

func (y *syncer) linesWanted(inner, hash string, index int) (string, bool) {
	_, lang, _, err := decodeID(inner)
	if err != nil || !y.svc.cfg.Lines || lang != linesLang {
		return "", false
	}
	key, err := syncKey(inner, hash, index)
	if err != nil || y.keptLines(key) {
		return "", false
	}
	t, ok := y.lastTry(key)
	switch {
	case !ok:
		return key, true
	case t.final:
		return "", false
	case t.speech >= 0:
		if y.svc.flights.running("sync|" + key) {
			return key, true
		}
		f := y.knownFilm(syncFileKey(hash, index))
		return key, f == nil || f.usable() || t.retry && time.Since(t.at) > syncRetryAfter || len(y.heardWith(hash, index, f)) > t.speech
	}
	return key, time.Since(t.at) > syncRetryAfter
}

// provenOn says of an answer whose lines have the file's times how much of those is confirmed by now. The lines do
// not depend on it: they stay where they are when more is. loose: the place of some is only likely.
func (y *syncer) provenOn(a FileAnswer, hash string, index int, loose bool) FileAnswer {
	fk := syncFileKey(hash, index)
	f := y.knownFilm(fk)
	if f != nil && f.outside() {
		y.checkFilm(hash, index, f)
		f = y.knownFilm(fk)
	}
	switch {
	case f == nil:
		a.Proven, a.unsettled = provenPart, true
	case f.outside():
		a.Proven, a.unsettled = provenPart, true
		if y.svc.flights.running(hearingFlight(fk)) || y.moreSpeech(hash, index) {
			a.Proven = provenChecking
		}
	case len(f.Doubt) > 0 || loose:
		a.Proven = provenPart
	default:
		a.Proven = provenYes
	}
	return a
}

// loose reports whether a result shows lines whose place is only the likelier one.
func (y *syncer) loose(key string) bool {
	m := y.meta(key)
	return m != nil && m.Lines != nil && len(m.Lines.Likely) > 0
}

// pretimeLines is startLines for a file that does not play yet (pretimeOne).
func (y *syncer) pretimeLines(ctx context.Context, inner, hash string, index int) {
	if _, ok := y.linesWanted(inner, hash, index); !ok {
		return
	}
	if base, err := y.svc.File(ctx, inner); err == nil {
		y.startLines(inner, hash, index, base, true)
	}
}

// untilProven keeps the players asking while the proof of a subtitle's lines runs (also when an older version of it
// left some), and gives them one that came while the answer was made.
func (y *syncer) untilProven(key, inner, hash string, index int, base []byte, a FileAnswer) FileAnswer {
	if _, lang, _, err := decodeID(inner); err != nil || lang != linesLang || !y.svc.cfg.Lines {
		return a
	}
	if (!a.lines || a.stale) && y.svc.flights.running(linesFlight(key)) {
		if a.Proven = provenChecking; !a.Partial {
			a.VTT, a.Partial = renderVTT(vttCues(a.VTT), true), true
		}
		return a
	}
	if (!a.lines || a.stale) && y.keptLines(key) {
		if b, ok := y.result(key, base); ok {
			a = b
		}
	}
	if a.stale {
		// The lines as they were, never the last word: the players ask on until the new result is there
		a.Proven, a.unsettled = provenChecking, true
		if !a.Partial {
			a.Sync = syncStateLive
		}
		return a
	}
	if a.lines {
		return y.provenOn(a, hash, index, y.loose(key))
	}
	a.Proven = provenNo
	t, _ := y.lastTry(key)
	a.unsettled = !t.final
	if !t.final && t.speech >= 0 && y.moreSpeech(hash, index) {
		a.Proven = provenChecking
	}
	if s := a.Sync; !a.Partial && (s == syncStatePending || s == syncStateLive || s == syncStateFailed) {
		a.Proven = provenChecking // the players would keep it as final
	}
	return a
}

// proveLines places the lines of a subtitle on the file and stores the result when it is proven. A
// subtitle whose words are not the file's is replaced by the first other one that is.
func (y *syncer) proveLines(ctx context.Context, inner, hash string, index int, base []byte) (linesTry, error) {
	start := time.Now()
	again := linesTry{speech: -1}
	film, err := y.lineFilm(ctx, hash, index)
	if err != nil {
		return again, err
	}
	key, err := syncKey(inner, hash, index)
	if err != nil {
		return again, err
	}
	for film.State == linesUnchecked && !film.Checked {
		ok, n, why := y.checkFilm(hash, index, film)
		if !ok && !y.svc.flights.running("sync|"+key) {
			if y.readHearing(ctx, hash, index, film) {
				continue
			}
			log.Printf("subtitles: lines of %s on %s:%d wait: its base is not confirmed, %s id=%s", shortSubID(inner), hash[:8], index, why,
				syncLogID(inner, hash, index))
			return linesTry{speech: n, retry: ctx.Err() != nil || y.recentlyFailed(heardFailed(syncFileKey(hash, index)))}, nil
		}
		if !ok {
			// The timing by the speech reads it now
			select {
			case <-time.After(y.lines.poll):
			case <-ctx.Done():
				return linesTry{speech: n}, ctx.Err()
			}
		}
		if film, err = y.lineFilm(ctx, hash, index); err != nil {
			return again, err
		}
	}
	if !film.usable() {
		log.Printf("subtitles: lines of %s on %s:%d: nothing to prove them with: %s id=%s", shortSubID(inner), hash[:8], index, film.Why,
			syncLogID(inner, hash, index))
		return linesTry{final: true}, nil
	}

	p, w := y.placeSub(ctx, hash, index, film, base, true, func(p linePlacing) {
		y.askWords(key, true)
		y.useShifts(ctx, key, inner, hash, index, base, clearShifts(p, film))
	})
	defer y.askWords(key, false)
	if p.proven {
		y.storeLines(key, inner, hash, index, base, syncMeta{State: syncStateProven}, p, start)
		return linesTry{final: true}, nil
	}
	logLines(inner, hash, index, "not proven: "+p.why, p, start)
	if p.other || p.conflicts > 0 && len(p.cues) == 0 {
		y.useShifts(ctx, key, inner, hash, index, base, nil) // the words speak against the pattern
	}
	if !p.other {
		return linesTry{final: w.whole, speech: -1}, ctx.Err()
	}
	for _, alt := range y.alternatives(hash, index, inner) {
		if cues, _ := y.provenCues(ctx, hash, index, film, alt); cues == nil {
			continue
		}
		altKey, err := syncKey(alt, hash, index)
		if err != nil {
			continue
		}
		if a, ok := y.result(altKey, nil); ok {
			m := *y.meta(altKey)
			m.State, m.ReplacedBy = syncStateReplaced, alt
			y.storeWatched(key, inner, hash, index, base, y.meta(key), m, a.VTT)
			log.Printf("subtitles: lines of %s on %s:%d: replaced by %s, whose lines are proven id=%s", shortSubID(inner), hash[:8], index,
				shortSubID(alt), syncLogID(inner, hash, index))
			return linesTry{final: true}, nil
		}
	}
	return again, ctx.Err()
}

// placeSub places a subtitle by its pattern and, when that leaves lines of a Turkish one open (open is called), by
// the words too.
func (y *syncer) placeSub(ctx context.Context, hash string, index int, film *lineFilm, sub []byte, turkish bool, open func(linePlacing)) (linePlacing, fileWords) {
	cues := vttCues(sub)
	base := film.base()
	ref, _, _ := y.knownRef(hash, index)
	base.speech = y.speechOf(hash, index, ref)
	place := func(words []linewords.Line, whole bool) linePlacing {
		y.lines.sem <- struct{}{}
		defer func() { <-y.lines.sem }()
		return placeLines(cues, base, words, whole)
	}
	p := place(nil, false)
	if p.alone() || !turkish {
		return p, fileWords{}
	}
	if open != nil {
		open(p)
	}
	w := y.fileWords(ctx, hash, index, film)
	if len(w.lines) == 0 {
		return p, w
	}
	return place(w.lines, w.whole), w
}

// storeLines stores the placed lines of a subtitle and returns the result.
func (y *syncer) storeLines(key, inner, hash string, index int, base []byte, m syncMeta, p linePlacing, start time.Time) syncMeta {
	m.Fit, m.Ref = p.fit, "lines"
	m.Lines = &linesMeta{Version: linesVersion, Total: p.total, Unplaced: p.unplaced, PastEnd: p.pastEnd, Conflicts: p.conflicts,
		Near: p.count(shownNear), Chosen: p.count(shownChosen), Likely: p.likely, Credits: p.count(shownCredit),
		Pattern: p.pattern, Words: p.words}
	y.storeWatched(key, inner, hash, index, base, y.meta(key), m, renderVTT(p.cues, false))
	logLines(inner, hash, index, m.State, p, start)
	if y.svc.cfg.LiveTiming {
		y.offerSameCut(inner, syncFileKey(hash, index))
	}
	return m
}

func logLines(inner, hash string, index int, state string, p linePlacing, start time.Time) {
	fit, more := "", ""
	if n := len(p.cues) - p.sure; n > 0 {
		more = fmt.Sprintf("; %d more shown: %d between near shifts, %d on a shift by evidence, %d on the likelier one, %d of the translator", n,
			p.count(shownNear), p.count(shownChosen), p.count(shownLikely), p.count(shownCredit))
	}
	if len(p.fit.Segments) > 0 {
		fit = fmt.Sprintf(", scale %.4f, offsets %s", p.fit.Scale, offsetsText(p.fit))
	}
	log.Printf("subtitles: lines of %s on %s:%d: %s (%d of %d lines placed%s; %d not shown, %d of them past the end; proven by the pattern %.0f %%, by the words %.0f %%, %d conflicts%s; %s) id=%s",
		shortSubID(inner), hash[:8], index, state, p.sure, p.total, more, len(p.unplaced), p.pastEnd, 100*p.pattern, 100*p.words,
		p.conflicts, fit, time.Since(start).Round(100*time.Millisecond), syncLogID(inner, hash, index))
}

// The window reads of the timing (hundreds of MB) are not needed for a subtitle whose lines the index proves:
// they wait until the pattern was tried, at most linesHeadStart, and stop once the proof is there.
var linesHeadStart = 3 * time.Second // tests shorten it

var errLinesProven = errors.New("its lines are proven")

type proofKey struct{}

// proofWait is the proof the window reads of a timing job watch.
type proofWait struct {
	y         *syncer
	key, hash string
	index     int
}

func (y *syncer) askWords(key string, on bool) {
	y.lines.mu.Lock()
	defer y.lines.mu.Unlock()
	if on {
		y.lines.words[key] = true
	} else {
		delete(y.lines.words, key)
	}
}

func (y *syncer) untilPlaced(ctx context.Context, inner, hash string, index int) context.Context {
	key, err := syncKey(inner, hash, index)
	if err != nil || !y.svc.flights.running(linesFlight(key)) {
		return ctx
	}
	return context.WithValue(ctx, proofKey{}, &proofWait{y, key, hash, index})
}

func linesProven(ctx context.Context) bool {
	w, _ := ctx.Value(proofKey{}).(*proofWait)
	return w != nil && w.y.keptLines(w.key)
}

func waitPlaced(ctx context.Context) {
	w, _ := ctx.Value(proofKey{}).(*proofWait)
	if w == nil {
		return
	}
	for end := time.Now().Add(linesHeadStart); time.Now().Before(end) && w.y.svc.flights.running(linesFlight(w.key)); {
		f := w.y.knownFilm(syncFileKey(w.hash, w.index))
		w.y.lines.mu.Lock()
		words := w.y.lines.words[w.key]
		w.y.lines.mu.Unlock()
		if words || f != nil && !f.usable() || w.y.keptLines(w.key) || sleepCtx(ctx, w.y.lines.poll/4) != nil {
			return
		}
	}
}
