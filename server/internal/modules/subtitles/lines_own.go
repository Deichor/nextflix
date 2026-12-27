package subtitles

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"nextflix/internal/platform/lineclock"
)

// The file's own Turkish: a track in it, or a subtitle file of its torrent. It is made for the file by its
// name only: some belong to another cut, some start minutes off. It is held against the base like a
// provider subtitle, and shown moved when it sits elsewhere.

const (
	ownFitShare = 0.9  // of its lines that sit where the base has them (lineclock.OwnFit)
	ownFitRun   = 12   // lines in a row that do not...
	ownFitNear  = 0.7  // ...must still start with a line of the base this often, or the track is not in place there
	ownFitCue   = 0.1  // seconds between a cue read from the track and its line in the index
	ownFitCues  = 0.9  // of the cues must have one: else the index entry is another track's
	ownMinLines = 100  // fewer lines say nothing
	ownRefFiles = 1000 // torrent subtitles whose video is remembered
)

const (
	ownFits    = "fits"
	ownMoved   = "moved"
	ownRefused = "refused"
)

// ownTrack is a Turkish track of the file as its index has it.
type ownTrack struct {
	Stream int        `json:"stream"`
	Lines  []lineSpan `json:"lines"`
}

// ownLines is the judgement of an own subtitle.
type ownLines struct {
	Version int       `json:"version"`
	State   string    `json:"state"`
	Share   float64   `json:"share"` // OwnFit's
	From    []float64 `json:"from"`  // its line starts, sorted
	To      []float64 `json:"to,omitempty"`
	Rate    float64   `json:"rate,omitempty"`
}

// ownSub tells an own Turkish subtitle, which has no file in its id but its torrent's.
func (y *syncer) ownSub(id string) (source, ref string, ok bool) {
	source, lang, ref, err := decodeID(id)
	return source, ref, err == nil && y.svc.cfg.Lines && lang == linesLang && (source == SourceEmbedded || source == SourceTorrent)
}

// ownFile is the video an own subtitle belongs to: named by a track's id, for a file of the torrent the one
// video it goes with. forced: it holds only the foreign parts.
func (y *syncer) ownFile(ctx context.Context, source, ref string) (hash string, index int, forced, ok bool) {
	if source == SourceEmbedded {
		hash, index, _, err := embeddedRef(ref)
		return hash, index, false, err == nil
	}
	p := strings.Split(ref, "|")
	if len(p) != 3 || !infoHashRe.MatchString(p[0]) {
		return "", 0, false, false
	}
	hash = strings.ToLower(p[0])
	k := y.lines
	k.mu.Lock()
	v, known := k.videos[ref]
	k.mu.Unlock()
	if known {
		return hash, v[0], v[1] != 0, v[0] > 0
	}
	sub, err := strconv.Atoi(p[1])
	files, ferr := torrentFiles(ctx, y.svc.cfg.TorrServerURL, hash)
	if err != nil || ferr != nil {
		return hash, 0, false, false
	}
	var best, second torrFile
	for _, f := range files {
		if f.ID == sub {
			forced, _ = subFlags(f.Path)
		} else if torrentSubForFile(files, sub, f.ID) {
			if f.Length > best.Length {
				best, second = f, best
			} else if f.Length > second.Length {
				second = f
			}
		}
	}
	if second.Length >= best.Length/5 {
		best.ID = 0 // two videos of a size: not told
	}
	v = [2]int{best.ID, 0}
	if forced {
		v[1] = 1
	}
	k.mu.Lock()
	if len(k.videos) > ownRefFiles {
		clear(k.videos)
	}
	k.videos[ref] = v
	k.mu.Unlock()
	return hash, best.ID, forced, best.ID > 0
}

// knownOwn is the judgement of an own subtitle on the file, nil without one.
func (y *syncer) knownOwn(key string) *ownLines {
	k := y.lines
	k.mu.Lock()
	defer k.mu.Unlock()
	if v, ok := k.own[key]; ok {
		return v
	}
	var out *ownLines
	if b, ok := y.svc.files.read(linesKind, "own|"+key, ".json", 0); ok {
		var v ownLines
		if json.Unmarshal(b, &v) == nil && v.Version == linesVersion {
			out = &v
		}
	}
	k.keepOwn(key, out)
	return out
}

func (k *linesKeeper) keepOwn(key string, v *ownLines) {
	if len(k.own) >= 500 {
		clear(k.own)
	}
	k.own[key] = v
}

