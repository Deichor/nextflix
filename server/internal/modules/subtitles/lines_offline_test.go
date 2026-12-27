package subtitles

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestTranslationWithoutATurkishSubtitle(t *testing.T) {
	fastAI(t)
	film := filmLines(61)
	cut := func(x float64) float64 { // the English is another release's
		if x > 2000 {
			return x + 12
		}
		return x + 8
	}
	for _, c := range []struct {
		name, author string
		ai           bool
		english      []liveCue
	}{
		{"offline", offlineAuthor, false, movedCues(english(film), cut)},
		{"Claude", "Claude", true, movedCues(english(film), cut)},
		{"another film's English", "", false, english(filmLines(62))},
	} {
		t.Run(c.name, func(t *testing.T) {
			sdl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch langs := r.URL.Query().Get("languages"); {
				case strings.HasPrefix(r.URL.Path, "/subtitle/"):
					w.Write(makeZip(t, map[string]string{"film.srt": srtOf(c.english)}))
				case strings.Contains(langs, "EN"):
					fmt.Fprint(w, `{"status":true,"subtitles":[{"release_name":"Film.2020.WEB","language":"EN","url":"/subtitle/2-1.zip"}]}`)
				default:
					fmt.Fprint(w, `{"status":true,"subtitles":[]}`)
				}
			}))
			defer sdl.Close()
			h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, func(cfg *Config) { cfg.SubDLAPIURL, cfg.SubDLDownloadURL = sdl.URL, sdl.URL })
			fake := &fakeAI{}
			h.svc.ai.call = fake.call(t)
			if err := h.svc.settings.save(Settings{SubDLAPIKey: "K", DefaultLangs: "tr", AITranslateEnabled: c.ai, AITranslateLangs: "tr", AnthropicAPIKey: "K"}); err != nil {
				t.Fatal(err)
			}
			q := Query{TmdbID: 10, MediaType: "movie", Hash: syncHash, Index: 1, Langs: []string{"tr"}, UILang: "tr"}
			for range 2 { // the first list misses a source: there is no ffprobe here
				h.svc.List(context.Background(), q)
				h.idle(t)
			}
			var got *Sub
			subs := h.svc.List(context.Background(), q)
			for i, s := range subs {
				if s.Language == "tr" {
					got = &subs[i]
				}
			}
			if c.author == "" {
				if got != nil {
					t.Fatalf("listed %+v", got)
				}
				return
			}
			if got == nil || got.Source != SourceAI || got.Author != c.author || got.AIFrom != "en" {
				t.Fatalf("list %+v", subs)
			}
			a := h.finishID(t, got.ID)
			if a.Proven != provenYes {
				t.Errorf("proven %q", a.Proven)
			}
			cues := vttCues(a.VTT)
			if len(cues) < len(film)*95/100 {
				t.Fatalf("%d of %d lines", len(cues), len(film))
			}
			base := startsOf(film)
			for _, x := range cues {
				if i := nearestAt(base, x.start); math.Abs(base[i]-x.start) > linesAgree || !c.ai && x.text != film[i].text {
					t.Errorf("%.2f %q, want %.2f %q", x.start, x.text, base[i], film[i].text)
				}
			}
			if !c.ai {
				if len(fake.requests()) > 0 {
					t.Error("Claude was asked")
				}
				return
			}
			if h.tr.lines.Load() > 0 {
				t.Error("translated offline too")
			}
		})
	}
}

func (y *syncer) mustFilm(t *testing.T) *lineFilm {
	t.Helper()
	f, err := y.lineFilm(context.Background(), syncHash, 1)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestOfflineTranslationOfTheOwnTrack(t *testing.T) {
	film := filmLines(63)
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
	stream := h.svc.sync.mustFilm(t).Stream
	embedded := Sub{ID: h.sub(t, SourceEmbedded, "en", fmt.Sprintf("%s|1|%d", syncHash, stream), english(film)), Source: SourceEmbedded, Language: "en", Synced: true}
	q := Query{Hash: syncHash, Index: 1, Langs: []string{"tr", "en"}}
	h.list(embedded)
	if subs := h.svc.addOffline([]Sub{embedded}, q, false); len(subs) != 1 || h.svc.flights.running("lineoffline|"+syncFileKey(syncHash, 1)) {
		t.Fatal("looked for before every provider answered")
	}
	h.svc.addOffline([]Sub{embedded}, q, true)
	h.idle(t)
	subs := h.svc.addOffline([]Sub{embedded}, q, true)
	if len(subs) != 2 || subs[0].Author != offlineAuthor || subs[1].ID != embedded.ID {
		t.Fatalf("list %+v", subs)
	}
	for _, x := range []Sub{{ID: "a", Language: "tr"}, {ID: "b", Language: "tr", Source: SourceAI}} {
		if got := h.svc.addOffline([]Sub{x, embedded}, q, true); len(got) != 2 {
			t.Errorf("listed beside %+v", x)
		}
	}

	// The player's position comes first, and what is there is shown while the rest is made
	first := aiFirstWait
	aiFirstWait = 0
	defer func() { aiFirstWait = first }()
	hold := make(chan struct{})
	h.tr.hook = func() {
		if h.tr.calls.Load() > 1 {
			<-hold
		}
	}
	at := film[len(film)/2].start
	var a FileAnswer
	for len(vttCues(a.VTT)) == 0 {
		var err error
		if a, err = h.svc.FileFor(context.Background(), subs[0].ID, at); err != nil {
			t.Fatal(err)
		}
	}
	if cues := vttCues(a.VTT); !a.Partial || len(cues) > offlinePart+5 || cues[0].start < at-5 || !strings.Contains(string(a.VTT), AINote) {
		t.Errorf("partial %v, %d lines from %.0f", a.Partial, len(cues), cues[0].start)
	}
	close(hold)
	a = h.finishID(t, subs[0].ID)
	if n := len(vttCues(a.VTT)); n != len(film) || a.Proven != provenYes {
		t.Errorf("%d of %d lines, proven %q", n, len(film), a.Proven)
	}
	// Kept: a restart translates nothing again
	calls := h.tr.calls.Load()
	if h.finishID(t, subs[0].ID); h.tr.calls.Load() != calls {
		t.Error("translated again")
	}

	other := offlineID(encodeID(SourceSubDL, "en", "99"), syncHash, 1)
	h.sub(t, SourceSubDL, "en", "99", english(filmLines(64)))
	if _, err := h.svc.FileFor(context.Background(), other, 0); !errors.Is(err, errNoOffline) {
		t.Errorf("another film's subtitle: %v", err)
	}
	if _, err := h.svc.FileFor(context.Background(), offlineID(subs[0].ID, syncHash, 1), 0); !errors.Is(err, ErrBadID) {
		t.Errorf("a translation of a translation: %v", err)
	}
	if !slices.ContainsFunc(subs, func(s Sub) bool { return s.Synced }) {
		t.Error("not listed as synced")
	}
}
