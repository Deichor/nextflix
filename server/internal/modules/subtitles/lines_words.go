package subtitles

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"nextflix/internal/platform/lineclock"
	"nextflix/internal/platform/linewords"
)

const (
	// share of an English subtitle on the file's lines to count, whatever their language: none of 40,240 of other
	// films had 0.01, and from here on every proven line was within 0.6 s
	linesTextShare  = linesMinPattern
	linesTextEnough = 0.8  // of the file's lines with a text: no more sources, and enough to refuse a subtitle
	linesTextMax    = 4    // English provider subtitles used for one file...
	linesTextTries  = 10   // ...out of this many different ones looked at...
	linesTextLooks  = 16   // ...and this many in all: sites share their files
	linesTextLong   = 1000 // characters: not a line of dialogue
)

// Translator turns lines into another language, one for one (localtranslate).
type Translator interface {
	Translate(ctx context.Context, from, to string, lines []string) ([]string, error)
}

// lineText is an English line at the time the file's own track has it.
type lineText struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

type lineTexts struct {
	Version int        `json:"version"`
	Lines   []lineText `json:"lines"`
	Cover   float64    `json:"cover"` // share of the file's lines that have a text
	From    []string   `json:"from"`
}

// plainText is a cue's text without tags, entities and hearing-impaired parts.
func plainText(s string) string {
	return html.UnescapeString(cueTag.ReplaceAllString(stripHI(s), ""))
}

// fileWords are the file's lines in Turkish, for linewords.Place; whole: they cover enough of the
// file to speak against a subtitle. Without an English text or a translation there are none.
type fileWords struct {
	lines []linewords.Line
	whole bool
}

func (y *syncer) fileWords(ctx context.Context, hash string, index int, film *lineFilm) fileWords {
	tr := y.svc.cfg.Translator
	if tr == nil {
		return fileWords{}
	}
	fk := syncFileKey(hash, index)
	call := y.svc.flights.start("lineswords|"+fk, func() (any, error) {
		var out fileWords
		err := guardTiming(func() error {
			if _, err := tr.Translate(ctx, "en", linesLang, nil); err != nil {
				return err // no service configured: no downloads for it
			}
			t := y.lineTexts(ctx, hash, index, film)
			if len(t.Lines) == 0 {
				return errors.New("no English text for its lines")
			}
			turkish, err := y.translateLines(ctx, fk, tr, t.Lines)
			if err != nil {
				return err
			}
			for i, l := range t.Lines {
				out.lines = append(out.lines, linewords.Line{Start: l.Start, End: l.End, Text: turkish[i]})
			}
			out.whole = t.Cover >= linesTextEnough
			return nil
		})
		if err != nil && ctx.Err() == nil {
			log.Printf("subtitles: lines of %s:%d: no words to compare: %v", hash[:8], index, err)
		}
		return out, err
	})
	select {
	case <-call.done:
		w, _ := call.val.(fileWords)
		return w
	case <-ctx.Done():
		return fileWords{}
	}
}

// lineTexts gives the file's lines their English text, from sources that do not read the film and
// do not use up a quota. It is kept on disk; one that covers too little is completed when asked again.
func (y *syncer) lineTexts(ctx context.Context, hash string, index int, film *lineFilm) lineTexts {
	mine := false
	call := y.svc.flights.start("linestext|"+syncFileKey(hash, index), func() (any, error) {
		mine = true
		var t lineTexts
		err := guardTiming(func() error {
			t = y.findTexts(ctx, hash, index, film)
			return nil
		})
		return t, err
	})
	select {
	case <-call.done:
		if t, _ := call.val.(lineTexts); len(t.Lines) > 0 || mine {
			return t
		}
		return y.lineTexts(ctx, hash, index, film) // the job joined may have run out of its own time
	case <-ctx.Done():
		return lineTexts{}
	}
}

func (y *syncer) findTexts(ctx context.Context, hash string, index int, film *lineFilm) lineTexts {
	fk := syncFileKey(hash, index)
	var kept lineTexts
	if b, ok := y.svc.files.read(linesKind, "text|"+fk, ".json", 0); ok {
		if json.Unmarshal(b, &kept) == nil && kept.Version == linesVersion && kept.Cover >= linesTextEnough {
			return kept
		}
	}
	g := newTextGather(film)
	y.gatherTexts(ctx, hash, index, g)
	s := g.best()
	t := lineTexts{Version: linesVersion, Lines: s.lines(), Cover: s.cover(), From: s.from}
	if ctx.Err() != nil && t.Cover < kept.Cover || kept.Version == linesVersion && kept.Cover >= t.Cover {
		return kept
	}
	if len(t.Lines) > 0 {
		y.writeLines("text|"+fk, t)
		log.Printf("subtitles: lines of %s:%d: English text for %.0f %% of %d lines from %s", hash[:8], index, 100*t.Cover, len(s.onto),
			strings.Join(t.From, ", "))
	}
	return t
}

