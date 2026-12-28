package subtitles

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"nextflix/internal/platform/lineclock"
)

// hearFilm is the speech of a made-up film in stretches.
func hearFilm(film []liveCue, at ...float64) []refWindow {
	out := truthWindows(spansOf(film), at, 0.1, 0, 5)
	for i := range out {
		out[i].Kind = "audio"
		for k, v := range out[i].Speech {
			out[i].Speech[k] = min(v, 1)
		}
	}
	return out
}

func TestHearBase(t *testing.T) {
	film := filmLines(41)
	after := func(cut, d float64) func(float64) float64 {
		return func(x float64) float64 {
			if x > cut {
				return x + d
			}
			return x
		}
	}
	plan := hearingPlan(startsOf(film), nil, filmLength, heardReads)
	if len(plan) != heardReads {
		t.Fatalf("plan %v", plan)
	}
	speech := hearFilm(film, plan...)
	for _, c := range []struct {
		name  string
		base  func(float64) float64
		sound float64 // the base is right up to here
		cover float64
	}{
		{"right", after(0, 0), filmLength, 0.95},
		{"late by 1 s", after(0, 1), 0, 0},
		{"early by 1.5 s", after(0, -1.5), 0, 0},
		{"half of it late", after(filmLength/2, 1.5), filmLength / 2, 0},
		{"the last quarter early", after(filmLength*3/4, -2), filmLength * 3 / 4, 0},
		{"the end late", after(filmLength*.9, 3), filmLength * .9, 0},
		{"another speed", func(x float64) float64 { return x * 1.001 }, 1000, 0},
	} {
		starts := startsOf(movedCues(film, c.base))
		h := hearBase(starts, speech)
		if share := heardShare(starts, h.part); h.ok && h.part.To > c.sound || share < c.cover || c.cover == 0 && h.ok && share >= heardCover {
			t.Errorf("%s: %+v, %.2f of its lines", c.name, h, share)
		}
	}
	if h := hearBase(startsOf(film), speech[:heardMinimum-1]); h.ok {
		t.Error("confirmed by too little speech")
	}
	quiet := slices.Clone(speech)
	for i := range quiet {
		quiet[i].Speech = make([]byte, len(quiet[i].Speech))
	}
	if h := hearBase(startsOf(film), quiet); h.ok {
		t.Error("confirmed by silence")
	}
}

func TestHearingPlan(t *testing.T) {
	film := filmLines(42)
	starts := startsOf(film)
	plan := hearingPlan(starts, nil, filmLength, 8)
	if len(plan) != 8 || plan[0]+syncWindowLen/2 > starts[0]+syncWindowLen/2 || plan[1]+syncWindowLen/2 < starts[len(starts)-1]-syncWindowLen/2 {
		t.Fatalf("plan %v", plan)
	}
	for i, a := range plan {
		for _, b := range plan[i+1:] {
			if math.Abs(a-b) < syncWindowLen {
				t.Fatalf("stretches overlap: %v", plan)
			}
		}
	}
	// What is known is not read again
	if left := hearingPlan(starts, hearFilm(film, plan[0], plan[3], plan[5]), filmLength, 8); len(left) != 5 || slices.Contains(left, plan[0]) {
		t.Fatalf("left to read %v of %v", left, plan)
	}
	if short := hearingPlan(starts[:9], nil, filmLength, 8); short != nil {
		t.Fatalf("plan for a minute of dialogue: %v", short)
	}
}

// A file with one track only: its base is read for, and the timing keeps its windows.
func TestSpeechIsReadForTheBase(t *testing.T) {
	film := filmLines(43)
	alone := []mkvTrack{{number: 2, lang: "eng", lines: film}}
	for _, c := range []struct {
		name          string
		bitrate       float64
		fewest, most  int
		proven, timed bool
	}{
		{"within the budget", 500 << 10, 10, 12, true, true},
		{"too dear for the timing", 1700 << 10, 6, 7, true, false},
		{"too dear", 4 << 20, 0, 0, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newLinesTest(t, mkvFile(alone), film, nil)
			y := h.svc.sync
			probe := y.probe
			y.probe = func(ctx context.Context, url string) (mediaProbe, error) {
				p, err := probe(ctx, url)
				p.Bitrate, p.Audio, p.OwnSub, p.SubCodec = c.bitrate, 1, 2, "subrip"
				return p, err
			}
			reads := 0
			truth := readTruth(spansOf(film), new(int))
			y.read = func(ctx context.Context, url string, p mediaProbe, at, length float64) (refWindow, error) {
				if p.OwnSub >= 0 {
					t.Error("the lines of the own track were read again")
				}
				reads++
				return truth(ctx, url, p, at, length)
			}
			a := h.settle(t, h.turkish(t, "1|a|2|7|1", movedCues(film, threeCuts)))
			if (a.Sync == syncStateProven) != c.proven || reads < c.fewest || reads > c.most {
				t.Fatalf("answer %q after %d reads, film %+v", a.Sync, reads, y.knownFilm(syncFileKey(syncHash, 1)).Part)
			}
			r, _, _ := y.knownRef(syncHash, 1)
			if c.timed != (len(r.Windows) >= len(windowStarts(filmLength, syncWindowLen, 12)) && hasOwnWindows(r.Windows)) {
				t.Fatalf("%d windows for the timing", len(r.Windows))
			}
		})
	}
}

