package subtitles

import (
	"context"
	"time"
)

const (
	downloadSubTime  = 3 * time.Minute // finding and timing the subtitle of one language
	downloadSubTries = 12              // subtitles tried per language
)

// The providers that miss the first answer finish in the background (listWait)
var downloadListWaits = []time.Duration{0, 8 * time.Second, 12 * time.Second}

// DownloadSub is a subtitle for a downloaded file: its WebVTT, or the number of the file's own
// text stream when VTT is empty.
type DownloadSub struct {
	Lang   string
	VTT    []byte
	Stream int
}

// DownloadSubs are the subtitles worth trying for a file being downloaded.
type DownloadSubs struct {
	s     *Service
	langs []string
	picks map[string][]Sub
}

// ForDownload lists the subtitles of q's file. Timed picks from them once the timing heard the whole
// file (OpenSpeech).
func (s *Service) ForDownload(ctx context.Context, q Query) *DownloadSubs {
	d := &DownloadSubs{s: s, langs: q.Langs, picks: map[string][]Sub{}}
	if len(q.Langs) == 0 {
		return d
	}
	for _, wait := range downloadListWaits {
		if sleepCtx(ctx, wait) != nil {
			break
		}
		items := s.List(ctx, q)
		for _, lang := range q.Langs {
			d.picks[lang] = downloadPicks(items, lang)
		}
		if len(d.picks[q.Langs[0]]) > 0 {
			break
		}
	}
	return d
}

// dropUnreadable leaves out the leading picks whose provider gives no file (quota used up, dead link).
func (s *Service) dropUnreadable(ctx context.Context, picks []Sub) []Sub {
	for len(picks) > 0 && picks[0].Source != SourceEmbedded && ctx.Err() == nil {
		id := picks[0].ID
		if inner, _, _, ok := unwrapSyncID(id); ok {
			id = inner
		}
		if _, err := s.File(ctx, id); err == nil {
			break
		}
		picks = picks[1:]
	}
	return picks
}

// Own lists the file's own text streams Timed may answer with.
func (d *DownloadSubs) Own() []int {
	var out []int
	for _, lang := range d.langs {
		for _, it := range d.picks[lang] {
			if n, ok := ownStream(it); ok {
				out = append(out, n)
			}
		}
	}
	return out
}

// Timed returns the best subtitle of each language that fits the file, timed to it. Nobody can
// correct a downloaded file later, so one that does not fit is left out.
func (d *DownloadSubs) Timed(ctx context.Context) []DownloadSub {
	var out []DownloadSub
	for _, lang := range d.langs {
		if sub, ok := d.s.downloadLang(ctx, d.picks[lang]); ok {
			sub.Lang = lang
			out = append(out, sub)
		}
	}
	return out
}

func (s *Service) downloadLang(ctx context.Context, picks []Sub) (DownloadSub, bool) {
	ctx, cancel := context.WithTimeout(ctx, downloadSubTime)
	defer cancel()
	for try := 0; try < downloadSubTries && len(picks) > 0; try++ {
		if picks = s.dropUnreadable(ctx, picks); len(picks) == 0 {
			break
		}
		it := picks[0]
		picks = picks[1:]
		if n, ok := ownStream(it); ok {
			return DownloadSub{Stream: n}, true
		}
		if ctx.Err() != nil {
			break
		}
		if vtt, ok := s.downloadSub(ctx, it.ID); ok {
			return DownloadSub{VTT: vtt}, true
		}
	}
	return DownloadSub{}, false
}

// ownStream is the stream number of an embedded subtitle.
func ownStream(it Sub) (int, bool) {
	if it.Source != SourceEmbedded {
		return 0, false
	}
	id := it.ID
	if inner, _, _, ok := unwrapSyncID(id); ok {
		id = inner
	}
	_, _, ref, err := decodeID(id)
	if err != nil {
		return 0, false
	}
	_, _, stream, err := embeddedRef(ref)
	return stream, err == nil
}

// downloadPicks lists the subtitles of lang worth trying, best first. Translations are made while
// a file plays and are not waited for.
func downloadPicks(items []Sub, lang string) []Sub {
	var out []Sub
	for _, it := range items {
		if normLang(it.Language) == lang && !it.Forced && !it.Quota && it.Source != SourceAI {
			out = append(out, it)
		}
	}
	return out
}

// downloadSub times a subtitle with the speech heard so far, the whole file once it was written.
// Nothing more of the source is read for it.
func (s *Service) downloadSub(ctx context.Context, id string) ([]byte, bool) {
	inner, hash, index, timed := unwrapSyncID(id)
	if !timed { // made for this file
		b, err := s.File(ctx, id)
		return b, err == nil && len(b) > 0
	}
	base, err := s.File(ctx, inner)
	if err != nil {
		return nil, false
	}
	key, err := syncKey(inner, hash, index)
	if err != nil {
		return nil, false
	}
	if m := s.sync.meta(key); m == nil || m.Live || m.stale() {
		s.sync.refitSubs(s.sync.liveFile(hash, index), []servedSub{{key: key, inner: inner, fk: syncFileKey(hash, index), hash: hash, index: index}})
	}
	a, ok := s.sync.answer(key, base, func() bool { return false })
	return a.VTT, ok && downloadFits(a)
}

func downloadFits(a FileAnswer) bool {
	return len(a.VTT) > 0 && a.Sync != syncStatePoor && a.Sync != syncStateFailed && a.Sync != syncStatePending
}
