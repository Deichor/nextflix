package subtitles

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func (h *linesTest) get(t *testing.T, id string) FileAnswer {
	t.Helper()
	a, err := h.svc.FileFor(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (h *linesTest) headers(t *testing.T, id string) http.Header {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), h.svc)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/subtitles/file?id="+id, nil))
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	return w.Header()
}

// ownFilm is a film whose Turkish track (stream 4) has the lines given, with the subtitle of it extracted.
func ownFilm(t *testing.T, film, own []liveCue) (*linesTest, string) {
	t.Helper()
	h := newLinesTest(t, mkvFile(append(agreeingTracks(film), mkvTrack{number: 5, lang: "tur", lines: own})), film, nil)
	return h, h.sub(t, SourceEmbedded, "tr", syncHash+"|1|4", own)
}

func TestOwnTrackIsChecked(t *testing.T) {
	film := filmLines(41)
	shift := func(by float64) []liveCue { return movedCues(film, func(x float64) float64 { return x + by }) }
	cut := movedCues(film, threeCuts)
	for _, c := range []struct {
		name   string
		own    []liveCue
		state  string
		proven string
	}{
		{"in place", film, ownFits, provenYes},
		{"in place, loose times", jittered(3, film, 0.1), ownFits, provenYes},
		{"174 s off", shift(174), ownMoved, provenYes},
		{"another cut", cut, ownMoved, provenYes},
		{"one scene elsewhere", movedCues(film, func(x float64) float64 {
			if x > 3000 && x < 3200 {
				return x + 5
			}
			return x
		}), "", ""},
		{"another title", filmLines(42), ownRefused, provenNo},
		{"25 fps", movedCues(film, func(x float64) float64 { return x * 24 / 25 }), ownMoved, provenYes},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, id := ownFilm(t, film, c.own)
			if a := h.get(t, id); a.Proven != provenChecking || !a.Partial {
				t.Fatalf("first answer: %q, partial %v", a.Proven, a.Partial)
			}
			h.idle(t)
			a := h.get(t, id)
			for a.Partial {
				h.idle(t)
				a = h.get(t, id)
			}
			v := h.svc.sync.knownOwn(mustKey(t, id))
			if v == nil {
				t.Fatal("not judged")
			}
			if c.state == "" { // whatever it says, no line may stand 5 s off as proven
				if a.Proven == provenYes {
					wantFilled(t, a, film, linesAgree)
				}
				return
			}
			if v.State != c.state || a.Proven != c.proven {
				t.Fatalf("%s (%.2f), proven %q", v.State, v.Share, a.Proven)
			}
			switch c.state {
			case ownMoved:
				if n := len(wantFilled(t, a, film, 0.05)); a.Sync != syncStateProven || float64(n) < .98*float64(len(film)) {
					t.Errorf("%q with %d of %d lines", a.Sync, n, len(film))
				}
			default:
				if string(a.VTT) != string(renderVTT(c.own, false)) || a.Sync == syncStateProven {
					t.Error("not shown as it is")
				}
			}
			// Kept over a restart
			reads := h.reads.Load()
			h.svc.sync.lines.mu.Lock()
			clear(h.svc.sync.lines.own)
			clear(h.svc.sync.lines.tried)
			h.svc.sync.lines.mu.Unlock()
			if b := h.finishID(t, id); b.Proven != a.Proven || h.reads.Load() != reads {
				t.Error("checked again")
			}
		})
	}
}

func (h *linesTest) finishID(t *testing.T, id string) FileAnswer {
	t.Helper()
	a := h.get(t, id)
	for n := 0; a.Partial && n < 200; n++ {
		h.idle(t)
		a = h.get(t, id)
	}
	return a
}

func TestOwnSubtitleFileOfTheTorrent(t *testing.T) {
	film := filmLines(43)
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
	h.files = append(h.files, torrFile{2, "Film.tr.srt", 40000}, torrFile{3, "Film.tr.forced.srt", 4000})
	id := h.sub(t, SourceTorrent, "tr", syncHash+"|2|", movedCues(film, func(x float64) float64 { return x - 8 }))
	forced := h.sub(t, SourceTorrent, "tr", syncHash+"|3|", film[:4])
	a := h.finishID(t, id)
	if a.Proven != provenYes || len(wantFilled(t, a, film, 0.05)) < len(film)*98/100 {
		t.Fatalf("%q", a.Proven)
	}
	if a := h.finishID(t, forced); a.Proven != "" {
		t.Fatalf("forced: %q", a.Proven)
	}
}

