package subtitles

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nextflix/internal/platform/lineclock"
	"nextflix/internal/platform/linewords"
)

// Everything here is made up: a film is a list of lines of invented words, its English is the same
// words spelled backwards, and the fake translation service spells them backwards again.

const filmLength = 4200.0

func filmLines(seed int64) []liveCue {
	r := rand.New(rand.NewSource(seed))
	syl := []string{"ka", "li", "mo", "şe", "rü", "ta", "ğı", "ne", "bo", "çi", "du", "va", "zö", "pe", "su", "ha"}
	var out []liveCue
	for t := 20.0; t < filmLength-60; {
		text := ""
		for range 4 + r.Intn(4) {
			k := r.Intn(4000)
			if r.Intn(3) == 0 {
				k = r.Intn(30)
			}
			for range 3 {
				text += syl[k%16]
				k /= 16
			}
			text += " "
		}
		length := 1 + r.Float64()*1.5
		out = append(out, liveCue{t, t + length, strings.TrimSpace(text)})
		t += length + 0.4 + r.ExpFloat64()*2.5
	}
	return out
}

func backwards(s string) string {
	words := strings.Split(s, " ")
	for i, w := range words {
		r := []rune(w)
		slices.Reverse(r)
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

func english(cues []liveCue) []liveCue {
	out := slices.Clone(cues)
	for i := range out {
		out[i].text = backwards(out[i].text)
	}
	return out
}

func movedCues(cues []liveCue, f func(float64) float64) []liveCue {
	out := slices.Clone(cues)
	for i := range out {
		out[i].start, out[i].end = f(out[i].start), f(out[i].end)
	}
	return out
}

// jittered moves every start by up to by seconds: its pattern proves nothing any more.
func jittered(seed int64, cues []liveCue, by float64) []liveCue {
	r := rand.New(rand.NewSource(seed))
	out := slices.Clone(cues)
	for i := range out {
		out[i].start += (r.Float64()*2 - 1) * by
	}
	return out
}

// jitterTol is what such lines may be off by: their own jitter and the shift found among it.
const jitterTol = 0.5

type mkvTrack struct {
	number     int
	lang, name string
	codec      string
	lines      []liveCue
}

// otherLanguage keeps nine lines of ten, a few hundredths of a second away.
func otherLanguage(n int, lang string, lines []liveCue) mkvTrack {
	r := rand.New(rand.NewSource(int64(n)))
	t := mkvTrack{number: n, lang: lang}
	for _, l := range lines {
		if r.Float64() < .9 {
			d := r.Float64()*.06 - .03
			t.lines = append(t.lines, liveCue{l.start + d, l.end + d, ""})
		}
	}
	return t
}

func agreeingTracks(lines []liveCue) []mkvTrack {
	return []mkvTrack{{number: 2, lang: "eng", lines: lines}, otherLanguage(3, "ger", lines), otherLanguage(4, "fre", lines)}
}

func mkvEl(id uint32, parts ...[]byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, id)
	for b[0] == 0 {
		b = b[1:]
	}
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	b = binary.BigEndian.AppendUint64(b, uint64(n)|1<<56)
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func mkvNum(id uint32, v uint64) []byte { return mkvEl(id, binary.BigEndian.AppendUint64(nil, v)) }

// mkvFile writes a Matroska file with an index that lists the lines of its subtitle tracks.
func mkvFile(tracks []mkvTrack) []byte {
	entries := [][]byte{mkvEl(0xAE, mkvNum(0xD7, 1), mkvNum(0x83, 1), mkvEl(0x86, []byte("V_MPEGH/ISO/HEVC")))}
	type at struct {
		ms    uint64
		point []byte
	}
	var points []at
	for _, t := range tracks {
		codec := t.codec
		if codec == "" {
			codec = "S_TEXT/UTF8"
		}
		entries = append(entries, mkvEl(0xAE, mkvNum(0xD7, uint64(t.number)), mkvNum(0x83, 17), mkvEl(0x86, []byte(codec)),
			mkvEl(0x22B59C, []byte(t.lang)), mkvEl(0x536E, []byte(t.name))))
		for _, l := range t.lines {
			ms := uint64(math.Round(l.start * 1000))
			points = append(points, at{ms, mkvEl(0xBB, mkvNum(0xB3, ms), mkvEl(0xB7, mkvNum(0xF7, uint64(t.number)), mkvNum(0xF1, 500),
				mkvNum(0xB2, uint64(math.Round((l.end-l.start)*1000)))))})
		}
	}
	slices.SortStableFunc(points, func(a, b at) int { return int(a.ms) - int(b.ms) })
	var cues [][]byte
	for _, p := range points {
		cues = append(cues, p.point)
	}
	if len(cues) == 0 {
		cues = [][]byte{mkvEl(0xBB, mkvNum(0xB3, 0), mkvEl(0xB7, mkvNum(0xF7, 1), mkvNum(0xF1, 500)))}
	}
	info := mkvEl(0x1549A966, mkvNum(0x2AD7B1, 1e6), mkvEl(0x4489, binary.BigEndian.AppendUint64(nil, math.Float64bits(filmLength*1000))))
	list := mkvEl(0x1654AE6B, entries...)
	video := mkvEl(0x1F43B675, make([]byte, 3<<20))
	seek := func(id uint32, at int) []byte {
		return mkvEl(0x4DBB, mkvNum(0x53AB, uint64(id)), mkvNum(0x53AC, uint64(at)))
	}
	const head = 200
	seeks := mkvEl(0x114D9B74, seek(0x1549A966, head), seek(0x1654AE6B, head+len(info)), seek(0x1C53BB6B, head+len(info)+len(list)+len(video)))
	seeks = append(seeks, mkvEl(0xEC, make([]byte, head-len(seeks)-9))...)
	return append(mkvEl(0x1A45DFA3, mkvEl(0x4282, []byte("matroska"))),
		mkvEl(0x18538067, seeks, info, list, video, mkvEl(0x1C53BB6B, cues...))...)
}

// backTranslator is the fake translation service.
type backTranslator struct {
	calls, lines atomic.Int64
	err          error
	hook         func()
}

func (b *backTranslator) Translate(_ context.Context, from, to string, lines []string) ([]string, error) {
	if len(lines) == 0 {
		return nil, nil
	}
	b.calls.Add(1)
	b.lines.Add(int64(len(lines)))
	if b.hook != nil {
		b.hook()
	}
	if b.err != nil {
		return nil, b.err
	}
	if from != "en" || to != "tr" {
		return nil, fmt.Errorf("asked %s to %s", from, to)
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = backwards(l)
	}
	return out, nil
}

// linesTest is a service whose playing file is a made-up film on a fake TorrServer.
type linesTest struct {
	svc    *Service
	tr     *backTranslator
	lines  []liveCue
	reads  atomic.Int64 // requests for bytes of the film
	block  chan struct{}
	status int
	files  []torrFile
	extra  map[string][]byte // bodies of other torrent files by index
	mu     sync.Mutex
}

func newLinesTest(t *testing.T, film []byte, lines []liveCue, more func(*Config)) *linesTest {
	t.Helper()
	savedDelay, savedWait := syncReadDelay, syncFirstWait
	syncReadDelay, syncFirstWait = 0, 20*time.Millisecond
	h := &linesTest{tr: &backTranslator{}, lines: lines, files: []torrFile{{1, "Film.mkv", 5 << 30}}, extra: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path != "/stream":
			http.NotFound(w, r)
		case q.Has("stat"):
			_ = json.NewEncoder(w).Encode(map[string]any{"file_stats": h.files})
		case q.Get("index") != "1":
			w.Write(h.extra[q.Get("index")])
		default:
			h.reads.Add(1)
			if h.block != nil {
				select {
				case <-h.block:
				case <-r.Context().Done():
					return
				}
			}
			h.mu.Lock()
			status := h.status
			h.mu.Unlock()
			if status != 0 {
				w.WriteHeader(status)
				return
			}
			http.ServeContent(w, r, "film.mkv", time.Time{}, strings.NewReader(string(film)))
		}
	}))
	cfg := Config{CacheDir: t.TempDir(), AIDir: t.TempDir(), TorrServerURL: srv.URL, LiveTiming: true, Lines: true, Translator: h.tr}
	if more != nil {
		more(&cfg)
	}
	h.svc = NewService(nil, cfg)
	if err := h.svc.settings.save(Settings{DefaultLangs: "tr"}); err != nil {
		t.Fatal(err)
	}
	y := h.svc.sync
	y.lines.poll = 5 * time.Millisecond
	y.onGrow = func(*liveFile) {}
	y.probe = func(context.Context, string) (mediaProbe, error) {
		return mediaProbe{Duration: filmLength, FPS: 23.976, Audio: 1, OwnSub: -1, SubCodec: "none"}, nil
	}
	y.read = func(context.Context, string, mediaProbe, float64, float64) (refWindow, error) {
		return refWindow{}, errors.New("no window here")
	}
	t.Cleanup(func() {
		h.idle(t)
		srv.Close()
		syncReadDelay, syncFirstWait = savedDelay, savedWait
	})
	return h
}

