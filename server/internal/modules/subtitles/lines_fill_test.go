package subtitles

import (
	"context"
	"math"
	"math/rand"
	"slices"
	"sort"
	"strings"
	"testing"
)

// gapsOf makes the search for gaps of a made-up film; words: with the offline translation.
func gapsOf(film []liveCue, words bool) *lineGaps {
	f := &lineFilm{State: linesConfirmed, End: filmLength}
	var texts []lineText
	for _, l := range film {
		f.Base = append(f.Base, l.start)
		texts = append(texts, lineText{l.start, l.end, backwards(l.text)})
	}
	g := newLineGaps(f, texts)
	if words {
		g.tr = map[string]string{}
		for _, l := range g.lines {
			g.tr[l.Text] = backwards(l.Text)
		}
	}
	return g
}

// retold is a human subtitle of the film: it joins lines in three ways, splits and shortens others. gone are
// left out for real.
func retold(seed int64, film []liveCue, gone map[int]bool) []liveCue {
	r := rand.New(rand.NewSource(seed))
	var out []liveCue
	for i := 0; i < len(film); i++ {
		c := film[i]
		if gone[i] {
			continue
		}
		words := strings.Fields(c.text)
		switch next := i+1 < len(film) && !gone[i+1]; {
		case next && film[i+1].start-c.end < 1.5 && r.Float64() < .25:
			n := film[i+1]
			both := c.text + " " + n.text
			switch r.Intn(3) {
			case 0: // shown over both
				out = append(out, liveCue{c.start, n.end, both})
			case 1: // gone before the second one is spoken
				out = append(out, liveCue{c.start, c.end, both})
			case 2: // shown with the second one only
				out = append(out, liveCue{n.start, n.end, both})
			}
			i++
		case r.Float64() < .12: // two cues for one line
			k, at := len(words)/2, (c.start+c.end)/2
			out = append(out, liveCue{c.start, at, strings.Join(words[:k], " ")}, liveCue{at, c.end, strings.Join(words[k:], " ")})
		case r.Float64() < .3: // in fewer words
			out = append(out, liveCue{c.start, c.end, strings.Join(words[:len(words)-1], " ")})
		default:
			out = append(out, c)
		}
	}
	return out
}

func TestMergedAndSplitLinesAreNoGaps(t *testing.T) {
	for _, words := range []bool{true, false} {
		lines, doubles, missing, found := 0, 0, 0, 0
		for seed := int64(1); seed <= 20; seed++ {
			film := filmLines(100 + seed)
			r := rand.New(rand.NewSource(seed))
			gone := map[int]bool{}
			for range 12 { // single lines
				gone[r.Intn(len(film))] = true
			}
			for at := 100; at < len(film)-40; at += 200 { // and scenes
				for i := range 3 + r.Intn(20) {
					gone[at+i] = true
				}
			}
			lines += len(film)
			missing += len(gone)
			at := map[float64]int{}
			for i, l := range film {
				at[l.start] = i
			}
			g := gapsOf(film, words)
			for _, i := range g.open(retold(seed, film, gone)) {
				if gone[at[g.lines[i].Start]] {
					found++
				} else {
					doubles++
				}
			}
		}
		t.Logf("words %v: %d lines, %d missing, %d found, %d taken for missing although their words are shown", words, lines, missing, found, doubles)
		if doubles > 0 {
			t.Errorf("words %v: %d lines would be said twice", words, doubles)
		}
		if share := float64(found) / float64(missing); share < map[bool]float64{true: .9, false: .7}[words] {
			t.Errorf("words %v: only %.2f of the missing lines found", words, share)
		}
	}
}