// ownFitOf is fitOf for an own subtitle: fitProven in place or moved there, -1 refused, 0 not judged.
func (y *syncer) ownFitOf(id, hash string, index int) int {
	if _, _, ok := y.ownSub(id); !ok {
		return 0
	}
	key, err := syncKey(id, hash, index)
	if err != nil {
		return 0
	}
	switch v := y.knownOwn(key); {
	case v == nil:
		return 0
	case v.State == ownRefused:
		return -1
	}
	return fitProven
}

// judgeOwn holds the lines of an own subtitle against the base.
func judgeOwn(cues []liveCue, base lineBase) ownLines {
	v := ownLines{Version: linesVersion, State: ownRefused}
	cues = slices.Clone(cues)
	sort.SliceStable(cues, func(i, j int) bool { return cues[i].start < cues[j].start })
	for i, c := range cues {
		v.From = append(v.From, c.start)
		cues[i].text = strconv.Itoa(i)
	}
	if len(cues) < ownMinLines || len(base.starts) == 0 {
		return v
	}
	starts := lineclock.Clean(base.starts)
	inPlace := func(ok func(i int) bool) bool {
		run, near := 0, 0
		for i := 0; i <= len(cues); i++ {
			if i < len(cues) && !ok(i) {
				run++
				if t := cues[i].start; math.Abs(starts[nearestAt(starts, t)]-t) <= linesAgree {
					near++
				}
				continue
			}
			if run >= ownFitRun && float64(near) < ownFitNear*float64(run) {
				return false
			}
			run, near = 0, 0
		}
		return true
	}
	fits, share := lineclock.OwnFit(v.From, [][]float64{base.starts})
	v.Share = share
	if share >= ownFitShare && inPlace(func(i int) bool { return fits[i] }) {
		v.State = ownFits
		return v
	}
	p := placeLines(cues, base, nil, false)
	if !p.proven {
		return v
	}
	v.State, v.Rate, v.To = ownMoved, p.fit.Scale, make([]float64, len(cues))
	for i := range v.To {
		v.To[i] = -1
	}
	far := 0.0
	for _, c := range p.cues {
		if i, err := strconv.Atoi(c.text); err == nil {
			v.To[i] = c.start
			far = math.Max(far, math.Abs(c.start-v.From[i]))
		}
	}
	if far <= linesAgree && inPlace(func(i int) bool { return v.To[i] >= 0 }) {
		v.State, v.To, v.Rate = ownFits, nil, 0
	}
	return v
}

// moved puts cues on the judged times and returns them with the time of each (-1 not shown). false: they are
// not the lines that were judged.
func (v *ownLines) moved(cues []liveCue) (out []liveCue, at []float64, ok bool) {
	at = make([]float64, len(cues))
	found := 0
	for i, c := range cues {
		at[i] = -1
		if len(v.From) == 0 {
			break
		}
		k := nearestAt(v.From, c.start)
		if math.Abs(v.From[k]-c.start) > ownFitCue {
			continue
		}
		found++
		if v.State != ownMoved {
			at[i] = c.start
		} else if at[i] = v.To[k]; at[i] >= 0 {
			out = append(out, liveCue{at[i], at[i] + (c.end-c.start)*v.Rate, c.text})
		}
	}
	if float64(found) < ownFitCues*float64(len(cues)) {
		return nil, nil, false
	}
	if v.State != ownMoved {
		return cues, at, true
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].start < out[j].start })
	for i := range out {
		for _, n := range out[i+1:] {
			if n.start > out[i].start {
				out[i].end = min(out[i].end, n.start)
				break
			}
		}
	}
	return out, at, true
}

// startOwn starts the check of an own subtitle, once per result.
func (y *syncer) startOwn(id, key, hash string, index int, pre bool) {
	if y.knownOwn(key) != nil {
		return
	}
	if t, tried := y.lastTry(key); tried && time.Since(t.at) < syncRetryAfter {
		f := y.knownFilm(syncFileKey(hash, index))
		if t.speech < 0 || f == nil || !f.usable() && len(y.speechPairs(hash, index, f)) <= t.speech {
			return
		}
	}
	y.startLinesJob("lineown|"+key, key, id, hash, index, pre, func(ctx context.Context) (linesTry, error) {
		return y.checkOwnSub(ctx, id, key, hash, index)
	})
}