// textGather collects texts for the lines of the file. English subtitles are timed like its own English track or like
// the base: each kind fills its own sheet, and the fuller one is used.
type textGather struct {
	sheets []*textSheet
}

type textSheet struct {
	onto []float64
	at   map[int]lineText
	from []string
}

func newTextGather(film *lineFilm) *textGather {
	g := &textGather{}
	for _, onto := range [][]float64{film.English, film.Base} {
		if onto = lineclock.Clean(onto); len(onto) > 0 && (len(g.sheets) == 0 || shareOn(onto, g.sheets[0].onto, otherSame) < otherCopy) {
			g.sheets = append(g.sheets, &textSheet{onto: onto, at: map[int]lineText{}})
		}
	}
	return g
}

func (s *textSheet) cover() float64 { return float64(len(s.at)) / float64(len(s.onto)) }

// best is the fuller sheet.
func (g *textGather) best() *textSheet {
	if len(g.sheets) == 0 {
		return &textSheet{onto: []float64{0}}
	}
	return slices.MaxFunc(g.sheets, func(a, b *textSheet) int { return cmp.Compare(a.cover(), b.cover()) })
}

func (g *textGather) enough() bool { return g.best().cover() >= linesTextEnough }

func (s *textSheet) lines() []lineText {
	out := make([]lineText, 0, len(s.at))
	for _, l := range s.at {
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b lineText) int { return int(math.Copysign(1, a.Start-b.Start)) })
	return out
}

// add puts the proven lines of an English subtitle, and those between them, where no source before had one; false: it
// had none.
func (g *textGather) add(name string, vtt []byte) bool {
	cues := aiCues(vtt)
	slices.SortStableFunc(cues, func(a, b liveCue) int { return cmp.Compare(a.start, b.start) })
	starts := make([]float64, len(cues))
	for i, c := range cues {
		starts[i] = c.start
	}
	var s *textSheet
	var f lineclock.Fitted
	for _, t := range g.sheets {
		if x := lineclock.Fit(starts, t.onto); x.Share >= linesTextShare && x.Share > f.Share {
			s, f = t, x
		}
	}
	if s == nil {
		return false
	}
	at, state := make([]float64, len(cues)), make([]byte, len(cues))
	for i, m := range f.Lines {
		if m.Proven {
			at[i], state[i] = m.At, lineAnchor
		}
	}
	carryLines(starts, at, state, f.Rate)
	mine := map[int]lineText{}
	for i := range cues {
		if state[i] == lineOpen || len(cues[i].text) > linesTextLong {
			continue
		}
		k := nearestAt(s.onto, at[i])
		if _, taken := s.at[k]; taken || math.Abs(s.onto[k]-at[i]) > linesAgree {
			continue
		}
		text := plainText(cues[i].text)
		l, ok := mine[k]
		if ok {
			l.Text += "\n" + text
		} else {
			l = lineText{Start: s.onto[k], Text: text}
		}
		l.End = max(l.End, l.Start+math.Max(cues[i].end-cues[i].start, 0.5)*f.Rate)
		mine[k] = l
	}
	for k, l := range mine {
		s.at[k] = l
	}
	if len(mine) > 0 {
		s.from = append(s.from, name)
	}
	return len(mine) > 0
}

// nearestAt is the index of the value of sorted s nearest to t.
func nearestAt(s []float64, t float64) int {
	i, _ := slices.BinarySearch(s, t)
	if i == len(s) || i > 0 && t-s[i-1] < s[i]-t {
		i--
	}
	return i
}