// idle waits until no background job runs.
func (h *linesTest) idle(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		h.svc.flights.mu.Lock()
		n := len(h.svc.flights.calls)
		h.svc.flights.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("jobs still run")
		}
	}
}

func (h *linesTest) sub(t *testing.T, source, lang, ref string, cues []liveCue) string {
	t.Helper()
	if err := h.svc.files.write(source, source+"|"+ref, ".vtt", renderVTT(cues, false)); err != nil {
		t.Fatal(err)
	}
	return encodeID(source, lang, ref)
}

func (h *linesTest) turkish(t *testing.T, ref string, cues []liveCue) string {
	return h.sub(t, SourceTurkceAltyazi, "tr", ref, cues)
}

func (h *linesTest) list(subs ...Sub) { h.svc.sync.listed(subs, map[string]bool{}, syncHash, 1) }

func (h *linesTest) ask(t *testing.T, inner string) FileAnswer {
	t.Helper()
	a, err := h.svc.FileFor(context.Background(), wrapSyncID(inner, syncHash, 1), 0)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// settle asks until the jobs are done and returns the last answer.
func (h *linesTest) settle(t *testing.T, inner string) FileAnswer {
	t.Helper()
	h.ask(t, inner)
	h.idle(t)
	return h.ask(t, inner)
}

func (h *linesTest) meta(t *testing.T, inner string) *syncMeta {
	t.Helper()
	key, err := syncKey(inner, syncHash, 1)
	if err != nil {
		t.Fatal(err)
	}
	return h.svc.sync.meta(key)
}

// wantLines checks an answer line by line against where the film has the lines of the same text.
func wantLines(t *testing.T, a FileAnswer, film []liveCue, tol, share float64) {
	t.Helper()
	if a.Sync != syncStateProven && a.Sync != syncStateReplaced || a.Partial {
		t.Fatalf("answer %q, partial %v", a.Sync, a.Partial)
	}
	at := map[string]float64{}
	for _, l := range film {
		at[l.text] = l.start
	}
	got := vttCues(a.VTT)
	if float64(len(got)) < share*float64(len(film)) {
		t.Fatalf("%d of %d lines", len(got), len(film))
	}
	for i, c := range got {
		want, ok := at[c.text]
		if !ok {
			t.Fatalf("line %d is not of the film", i)
		}
		if math.Abs(c.start-want) > tol {
			t.Errorf("line %d at %.3f, want %.3f", i, c.start, want)
		}
		if c.end <= c.start || i > 0 && c.start > got[i-1].start && got[i-1].end > c.start+0.0011 {
			t.Errorf("line %d: %.3f-%.3f after %.3f-%.3f", i, c.start, c.end, got[max(i-1, 0)].start, got[max(i-1, 0)].end)
		}
	}
}

func threeCuts(x float64) float64 {
	switch {
	case x < 1500:
		return x + 2
	case x < 3000:
		return x + 14.4
	}
	return x + 31
}

func TestPatternProvesWithoutWords(t *testing.T) {
	film := filmLines(1)
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
	inner := h.turkish(t, "1|a|2|7|1", movedCues(film, threeCuts))
	h.block = make(chan struct{})
	first := h.ask(t, inner)
	if !first.Partial || first.Sync == syncStateProven {
		t.Fatalf("first answer %q, partial %v: the players would not ask again", first.Sync, first.Partial)
	}
	close(h.block)
	h.idle(t)
	a := h.ask(t, inner)
	wantLines(t, a, film, 0.05, 0.98)
	if n := h.tr.calls.Load(); n != 0 {
		t.Fatalf("%d translations although the pattern placed the lines", n)
	}
	m := h.meta(t, inner)
	if m.State != syncStateProven || m.Live || m.Lines == nil || m.Lines.Total != len(film) || len(m.Lines.Unplaced)+len(vttCues(a.VTT)) != len(film) {
		t.Fatalf("result %+v %+v", m, m.Lines)
	}
	if h.svc.sync.fitOf(inner, syncHash, 1) != fitProven {
		t.Fatal("the list does not know it")
	}
	// The index is read once per file
	n := h.reads.Load()
	h.settle(t, h.turkish(t, "2|b|2|7|1", movedCues(film, func(x float64) float64 { return x*23.976/25 + 4 })))
	if h.reads.Load() != n {
		t.Fatalf("%d more reads for a second subtitle", h.reads.Load()-n)
	}
}

func TestLinesFollowThePlayersClock(t *testing.T) {
	film := filmLines(2)
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
	probe := h.svc.sync.probe
	h.svc.sync.probe = func(ctx context.Context, url string) (mediaProbe, error) {
		p, err := probe(ctx, url)
		p.Start = 1.4
		return p, err
	}
	a := h.settle(t, h.turkish(t, "1|a|2|7|1", film))
	wantLines(t, a, movedCues(film, func(x float64) float64 { return x - 1.4 }), 0.05, 0.98)
	p, err := parseMediaProbe([]byte(`{"format":{"duration":"10","start_time":"1.400000"}}`))
	if err != nil || p.Start != 1.4 {
		t.Fatalf("probe %+v %v", p, err)
	}
}

func TestUnconfirmedBaseWaitsForTheSpeech(t *testing.T) {
	film := filmLines(3)
	speech := func(of []liveCue) []span {
		out := make([]span, len(of))
		for i, l := range of {
			out[i] = span{l.start, l.end}
		}
		return out
	}
	alone := []mkvTrack{{number: 2, lang: "eng", lines: film}}
	// One track agrees, the other one is of something else: refused, but nobody objects
	seconded := []mkvTrack{alone[0], otherLanguage(3, "ger", film), {number: 4, lang: "fre", lines: filmLines(6)}}
	for _, c := range []struct {
		name   string
		tracks []mkvTrack
		speech []span
		proven bool
	}{
		{"nothing heard", alone, nil, false},
		{"the speech agrees", alone, speech(film), true},
		{"seconded, nothing heard", seconded, nil, false},
		{"seconded, the speech agrees", seconded, speech(film), true},
		{"the speech is another film's", alone, speech(filmLines(4)), false},
		{"the track is cut differently", alone, speech(movedCues(film, func(x float64) float64 {
			if x > 2000 {
				return x + 9
			}
			return x
		})), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newLinesTest(t, mkvFile(c.tracks), film, nil)
			if c.speech != nil {
				h.svc.sync.read = readTruth(c.speech, new(int))
			}
			inner := h.turkish(t, "1|a|2|7|1", movedCues(film, threeCuts))
			a := h.settle(t, inner)
			f := h.svc.sync.knownFilm(syncFileKey(syncHash, 1))
			if f == nil || f.State != linesUnchecked || f.Checked != c.proven {
				t.Fatalf("film %+v", f)
			}
			if c.proven {
				wantLines(t, a, film, 0.05, 0.96) // the first and the last few lines are not confirmed
			} else if a.Sync == syncStateProven {
				t.Fatal("proven by a track nobody confirmed")
			}
		})
	}
}