func TestSoundsAndShortLinesAreNoGaps(t *testing.T) {
	film := []liveCue{{10, 12, "bir iki üç dört"}, {20, 22, "♪ la la la la ♪"}, {30, 32, "beş altı"}, {40, 42, "yedi sekiz dokuz on"},
		{50, 52, "on bir on iki"}, {60, 62, "on üç on dört"}}
	f := &lineFilm{Base: []float64{10, 20, 30, 40, 50, 60}, End: 100, Doubt: nil}
	var texts []lineText
	for _, c := range film {
		texts = append(texts, lineText{c.start, c.end, c.text})
	}
	texts = append(texts, lineText{99.9, 104, "sonra gelen bir satır"}, lineText{75, 77, "tabanda olmayan bir satır"})
	g := newLineGaps(f, texts)
	g.tr = map[string]string{}
	for _, l := range g.lines {
		g.tr[l.Text] = l.Text
	}
	var got []float64
	for _, i := range g.open([]liveCue{film[0], film[4]}) {
		got = append(got, g.lines[i].Start)
	}
	// 20 is a song, 30 and 40 go together, 60 stands alone but is long enough
	if want := []float64{30, 40, 60}; !slices.Equal(got, want) {
		t.Fatalf("gaps %v, want %v", got, want)
	}
	cries := newLineGaps(&lineFilm{Base: []float64{10, 14, 18, 22}, End: 100}, []lineText{{10, 11, "Ay!"}, {14, 15, "- Ay! Ay!"}, {18, 19, "Hı-hı."}, {22, 23, "Ay!"}})
	if got := cries.open(nil); len(got) != 0 {
		t.Fatalf("cries are no gaps: %v", got)
	}
	if got := g.open([]liveCue{film[0], film[3], film[4], film[5]}); len(got) != 0 {
		t.Fatalf("a short line left out by the translator is no gap: %v", got)
	}
}

func linesOf(film []liveCue, from, to int) []liveCue { return slices.Clone(film[from:to]) }

// wantFilled checks that every line shown is at its place and none is there twice, and returns their number.
func wantFilled(t *testing.T, a FileAnswer, film []liveCue, tol float64) map[string]bool {
	t.Helper()
	at := map[string]float64{}
	for _, l := range film {
		at[l.text] = l.start
	}
	seen := map[string]bool{}
	got := vttCues(a.VTT)
	for i, c := range got {
		text := strings.TrimPrefix(c.text, "çev ")
		if text != c.text {
			text = backwards(text)
		}
		want, ok := at[text]
		if !ok {
			t.Errorf("%q is no line of the film", c.text)
			continue
		}
		if math.Abs(want-c.start) > tol {
			t.Errorf("line at %.2f, want %.2f", c.start, want)
		}
		if seen[text] {
			t.Errorf("the line at %.2f is there twice", want)
		}
		seen[text] = true
		if i > 0 && got[i-1].end > c.start+fillKept+0.002 && got[i-1].start < c.start {
			t.Errorf("%.2f-%.2f runs into %.2f", got[i-1].start, got[i-1].end, c.start)
		}
	}
	return seen
}

func (h *linesTest) fill(t *testing.T, inner string) *lineFill {
	t.Helper()
	f := h.svc.sync.knownFill(mustKey(t, inner))
	if f == nil {
		t.Fatal("nothing looked for its gaps")
	}
	return f
}

func fillFrom(f *lineFill) map[string]int {
	n := map[string]int{}
	for _, l := range f.Lines {
		n[l.From]++
	}
	return n
}

// finish asks until the answer is complete.
func (h *linesTest) finish(t *testing.T, inner string) FileAnswer {
	t.Helper()
	a := h.ask(t, inner)
	for n := 0; a.Partial && n < 200; n++ {
		h.idle(t)
		a = h.ask(t, inner)
	}
	if a.Partial {
		t.Fatalf("still partial: %q %q", a.Sync, a.Proven)
	}
	return a
}

