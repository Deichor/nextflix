package subtitles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A file with usable lines and no Turkish subtitle anywhere: an English one is placed on its lines, and the
// translation of that is as proven as a Turkish subtitle. Claude's (ai.go) is listed when it can be used, else
// the offline one, as the machine translation it is.

const (
	offlineSources = 4 // English subtitles looked at for one that fits the file
	offlinePart    = 150
	offlineAuthor  = "Offline"
)

var errNoOffline = errors.New("the offline translation is not available")

// offlineSource is the English subtitle the offline translation of a file is made from.
type offlineSource struct {
	Version int    `json:"version"`
	ID      string `json:"id"`
}

func offlineID(src, hash string, index int) string {
	return encodeID(SourceAI, linesLang, fmt.Sprintf("offline|%s|%d|%s", strings.ToLower(hash), index, src))
}

func offlineRef(ref string) (src, hash string, index int, ok bool) {
	p := strings.SplitN(ref, "|", 4)
	if len(p) != 4 || p[0] != "offline" || !infoHashRe.MatchString(p[1]) {
		return "", "", 0, false
	}
	index, err := strconv.Atoi(p[2])
	return p[3], p[1], index, err == nil && index > 0
}

// addOffline lists the offline translation when there is no Turkish at all, once an English subtitle is proven on
// the file; whole: every provider answered.
func (s *Service) addOffline(subs []Sub, q Query, whole bool) []Sub {
	if !s.cfg.Lines || s.cfg.Translator == nil || q.Hash == "" || q.Index <= 0 || !slices.Contains(q.Langs, linesLang) ||
		slices.ContainsFunc(subs, func(x Sub) bool { return x.Language == linesLang && !x.Forced && !x.Quota }) {
		return subs
	}
	src, ok := s.sync.offlineSource(q.Hash, q.Index, whole)
	if !ok {
		return subs
	}
	return insertSub(subs, q.Langs, Sub{ID: offlineID(src, q.Hash, q.Index), Source: SourceAI, Language: linesLang,
		Label: langLabel(linesLang), Synced: true, Author: offlineAuthor, AIFrom: "en"})
}

// offlineSource is the stored source of a file's offline translation; look starts the search for one.
func (y *syncer) offlineSource(hash string, index int, look bool) (string, bool) {
	fk := syncFileKey(hash, index)
	if b, ok := y.svc.files.read(linesKind, "offline|"+fk, ".json", 0); ok {
		var v offlineSource
		if json.Unmarshal(b, &v) == nil && v.Version == linesVersion {
			return v.ID, true
		}
	}
	key := "offline|" + fk
	if t, tried := y.lastTry(key); !look || tried && time.Since(t.at) < syncRetryAfter && !y.heardMore(t, hash, index) {
		return "", false
	}
	y.startLinesJob("line"+key, key, key, hash, index, false, func(ctx context.Context) (linesTry, error) {
		return y.findOfflineSource(ctx, fk, hash, index)
	})
	return "", false
}

// heardMore: a job that waits for the speech can go on.
func (y *syncer) heardMore(t linesTry, hash string, index int) bool {
	if t.speech < 0 {
		return false
	}
	f := y.knownFilm(syncFileKey(hash, index))
	return f != nil && (f.usable() || len(y.heardWith(hash, index, f)) > t.speech)
}

func (y *syncer) findOfflineSource(ctx context.Context, fk, hash string, index int) (linesTry, error) {
	film, t, err := y.readyFilm(ctx, "offline translation", hash, index)
	if film == nil {
		return t, err
	}
	if _, err := y.svc.cfg.Translator.Translate(ctx, "en", linesLang, nil); err != nil {
		return linesTry{speech: -1}, err // no service configured: no downloads for it
	}
	// The file's own track unless it would have to be read first: then a provider's is there at once
	id, own, tries := "", "", 0
	embedded, _, provider := englishIDs(y.listOf(fk), hash, index)
	if i := slices.IndexFunc(embedded, func(id string) bool {
		_, _, stream, err := embeddedRef(refOf(id))
		return err == nil && len(film.English) > 0 && stream == film.Stream
	}); i >= 0 {
		own = embedded[i]
	}
	if own != "" && y.svc.hasFile(own) {
		id = own
	} else if len(provider) == 0 {
		provider = y.searchEnglish(ctx, hash, index)
	}
	for k := 0; id == "" && k < len(provider) && tries < offlineSources; k++ {
		if source, _, _, err := decodeID(provider[k]); err != nil || source == SourceOpenSubtitles && !y.svc.hasFile(provider[k]) {
			continue
		}
		tries++
		if cues, _ := y.provenCues(ctx, hash, index, film, provider[k]); cues != nil {
			id = provider[k]
		}
	}
	if id == "" {
		id = own
	}
	if id == "" {
		if ctx.Err() == nil {
			log.Printf("subtitles: offline translation on %s:%d: none of %d English subtitles is proven on it", hash[:8], index, tries)
		}
		return linesTry{speech: -1}, ctx.Err()
	}
	y.writeLines("offline|"+fk, offlineSource{linesVersion, id})
	log.Printf("subtitles: offline translation on %s:%d: no Turkish subtitle, made from %s", hash[:8], index, shortSubID(id))
	return linesTry{done: true}, nil
}

// onBase: the cues of one of the file's tracks sit on its proven lines.
func onBase(cues []liveCue, film *lineFilm) bool {
	if len(cues) == 0 || len(film.Base) == 0 {
		return false
	}
	base := slices.Clone(film.Base)
	slices.Sort(base)
	n := 0
	for _, c := range cues {
		if math.Abs(base[nearestAt(base, c.start)]-c.start) <= linesAgree {
			n++
		}
	}
	return float64(n) >= linesMinPlaced*float64(len(cues))
}