func TestFilesThatProveNothing(t *testing.T) {
	film := filmLines(5)
	for name, file := range map[string][]byte{
		"tracks disagree": mkvFile([]mkvTrack{{number: 2, lang: "eng", lines: film}, {number: 3, lang: "ger", lines: filmLines(6)},
			{number: 4, lang: "fre", lines: filmLines(7)}}),
		"not matroska":       append([]byte{0, 0, 0, 32}, append([]byte("ftypisom"), make([]byte, 4000)...)...),
		"no lines in index":  mkvFile([]mkvTrack{{number: 2, lang: "eng"}}),
		"only its Turkish":   mkvFile([]mkvTrack{{number: 2, lang: "tur", lines: film}}),
		"no subtitle tracks": mkvFile(nil),
	} {
		t.Run(name, func(t *testing.T) {
			h := newLinesTest(t, file, film, func(cfg *Config) { cfg.LiveTiming = false })
			h.svc.sync.read = readTruth(spansOf(film), new(int))
			inner := h.turkish(t, "1|a|2|7|1", movedCues(film, func(x float64) float64 { return x + 3 }))
			a := h.settle(t, inner)
			if f := h.svc.sync.knownFilm(syncFileKey(syncHash, 1)); f == nil || f.State != linesNever {
				t.Fatalf("film %+v", f)
			}
			if a.Partial || !timedAnswer(a) || a.Sync == syncStateProven {
				t.Fatalf("the old way did not go on: %q, partial %v", a.Sync, a.Partial)
			}
			n := h.reads.Load()
			h.settle(t, inner)
			if h.reads.Load() != n {
				t.Fatal("read again")
			}
		})
	}
}

func spansOf(cues []liveCue) []span {
	out := make([]span, len(cues))
	for i, c := range cues {
		out[i] = span{c.start, c.end}
	}
	return out
}

