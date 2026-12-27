package subtitles

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"nextflix/internal/platform/linewords"
)

// fitProven is fitOf's answer for a subtitle whose lines are proven.
const fitProven = 2

// linesMeta is how the lines of a proven result were placed. The unplaced ones are not shown.
type linesMeta struct {
	Version   int     `json:"version"`
	Total     int     `json:"total"`
	Unplaced  []int   `json:"unplaced,omitempty"` // indexes of the cues of the subtitle whose lines are served
	PastEnd   int     `json:"past_end,omitempty"` // of them: past the end of the file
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
	y.svc.flights.start(linesFlight(key), func() (any, error) {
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
			t, err = y.proveLines(ctx, inner, hash, index, base)
			return err
		})
		if err != nil && ctx.Err() == nil && !errors.Is(err, errLinesFailed) {
			log.Printf("subtitles: lines of %s on %s:%d: %v id=%s", shortSubID(inner), hash[:8], index, err, syncLogID(inner, hash, index))
		}
		if pre && ctx.Err() != nil {
			return nil, err // no room or no time before the file played: its first request tries again
		}
		if y.keptLines(key) {
			return nil, nil
		}
		t.at = time.Now()
		y.lines.mu.Lock()
		if len(y.lines.tried) > 5000 {
			clear(y.lines.tried)
		}
		y.lines.tried[key] = t
		y.lines.mu.Unlock()
		return nil, err
	})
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
	y.lines.mu.Lock()
	t, ok := y.lines.tried[key]
	y.lines.mu.Unlock()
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
		return key, f == nil || f.usable() || len(y.speechPairs(hash, index, f)) > t.speech
	}
	return key, time.Since(t.at) > syncRetryAfter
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

// untilProven keeps the players asking while the proof of a subtitle's lines runs, and gives them
// one that came while the answer was made.
func (y *syncer) untilProven(key string, base []byte, a FileAnswer) FileAnswer {
	if a.lines {
		return a
	}
	if y.svc.flights.running(linesFlight(key)) {
		if !a.Partial {
			a.VTT, a.Partial = renderVTT(vttCues(a.VTT), true), true
		}
		return a
	}
	if y.keptLines(key) {
		if b, ok := y.result(key, base); ok {
			return b
		}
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
		ok, n := y.checkFilm(hash, index, film)
		if !ok && !y.svc.flights.running("sync|"+key) {
			return linesTry{speech: n}, nil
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
		return linesTry{final: true}, nil
	}

	p, w := y.placeSub(ctx, hash, index, film, base)
	if p.proven {
		y.storeLines(key, inner, hash, index, base, syncMeta{State: syncStateProven}, p, start)
		return linesTry{final: true}, nil
	}
	logLines(inner, hash, index, "not proven: "+p.why, p, start)
	if !p.other {
		return linesTry{final: w.whole, speech: -1}, ctx.Err()
	}
	for _, alt := range y.alternatives(hash, index, inner) {
		altKey, err := syncKey(alt, hash, index)
		if err != nil {
			continue
		}
		altBase, err := y.svc.File(ctx, alt)
		if err != nil {
			continue
		}
		var m syncMeta
		if y.keptLines(altKey) {
			m = *y.meta(altKey)
		} else {
			ap, _ := y.placeSub(ctx, hash, index, film, altBase)
			if ap.proven {
				m = y.storeLines(altKey, alt, hash, index, altBase, syncMeta{State: syncStateProven}, ap, start)
			} else {
				logLines(alt, hash, index, "not proven: "+ap.why, ap, start)
			}
		}
		if m.State != syncStateProven {
			continue
		}
		if a, ok := y.result(altKey, altBase); ok {
			m.State, m.ReplacedBy = syncStateReplaced, alt
			y.storeWatched(key, inner, hash, index, base, y.meta(key), m, a.VTT)
			log.Printf("subtitles: lines of %s on %s:%d: replaced by %s, whose lines are proven id=%s", shortSubID(inner), hash[:8], index,
				shortSubID(alt), syncLogID(inner, hash, index))
			return linesTry{final: true}, nil
		}
	}
	return again, ctx.Err()
}

// placeSub places a subtitle by its pattern and, when that leaves lines open, by the words too.
func (y *syncer) placeSub(ctx context.Context, hash string, index int, film *lineFilm, sub []byte) (linePlacing, fileWords) {
	cues := vttCues(sub)
	place := func(words []linewords.Line, whole bool) linePlacing {
		y.lines.sem <- struct{}{}
		defer func() { <-y.lines.sem }()
		return placeLines(cues, film.base(), words, whole)
	}
	p := place(nil, false)
	if p.proven && p.share() >= linesPatternAlone {
		return p, fileWords{}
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
		Pattern: p.pattern, Words: p.words}
	y.storeWatched(key, inner, hash, index, base, y.meta(key), m, renderVTT(p.cues, false))
	logLines(inner, hash, index, m.State, p, start)
	if y.svc.cfg.LiveTiming {
		y.offerSameCut(inner, syncFileKey(hash, index))
	}
	return m
}

func logLines(inner, hash string, index int, state string, p linePlacing, start time.Time) {
	fit := ""
	if len(p.fit.Segments) > 0 {
		fit = fmt.Sprintf(", scale %.4f, offsets %s", p.fit.Scale, offsetsText(p.fit))
	}
	log.Printf("subtitles: lines of %s on %s:%d: %s (%d of %d lines placed, %d unplaced, %d of them past the end; proven by the pattern %.0f %%, by the words %.0f %%, %d conflicts%s; %s) id=%s",
		shortSubID(inner), hash[:8], index, state, len(p.cues), p.total, len(p.unplaced), p.pastEnd, 100*p.pattern, 100*p.words,
		p.conflicts, fit, time.Since(start).Round(100*time.Millisecond), syncLogID(inner, hash, index))
}
