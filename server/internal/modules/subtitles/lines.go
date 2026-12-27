package subtitles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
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
	linesVersion = 2 // of what is kept on disk and of the results; an older one is made again
	linesKind    = "synclines"
	linesLang    = "tr"

	linesReadRate   = 1 << 20 // bytes/s of room the index reads of a file that does not play need
	linesMinSecond  = 0.9     // Refused base: share of it another track agrees with to ask the speech
	linesCheckPairs = 6       // stretches of speech an unconfirmed base is checked on...
	linesCheckSpan  = 0.6     // ...that span this share of it: a later cut would not show in a few minutes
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
	Checked bool             `json:"checked,omitempty"` // unchecked, and the speech agreed
	Base    []float64        `json:"base,omitempty"`    // line starts not in doubt
	Doubt   []lineclock.Span `json:"doubt,omitempty"`
	English []float64        `json:"english,omitempty"` // starts of its own English track that agrees with the base
	Track   []lineSpan       `json:"track,omitempty"`   // unchecked: the base's lines, for the check
	Own     []ownTrack       `json:"own,omitempty"`     // its Turkish tracks (lines_own.go)
	End     float64          `json:"end,omitempty"`
}

type lineSpan struct {
	Start float64 `json:"s"`
	End   float64 `json:"e"`
}

func (f *lineFilm) usable() bool { return f.State == linesConfirmed || f.Checked }

func (f *lineFilm) base() lineBase { return lineBase{starts: f.Base, doubt: f.Doubt, end: f.End} }

// linesTry is a job that did not prove a subtitle: when it may run again.
type linesTry struct {
	at     time.Time
	done   bool // it did: nothing to note
	final  bool
	speech int // stretches of speech known then, when it waits for more (-1: it does not)
}

type linesKeeper struct {
	mu     sync.Mutex
	films  map[string]*lineFilm
	failed map[string]time.Time // file key -> last index read that failed
	asked  map[string]int       // file key -> stretches the speech check ran on
	tried  map[string]linesTry  // result key -> its last job
	own    map[string]*ownLines // result key -> judgement of an own subtitle (nil: none on disk)
	videos map[string][2]int    // torrent subtitle -> its video and whether it is a forced one
	fills  map[string]*lineFill // result key -> what fills it (nil: none on disk)
	words  map[string]bool      // result keys the pattern alone did not prove: the words are being asked
	sem    chan struct{}        // placings at a time (CPU)
	poll   time.Duration        // how often a job looks whether the speech was read
	store  sync.Mutex           // syncer.store: a proven result is not overwritten
}

func newLinesKeeper() *linesKeeper {
	return &linesKeeper{films: map[string]*lineFilm{}, failed: map[string]time.Time{}, asked: map[string]int{},
		tried: map[string]linesTry{}, own: map[string]*ownLines{}, videos: map[string][2]int{}, fills: map[string]*lineFill{},
		words: map[string]bool{}, sem: make(chan struct{}, 1), poll: time.Second}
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
	f := &lineFilm{End: probe.Duration, Doubt: s.Doubt}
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
	if s.Lang == "en" {
		f.English = byNumber[s.Base].Starts
	} else {
		for _, n := range s.Agree {
			if t := byNumber[n]; lineclock.Lang(t.Lang) == "en" && len(t.Starts) > len(f.English) {
				f.English = t.Starts
			}
		}
	}
	return f, how
}

// speechPairs are the stretches where both the base track's lines and the file's speech, read or
// played, are known.
func (y *syncer) speechPairs(hash string, index int, f *lineFilm) []ownPair {
	ref, _, _ := y.knownRef(hash, index)
	cues := make([]span, len(f.Track))
	for i, l := range f.Track {
		cues[i] = span{l.Start, l.End}
	}
	var out []ownPair
	for _, w := range y.speechOf(hash, index, ref) {
		if own, ok := spanWindow(cues, w.Start, len(w.Speech)); ok && slices.Contains(own.Speech, 2) {
			out = append(out, ownPair{w.Start, own.Speech, w.Speech})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].start < out[j].start })
	return distinctPairs(out)
}

// checkFilm holds an unconfirmed base against the speech, as the own-track check does with the
// windows of a track (sync_owncheck.go), and returns the stretches it had. The stretches must
// spread over the film. One that failed runs again with a third more.
func (y *syncer) checkFilm(hash string, index int, f *lineFilm) (bool, int) {
	pairs := y.speechPairs(hash, index, f)
	n := len(pairs)
	if n < linesCheckPairs {
		return false, n
	}
	lo, hi := slices.Min(f.Base), slices.Max(f.Base)
	if pairs[n-1].start+syncWindowLen-pairs[0].start < linesCheckSpan*(hi-lo) {
		return false, n
	}
	fk := syncFileKey(hash, index)
	y.lines.mu.Lock()
	last := y.lines.asked[fk]
	if last == 0 || n >= last+max(1, last/3) {
		if len(y.lines.asked) > 1000 {
			clear(y.lines.asked)
		}
		y.lines.asked[fk], last = n, 0
	}
	y.lines.mu.Unlock()
	if last != 0 {
		return false, n
	}
	c := checkOwn(pairs)
	log.Printf("subtitles: lines of %s:%d: base held against the speech of %d stretches: %s", hash[:8], index, n, firstNonEmpty(c.State, "not known"))
	if c.State != ownTimed {
		return false, n
	}
	ok := *f
	ok.Checked, ok.Track = true, nil
	y.saveFilm(fk, &ok)
	return true, n
}