// The pattern of these subtitles is gone: only words can place them.
func TestEnglishTextSources(t *testing.T) {
	film := filmLines(8)
	eng := english(film)
	moved := movedCues(eng, func(x float64) float64 { return x + 7 })
	embedded := fmt.Sprintf("%s|1|3", syncHash)
	for _, c := range []struct {
		name   string
		setup  func(t *testing.T, h *linesTest)
		proven bool
		from   string
	}{
		{"its own track on disk", func(t *testing.T, h *linesTest) {
			h.list(Sub{ID: h.sub(t, SourceEmbedded, "en", embedded, eng), Source: SourceEmbedded, Language: "en", Synced: true})
		}, true, "its own track"},
		{"a file of the torrent", func(t *testing.T, h *linesTest) {
			h.files = append(h.files, torrFile{2, "Film.en.srt", 1000})
			h.extra["2"] = []byte(srtOf(moved))
			h.list(Sub{ID: encodeID(SourceTorrent, "en", syncHash+"|2|srt"), Source: SourceTorrent, Language: "en", Synced: true})
		}, true, "a file of the torrent"},
		{"a provider subtitle", func(t *testing.T, h *linesTest) {
			h.list(Sub{ID: h.sub(t, SourceSubDL, "en", "77", moved), Source: SourceSubDL, Language: "en"})
		}, true, "subdl/en/77"},
		{"two that fill each other's gaps", func(t *testing.T, h *linesTest) {
			h.list(Sub{ID: h.sub(t, SourceSubDL, "en", "1", moved[:len(moved)*2/3]), Source: SourceSubDL, Language: "en"},
				Sub{ID: h.sub(t, SourceSubDL, "en", "2", moved[len(moved)/3:]), Source: SourceSubDL, Language: "en"})
		}, true, "subdl/en/2"},
		{"OpenSubtitles on disk", func(t *testing.T, h *linesTest) {
			h.list(Sub{ID: h.sub(t, SourceOpenSubtitles, "en", "5", moved), Source: SourceOpenSubtitles, Language: "en"})
		}, true, "opensubtitles/en/5"},
		{"OpenSubtitles not on disk", func(t *testing.T, h *linesTest) {
			h.list(Sub{ID: encodeID(SourceOpenSubtitles, "en", "6"), Source: SourceOpenSubtitles, Language: "en"})
		}, false, ""},
		{"another film's English", func(t *testing.T, h *linesTest) {
			h.list(Sub{ID: h.sub(t, SourceSubDL, "en", "9", english(filmLines(9))), Source: SourceSubDL, Language: "en"})
		}, false, ""},
		{"one after four of other films", func(t *testing.T, h *linesTest) {
			var subs []Sub
			for i := range 4 {
				subs = append(subs, Sub{ID: h.sub(t, SourceSubDL, "en", fmt.Sprint(20+i), english(filmLines(int64(20+i)))), Source: SourceSubDL, Language: "en"})
			}
			h.list(append(subs, Sub{ID: h.sub(t, SourceSubDL, "en", "77", moved), Source: SourceSubDL, Language: "en"})...)
		}, true, "subdl/en/77"},
		{"none", func(*testing.T, *linesTest) {}, false, ""},
		{"service not there", func(t *testing.T, h *linesTest) {
			h.tr.err = errors.New("not available")
			h.list(Sub{ID: h.sub(t, SourceSubDL, "en", "77", moved), Source: SourceSubDL, Language: "en"})
		}, false, "subdl/en/77"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, func(cfg *Config) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					t.Errorf("OpenSubtitles was asked for %s", r.URL.Path)
				}))
				t.Cleanup(srv.Close)
				cfg.OpenSubtitlesURL = srv.URL
			})
			c.setup(t, h)
			inner := h.turkish(t, "1|a|2|7|1", jittered(1, movedCues(film, threeCuts), 0.3))
			a := h.settle(t, inner)
			if c.proven {
				wantLines(t, a, film, jitterTol, 0.9)
				if m := h.meta(t, inner); m.Lines.Words == 0 {
					t.Fatalf("not by words: %+v", m.Lines)
				}
			} else if a.Sync == syncStateProven {
				t.Fatal("proven without words or pattern")
			}
			var kept lineTexts
			if b, ok := h.svc.files.read(linesKind, "text|"+syncFileKey(syncHash, 1), ".json", 0); ok {
				if err := json.Unmarshal(b, &kept); err != nil {
					t.Fatal(err)
				}
			}
			if c.from == "" && len(kept.From) > 0 || c.from != "" && !slices.Contains(kept.From, c.from) {
				t.Fatalf("text from %q, want %q", kept.From, c.from)
			}
		})
	}
}

func srtOf(cues []liveCue) string {
	var b strings.Builder
	stamp := func(s float64) string { return strings.Replace(formatVTTTime(s), ".", ",", 1) }
	for i, c := range cues {
		fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n\n", i+1, stamp(c.start), stamp(c.end), c.text)
	}
	return b.String()
}

func TestPatternStillWorksWithoutTheService(t *testing.T) {
	film := filmLines(10)
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
	h.tr.err = errors.New("not available")
	h.list(Sub{ID: h.sub(t, SourceSubDL, "en", "77", english(film)), Source: SourceSubDL, Language: "en"})
	// 6 % of its lines come in a stretch the file does not have: under the 97 % that need no words
	sub := movedCues(film, func(x float64) float64 { return x + 5 })
	n := len(sub) * 6 / 100
	for i := range n {
		at := filmLength + 200 + float64(i)*2.7
		sub = append(sub, liveCue{at, at + 1, "fazladan"})
	}
	inner := h.turkish(t, "1|a|2|7|1", sub)
	wantLines(t, h.settle(t, inner), film, 0.05, 0.95)
	if h.tr.calls.Load() == 0 {
		t.Fatal("the words were not asked for")
	}
	if m := h.meta(t, inner); m.Lines.Words != 0 || len(m.Lines.Unplaced) < n {
		t.Fatalf("%+v", m.Lines)
	}
}

func placeInputs(seed int64) ([]liveCue, lineBase, []linewords.Line) {
	film := filmLines(seed)
	base := lineBase{end: filmLength}
	var words []linewords.Line
	for _, l := range film {
		base.starts = append(base.starts, l.start)
		words = append(words, linewords.Line{Start: l.start, End: l.end, Text: l.text})
	}
	return film, base, words
}

func TestPatternAndWordsDisagree(t *testing.T) {
	film, base, words := placeInputs(11)
	// The words say everything after 3,900 s is 2 s later: a few lines, so only those are left out
	late := slices.Clone(words)
	for i := range late {
		if late[i].Start > 4050 {
			late[i].Start += 2
			late[i].End += 2
		}
	}
	p := placeLines(film, base, late, true)
	if !p.proven || p.conflicts == 0 || p.sure > len(film)-p.conflicts || len(p.likely) < p.conflicts {
		t.Fatalf("proven %v (%s), %d conflicts, %d proven lines, %d likely", p.proven, p.why, p.conflicts, p.sure, len(p.likely))
	}
	for i, c := range p.cues {
		if p.how[i] == shownProven && !slices.ContainsFunc(film, func(l liveCue) bool { return l.text == c.text && math.Abs(l.start-c.start) < 0.35 }) {
			t.Errorf("a line at %.2f where only one of the two has it", c.start)
		}
	}
	for i := range late {
		late[i] = words[i]
		if late[i].Start > 2000 {
			late[i].Start += 2
			late[i].End += 2
		}
	}
	if p := placeLines(film, base, late, true); p.proven || p.why != "the pattern and the words disagree" {
		t.Fatalf("proven %v (%s) with half the lines contradicted", p.proven, p.why)
	}
}