// onLines is a provider's English subtitle at the file's proven times, for a Turkish translation; false when it has
// none there (unsettled: it may get some).
func (y *syncer) onLines(ctx context.Context, src, lang string) (FileAnswer, bool) {
	inner, hash, index, ok := unwrapSyncID(src)
	if !ok || lang != linesLang || !y.svc.cfg.Lines {
		return FileAnswer{}, false
	}
	film := y.filmSoon(src, hash, index)
	if film == nil || !film.usable() {
		return waitingFor(film), false
	}
	cues, err := y.provenCues(ctx, hash, index, film, inner)
	if cues == nil {
		return FileAnswer{unsettled: err != nil}, false
	}
	key, _ := syncKey(inner, hash, index)
	return y.provenOn(FileAnswer{VTT: renderVTT(cues, false), Sync: syncStateProven}, hash, index, y.loose(key)), true
}

// ownOnLines marks the answer of a track of the file, the source of a Turkish translation, whose cues sit on its
// proven lines.
func (y *syncer) ownOnLines(src, lang string, a FileAnswer) FileAnswer {
	source, _, ref, _ := decodeID(src)
	hash, index, _, err := embeddedRef(ref)
	if source != SourceEmbedded || err != nil || lang != linesLang || !y.svc.cfg.Lines {
		return a
	}
	film := y.filmSoon(src, hash, index)
	if film == nil || !film.usable() {
		w := waitingFor(film)
		a.Proven, a.unsettled = w.Proven, w.unsettled
	} else if onBase(aiCues(a.VTT), film) {
		a = y.provenOn(a, hash, index, false)
	}
	return a
}

// filmSoon is the file's lineFilm; what is missing for a usable one is looked for in the background.
func (y *syncer) filmSoon(src, hash string, index int) *lineFilm {
	fk := syncFileKey(hash, index)
	if f := y.knownFilm(fk); f != nil && f.usable() {
		return f
	}
	key := "ready|" + fk
	if t, tried := y.lastTry(key); !tried || !t.final && (time.Since(t.at) >= syncRetryAfter || y.heardMore(t, hash, index)) {
		y.startLinesJob("line"+key, key, src, hash, index, false, func(ctx context.Context) (linesTry, error) {
			f, t, err := y.readyFilm(ctx, "translation of "+shortSubID(src), hash, index)
			t.done = f != nil
			return t, err
		})
	}
	return y.knownFilm(fk)
}

// waitingFor is what a translation says of its times without a usable film.
func waitingFor(film *lineFilm) FileAnswer {
	if film == nil {
		return FileAnswer{Proven: provenChecking, unsettled: true}
	}
	return FileAnswer{unsettled: film.State != linesNever}
}

// serveOffline answers a file request of an offline translation: what is translated, while the rest is, from the
// player's position on.
func (s *Service) serveOffline(ctx context.Context, src, hash string, index int, t float64) (FileAnswer, error) {
	y := s.sync
	source, lang, _, err := decodeID(src)
	if err != nil || source == SourceAI || lang != "en" {
		return FileAnswer{}, ErrBadID
	}
	if !s.cfg.Lines || s.cfg.Translator == nil {
		return FileAnswer{}, errNoOffline
	}
	var a FileAnswer
	if source == SourceEmbedded {
		if a, err = s.fileFor(ctx, src, t, false); err != nil {
			return a, err
		}
		a = y.ownOnLines(src, linesLang, a)
	} else {
		ok := false
		if a, ok = y.onLines(ctx, wrapSyncID(src, hash, index), linesLang); !ok {
			return FileAnswer{}, fmt.Errorf("%w: its English subtitle is not proven on the file", errNoOffline)
		}
	}
	fk := syncFileKey(hash, index)
	var lines []lineText
	for _, c := range aiCues(a.VTT) {
		if text := plainText(c.text); text != "" && len(text) <= linesTextLong {
			lines = append(lines, lineText{c.start, c.end, text})
		}
	}
	kept := y.translated(fk).Lines
	missing := func() bool {
		return slices.ContainsFunc(lines, func(l lineText) bool { _, ok := kept[l.Text]; return !ok })
	}
	if missing() {
		at := max(0, slices.IndexFunc(lines, func(l lineText) bool { return l.End >= t }))
		call := s.flights.start("offlinelines|"+fk, func() (any, error) {
			ctx, cancel := context.WithTimeout(context.Background(), syncJobLimit)
			defer cancel()
			return nil, guardTiming(func() error {
				for _, part := range [][]lineText{lines[at:], lines[:at]} {
					for part := range slices.Chunk(part, offlinePart) {
						if _, err := y.translateLines(ctx, fk, s.cfg.Translator, part); err != nil {
							return err
						}
					}
				}
				return nil
			})
		})
		timer := time.NewTimer(aiFirstWait)
		defer timer.Stop()
		select {
		case <-call.done:
			if call.err != nil {
				return FileAnswer{}, fmt.Errorf("%w: %v", errNoOffline, call.err)
			}
		case <-timer.C:
		case <-ctx.Done():
			return FileAnswer{}, ctx.Err()
		}
		kept = y.translated(fk).Lines
	}
	var out []liveCue
	for _, l := range lines {
		if text := kept[l.Text]; text != "" {
			out = append(out, liveCue{l.Start, l.End, text})
		}
	}
	translating := missing()
	a.Partial = a.Partial || translating
	a.VTT = renderVTT(out, a.Partial)
	if translating {
		a.VTT = noteTranslating(a.VTT)
	}
	return a, nil
}
