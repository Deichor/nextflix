package subtitles

import (
	"context"
	"math"
	"slices"
)

// A subtitle whose lines cannot be proven can still have a clear pattern: its breaks are then placed by the lines
// of the whole file, those of a fit to the speech only by the windows that were heard. Its shifts time it in place
// of that fit. It is no proof: the state stays "synced" and the header "no".
//
// Measured on 3,300 damaged tracks of 1,838 files: from linesClearPattern on, 1.3 % of the lines or fewer end up
// over 1 s off (2.9 % at 0.20). Of 40,240 subtitles of other titles none reached 0.01.
const linesClearPattern = 0.30

// clearShifts are the shifts of a placing by the pattern alone that is clear without being proven.
func clearShifts(p linePlacing, film *lineFilm) *syncFit {
	if p.proven || p.pattern < linesClearPattern || len(p.cues) == 0 || len(p.fit.Segments) == 0 || len(film.Doubt) > 0 ||
		p.cues[len(p.cues)-1].start-p.cues[0].start < linesMinSpan*(slices.Max(film.Base)-slices.Min(film.Base)) {
		return nil
	}
	return &p.fit
}

func (y *syncer) keepShifts(key string, f *syncFit) {
	y.lines.mu.Lock()
	defer y.lines.mu.Unlock()
	if len(y.lines.shifts) > 5000 {
		clear(y.lines.shifts)
	}
	y.lines.shifts[key] = f
}

// shiftsOf are the shifts a result is timed by, from memory or the result itself.
func (y *syncer) shiftsOf(key string) (syncFit, bool) {
	y.lines.mu.Lock()
	f, known := y.lines.shifts[key]
	y.lines.mu.Unlock()
	if known {
		if f == nil {
			return syncFit{}, false
		}
		return *f, true
	}
	if m := y.meta(key); m != nil && m.LineShifts == linesVersion && m.State == syncStateSynced {
		return m.Fit, true
	}
	return syncFit{}, false
}

// useShifts times a subtitle by the shifts of its lines, or no longer by them (nil), now if that is news.
func (y *syncer) useShifts(ctx context.Context, key, inner, hash string, index int, base []byte, f *syncFit) {
	y.keepShifts(key, f)
	m := y.meta(key)
	by := m != nil && m.LineShifts == linesVersion
	if f == nil && !by || f != nil && by && slices.Equal(m.Fit.Segments, f.Segments) && m.Fit.Scale == f.Scale {
		return
	}
	mu := y.decideLock(key)
	mu.Lock()
	defer mu.Unlock()
	y.decide(ctx, inner, hash, index, base, y.liveRef(ctx, hash, index), false)
}

// shiftedByLines is the result for shifts f; its score on the windows is only for the logs.
func shiftedByLines(f syncFit, base []byte, ws []refWindow, duration float64) (syncMeta, []byte) {
	f.Score, f.Base, f.Peak = 0, 0, 0
	if raw, lines := rescore(baseSpans(base, duration), ws, f); lines > 0 {
		f.Score = math.Round(1000*raw/lines) / 1000
	}
	return syncMeta{State: syncStateSynced, Fit: f, Ref: "lines", Windows: len(ws), LineShifts: linesVersion},
		renderVTT(applyFit(vttCues(base), f), false)
}