func TestPlacedLinesKeepToTheirRules(t *testing.T) {
	film, base, _ := placeInputs(12)
	base.end = film[len(film)-3].start - 0.01
	sub := slices.Clone(film)
	sub[10].end = sub[11].start + 3 // it runs into the next line
	sub[20].end = sub[20].start     // broken
	pair := sub[30]                 // two people at once
	pair.text = "öteki"
	sub = slices.Insert(sub, 31, pair)
	p := placeLines(sub, base, nil, false)
	if !p.proven || p.pastEnd != 3 || len(p.cues)+len(p.unplaced) != len(sub) {
		t.Fatalf("proven %v (%s), %d past the end, %d placed, %d unplaced of %d", p.proven, p.why, p.pastEnd, len(p.cues), len(p.unplaced), len(sub))
	}
	for i, c := range p.cues {
		if i > 0 && p.cues[i-1].start < c.start && p.cues[i-1].end > c.start {
			t.Errorf("lines %d and %d overlap", i-1, i)
		}
	}
	if a, b := p.cues[30], p.cues[31]; a.start != b.start || a.end != b.end || b.text != "öteki" {
		t.Errorf("two lines at once: %+v %+v", a, b)
	}
	if c := p.cues[20]; c.end <= c.start {
		t.Errorf("a broken end stayed: %+v", c)
	}
	// Half a film proves nothing about the film
	if p := placeLines(film[:len(film)/2], base, nil, false); p.proven {
		t.Error("the first half alone is proven")
	}
	if p := placeLines(nil, base, nil, false); p.proven {
		t.Error("nothing is proven")
	}
}

// Where the file's tracks contradict each other a line goes with the lines on both sides; with a cut in there the words
// tell which.
func TestLinesInAStretchInDoubt(t *testing.T) {
	film, base, words := placeInputs(13)
	at := len(film) / 2
	from, to := film[at].start-0.1, film[at+5].start+0.1
	base.doubt = []lineclock.Span{{From: from, To: to}}
	base.starts = slices.DeleteFunc(base.starts, func(s float64) bool { return s >= from && s <= to })
	for _, c := range []struct {
		name  string
		after float64 // what the lines after the stretch are moved by on top
		shown int
	}{{"the same shift", 0, 6}, {"a cut inside", 2, 6}} {
		sub := movedCues(film, func(x float64) float64 {
			if x > to {
				return x + 4 + c.after
			}
			return x + 4
		})
		p := placeLines(sub, base, words, true)
		n := 0
		for i, l := range p.cues {
			if l.start < from || l.start > to {
				continue
			}
			n++
			if c.after > 0 && p.how[i] == shownProven {
				t.Errorf("%s: a line at %.2f counts as proven", c.name, l.start)
			}
			if !slices.ContainsFunc(film, func(f liveCue) bool { return f.text == l.text && math.Abs(f.start-l.start) < .05 }) {
				t.Errorf("%s: a line at %.2f that is not there", c.name, l.start)
			}
		}
		if !p.proven || n != c.shown {
			t.Errorf("%s: proven %v, %d lines in the stretch, want %d", c.name, p.proven, n, c.shown)
		}
	}
}

// Order and room hold for whatever comes in: times and words by chance, simultaneous, reversed and broken lines.
func TestPlacedLinesAreInOrderForAnyInput(t *testing.T) {
	placed, proven := 0, 0
	for seed := range int64(400) {
		r := rand.New(rand.NewSource(seed))
		film := filmLines(1000 + seed%7)
		film = film[:150+r.Intn(len(film)-150)]
		base := lineBase{end: []float64{0, filmLength, filmLength / 2}[r.Intn(3)]}
		var words []linewords.Line
		wild := r.Float64() * 3
		for _, l := range film {
			if r.Float64() < .95 {
				base.starts = append(base.starts, l.start+(r.Float64()-.5)*wild*float64(r.Intn(2)))
			}
			if r.Float64() < .8 {
				at := l.start + (r.Float64()-.5)*wild*4*float64(r.Intn(8)/7)
				words = append(words, linewords.Line{Start: at, End: at + l.end - l.start, Text: l.text})
			}
		}
		slices.SortFunc(words, func(a, b linewords.Line) int { return cmp.Compare(a.Start, b.Start) })
		if r.Intn(2) == 0 {
			r.Shuffle(len(base.starts), func(i, j int) { base.starts[i], base.starts[j] = base.starts[j], base.starts[i] })
		}
		other := slices.Clone(base.starts)
		for i := range other {
			other[i] += (r.Float64() - .5) * wild / 3
		}
		slices.Sort(other)
		base.others = [][]float64{other, startsOf(film)}[:r.Intn(3)]
		if r.Intn(3) == 0 {
			a := r.Float64() * filmLength
			base.doubt = []lineclock.Span{{From: a, To: a + r.Float64()*300}}
		}
		cut, by, own := r.Float64()*filmLength, (r.Float64()-.5)*6, r.Float64()*float64(r.Intn(3))
		var sub []liveCue
		for i, l := range film {
			d := (r.Float64() - .5) * own
			if l.start > cut {
				d += by
			}
			l.start, l.end = l.start+d, l.end+d
			switch r.Intn(12) {
			case 0: // two at once
				sub = append(sub, l)
				l.text = film[r.Intn(len(film))].text
			case 1: // it runs over the next ones, or its end is broken
				l.end = l.start + r.Float64()*12 - 1
			case 2: // swapped texts
				l.text = film[min(i+1, len(film)-1)].text
			case 3: // two halves
				half := (l.start + l.end) / 2
				sub = append(sub, liveCue{l.start, half, l.text})
				l.start = half
			}
			sub = append(sub, l)
		}
		if r.Intn(4) == 0 {
			r.Shuffle(len(sub), func(i, j int) { sub[i], sub[j] = sub[j], sub[i] })
		}
		for i := range sub { // to know them again
			sub[i].text += fmt.Sprintf(" #%d", i)
		}
		given := map[string]float64{}
		for _, c := range sub {
			given[c.text] = c.start
		}
		p := placeLines(sub, base, words, r.Intn(2) == 0)
		placed += len(p.cues)
		if p.proven {
			proven++
		}
		check := func(what string, cues []liveCue) {
			for i, c := range cues {
				if c.end <= c.start || c.start < 0 {
					t.Fatalf("seed %d, %s: line %+v", seed, what, c)
				}
				if i == 0 {
					continue
				}
				b := cues[i-1]
				if c.start < b.start || given[c.text] < given[b.text] && what != "filled" {
					t.Fatalf("seed %d, %s: out of order: %+v, %+v", seed, what, b, c)
				}
				for _, b := range cues[max(0, i-4):i] {
					if b.start < c.start && b.end > c.start {
						t.Fatalf("seed %d, %s: overlap: %+v, %+v", seed, what, b, c)
					}
				}
			}
		}
		check("placed", p.cues)
		check("served", vttCues(renderVTT(p.cues, false)))
		shown := slices.Clone(p.cues)
		for range 60 {
			at := r.Float64() * filmLength
			shown, _ = put(shown, liveCue{at, at + r.Float64()*4, "x"})
		}
		check("filled", shown)
	}
	if placed < 20000 || proven < 50 {
		t.Fatalf("only %d lines placed, %d subtitles proven", placed, proven)
	}
}