func (y *syncer) checkOwnSub(ctx context.Context, id, key, hash string, index int) (linesTry, error) {
	again := linesTry{speech: -1}
	film, err := y.lineFilm(ctx, hash, index)
	if err != nil {
		return again, err
	}
	if film.State == linesUnchecked && !film.Checked {
		ok, n := y.checkFilm(hash, index, film)
		if !ok {
			return linesTry{speech: n}, nil
		}
		if film, err = y.lineFilm(ctx, hash, index); err != nil {
			return again, err
		}
	}
	if !film.usable() {
		return linesTry{final: true, speech: -1}, nil
	}
	var cues []liveCue
	source, ref, _ := y.ownSub(id)
	if source == SourceEmbedded {
		_, _, stream, err := embeddedRef(ref)
		i := slices.IndexFunc(film.Own, func(t ownTrack) bool { return t.Stream == stream })
		if err != nil || i < 0 {
			return linesTry{final: true, speech: -1}, nil // the index has no lines of it
		}
		for _, l := range film.Own[i].Lines {
			cues = append(cues, liveCue{l.Start, l.End, ""})
		}
	} else {
		b, err := y.svc.File(ctx, id)
		if err != nil {
			return again, err
		}
		cues = vttCues(b)
	}
	y.lines.sem <- struct{}{}
	v := judgeOwn(cues, film.base())
	<-y.lines.sem
	y.lines.mu.Lock()
	y.lines.keepOwn(key, &v)
	y.lines.mu.Unlock()
	y.writeLines("own|"+key, v)
	log.Printf("subtitles: own %s on %s:%d: %s (%.0f %% of %d lines where the base has them) id=%s", shortSubID(id), hash[:8], index, v.State,
		100*v.Share, len(cues), subLogID(id))
	if v.State != ownRefused {
		return linesTry{final: true, speech: -1}, nil
	}
	// The list can only put a proven one before it when there is one
	for _, alt := range y.alternatives(hash, index, id) {
		if cues, _ := y.provenCues(ctx, hash, index, film, alt); cues != nil {
			break
		}
	}
	return linesTry{final: true, speech: -1}, ctx.Err()
}

// withOwn says of an own Turkish subtitle whether its lines sit on proven times, and moves them there.
func (s *Service) withOwn(ctx context.Context, id string, a FileAnswer, t float64) FileAnswer {
	y := s.sync
	source, ref, ok := y.ownSub(id)
	if !ok {
		return a
	}
	hash, index, forced, ok := y.ownFile(ctx, source, ref)
	forced = forced || slices.ContainsFunc(y.listOf(syncFileKey(hash, index)), func(x Sub) bool { return x.ID == id && x.Forced })
	if forced {
		return a
	}
	a.Proven = provenNo
	if !ok {
		return a
	}
	key, err := syncKey(id, hash, index)
	if err != nil {
		return a
	}
	y.startOwn(id, key, hash, index, false)
	v := y.knownOwn(key)
	if v == nil {
		t, _ := y.lastTry(key)
		switch {
		case y.svc.flights.running("lineown|" + key):
			a.Proven = provenChecking
			if !a.Partial {
				a.VTT, a.Partial = renderVTT(vttCues(a.VTT), true), true
			}
		case t.speech >= 0 && y.moreSpeech(hash, index):
			a.Proven = provenChecking
		default:
			a.unsettled = !t.final
		}
		return a
	}
	if v.State == ownRefused {
		return a
	}
	cues := vttCues(a.VTT)
	shown, at, ok := v.moved(cues)
	if !ok {
		if len(cues) > 0 {
			log.Printf("subtitles: own %s on %s:%d: its cues are not the lines of the index id=%s", shortSubID(id), hash[:8], index, subLogID(id))
		}
		return a
	}
	a.Proven = provenYes
	if v.State == ownFits {
		return a
	}
	a.VTT, a.Sync, a.lines = renderVTT(shown, a.Partial), syncStateProven, true
	if a.Partial {
		return a // the track is still being read
	}
	return s.withFill(ctx, a, fillInput{key: key, inner: id, hash: hash, index: index, cues: cues, at: at, shown: shown, rate: v.Rate}, t)
}

// pretimeOwn starts the check for a file that does not play yet.
func (y *syncer) pretimeOwn(ctx context.Context, id string) {
	source, ref, ok := y.ownSub(id)
	if !ok {
		return
	}
	hash, index, forced, ok := y.ownFile(ctx, source, ref)
	if key, err := syncKey(id, hash, index); ok && !forced && err == nil {
		y.startOwn(id, key, hash, index, true)
	}
}

// moreSpeech: the file plays and not all of it was heard.
func (y *syncer) moreSpeech(hash string, index int) bool {
	if !y.svc.cfg.LiveTiming || !y.livePlaying(syncFileKey(hash, index)) {
		return false
	}
	f := y.liveFile(hash, index)
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.complete
}