// Lines the speech did not reach are shown where the base puts them, and not called proven; none moves once it did.
func TestBaseConfirmedInPart(t *testing.T) {
	film := filmLines(44)
	h := newLinesTest(t, mkvFile([]mkvTrack{{number: 2, lang: "eng", lines: film}}), film, nil)
	y := h.svc.sync
	inner := h.turkish(t, "1|a|2|7|1", movedCues(film, func(x float64) float64 { return x + 6 }))
	h.settle(t, inner)
	fk := syncFileKey(syncHash, 1)
	f := *y.knownFilm(fk)
	if f.State != linesUnchecked || f.Checked {
		t.Fatalf("film %q checked %v", f.State, f.Checked)
	}
	hear := func(at ...float64) {
		st, release := y.refState(fk)
		defer release()
		y.saveRef(fk, st, syncRef{Probe: mediaProbe{Duration: filmLength, OwnSub: -1}, Skipped: true, Speech: hearFilm(film, at...)})
	}
	most := []float64{10, 500, 900, 1400, 1900, 2400, 2900, 3400, 3780}
	hear(most...)
	part := h.settle(t, inner)
	f = *y.knownFilm(fk)
	if part.Sync != syncStateProven || !f.Checked || f.Part.To > 3840 {
		t.Fatalf("answer %q, confirmed %+v", part.Sync, f.Part)
	}
	if part.Proven != provenPart || !part.unsettled || part.Partial {
		t.Fatalf("proven %q with %+v confirmed", part.Proven, f.Part)
	}
	wantLines(t, part, film, .05, 1)
	live := y.liveFile(syncHash, 1)
	play := func(at time.Time) {
		live.mu.Lock()
		live.lastTap = at
		live.mu.Unlock()
	}
	play(time.Now())
	if a := h.ask(t, inner); a.Proven != provenChecking {
		t.Errorf("proven %q while it plays", a.Proven)
	}
	play(time.Time{})
	hear(append(most, 3950, 4070)...)
	all := h.settle(t, inner)
	if to := y.knownFilm(fk).Part.To; to <= f.Part.To {
		t.Fatalf("confirmed to %.0f s after more speech, to %.0f s before", to, f.Part.To)
	}
	if string(all.VTT) != string(part.VTT) {
		t.Error("the lines moved with more speech")
	}
	f = *y.knownFilm(fk)
	f.Part = lineclock.Span{From: 0, To: filmLength}
	y.saveFilm(fk, &f)
	if a := h.ask(t, inner); a.Proven != provenYes || string(a.VTT) != string(part.VTT) {
		t.Errorf("proven %q once all of it is confirmed", a.Proven)
	}
}

