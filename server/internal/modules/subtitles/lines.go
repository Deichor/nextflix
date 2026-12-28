package subtitles

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"sync"
	"time"

	"nextflix/internal/platform/lineclock"
	"nextflix/internal/platform/mkvindex"
)

// Proven line times. The file's own subtitle tracks say when its lines are spoken; their times are
// in the file's index, a few MB of reads (mkvindex). Where the tracks agree they are the base
// (lineclock) onto which the lines of an existing Turkish subtitle are placed one by one, each with
// a proof (lines_place.go). A subtitle placed that way is "proven": final, and it wins over every
// timing by the speech (sync.go), which goes on for all others and until the proof is there.

const (
	linesVersion = 4 // of what is kept on disk and of the results; an older one is made again
	linesKind    = "synclines"
	linesLang    = "tr"

	linesReadRate  = 1 << 20 // bytes/s of room the index reads of a file that does not play need
	linesMinSecond = 0.9     // Refused base: share of it another track agrees with to ask the speech

	otherSame = 0.05 // seconds and...
	otherCopy = 0.97 // ...share of its lines for a track with the timing of another
)

const (
	linesConfirmed = "confirmed" // the tracks agree
	linesUnchecked = "unchecked" // too few tracks to tell: usable once the speech agrees
	linesNever     = "never"     // nothing to prove with in this file
)

// lineFilm is what the index of a file says about its lines, on the player's timeline.
type lineFilm struct {
	Version int              `json:"version"`
	State   string           `json:"state"`
	Why     string           `json:"why,omitempty"`
	Checked bool             `json:"checked,omitempty"` // unchecked, and the speech agreed...
	Part    lineclock.Span   `json:"part,omitzero"`     // ...from here to there; the lines outside are shown, not proven
	Base    []float64        `json:"base,omitempty"`    // line starts not in doubt
	Doubt   []lineclock.Span `json:"doubt,omitempty"`
	Others  [][]float64      `json:"others,omitempty"`  // line starts of the tracks on the base's time, each timing once
	English []float64        `json:"english,omitempty"` // starts of its own English track that is proven on the base...
	Stream  int              `json:"stream,omitempty"`  // ...and which stream of the file it is
	Track   []lineSpan       `json:"track,omitempty"`   // unchecked: the base's lines, for the check
	Own     []ownTrack       `json:"own,omitempty"`     // its Turkish tracks (lines_own.go)
	End     float64          `json:"end,omitempty"`
}

type lineSpan struct {
	Start float64 `json:"s"`
	End   float64 `json:"e"`
}

func (f *lineFilm) usable() bool { return f.State == linesConfirmed || f.Checked }

func (f *lineFilm) base() lineBase {
	return lineBase{starts: f.Base, others: f.Others, english: f.English, doubt: f.Doubt, end: f.End}
}

// outside: lines of the base start before or after the part the speech confirmed.
func (f *lineFilm) outside() bool {
	return f.Checked && slices.ContainsFunc(f.Base, func(t float64) bool { return t < f.Part.From || t > f.Part.To })
}

// trackSpans and trackStarts are the lines of an unconfirmed base.
func (f *lineFilm) trackSpans() []span {
	out := make([]span, len(f.Track))
	for i, l := range f.Track {
		out[i] = span{l.Start, l.End}
	}
	return out
}

func (f *lineFilm) trackStarts() []float64 {
	out := make([]float64, len(f.Track))
	for i, l := range f.Track {
		out[i] = l.Start
	}
	slices.Sort(out)
	return out
}

// linesTry is a job that did not prove a subtitle: when it may run again.
type linesTry struct {
	at     time.Time
	done   bool // it did: nothing to note
	final  bool
	speech int  // stretches of speech known then, when it waits for more (-1: it does not)
	retry  bool // ...and could not read any itself: it may later
}

// heardTry is a check of a base by the speech that did not confirm it (any further).
type heardTry struct {
	n   int // stretches
	why string
}

type linesKeeper struct {
	mu     sync.Mutex
	films  map[string]*lineFilm
	failed map[string]time.Time // file key -> last index read that failed
	heard  map[string]heardTry  // file key -> what the speech last said about its base
	asked  map[string][]float64 // file key -> where its speech was read for that
	lost   map[string]int64     // file key -> bytes of the reads for that which failed
	tried  map[string]linesTry  // result key -> its last job
	own    map[string]*ownLines // result key -> judgement of an own subtitle (nil: none on disk)
	videos map[string][2]int    // torrent subtitle -> its video and whether it is a forced one
	fills  map[string]*lineFill // result key -> what fills it (nil: none on disk)
	shifts map[string]*syncFit  // result key -> the shifts of its lines when too few are proven (nil: not clear)
	words  map[string]bool      // result keys the pattern alone did not prove: the words are being asked
	sem    chan struct{}        // placings at a time (CPU)
	poll   time.Duration        // how often a job looks whether the speech was read
	store  sync.Mutex           // syncer.store: a proven result is not overwritten
}