type sayTranslator string

func (s sayTranslator) Translate(_ context.Context, _, _ string, lines []string) ([]string, error) {
	return slices.Repeat([]string{string(s)}, len(lines)), nil
}

type waitTranslator struct {
	Translator
	wait func()
}

func (w waitTranslator) Translate(ctx context.Context, from, to string, lines []string) ([]string, error) {
	w.wait()
	return w.Translator.Translate(ctx, from, to, lines)
}

// Two jobs that translate a line at once end up with the same words: lines were placed by them.
func TestATranslatedLineStays(t *testing.T) {
	h := newLinesTest(t, nil, nil, nil)
	y, ctx, lines := h.svc.sync, context.Background(), []lineText{{1, 2, "There are no sides"}}
	late, err := y.translateLines(ctx, "file", waitTranslator{sayTranslator("ikinci"), func() {
		if _, err := y.translateLines(ctx, "file", sayTranslator("birinci"), lines); err != nil {
			t.Error(err)
		}
	}}, lines)
	if err != nil || late[0] != "birinci" || y.translated("file").Lines[lines[0].Text] != "birinci" {
		t.Fatalf("%v, %v", late, err)
	}
}

func TestAnotherEpisodeIsReplaced(t *testing.T) {
	film, other := filmLines(13), filmLines(14)
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
	wrong := h.turkish(t, "1|wrong|2|7|1", other)
	right := h.turkish(t, "2|right|2|7|1", jittered(2, movedCues(film, func(x float64) float64 { return x + 3 }), 0.3))
	h.list(Sub{ID: wrong, Source: SourceTurkceAltyazi, Language: "tr"}, Sub{ID: right, Source: SourceTurkceAltyazi, Language: "tr"},
		Sub{ID: h.sub(t, SourceSubDL, "en", "77", english(film)), Source: SourceSubDL, Language: "en"})
	a := h.settle(t, wrong)
	if a.Sync != syncStateReplaced {
		t.Fatalf("answer %q", a.Sync)
	}
	wantLines(t, a, film, jitterTol, 0.9)
	if m := h.meta(t, wrong); m.ReplacedBy != right || m.Live || h.svc.sync.fitOf(wrong, syncHash, 1) != -1 {
		t.Fatalf("result %+v", m)
	}
	if h.svc.sync.fitOf(right, syncHash, 1) != fitProven {
		t.Fatal("the other one is not proven")
	}
	h.svc.sync.store(mustKey(t, wrong), syncMeta{State: syncStatePoor}, nil)
	if m := h.meta(t, wrong); m.State != syncStateReplaced {
		t.Fatalf("overwritten by %q", m.State)
	}
}

func mustKey(t *testing.T, inner string) string {
	t.Helper()
	key, err := syncKey(inner, syncHash, 1)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestProvenStays(t *testing.T) {
	film := filmLines(15)
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
	inner := h.turkish(t, "1|a|2|7|1", movedCues(film, func(x float64) float64 { return x + 3 }))
	want := string(h.settle(t, inner).VTT)
	y, ctx, key := h.svc.sync, context.Background(), mustKey(t, inner)
	same := func(after string) {
		t.Helper()
		if a := h.ask(t, inner); a.Sync != syncStateProven || a.Partial || string(a.VTT) != want {
			t.Fatalf("after %s: %q, partial %v", after, a.Sync, a.Partial)
		}
	}
	// The speech says 5 s later
	wrong := spansOf(movedCues(film, func(x float64) float64 { return x + 5 }))
	f := y.liveFile(syncHash, 1)
	f.setDuration(filmLength)
	injectLive(f, wrong, []int{2, 5, 9, 14, 20, 30, 40, 50})
	y.refitFile(f)
	same("a live re-fit")
	base, _ := h.svc.File(ctx, inner)
	probe, _ := y.probe(ctx, "")
	ref := syncRef{Probe: probe, Windows: truthWindows(wrong, windowStarts(filmLength, syncWindowLen, 10), 0, 0, 1), Paired: true, MaxWindows: 10}
	y.decide(ctx, inner, syncHash, 1, base, ref, false)
	same("a timing by the speech")
	y.store(key, syncMeta{State: syncStateSynced, Live: true}, vttOf(wrong))
	same("a job that was slower")
	y.mu.Lock()
	y.metas = map[string]*syncMeta{}
	y.mu.Unlock()
	same("a restart")

	// Its fit is lent to a file of the same cut as an ordinary, provisional one
	const twin = "5c8f6d1e2a3b4c5d6e7f8091a2b3c4d5e6f70812"
	cs := y.sameCutFits(ctx, inner, twin, 1, base, probe, true, true)
	if len(cs) != 1 || cs[0].m.State != syncStateSynced || !cs[0].m.Live || cs[0].m.Lines != nil {
		t.Fatalf("lent %+v", cs)
	}

	// The cache sweep took its cues: proven again
	if err := os.Remove(h.svc.files.path("synced", key, ".vtt")); err != nil {
		t.Fatal(err)
	}
	h.settle(t, inner)
	same("its cues were gone")
}

func TestOlderResultsAreUpgraded(t *testing.T) {
	film := filmLines(16)
	for _, old := range []syncMeta{{State: syncStateSynced}, {State: syncStateUnchanged}, {State: syncStatePoor}, {State: syncStateReplaced},
		{State: syncStateSynced, Live: true, Pre: true}} {
		t.Run(old.State, func(t *testing.T) {
			h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
			sub := movedCues(film, func(x float64) float64 { return x + 3 })
			inner := h.turkish(t, "1|a|2|7|1", sub)
			h.svc.sync.store(mustKey(t, inner), old, renderVTT(sub, false))
			if a := h.ask(t, inner); !a.Partial && a.Sync != syncStateProven {
				t.Fatalf("the players stop asking at %q", a.Sync)
			}
			h.idle(t)
			wantLines(t, h.ask(t, inner), film, 0.05, 0.98)
		})
	}
}

// Lines of an older version are shown while the new ones are made, never as the last word, and what fills them is
// not kept for the new ones.
func TestOlderLinesAreNotFinal(t *testing.T) {
	film := filmLines(18)
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
	sub := movedCues(film, func(x float64) float64 { return x + 3 })
	inner := h.turkish(t, "1|a|2|7|1", sub)
	y, key := h.svc.sync, mustKey(t, inner)
	old := syncMeta{State: syncStateProven, Lines: &linesMeta{Version: linesVersion - 1}}
	y.store(key, old, renderVTT(sub, false))
	if in := y.fillOf(inner, syncHash, 1); in.key != "" {
		t.Error("the old lines are filled")
	}
	notFinal := func(when string, a FileAnswer) {
		t.Helper()
		if a.Proven != provenChecking || a.Sync == syncStateProven && !a.Partial || !a.Partial && !a.unsettled {
			t.Errorf("%s: proven %q, state %q, partial %v", when, a.Proven, a.Sync, a.Partial)
		}
	}
	b, _ := y.result(key, renderVTT(sub, false))
	notFinal("no job runs", y.untilProven(key, inner, syncHash, 1, renderVTT(sub, false), b))
	done := make(chan struct{})
	y.svc.flights.start(linesFlight(key), func() (any, error) { <-done; return nil, nil })
	a := y.untilProven(key, inner, syncHash, 1, renderVTT(sub, false), b)
	if notFinal("the job runs", a); !a.Partial {
		t.Error("complete while the job runs")
	}
	close(done)
	h.idle(t)
	notFinal("the first answer", h.ask(t, inner))
	h.idle(t)
	now := h.ask(t, inner)
	if wantLines(t, now, film, .05, .98); now.Proven != provenYes && now.Proven != provenPart {
		t.Errorf("the new result: proven %q", now.Proven)
	}
}

func TestPreTimingOpensProven(t *testing.T) {
	film := filmLines(17)
	room := &roomVar{}
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, func(cfg *Config) { cfg.ReadRoom = room })
	h.svc.sync.roomPoll = 5 * time.Millisecond
	inner := h.turkish(t, "1|a|2|7|1", movedCues(film, threeCuts))
	id := wrapSyncID(inner, syncHash, 1)
	ctx := context.Background()
	// An older result does not keep the proof from being made ahead
	h.svc.sync.store(mustKey(t, inner), syncMeta{State: syncStateSynced}, renderVTT(film, false))
	if _, err := h.svc.PreTime(ctx, id); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := h.reads.Load(); n != 0 {
		t.Fatalf("%d reads without room beside the playing stream", n)
	}
	room.set(50 << 20)
	h.idle(t)
	if len(h.svc.sync.servedFor(syncFileKey(syncHash, 1))) != 0 {
		t.Fatal("noted as a viewing")
	}
	wantLines(t, h.ask(t, inner), film, 0.05, 0.98) // the first answer of the episode
}