// gatherTexts asks the sources one after the other until the lines have enough text: the file's own
// English track when its text is on disk, English files of the torrent, English provider subtitles
// (OpenSubtitles only from disk), at last the extraction of the own track where that is cheap.
func (y *syncer) gatherTexts(ctx context.Context, hash string, index int, g *textGather) {
	embedded, torrent, provider := englishIDs(y.listOf(syncFileKey(hash, index)), hash, index)

	for _, id := range embedded {
		if !y.svc.hasFile(id) {
			continue
		}
		if b, err := y.svc.File(ctx, id); err == nil {
			g.add("its own track", b)
		}
	}
	if len(torrent) > 0 && !g.enough() {
		files, _ := torrentFiles(ctx, y.svc.cfg.TorrServerURL, hash)
		for _, id := range torrent {
			p := strings.Split(refOf(id), "|")
			if g.enough() || len(p) != 3 {
				continue
			}
			if n, err := strconv.Atoi(p[1]); err != nil || !torrentSubForFile(files, n, index) {
				continue
			}
			if b, err := y.svc.File(ctx, id); err == nil {
				g.add("a file of the torrent", b)
			}
		}
	}
	if len(provider) == 0 && !g.enough() {
		provider = y.searchEnglish(ctx, hash, index)
	}
	// Files on disk count like downloads: the text does not depend on what was opened before
	seen := map[string]bool{}
	for used, looks, k := 0, 0, 0; k < len(provider) && used < linesTextMax && looks < linesTextLooks && len(seen) < linesTextTries &&
		!g.enough() && ctx.Err() == nil; k++ {
		id := provider[k]
		if source, _, _, err := decodeID(id); err != nil || source == SourceOpenSubtitles && !y.svc.hasFile(id) {
			continue
		}
		looks++
		b, err := y.svc.File(ctx, id)
		if err != nil || seen[string(b)] {
			continue
		}
		seen[string(b)] = true
		if g.add(shortSubID(id), b) {
			used++
		}
	}
	// A file that does not play yet is not read as a whole beside the playing one
	pre := ctx.Value(preTimingKey{}) != nil && !y.viewing(hash, index)
	if g.enough() || pre || len(embedded) == 0 || y.svc.hasFile(embedded[0]) || !y.waitLine(ctx, hash) ||
		!extractionPractical(ctx, y.svc.cfg.TorrServerURL, hash, index) {
		return
	}
	if b, err := y.svc.File(ctx, embedded[0]); err == nil {
		g.add("its own track", b)
	}
}

// englishIDs are the English subtitles of a list, best first: the file's own tracks, files of its torrent
// and those of the providers.
func englishIDs(subs []Sub, hash string, index int) (embedded, torrent, provider []string) {
	for _, s := range subs {
		if s.Language != "en" || s.Forced {
			continue
		}
		switch s.Source {
		case SourceAI:
		case SourceEmbedded:
			if h, i, _, err := embeddedRef(refOf(s.ID)); err == nil && h == strings.ToLower(hash) && i == index {
				embedded = append(embedded, s.ID)
			}
		case SourceTorrent:
			torrent = append(torrent, s.ID)
		default:
			provider = append(provider, rawSubID(s.ID))
		}
	}
	return embedded, torrent, provider
}

const linesListWait = 20 * time.Second

// searchEnglish asks the providers for English subtitles: the file's list may hold none, nobody asked for them.
func (y *syncer) searchEnglish(ctx context.Context, hash string, index int) []string {
	t := y.titleOf(hash, index)
	if t.TmdbID <= 0 {
		return nil
	}
	_, _, ids := englishIDs(y.svc.list(ctx, Query{TmdbID: t.TmdbID, MediaType: t.MediaType, Season: t.Season, Episode: t.Episode,
		Langs: []string{"en"}}, linesListWait, []string{}), hash, index)
	return ids
}

// offlineLines are the offline translations of a file's lines, by their English text.
type offlineLines struct {
	Version int               `json:"version"`
	Lines   map[string]string `json:"lines"`
}

func (y *syncer) translated(fk string) (kept offlineLines) {
	if b, ok := y.svc.files.read(linesKind, linesLang+"|"+fk, ".json", 0); ok {
		_ = json.Unmarshal(b, &kept)
	}
	if kept.Version != linesVersion || kept.Lines == nil {
		kept = offlineLines{linesVersion, map[string]string{}}
	}
	return kept
}

// translateLines gives the Turkish of every line. Translations are kept on disk per file and text,
// so only texts that are new are translated.
func (y *syncer) translateLines(ctx context.Context, fk string, tr Translator, lines []lineText) ([]string, error) {
	kept := y.translated(fk)
	var fresh []string
	asked := map[string]bool{}
	for _, l := range lines {
		if _, ok := kept.Lines[l.Text]; !ok && !asked[l.Text] {
			asked[l.Text] = true
			fresh = append(fresh, l.Text)
		}
	}
	if len(fresh) > 0 {
		start := time.Now()
		got, err := tr.Translate(ctx, "en", linesLang, fresh)
		if err != nil {
			return nil, err
		}
		if len(got) != len(fresh) {
			return nil, fmt.Errorf("%d translations for %d lines", len(got), len(fresh))
		}
		y.lines.store.Lock()
		kept = y.translated(fk) // another job may have added some
		for i, s := range got {
			// A line reads differently with others around it: the first one stays, results were made with it
			if _, ok := kept.Lines[fresh[i]]; !ok {
				kept.Lines[fresh[i]] = s
			}
		}
		y.writeLines(linesLang+"|"+fk, kept)
		y.lines.store.Unlock()
		log.Printf("subtitles: lines of %s: %d lines translated offline in %s", truncateString(fk, 8), len(fresh), time.Since(start).Round(100*time.Millisecond))
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = kept.Lines[l.Text]
	}
	return out, nil
}
