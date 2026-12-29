package subtitles

import (
	"context"
	"time"
)

const (
	downloadSubTime  = 3 * time.Minute // finding and timing the subtitle of one language
	downloadSubTries = 12              // subtitles tried per language
	downloadListWait = 30 * time.Second
	// Daily downloads are few and shared with viewers, so a season must not use them up
	downloadQuotaTries = 2 // OpenSubtitles files per title
)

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

// ForDownload lists the subtitles of q's file, waiting for every source: nothing can be added later.
// Timed picks from them once the timing heard the whole file (OpenSpeech).
func (s *Service) ForDownload(ctx context.Context, q Query) *DownloadSubs {
	d := &DownloadSubs{s: s, langs: q.Langs, picks: map[string][]Sub{}}
	items := s.list(ctx, q, downloadListWait, []string{})
	for _, lang := range q.Langs {
		d.picks[lang] = downloadPicks(items, lang)
	}
	return d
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
	quota := downloadQuotaTries
	for _, lang := range d.langs {
		if sub, ok := d.s.downloadLang(ctx, d.picks[lang], &quota); ok {
			sub.Lang = lang
			out = append(out, sub)
		}
	}
	return out
}

func (s *Service) downloadLang(ctx context.Context, picks []Sub, quota *int) (DownloadSub, bool) {
	ctx, cancel := context.WithTimeout(ctx, downloadSubTime)
	defer cancel()
	tries := 0
	for _, it := range picks {
		vtt, inPlace := s.ownInPlace(ctx, it.ID)
		if !inPlace {
			continue
		}
		if vtt != nil {
			return DownloadSub{VTT: vtt}, true
		}
		if n, ok := ownStream(it); ok {
			return DownloadSub{Stream: n}, true
		}
		if ctx.Err() != nil || tries == downloadSubTries {
			break
		}
		if it.Source == SourceOpenSubtitles {
			if *quota == 0 {
				continue
			}
			*quota--
		}
		vtt, read, ok := s.downloadSub(ctx, it.ID)
		if ok {
			return DownloadSub{VTT: vtt}, true
		}
		if read {
			tries++
		}
	}
	return DownloadSub{}, false
}

// ownInPlace applies what is known about the file's own Turkish subtitle, like withOwn for players: ok is
// false for one with wrong times, vtt is set when its lines had to be moved. Its text is only taken
// from the cache, reading it again would take the whole source.
func (s *Service) ownInPlace(ctx context.Context, id string) (vtt []byte, ok bool) {
	if inner, _, _, wrapped := unwrapSyncID(id); wrapped {
		id = inner
	}
	source, ref, own := s.sync.ownSub(id)
	if !own {
		return nil, true
	}
	hash, index, _, found := s.sync.ownFile(ctx, source, ref)
	key, err := syncKey(id, hash, index)
	if !found || err != nil {
		return nil, true
	}
	v := s.sync.knownOwn(key)
	if v == nil || v.State == ownFits {
		return nil, true
	}
	if v.State != ownMoved || !s.hasFile(id) {
		return nil, false
	}
	b, err := s.File(ctx, id)
	if err != nil {
		return nil, false
	}
	shown, _, ok := v.moved(vttCues(b))
	if !ok || len(shown) == 0 {
		return nil, false
	}
	return renderVTT(shown, false), true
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
// Nothing more of the source is read for it. read is false when its provider gave no file.
func (s *Service) downloadSub(ctx context.Context, id string) (vtt []byte, read, ok bool) {
	inner, hash, index, timed := unwrapSyncID(id)
	if !timed { // made for this file
		b, err := s.File(ctx, id)
		return b, err == nil, err == nil && len(b) > 0
	}
	base, err := s.File(ctx, inner)
	if err != nil {
		return nil, false, false
	}
	key, err := syncKey(inner, hash, index)
	if err != nil {
		return nil, true, false
	}
	m := s.sync.meta(key)
	if m.stale() {
		s.sync.forget(key) // timed by an older version: refitSubs would keep it as final
		m = nil
	}
	if m == nil || m.Live {
		s.sync.refitSubs(s.sync.liveFile(hash, index), []servedSub{{key: key, inner: inner, fk: syncFileKey(hash, index), hash: hash, index: index}})
	}
	a, ok := s.sync.answer(key, base, func() bool { return false })
	return a.VTT, true, ok && downloadFits(a)
}

// forget drops the stored result of key until it is timed again.
func (y *syncer) forget(key string) {
	y.mu.Lock()
	y.metas[key] = nil
	y.mu.Unlock()
}

func downloadFits(a FileAnswer) bool {
	return len(a.VTT) > 0 && a.Sync != syncStatePoor && a.Sync != syncStateFailed && a.Sync != syncStatePending
}