func TestGapsAreFilledInOrder(t *testing.T) {
	fastAI(t)
	film := filmLines(31)
	for _, c := range []struct {
		name    string
		ai      bool
		aiError error
		from    string
	}{{"Claude", true, nil, fillAI}, {"Claude off", false, nil, fillOffline}, {"Claude fails", true, AIKeyError{Kind: "key", Msg: "made up"}, fillOffline}} {
		t.Run(c.name, func(t *testing.T) {
			h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
			fake := &fakeAI{}
			call := fake.call(t)
			h.svc.ai.call = func(ctx context.Context, key, system, user string) (string, aiTokens, error) {
				if c.aiError != nil {
					return "", aiTokens{}, c.aiError
				}
				return call(ctx, key, system, user)
			}
			if err := h.svc.settings.save(Settings{DefaultLangs: "tr", AITranslateEnabled: c.ai, AnthropicAPIKey: "K"}); err != nil {
				t.Fatal(err)
			}
			// Nobody has 300-320 in Turkish, the other subtitle has 500-525; around 700 the file is cut
			// by 3 s and the lines of the scene there lie elsewhere in the subtitle, too few to place them
			served := slices.Concat(linesOf(film, 0, 300), linesOf(film, 320, 500), linesOf(film, 525, len(film)))
			for i := range served {
				switch s := served[i].start; {
				case s >= film[704].start:
					served[i].start, served[i].end = s+6, served[i].end+6
				case s >= film[700].start:
					served[i].start, served[i].end = s+3, served[i].end+3
				}
			}
			other := movedCues(slices.Concat(linesOf(film, 0, 300), linesOf(film, 320, len(film))), func(x float64) float64 { return x*23.976/25 + 9 })
			inner := h.turkish(t, "1|a|2|7|1", served)
			h.list(Sub{ID: inner, Source: SourceTurkceAltyazi, Language: "tr"},
				Sub{ID: h.turkish(t, "2|b|2|7|1", other), Source: SourceTurkceAltyazi, Language: "tr"},
				Sub{ID: h.sub(t, SourceSubDL, "en", "77", english(film)), Source: SourceSubDL, Language: "en"})
			a := h.finish(t, inner)
			if a.Sync != syncStateProven || a.Proven != provenPart {
				t.Fatalf("%q, proven %q", a.Sync, a.Proven)
			}
			if n := len(wantFilled(t, a, film, linesAgree)); n < len(film)-2 {
				t.Errorf("%d of %d lines shown", n, len(film))
			}
			f := h.fill(t, inner)
			from := fillFrom(f)
			t.Logf("%s: %d missing, %v", a.Holes, f.Missing, from)
			if from[c.from] != 20 || from[fillOther] < 25 || from[fillOther]+from[fillOwn] > 40 {
				t.Errorf("filled from %v", from)
			}
			for _, l := range f.Lines {
				gone := l.Start >= film[300].start-.1 && l.Start < film[320].start-.1
				if gone != (l.From == c.from) || l.From == fillOther && l.Sub == "" {
					t.Errorf("the line at %.2f is from %q %q", l.Start, l.From, l.Sub)
				}
			}
			asked := 0
			for _, r := range fake.requests() {
				asked += len(r)
			}
			if c.from == fillAI && asked != 20 || c.from != fillAI && asked != 0 {
				t.Errorf("%d lines asked", asked)
			}
			// All of it is kept
			calls, reads := h.tr.calls.Load(), h.reads.Load()
			y := h.svc.sync
			y.lines.mu.Lock()
			clear(y.lines.fills)
			clear(y.lines.tried)
			y.lines.mu.Unlock()
			if b := h.finish(t, inner); string(b.VTT) != string(a.VTT) || h.tr.calls.Load() != calls || h.reads.Load() != reads {
				t.Error("made again after a restart")
			}
		})
	}
}