func TestOwnTrackWithoutABase(t *testing.T) {
	film := filmLines(44)
	h := newLinesTest(t, mkvFile([]mkvTrack{{number: 5, lang: "tur", lines: film}}), film, nil)
	id := h.sub(t, SourceEmbedded, "tr", syncHash+"|1|1", film)
	a := h.finishID(t, id)
	if a.Proven != provenNo || a.unsettled || string(a.VTT) != string(renderVTT(film, false)) {
		t.Fatalf("%q, unsettled %v", a.Proven, a.unsettled)
	}
}

// A refused own track makes the server prove another one, and the list puts that first.
func TestRefusedOwnTrackRanksBehindAProvenOne(t *testing.T) {
	film := filmLines(45)
	h, id := ownFilm(t, film, filmLines(46))
	other := h.turkish(t, "1|a|2|7|1", movedCues(film, threeCuts))
	cands := func() []candidate {
		return []candidate{{Sub: Sub{ID: id, Source: SourceEmbedded, Language: "tr", Synced: true}},
			{Sub: Sub{ID: other, Source: SourceTurkceAltyazi, Language: "tr"}}}
	}
	q := Query{Hash: syncHash, Index: 1, Langs: []string{"tr"}}
	first := h.svc.rank(cands(), q)
	if first[0].ID != id {
		t.Fatal("not first before it was checked")
	}
	h.finishID(t, id)
	h.idle(t)
	if got := h.svc.rank(cands(), q); got[0].ID != wrapSyncID(other, syncHash, 1) || got[1].ID != id {
		t.Fatalf("order %v", got)
	}
	// With none proven it stays where it was
	if got := h.svc.rank(cands()[:1], q); len(got) != 1 || !got[0].Synced {
		t.Fatalf("alone: %v", got)
	}
}

func TestProvenHeader(t *testing.T) {
	film := filmLines(47)
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
	want := func(name, id, proven string, final bool) {
		t.Helper()
		got := h.headers(t, id)
		if got.Get("X-Subtitle-Proven") != proven {
			t.Errorf("%s: %q, want %q", name, got.Get("X-Subtitle-Proven"), proven)
		}
		if cached := got.Get("Cache-Control") != "no-store"; cached != final {
			t.Errorf("%s: cache %q", name, got.Get("Cache-Control"))
		}
	}
	wrap := func(id string) string { return wrapSyncID(id, syncHash, 1) }
	good := h.turkish(t, "1|a|2|7|1", movedCues(film, threeCuts))
	h.list(Sub{ID: h.sub(t, SourceSubDL, "en", "77", english(film)), Source: SourceSubDL, Language: "en"},
		Sub{ID: good, Source: SourceTurkceAltyazi, Language: "tr"})
	h.block = make(chan struct{})
	want("first answer", wrap(good), provenChecking, false)
	close(h.block)
	h.finish(t, good)
	want("proven", wrap(good), provenYes, true)
	want("no file named", good, "", true)
	bad := h.turkish(t, "2|b|2|7|1", filmLines(48))
	h.finishReplaced(t, bad)
	want("replaced", wrap(bad), provenYes, true)
	if a := h.ask(t, bad); a.Sync != syncStateReplaced {
		t.Errorf("%q", a.Sync)
	}
	german := h.sub(t, SourceSubDL, "de", "78", film)
	if got := h.headers(t, wrap(german)); got.Get("X-Subtitle-Proven") != "" {
		t.Error("a language it does not cover")
	}

	// Not proven, and the timing by the speech is final
	none := newLinesTest(t, mkvFile(nil), film, func(cfg *Config) { cfg.LiveTiming = false })
	none.svc.sync.read = readTruth(spansOf(film), new(int))
	h = none
	sub := h.turkish(t, "1|a|2|7|1", movedCues(film, func(x float64) float64 { return x + 3 }))
	h.settle(t, sub)
	want("a file without an index", wrap(sub), provenNo, true)
	h.svc.cfg.Lines = false
	want("switched off", wrap(sub), "", true)
}