func TestLinesNeverHoldTheAnswer(t *testing.T) {
	film := filmLines(18)
	sub := movedCues(film, func(x float64) float64 { return x + 3 })
	read := func(cfg *Config) { cfg.LiveTiming = false } // the windows read time it, no played audio is awaited
	words := func(t *testing.T, h *linesTest) string {
		h.list(Sub{ID: h.sub(t, SourceSubDL, "en", "77", english(film)), Source: SourceSubDL, Language: "en"})
		return h.turkish(t, "1|j|2|7|1", jittered(3, film, 0.3))
	}
	t.Run("a hanging file", func(t *testing.T) {
		h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, read)
		h.block = make(chan struct{})
		h.svc.sync.read = readTruth(spansOf(film), new(int))
		inner := h.turkish(t, "1|a|2|7|1", sub)
		start := time.Now()
		h.ask(t, inner)
		if took := time.Since(start); took > 2*time.Second {
			t.Fatalf("answered after %s", took)
		}
		waitFlight(t, h.svc, "sync|"+mustKey(t, inner))
		if a := h.ask(t, inner); !timedAnswer(a) || !a.Partial {
			t.Fatalf("the timing by the speech: %q, partial %v", a.Sync, a.Partial)
		}
		close(h.block)
		h.idle(t)
		wantLines(t, h.ask(t, inner), film, 0.05, 0.98)
	})
	t.Run("a refusing server", func(t *testing.T) {
		h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, read)
		h.status = http.StatusForbidden
		h.svc.sync.read = readTruth(spansOf(film), new(int))
		inner := h.turkish(t, "1|a|2|7|1", sub)
		if a := h.settle(t, inner); !timedAnswer(a) || a.Sync == syncStateProven {
			t.Fatalf("answer %q", a.Sync)
		}
		n := h.reads.Load()
		h.settle(t, inner)
		if h.reads.Load() != n || h.svc.sync.knownFilm(syncFileKey(syncHash, 1)) != nil {
			t.Fatal("tried again at once, or taken for the file's answer")
		}
	})
	t.Run("a panic", func(t *testing.T) {
		h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, read)
		h.tr.hook = func() { panic("made up") }
		h.svc.sync.read = readTruth(spansOf(film), new(int))
		if a := h.settle(t, words(t, h)); a.Sync == syncStateProven || len(vttCues(a.VTT)) == 0 {
			t.Fatalf("answer %q", a.Sync)
		}
	})
	t.Run("switched off", func(t *testing.T) {
		h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, func(cfg *Config) { cfg.Lines = false })
		h.settle(t, h.turkish(t, "1|a|2|7|1", sub))
		if h.reads.Load() != 0 {
			t.Fatal("read the index")
		}
	})
}

func TestRankingPutsProvenBeforeSynced(t *testing.T) {
	c := func(id, lang string, fit, holes int) candidate {
		s := candidate{Sub: Sub{ID: id, Source: SourceSubDL, Language: lang, Holes: holes}, AutoSync: fit}
		return s
	}
	made := c("made", "tr", 0, 0)
	made.Synced = true
	named := c("same release", "tr", 0, 0)
	named.Releases = []string{"Film.2020.1080p.WEB-DL.x264-GRP"}
	forced := c("forced", "tr", fitProven, 0)
	forced.Forced = true
	q := Query{Langs: []string{"tr", "en"}, Title: "Film.2020.1080p.WEB-DL.x264-GRP"}
	var ids []string
	for _, s := range rankCandidates([]candidate{forced, c("synced", "tr", 1, 0), named, c("proven", "tr", fitProven, 3), made, c("english", "en", 1, 0)}, q) {
		ids = append(ids, s.ID)
		if s.ID == "proven" && !s.Synced {
			t.Error("not shown as synced")
		}
	}
	if want := []string{"made", "proven", "same release", "synced", "forced", "english"}; !slices.Equal(ids, want) {
		t.Fatalf("order %q", ids)
	}
}