func TestOwnLinesWithoutAPlaceFillGaps(t *testing.T) {
	film := filmLines(32)
	g := gapsOf(film, true)
	// Three lines at a cut had no place; one more of the subtitle is not in the film
	in := fillInput{rate: 1}
	for i, c := range film {
		at := c.start
		if i >= 400 {
			c.start, c.end = c.start+7, c.end+7
		}
		if i >= 403 {
			c.start, c.end = c.start+7, c.end+7
		} else if i >= 400 {
			at = -1
		}
		if i == 401 {
			in.cues, in.at = append(in.cues, liveCue{c.start - .5, c.start - .1, "başka bir şey işte"}), append(in.at, -1)
		}
		in.cues, in.at = append(in.cues, c), append(in.at, at)
		if at >= 0 {
			in.shown = append(in.shown, film[i])
		}
	}
	shown, got := g.fromOwn(in, slices.Clone(in.shown))
	if len(got) != 3 || len(shown) != len(film) {
		t.Fatalf("%d lines filled: %+v", len(got), got)
	}
	for i, l := range got {
		if l.From != fillOwn || l.Start != film[400+i].start || l.Turkish != film[400+i].text {
			t.Errorf("%+v, want %+v", l, film[400+i])
		}
	}
	if !sort.SliceIsSorted(shown, func(i, j int) bool { return shown[i].start < shown[j].start }) {
		t.Error("not in order")
	}
}

func TestNothingFillsWithoutEnglish(t *testing.T) {
	film := filmLines(33)
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
	served := slices.Concat(linesOf(film, 0, 300), linesOf(film, 320, len(film)))
	inner := h.turkish(t, "1|a|2|7|1", served)
	h.list(Sub{ID: inner, Source: SourceTurkceAltyazi, Language: "tr"}, Sub{ID: h.turkish(t, "2|b|2|7|1", film), Source: SourceTurkceAltyazi, Language: "tr"})
	a := h.finish(t, inner)
	if a.Proven != provenYes || !a.unsettled || len(vttCues(a.VTT)) > len(served) || a.Holes != "" {
		t.Fatalf("%q, unsettled %v, %d lines, holes %q", a.Proven, a.unsettled, len(vttCues(a.VTT)), a.Holes)
	}
}

// Claude's lines at the player come first, and the answer does not wait for the others.
func TestGapsAtThePlayerComeFirst(t *testing.T) {
	fastAI(t)
	film := filmLines(34)
	h := newLinesTest(t, mkvFile(agreeingTracks(film)), film, nil)
	fake := &fakeAI{}
	call := fake.call(t)
	at := map[string]float64{}
	for _, l := range film {
		at[backwards(l.text)] = l.start
	}
	rest := make(chan struct{})
	h.svc.ai.call = func(ctx context.Context, key, system, user string) (string, aiTokens, error) {
		if slices.ContainsFunc(asked(aiRequestLines(t, user)), func(l aiInLine) bool { return at[l.Text] < film[600].start }) {
			<-rest
		}
		return call(ctx, key, system, user)
	}
	if err := h.svc.settings.save(Settings{DefaultLangs: "tr", AITranslateEnabled: true, AnthropicAPIKey: "K"}); err != nil {
		t.Fatal(err)
	}
	inner := h.turkish(t, "1|a|2|7|1", slices.Concat(linesOf(film, 0, 100), linesOf(film, 170, 700), linesOf(film, 770, len(film))))
	h.list(Sub{ID: inner, Source: SourceTurkceAltyazi, Language: "tr"},
		Sub{ID: h.sub(t, SourceSubDL, "en", "77", english(film)), Source: SourceSubDL, Language: "en"})
	key := mustKey(t, inner)
	base, _ := h.svc.File(context.Background(), inner)
	h.svc.sync.startLines(inner, syncHash, 1, base, false)
	h.idle(t)
	if h.svc.sync.knownFill(key) == nil {
		t.Fatal("no gaps looked for after the proof")
	}
	a, err := h.svc.FileFor(context.Background(), wrapSyncID(inner, syncHash, 1), film[699].start)
	if err != nil {
		t.Fatal(err)
	}
	shown := wantFilled(t, a, film, linesAgree)
	near := 0
	for _, l := range film[700:770] {
		if shown[l.text] {
			near++
		}
	}
	if near < 10 || shown[film[110].text] || !a.Partial || a.Proven != provenYes {
		t.Errorf("%d of the 70 lines at the player, partial %v, %q", near, a.Partial, a.Proven)
	}
	close(rest)
	if n := len(wantFilled(t, h.finish(t, inner), film, linesAgree)); n < len(film)-2 {
		t.Errorf("%d of %d lines", n, len(film))
	}
}