func (h *linesTest) finishReplaced(t *testing.T, inner string) {
	t.Helper()
	for range 20 {
		if a := h.settle(t, inner); !a.Partial {
			return
		}
	}
	t.Fatal("never complete")
}

// After a restart the job finds the list and the title without a player asking for the list.
func TestListAndTitleOutliveARestart(t *testing.T) {
	film := filmLines(49)
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
	y := h.svc.sync
	sub := h.turkish(t, "1|a|2|7|1", film)
	h.list(Sub{ID: sub, Source: SourceTurkceAltyazi, Language: "tr"}, Sub{ID: "own", Source: SourceEmbedded, Language: "en", Synced: true})
	y.noteTitle(syncHash, 1, aiMeta{TmdbID: 7, MediaType: "movie"})
	fk := syncFileKey(syncHash, 1)
	list, title := y.listOf(fk), y.titleOf(syncHash, 1)
	again := NewService(nil, h.svc.cfg)
	if got := again.sync.listOf(fk); len(got) != 2 || got[0] != list[0] || got[1] != list[1] {
		t.Errorf("list %v", got)
	}
	if got := again.sync.titleOf(syncHash, 1); got != title || got.TmdbID != 7 {
		t.Errorf("title %+v", got)
	}
	if len(again.sync.listOf("other|1")) != 0 || again.sync.titleOf(syncHash, 2) != (aiMeta{}) {
		t.Error("another file's")
	}
}

func TestWindowReadsWaitForTheProof(t *testing.T) {
	film := filmLines(50)
	windows := func(h *linesTest, each time.Duration) *atomic.Int64 {
		n := &atomic.Int64{}
		truth := readTruth(spansOf(film), new(int))
		h.svc.sync.read = func(ctx context.Context, url string, p mediaProbe, at, length float64) (refWindow, error) {
			n.Add(1)
			time.Sleep(each)
			return truth(ctx, url, p, at, length)
		}
		return n
	}
	noLive := func(cfg *Config) { cfg.LiveTiming = false }
	sub := movedCues(film, threeCuts)

	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, noLive)
	n := windows(h, 0)
	h.finish(t, h.turkish(t, "1|a|2|7|1", sub))
	if n.Load() != 0 {
		t.Errorf("proven by the pattern: %d windows read", n.Load())
	}

	// The words prove it while the windows are read: the rest is left
	h = newLinesTest(t, mkvFile(agreeingTracks(film)), film, noLive)
	n = windows(h, 20*time.Millisecond)
	h.tr.hook = func() { time.Sleep(50 * time.Millisecond) }
	loose := h.turkish(t, "1|j|2|7|1", jittered(3, film, 0.3))
	h.list(Sub{ID: h.sub(t, SourceSubDL, "en", "77", english(film)), Source: SourceSubDL, Language: "en"})
	h.finish(t, loose)
	all := len(windowStarts(filmLength, syncWindowLen, 1000))
	t.Logf("proven by the words: %d windows of up to %d", n.Load(), all)
	if n.Load() == 0 || n.Load() >= 12 {
		t.Errorf("%d windows read", n.Load())
	}

	// One that proves nothing is timed as before
	for name, file := range map[string][]byte{"another cut's words": mkvFile(agreeingTracks(film)), "no index": mkvFile(nil)} {
		h = newLinesTest(t, file, film, noLive)
		n = windows(h, 0)
		inner := h.turkish(t, "1|x|2|7|1", jittered(5, movedCues(film, func(x float64) float64 { return x + 3 }), 0.6))
		start := time.Now()
		h.ask(t, inner)
		waitFlight(t, h.svc, "sync|"+mustKey(t, inner))
		if took := time.Since(start); n.Load() == 0 || took > linesHeadStart/2 {
			t.Errorf("%s: %d windows after %s", name, n.Load(), took)
		}
	}

	// A file whose index does not answer holds them for the head start only
	saved := linesHeadStart
	linesHeadStart = 100 * time.Millisecond
	defer func() { linesHeadStart = saved }()
	h = newLinesTest(t, mkvFile(agreeingTracks(film)), film, noLive)
	h.block = make(chan struct{})
	n = windows(h, 0)
	inner := h.turkish(t, "1|a|2|7|1", sub)
	h.ask(t, inner)
	waitFlight(t, h.svc, "sync|"+mustKey(t, inner))
	if n.Load() == 0 {
		t.Error("never read")
	}
	close(h.block)
}