func newLinesKeeper() *linesKeeper {
	return &linesKeeper{films: map[string]*lineFilm{}, failed: map[string]time.Time{}, heard: map[string]heardTry{}, asked: map[string][]float64{}, lost: map[string]int64{},
		tried: map[string]linesTry{}, own: map[string]*ownLines{}, videos: map[string][2]int{}, fills: map[string]*lineFill{},
		shifts: map[string]*syncFit{}, words: map[string]bool{}, sem: make(chan struct{}, 1), poll: time.Second}
}

func (y *syncer) writeLines(key string, v any) {
	b, err := json.Marshal(v)
	if err == nil {
		err = y.svc.files.write(linesKind, key, ".json", b)
	}
	if err != nil {
		log.Printf("subtitles: cache write: %v", err)
	}
}

// knownFilm is the file's lineFilm from memory or disk, nil when its index was not read yet.
func (y *syncer) knownFilm(fk string) *lineFilm {
	k := y.lines
	k.mu.Lock()
	defer k.mu.Unlock()
	if f := k.films[fk]; f != nil {
		return f
	}
	b, ok := y.svc.files.read(linesKind, "film|"+fk, ".json", 0)
	if !ok {
		return nil
	}
	var f lineFilm
	if json.Unmarshal(b, &f) != nil || f.Version != linesVersion {
		return nil
	}
	k.keepFilm(fk, &f)
	return &f
}

func (k *linesKeeper) keepFilm(fk string, f *lineFilm) {
	if len(k.films) >= 64 {
		clear(k.films)
	}
	k.films[fk] = f
}

func (y *syncer) saveFilm(fk string, f *lineFilm) {
	y.lines.mu.Lock()
	y.lines.keepFilm(fk, f)
	y.lines.mu.Unlock()
	y.writeLines("film|"+fk, f)
}