// Whatever comes back, reading speech for a base ends and asks for no place twice.
func TestReadingSpeechForABaseEnds(t *testing.T) {
	film := filmLines(45)
	const bitrate = 500 << 10
	type reader = func(n int, ctx context.Context, url string, p mediaProbe, at, length float64) (refWindow, error)
	truth := readTruth(spansOf(film), new(int))
	good := func(_ int, ctx context.Context, url string, p mediaProbe, at, length float64) (refWindow, error) {
		return truth(ctx, url, p, at, length)
	}
	cut := func(w refWindow, share float64) refWindow {
		w.Speech = w.Speech[:int(share*float64(len(w.Speech)))]
		return w
	}
	some := func(every int, bad func(refWindow) refWindow) reader {
		return func(n int, ctx context.Context, url string, p mediaProbe, at, length float64) (refWindow, error) {
			w, err := truth(ctx, url, p, at, length)
			if n%every == 0 {
				w = bad(w)
			}
			return w, err
		}
	}
	silent := func(w refWindow) refWindow {
		w.Speech = make([]byte, len(w.Speech))
		return w
	}
	failing := func(read int64, which func(n int, at float64) bool) reader {
		return func(n int, ctx context.Context, url string, p mediaProbe, at, length float64) (refWindow, error) {
			if which(n, at) {
				return refWindow{Read: read}, errors.New("cut off")
			}
			return truth(ctx, url, p, at, length)
		}
	}
	for _, c := range []struct {
		name         string
		read         reader
		bitrate      float64
		fewest, most int
		checked      bool
	}{
		{"all is well", good, bitrate, 8, 12, true},
		{"an error in the middle", failing(0, func(n int, _ float64) bool { return n == 4 }), bitrate, 9, 13, true},
		{"errors here and there", failing(0, func(n int, _ float64) bool { return n%4 == 0 }), bitrate, 9, 18, true},
		{"the start cannot be read", failing(0, func(_ int, at float64) bool { return at < 60 }), bitrate, 10, 14, true},
		{"three errors in a row", failing(0, func(n int, _ float64) bool { return n > 3 }), bitrate, 6, 6, false},
		{"nothing can be read", failing(0, func(int, float64) bool { return true }), bitrate, 3, 3, false},
		{"errors use up the budget", failing(syncByteBudget/3, func(n int, _ float64) bool { return n%2 == 0 }), bitrate, 6, 6, false},
		{"every window short", some(1, func(w refWindow) refWindow { return cut(w, .1) }), bitrate, 6, heardReadsMost, false},
		{"every window empty", some(1, func(w refWindow) refWindow { return cut(w, 0) }), bitrate, 6, heardReadsMost, false},
		{"some windows short", some(3, func(w refWindow) refWindow { return cut(w, .4) }), bitrate, 8, heardReadsMost, true},
		{"no speech anywhere", some(1, silent), bitrate, syncMaxWindows + 1, heardReadsMost, false},
		{"no speech in some", some(4, silent), bitrate, 8, heardReadsMost, true},
		{"the budget runs out", func(n int, ctx context.Context, url string, p mediaProbe, at, length float64) (refWindow, error) {
			w, err := truth(ctx, url, p, at, length)
			w.Read = syncByteBudget / 3
			return w, err
		}, bitrate, 3, 3, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newLinesTest(t, mkvFile([]mkvTrack{{number: 2, lang: "eng", lines: film}}), film, nil)
			y := h.svc.sync
			f, err := y.lineFilm(context.Background(), syncHash, 1)
			if err != nil {
				t.Fatal(err)
			}
			fk := syncFileKey(syncHash, 1)
			st, release := y.refState(fk)
			y.saveRef(fk, st, syncRef{Probe: mediaProbe{Duration: filmLength, Audio: 1, OwnSub: -1, Bitrate: c.bitrate}, Skipped: true})
			release()
			var mu sync.Mutex
			var asked []float64
			y.read = func(ctx context.Context, url string, p mediaProbe, at, length float64) (refWindow, error) {
				mu.Lock()
				asked = append(asked, at)
				n := len(asked)
				mu.Unlock()
				return c.read(n, ctx, url, p, at, length)
			}
			// Two subtitles ask at once, and again until nothing more is read
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var wg sync.WaitGroup
			for range 2 {
				wg.Go(func() {
					for range 2 * heardReadsMost {
						if !y.readHearing(ctx, syncHash, 1, f) {
							return
						}
						y.checkFilm(syncHash, 1, f)
					}
					t.Error("it goes on reading")
				})
			}
			wg.Wait()
			if ctx.Err() != nil {
				t.Fatal("it did not end")
			}
			if n := len(asked); n < c.fewest || n > c.most {
				t.Errorf("%d reads", n)
			}
			for i, a := range asked {
				for _, b := range asked[i+1:] {
					if math.Abs(a-b) < syncWindowLen/2 && !(c.name == "the start cannot be read" && a == b && a < 60) {
						t.Fatalf("read twice: %v", asked)
					}
				}
			}
			t.Logf("%d reads", len(asked))
			if got := y.knownFilm(fk).Checked; got != c.checked {
				t.Errorf("confirmed %v after %d reads", got, len(asked))
			}
		})
	}
}

// Places that failed are asked again later: at once when the source only started slowly, else after a while.
func TestFailedSpeechIsReadLater(t *testing.T) {
	film := filmLines(47)
	h := newLinesTest(t, mkvFile([]mkvTrack{{number: 2, lang: "eng", lines: film}}), film, nil)
	y := h.svc.sync
	f, err := y.lineFilm(context.Background(), syncHash, 1)
	if err != nil {
		t.Fatal(err)
	}
	fk := syncFileKey(syncHash, 1)
	st, release := y.refState(fk)
	y.saveRef(fk, st, syncRef{Probe: mediaProbe{Duration: filmLength, Audio: 1, OwnSub: -1, Bitrate: 500 << 10}, Skipped: true})
	release()
	truth := readTruth(spansOf(film), new(int))
	var asked []float64
	fails := func(n int) bool { return n <= 2 || n == 6 }
	y.read = func(ctx context.Context, url string, p mediaProbe, at, length float64) (refWindow, error) {
		if asked = append(asked, at); fails(len(asked)) {
			return refWindow{}, errors.New("cut off")
		}
		return truth(ctx, url, p, at, length)
	}
	if !y.readHearing(context.Background(), syncHash, 1, f) {
		t.Fatal("nothing was read")
	}
	if len(asked) < 6 || asked[3] != asked[0] || asked[4] != asked[1] {
		t.Fatalf("the slow start is not made good: %v", asked)
	}
	bad, n := asked[5], len(asked)
	if slices.Contains(asked[6:], bad) {
		t.Fatalf("%.0f s was asked again at once: %v", bad, asked)
	}
	if y.readHearing(context.Background(), syncHash, 1, f); len(asked) != n {
		t.Fatal("read again before its time")
	}
	y.mu.Lock()
	y.failed[heardFailed(fk)] = time.Now().Add(-2 * syncRetryAfter)
	y.mu.Unlock()
	if slices.Contains(y.askSpeech(fk, nil), bad) {
		t.Error("the failed place is taken for read")
	}
}