func TestRankingPutsTheFilesOwnTimesFirst(t *testing.T) {
	c := func(id string, pattern, score float64) candidate {
		return candidate{Sub: Sub{ID: id, Source: SourceSubDL, Language: "tr"}, AutoSync: fitProven, Pattern: pattern, Rating: score, Votes: 100}
	}
	var ids []string
	for _, s := range rankCandidates([]candidate{c("by hand", .1, 9), c("exact, worse", .96, 1), c("loose", .4, 9), c("exact", .97, 9)}, Query{Langs: []string{"tr"}}) {
		ids = append(ids, s.ID)
	}
	if want := []string{"exact", "exact, worse", "loose", "by hand"}; !slices.Equal(ids, want) {
		t.Fatalf("order %q", ids)
	}
}

// The base is another language's track; the English one is too different from it to agree, but its pattern sits on it.
func TestEnglishTrackBesideAForeignBase(t *testing.T) {
	film := filmLines(41)
	var eng []liveCue // splits lines in two
	for i, l := range film {
		if i%12 == 0 {
			half := (l.start + l.end) / 2
			eng = append(eng, liveCue{l.start, half, l.text}, liveCue{half, l.end, "devamı"})
		} else {
			eng = append(eng, l)
		}
	}
	base := lineBase{end: filmLength}
	for _, l := range film {
		base.starts = append(base.starts, l.start)
	}
	track := func(n int, lang string, cues []liveCue) lineclock.Track {
		x := lineclock.Track{Number: n, Lang: lang, Codec: "S_TEXT/UTF8"}
		for _, c := range cues {
			x.Starts = append(x.Starts, c.start)
		}
		return x
	}
	foreign := track(2, "ger", film)
	s := lineclock.Skeleton{Base: 2, Agree: []int{3}}
	for _, c := range []struct {
		name   string
		tracks []lineclock.Track
		want   int
	}{
		{"proven on it", []lineclock.Track{foreign, track(3, "fre", film), track(4, "eng", eng)}, len(eng)},
		{"another film's", []lineclock.Track{foreign, track(3, "fre", film), track(4, "eng", filmLines(42))}, 0},
		{"one that agrees goes first", []lineclock.Track{foreign, track(3, "eng", film), track(4, "eng", eng)}, len(film)},
		{"none", []lineclock.Track{foreign, track(3, "fre", film)}, 0},
	} {
		starts, number := englishOf(c.tracks, s, base, nil)
		if got := len(starts); math.Abs(float64(got-c.want)) > float64(c.want)/20 || (number > 0) != (c.want > 0) {
			t.Errorf("%s: %d lines of track %d, want %d", c.name, got, number, c.want)
		}
	}
}

// From the search to the cues a player shows: a 25 fps subtitle with loose line times, which only
// the words can place, on a file whose index alone is read; the English comes from the provider.
func TestProvenEndToEnd(t *testing.T) {
	film := filmLines(19)
	turkish := movedCues(jittered(4, film, 0.25), func(x float64) float64 {
		if x > 2100 {
			x += 11.3
		}
		return x * 23.976 / 25
	})
	eng := movedCues(english(film), func(x float64) float64 { return x + 8 })
	var searched []string
	var mu sync.Mutex
	sdl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if langs := r.URL.Query().Get("languages"); langs != "" {
			mu.Lock()
			searched = append(searched, langs)
			mu.Unlock()
			n := map[string]string{"TR": "1", "EN": "2"}[langs]
			fmt.Fprintf(w, `{"status":true,"subtitles":[{"release_name":"Film.2020.WEB","language":"%s","url":"/subtitle/%s-1.zip"}]}`, langs, n)
			return
		}
		body := srtOf(turkish)
		if strings.Contains(r.URL.Path, "2-1") {
			body = srtOf(eng)
		}
		w.Write(makeZip(t, map[string]string{"film.srt": body}))
	}))
	defer sdl.Close()
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, func(cfg *Config) { cfg.SubDLAPIURL, cfg.SubDLDownloadURL = sdl.URL, sdl.URL })
	if err := h.svc.settings.save(Settings{SubDLAPIKey: "K", DefaultLangs: "tr"}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	q := Query{TmdbID: 10, MediaType: "movie", Hash: syncHash, Index: 1, Langs: []string{"tr"}}
	subs := h.svc.List(ctx, q)
	if len(subs) != 1 || subs[0].Synced {
		t.Fatalf("list %+v", subs)
	}
	h.svc.sync.mu.Lock()
	noted := h.svc.sync.titles[syncFileKey(syncHash, 1)].TmdbID
	h.svc.sync.mu.Unlock()
	if noted != 10 {
		t.Fatal("the title is not known")
	}
	a, err := h.svc.FileFor(ctx, subs[0].ID, 100)
	if err != nil || !a.Partial || len(vttCues(a.VTT)) != len(film) {
		t.Fatalf("first answer: partial %v, %d lines, %v", a.Partial, len(vttCues(a.VTT)), err)
	}
	for deadline := time.Now().Add(60 * time.Second); a.Partial; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("still partial, %q", a.Sync)
		}
		if a, err = h.svc.FileFor(ctx, subs[0].ID, 100); err != nil {
			t.Fatal(err)
		}
	}
	wantLines(t, a, film, jitterTol, 0.95)
	if subs := h.svc.List(ctx, q); !subs[0].Synced {
		t.Fatal("the list does not show it as synced")
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(searched, []string{"TR", "EN"}) {
		t.Fatalf("searched %q", searched)
	}
	if n := h.tr.lines.Load(); n == 0 || n > int64(len(film)) {
		t.Fatalf("%d lines translated for %d", n, len(film))
	}
	resp, err := http.Get(h.svc.cfg.TorrServerURL + "/stream?index=1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	size, _ := io.Copy(io.Discard, resp.Body)
	t.Logf("%d requests to a file of %d bytes, %d lines translated", h.reads.Load()-1, size, h.tr.lines.Load())
}