// lineFilm reads the index of the file once (one job per file, which later callers join). A failed
// read is not tried again for syncRetryAfter.
func (y *syncer) lineFilm(ctx context.Context, hash string, index int) (*lineFilm, error) {
	fk := syncFileKey(hash, index)
	for range 2 { // a job joined as it was cut goes on with this one's time
		if f := y.knownFilm(fk); f != nil {
			return f, nil
		}
		y.lines.mu.Lock()
		at := y.lines.failed[fk]
		y.lines.mu.Unlock()
		if time.Since(at) < syncRetryAfter {
			return nil, errLinesFailed
		}
		mine := false
		call := y.svc.flights.start("lines|"+fk, func() (any, error) {
			mine = true
			err := guardTiming(func() error { return y.readFilm(ctx, hash, index) })
			if err != nil && ctx.Err() == nil {
				log.Printf("subtitles: lines of %s:%d: %v", hash[:8], index, err)
				y.lines.mu.Lock()
				if len(y.lines.failed) > 1000 {
					clear(y.lines.failed)
				}
				y.lines.failed[fk] = time.Now()
				y.lines.mu.Unlock()
			}
			return nil, err
		})
		select {
		case <-call.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if mine && call.err != nil {
			return nil, call.err
		}
	}
	if f := y.knownFilm(fk); f != nil {
		return f, nil
	}
	return nil, errLinesFailed
}

var errLinesFailed = errors.New("its index could not be read")

// lineReader holds every read of the index in the gates of the timing reads.
type lineReader struct {
	y    *syncer
	hash string
	r    mkvindex.Reader
}

func (l lineReader) ReadAt(ctx context.Context, offset, length int64) ([]byte, error) {
	if err := l.y.lineGates(ctx, l.hash); err != nil {
		return nil, err
	}
	return l.r.ReadAt(ctx, offset, length)
}

// lineGates waits until no stream starts and, for a file that does not play yet, for room.
func (y *syncer) lineGates(ctx context.Context, hash string) error {
	if !y.waitLine(ctx, hash) {
		return ctx.Err()
	}
	if _, ok := y.readRoom(ctx, linesReadRate); !ok {
		return context.Cause(ctx)
	}
	return nil
}

func (y *syncer) readFilm(ctx context.Context, hash string, index int) error {
	select {
	case <-time.After(syncReadDelay):
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := y.lineGates(ctx, hash); err != nil {
		return err
	}
	start := time.Now()
	url := torrFileURL(y.svc.cfg.TorrServerURL, hash, index)
	probe, err := y.probeFile(ctx, hash, index, url)
	if err != nil {
		return err
	}
	_, size, err := rangeRead(ctx, y.svc.http, url, 0, 0)
	if err != nil {
		return errors.New("its size could not be read") // the error names the URL
	}
	x, err := mkvindex.Read(ctx, lineReader{y, hash, &mkvindex.HTTPReader{Client: y.svc.http, URL: url}}, size)
	if err != nil && !errors.Is(err, mkvindex.ErrTooLarge) {
		return fmt.Errorf("index not read after %d reads: %w", x.Reads, err)
	}
	var f *lineFilm
	how := ""
	if err != nil {
		f = &lineFilm{State: linesNever, Why: "its index is too large"}
	} else {
		y.lines.sem <- struct{}{}
		func() {
			defer func() { <-y.lines.sem }()
			f, how = filmOf(x, probe)
		}()
	}
	f.Version = linesVersion
	y.saveFilm(syncFileKey(hash, index), f)
	if f.Why != "" {
		how = f.Why
	}
	log.Printf("subtitles: lines of %s:%d: %s (%s), %d tracks, %d reads, %d KB in %d ms", hash[:8], index, f.State, how, len(x.Tracks),
		x.Reads, x.Bytes>>10, time.Since(start).Milliseconds())
	return nil
}

// filmOf judges the tracks of the index. The index counts from the container's zero, the player
// from the file's first timestamp (probe.Start).
func filmOf(x mkvindex.Index, probe mediaProbe) (*lineFilm, string) {
	if x.State != mkvindex.HasLines {
		why := x.State.String()
		if x.State == mkvindex.NotMatroska {
			why += ": " + x.Kind
		}
		return &lineFilm{State: linesNever, Why: why}, ""
	}
	byNumber := map[int]lineclock.Track{}
	var tracks []lineclock.Track
	for _, t := range x.Tracks {
		l := lineclock.Track{Number: t.Number, Lang: t.Lang(), Name: t.Name, Codec: t.Codec, Forced: t.Forced, Starts: t.Starts()}
		for i := range l.Starts {
			l.Starts[i] -= probe.Start
		}
		byNumber[t.Number] = l
		tracks = append(tracks, l)
	}
	s := lineclock.Build(tracks, linesLang)
	how := fmt.Sprintf("base track %d %s, %d lines, %.0f %% agreed by two others, %.0f %% by one, %d others, %.0f %% in doubt",
		s.Base, s.Lang, s.BaseLines, 100*s.Seen, 100*s.Seconded, s.Voters, 100*s.Doubtful)
	f := &lineFilm{End: probe.Duration, Doubt: s.Doubt, Others: otherTimes(tracks, s)}
	if f.End <= 0 {
		f.End = x.Duration
	}
	switch {
	case s.State == lineclock.Confirmed:
		f.State = linesConfirmed
		for _, l := range slices.Concat(s.Lines, s.Pictures) {
			if !l.Doubt {
				f.Base = append(f.Base, l.At)
			}
		}
	case s.State == lineclock.Unconfirmed:
		f.State = linesUnchecked
		for _, l := range s.Unproven {
			if !l.Doubt {
				f.Base = append(f.Base, l.At)
			}
		}
	case s.State == lineclock.Refused && s.Doubtful == 0 && s.Seconded >= linesMinSecond && len(s.Agree) > 0:
		// Too few tracks to confirm it. lineclock names no stretches in doubt here, so there may be none
		f.State = linesUnchecked
		f.Base = lineclock.Clean(byNumber[s.Base].Starts)
	case s.State == lineclock.Refused:
		return &lineFilm{State: linesNever, Why: "its tracks do not agree; " + how}, ""
	default:
		return &lineFilm{State: linesNever, Why: "no track follows the whole film"}, ""
	}
	spans := func(t mkvindex.Track) []lineSpan {
		out := make([]lineSpan, len(t.Lines))
		for i, l := range t.Lines {
			if l.End == mkvindex.UnknownEnd {
				l.End = l.Start + lineNoLength
			}
			out[i] = lineSpan{l.Start - probe.Start, l.End - probe.Start}
		}
		return out
	}
	for _, t := range x.Tracks {
		if f.State == linesUnchecked && t.Number == s.Base {
			f.Track = spans(t)
		}
		if lineclock.Lang(t.Lang()) == linesLang && !t.Forced && len(t.Lines) >= ownMinLines {
			f.Own = append(f.Own, ownTrack{t.Stream, spans(t)})
		}
	}
	number := 0
	beside := besideTracks(tracks, s, f.Base)
	f.English, number = englishOf(tracks, s, f.base(), beside)
	f.Others = append(f.Others, otherTimings(beside, append([][]float64{lineclock.Clean(f.Base)}, f.Others...))...)
	for _, t := range x.Tracks {
		if number > 0 && t.Number == number {
			f.Stream = t.Stream
		}
	}
	return f, how
}

// otherTimes are the line starts of the tracks that are on the base's time but split its lines another way. Many
// languages share one timing: it is kept once.
func otherTimes(tracks []lineclock.Track, s lineclock.Skeleton) [][]float64 {
	var known [][]float64
	var on []lineclock.Track
	for _, t := range tracks {
		if t.Number == s.Base {
			known = append(known, lineclock.Clean(t.Starts))
		} else if slices.Contains(s.OnTime, t.Number) {
			on = append(on, t)
		}
	}
	return otherTimings(on, known)
}

// otherTimings are the line starts of the tracks without those of known, each timing once.
func otherTimings(tracks []lineclock.Track, known [][]float64) [][]float64 {
	known = slices.Clone(known)
	base := len(known)
	for _, t := range tracks {
		starts := lineclock.Clean(t.Starts)
		for i, v := range starts {
			starts[i] = math.Round(v*1000) / 1000
		}
		if !slices.ContainsFunc(known, func(k []float64) bool { return shareOn(starts, k, otherSame) >= otherCopy }) {
			known = append(known, starts)
		}
	}
	return known[base:]
}

// shareOn is the share of a that has a start of b within d; both sorted.
func shareOn(a, b []float64, d float64) float64 {
	n, k := 0, 0
	for _, t := range a {
		for k < len(b) && b[k] < t-d {
			k++
		}
		if k < len(b) && b[k] <= t+d {
			n++
		}
	}
	return float64(n) / float64(max(1, len(a)))
}

// englishOf gives the lines of the file's own English track: the base, else the longest one that agrees
// with it, else the longest one its pattern puts on the base, there, else the longest beside it; and the track's number.
func englishOf(tracks []lineclock.Track, s lineclock.Skeleton, base lineBase, beside []lineclock.Track) ([]float64, int) {
	var agree, fits []float64
	agreed, fitted := 0, 0
	for _, t := range tracks {
		switch {
		case lineclock.Lang(t.Lang) != "en" || !lineclock.Whole(t):
		case t.Number == s.Base:
			return t.Starts, t.Number
		case slices.Contains(s.Agree, t.Number):
			if len(t.Starts) > len(agree) {
				agree, agreed = t.Starts, t.Number
			}
		case len(t.Starts) > len(fits):
			cues := make([]liveCue, len(t.Starts))
			for i, at := range t.Starts {
				cues[i].start = at
			}
			if p := placeLines(cues, base, nil, false); p.proven {
				fits, fitted = nil, t.Number
				for i, c := range p.cues {
					if p.how[i] == shownProven {
						fits = append(fits, c.start)
					}
				}
			}
		}
	}
	if agree != nil {
		return agree, agreed
	}
	if fits == nil && len(beside) > 0 {
		t := slices.MaxFunc(beside, func(a, b lineclock.Track) int { return cmp.Compare(len(a.Starts), len(b.Starts)) })
		return t.Starts, t.Number
	}
	return fits, fitted
}

// A track timed by hand apart from the base shares no pattern with it, though it is on the file's clock: its lines
// start with the base's a few tenths away. The rule that holds a base against the speech tells, with the starts of
// the base as the speech. Measured on 1,501 English tracks that did not agree: 1,242 pass; of those none once moved
// by 1 s or more, as a whole or from some line on (23,598 tries), at another speed, or from another film (3,708).
// One moved by 2 s for five minutes only passed 9 times: a line of the text is then up to 2 s off there.
const besideStretch = 120.0

// besideTracks are the English tracks of the file that are on the base's clock without agreeing with it.
func besideTracks(tracks []lineclock.Track, s lineclock.Skeleton, base []float64) (out []lineclock.Track) {
	for _, t := range tracks {
		if t.Number != s.Base && !slices.Contains(s.Agree, t.Number) && !slices.Contains(s.OnTime, t.Number) &&
			lineclock.Lang(t.Lang) == "en" && lineclock.Whole(t) && besideBase(lineclock.Clean(t.Starts), lineclock.Clean(base)) {
			out = append(out, t)
		}
	}
	return out
}

func besideBase(track, base []float64) bool {
	if len(track) == 0 || len(base) == 0 {
		return false
	}
	var said []refWindow
	for at := math.Max(0, base[0]-5); at < base[len(base)-1]; at += besideStretch {
		said = append(said, onsetWindow(base, at, besideStretch))
	}
	h := hearBase(track, said)
	return h.ok && math.Abs(h.lag) <= linesAgree+1e-9 && heardShare(track, h.part) >= heardCover
}

// onsetWindow is a stretch of speech that starts whenever a line does.
func onsetWindow(starts []float64, at, length float64) refWindow {
	w := refWindow{Start: at, Kind: "audio", Speech: make([]byte, int(length*syncRate))}
	const long = syncRate / 5
	for _, before := range []bool{false, true} { // a line right behind another one starts too
		for _, t := range starts {
			i := int(math.Round((t - at) * syncRate))
			if i <= 0 || i >= len(w.Speech) {
				continue
			}
			if before {
				w.Speech[i-1] = 0
				continue
			}
			for k := i; k < min(len(w.Speech), i+long); k++ {
				w.Speech[k] = 1
			}
		}
	}
	return w
}

// heardWith is the speech known of the file, read or played, where its unconfirmed base has lines.
func (y *syncer) heardWith(hash string, index int, f *lineFilm) []refWindow {
	ref, _, _ := y.knownRef(hash, index)
	starts := f.trackStarts()
	return slices.DeleteFunc(y.speechOf(hash, index, ref), func(w refWindow) bool {
		from, _ := slices.BinarySearch(starts, w.Start+0.5)
		to, _ := slices.BinarySearch(starts, w.end()-0.5)
		return to-from < heardLines
	})
}

// readyFilm is the file's base once it can be used. Without one the try says when to look again.
func (y *syncer) readyFilm(ctx context.Context, what, hash string, index int) (*lineFilm, linesTry, error) {
	film, err := y.lineFilm(ctx, hash, index)
	if err == nil && film.State == linesUnchecked && !film.Checked {
		ok, n, why := y.checkFilm(hash, index, film)
		if !ok {
			log.Printf("subtitles: %s on %s:%d waits: its base is not confirmed, %s", what, hash[:8], index, why)
			return nil, linesTry{speech: n}, nil
		}
		film, err = y.lineFilm(ctx, hash, index)
	}
	switch {
	case err != nil:
		return nil, linesTry{speech: -1}, err
	case !film.usable():
		log.Printf("subtitles: %s on %s:%d: nothing to prove it with: %s", what, hash[:8], index, film.Why)
		return nil, linesTry{final: true, speech: -1}, nil
	}
	return film, linesTry{}, nil
}

// checkFilm holds an unconfirmed base against the speech (lines_heard.go) whenever more of it is known, and
// returns the stretches it had and why it is not confirmed. A base that is confirmed in part is checked further:
// it only gets more.
func (y *syncer) checkFilm(hash string, index int, f *lineFilm) (bool, int, string) {
	speech := y.heardWith(hash, index, f)
	fk, n := syncFileKey(hash, index), len(speech)
	y.lines.mu.Lock()
	last, seen := y.lines.heard[fk]
	y.lines.mu.Unlock()
	if n == 0 || seen && n <= last.n {
		return f.Checked, n, firstNonEmpty(last.why, "no speech of it is known")
	}
	starts := f.trackStarts()
	h := hearBase(starts, speech)
	share := heardShare(starts, h.part)
	ok, why := h.ok && n >= heardMinReads && share >= heardCover, h.why
	switch {
	case n < heardMinReads:
		why = "too little speech"
	case h.ok && !ok:
		why = fmt.Sprintf("the speech confirms only %.0f %% of it", 100*share)
	}
	y.lines.mu.Lock()
	if len(y.lines.heard) > 1000 {
		clear(y.lines.heard)
	}
	last = heardTry{n, fmt.Sprintf("%s, %d stretches", why, n)}
	y.lines.heard[fk] = last
	y.lines.mu.Unlock()
	if ok && f.Checked && h.part.To-h.part.From <= f.Part.To-f.Part.From+1 {
		return true, n, ""
	}
	how := why
	if ok {
		how = fmt.Sprintf("confirmed from %.0f s to %.0f s, %.0f %% of its lines", h.part.From, h.part.To, 100*share)
	}
	log.Printf("subtitles: lines of %s:%d: base held against %d stretches of speech, lag %.2f s: %s", hash[:8], index, n, h.lag, how)
	if !ok {
		return f.Checked, n, last.why
	}
	next := *f
	next.Checked, next.Part = true, h.part
	y.saveFilm(fk, &next)
	return true, n, ""
}