// Stretches without speech do not use up the reads.
func TestSilentStretchesDoNotCount(t *testing.T) {
	film := filmLines(48)
	w := truthWindows(spansOf(film), []float64{600}, .1, 0, 1)[0]
	var starts []float64
	for _, c := range film {
		starts = append(starts, c.start)
	}
	if !tells(starts, w) {
		t.Error("speech with lines says nothing")
	}
	short, silent := w, w
	short.Speech, silent.Speech = w.Speech[:200], make([]byte, len(w.Speech))
	if tells(starts, short) || tells(starts, silent) || tells(nil, w) {
		t.Error("a stretch that says nothing counts")
	}
}

// A read is stopped at its limit, unless it started slowly and gets there now.
func TestSlowStartIsWaitedFor(t *testing.T) {
	const limit = 100 * time.Millisecond
	for _, c := range []struct {
		name string
		rate func(at time.Duration) int64 // bytes by then
		more bool
	}{
		{"nothing comes", func(time.Duration) int64 { return 0 }, false},
		{"it stalled", func(time.Duration) int64 { return 500 }, false},
		{"much too slow", func(at time.Duration) int64 { return int64(at / time.Millisecond) }, false},
		{"a late start", func(at time.Duration) int64 { return max(0, int64((at-70*time.Millisecond)/time.Millisecond)*20) }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			began := time.Now()
			var got readBytesNow
			countRead(context.WithValue(ctx, readBytesKey{}, &got), func() int64 { return c.rate(time.Since(began)) })
			got.watch(ctx, cancel, limit, 1000)
			if took := time.Since(began); ctx.Err() == nil || (took >= 2*limit) != c.more {
				t.Errorf("stopped after %s", took)
			}
		})
	}
}

// A job that is cut keeps what it read; one that had joined it goes on with its own time.
func TestReadingSpeechForABaseIsCut(t *testing.T) {
	film := filmLines(46)
	h := newLinesTest(t, mkvFile([]mkvTrack{{number: 2, lang: "eng", lines: film}}), film, nil)
	y := h.svc.sync
	f, err := y.lineFilm(context.Background(), syncHash, 1)
	if err != nil {
		t.Fatal(err)
	}
	fk := syncFileKey(syncHash, 1)
	st, release := y.refState(fk)
	y.saveRef(fk, st, syncRef{Probe: mediaProbe{Duration: filmLength, Audio: 1, OwnSub: -1, Bitrate: 500 << 10}, Skipped: true})
	release()
	truth := readTruth(spansOf(film), new(int))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	third := make(chan struct{})
	var asked []float64
	y.read = func(rctx context.Context, url string, p mediaProbe, at, length float64) (refWindow, error) {
		if asked = append(asked, at); len(asked) == 3 {
			close(third)
			<-rctx.Done()
			return refWindow{}, rctx.Err()
		}
		return truth(rctx, url, p, at, length)
	}
	first, second := make(chan bool), make(chan bool)
	go func() { first <- y.readHearing(ctx, syncHash, 1, f) }()
	<-third
	go func() { second <- y.readHearing(context.Background(), syncHash, 1, f) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if <-first {
		t.Error("the job that was cut goes on")
	}
	if !<-second {
		t.Error("the one that joined it gave up")
	}
	h.idle(t)
	y.readHearing(context.Background(), syncHash, 1, f)
	r, _, _ := y.knownRef(syncHash, 1)
	if ok, _, why := y.checkFilm(syncHash, 1, f); !ok || len(r.Speech) != len(asked)-1 {
		t.Errorf("%d stretches of %d reads: %s", len(r.Speech), len(asked), why)
	}
	// Only the place that was cut is asked again
	twice := 0
	for i, a := range asked {
		for _, b := range asked[i+1:] {
			if a == b && a == asked[2] {
				twice++
			} else if math.Abs(a-b) < syncWindowLen/2 {
				t.Errorf("read twice: %v", asked)
			}
		}
	}
	if twice != 1 {
		t.Errorf("the place that was cut was asked again %d times", twice)
	}
}
