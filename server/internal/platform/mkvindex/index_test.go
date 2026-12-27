package mkvindex

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// el writes an element with an 8-byte size.
func el(id uint32, parts ...[]byte) []byte {
	var body []byte
	for _, p := range parts {
		body = append(body, p...)
	}
	return append(open(id, uint64(len(body))), body...)
}

func open(id uint32, size uint64) []byte {
	b := binary.BigEndian.AppendUint32(nil, id)
	for b[0] == 0 {
		b = b[1:]
	}
	return binary.BigEndian.AppendUint64(b, size|1<<56)
}

func num(id uint32, v uint64) []byte { return el(id, binary.BigEndian.AppendUint64(nil, v)) }
func str(id uint32, s string) []byte { return el(id, []byte(s)) }
func flt(id uint32, v float64) []byte {
	return el(id, binary.BigEndian.AppendUint64(nil, math.Float64bits(v)))
}
func pad(n int) []byte { return el(idVoid, make([]byte, n)) }
func seekTo(id uint32, at int) []byte {
	return el(idSeek, num(idSeekID, uint64(id)), num(idSeekPosition, uint64(at)))
}
func point(ms int, at ...[]byte) []byte {
	return el(idCuePoint, append([][]byte{num(idCueTime, uint64(ms))}, at...)...)
}
func shown(track, cluster int, more ...[]byte) []byte {
	return el(idCuePositions, append([][]byte{num(idCueTrack, uint64(track)), num(idCueCluster, uint64(cluster))}, more...)...)
}

var (
	ebml  = el(idEBML, str(idDocType, "matroska"))
	info  = el(idInfo, num(idTimestampScale, 1e6), flt(idDuration, 5_400_000))
	video = el(idTrackEntry, num(idTrackNumber, 1), num(idTrackType, 1), str(idCodecID, "V_MPEGH/ISO/HEVC"))
	subs1 = el(idTrackEntry, num(idTrackNumber, 3), num(idTrackType, 17), str(idCodecID, "S_TEXT/UTF8"),
		str(idLanguage, "ger"), str(idLanguageBCP47, "de-AT"), str(idName, "Voll\x00\x00"), num(idFlagDefault, 0), num(idFlagHearing, 1))
	subs2 = el(idTrackEntry, num(idTrackNumber, 2), num(idTrackType, 17), str(idCodecID, "S_HDMV/PGS"), num(idFlagForced, 1), el(idEncodings))
)

type layout struct {
	tracks    []byte
	cues      []byte
	beforeSeg []byte // elements between the seek head and the info
	noSeek    bool
	second    bool // the first seek head points to another one, and only that one to the cues
	video     int  // bytes of video
	openSize  bool
}

// film puts a file together: seek head, info, tracks, a cluster, the index.
func film(l layout) []byte {
	const seekSize = 200
	rest := append(append(append([]byte{}, l.beforeSeg...), info...), l.tracks...)
	cluster := el(idCluster, make([]byte, l.video))
	cuesAt := seekSize + len(rest) + len(cluster)
	tracksAt := seekSize + len(l.beforeSeg) + len(info)
	entries := [][]byte{seekTo(idTracks, tracksAt), seekTo(idInfo, seekSize+len(l.beforeSeg))}
	var tail []byte
	if l.second {
		tail = el(idSeekHead, seekTo(idCues, cuesAt))
		entries = append(entries, seekTo(idSeekHead, cuesAt+len(l.cues)))
	} else if l.cues != nil {
		entries = append(entries, seekTo(idCues, cuesAt))
	}
	head := el(idSeekHead, entries...)
	if l.noSeek {
		head = nil
	}
	head = append(head, pad(seekSize-len(head)-9)...)
	body := append(append(append(append(head, rest...), cluster...), l.cues...), tail...)
	size := uint64(len(body))
	if l.openSize {
		size = 1<<56 - 1
	}
	return append(append(append([]byte{}, ebml...), open(idSegment, size)...), body...)
}

// memory is a file that goes on with zeros up to size, when size is set.
type memory struct {
	b     []byte
	size  int
	reads int
}

func (m *memory) ReadAt(_ context.Context, offset, length int64) ([]byte, error) {
	m.reads++
	end := offset + length
	if end > int64(max(m.size, len(m.b))) {
		return nil, errors.New("read past the end")
	}
	if end <= int64(len(m.b)) {
		return m.b[offset:end], nil
	}
	b := make([]byte, length)
	if offset < int64(len(m.b)) {
		copy(b, m.b[offset:])
	}
	return b, nil
}

func read(t *testing.T, b []byte) Index {
	t.Helper()
	x, err := Read(context.Background(), &memory{b: b}, int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func both() []byte { return el(idTracks, video, subs1, subs2) }

func lines() []byte {
	return el(idCues,
		point(0, shown(1, 500)),
		point(1500, shown(3, 500, num(idCueRelative, 77), num(idCueDuration, 2000)), shown(2, 500)),
		point(4000, shown(1, 600), shown(3, 1<<40, num(idCueDuration, 0))),
	)
}

func TestReadsTracksAndLines(t *testing.T) {
	const start = 12 // of the segment: its id and size
	first := int64(len(ebml)) + start + 500
	want := []Track{
		{Number: 2, Stream: 2, Codec: "S_HDMV/PGS", Language: "eng", Default: true, Forced: true, Encoded: true,
			Lines: []Line{{1.5, UnknownEnd, first, -1}}},
		{Number: 3, Stream: 1, Codec: "S_TEXT/UTF8", Language: "ger", BCP47: "de-AT", Name: "Voll", HearingImpaired: true,
			Lines: []Line{{1.5, 3.5, first, 77}, {4, 4, -1, -1}}},
	}
	for name, l := range map[string]layout{
		"small":            {},
		"index far away":   {video: 3 << 20},
		"open segment":     {video: 3 << 20, openSize: true},
		"second seek head": {video: 3 << 20, second: true},
		"tracks far away":  {video: 3 << 20, beforeSeg: pad(2 << 20)},
		"no seek head":     {noSeek: true},
	} {
		l.tracks, l.cues = both(), lines()
		if name == "no seek head" {
			// Without one, only an index before the video can be found.
			l.beforeSeg, l.cues = lines(), nil
		}
		x := read(t, film(l))
		if x.Kind != "matroska" || x.State != HasLines || x.Duration != 5400 {
			t.Errorf("%s: %s, %s, %v s", name, x.Kind, x.State, x.Duration)
		}
		if !reflect.DeepEqual(x.Tracks, want) {
			t.Errorf("%s: got  %+v\nwant %+v", name, x.Tracks, want)
		}
		if x.Reads > 5 || x.Bytes > 2<<20 {
			t.Errorf("%s: took %d reads and %d bytes", name, x.Reads, x.Bytes)
		}
	}
	if (Track{Language: "ger", BCP47: "de-AT"}).Lang() != "de-AT" || (Track{Language: "ger"}).Lang() != "ger" {
		t.Error("BCP 47 goes first")
	}
}

func TestStates(t *testing.T) {
	onlyVideo := el(idCues, point(0, shown(1, 500)), point(2000, shown(1, 600)))
	mp4 := append([]byte{0, 0, 0, 32}, "ftypisom................"...)
	for _, c := range []struct {
		name string
		file []byte
		want State
		kind string
	}{
		{"only video in the index", film(layout{tracks: both(), cues: onlyVideo}), NoLines, "matroska"},
		{"no index", film(layout{tracks: both()}), NoIndex, "matroska"},
		{"no subtitles", film(layout{tracks: el(idTracks, video), cues: onlyVideo, video: 3 << 20}), NoSubtitles, "matroska"},
		{"mp4", mp4, NotMatroska, "mp4"},
		{"text", []byte("hello"), NotMatroska, "unknown"},
	} {
		x := read(t, c.file)
		if x.State != c.want || x.Kind != c.kind {
			t.Errorf("%s: %s %s", c.name, x.Kind, x.State)
		}
		if c.want == NoSubtitles && x.Reads != 1 {
			t.Errorf("read the index of a file without subtitles")
		}
	}
}

func TestBrokenFiles(t *testing.T) {
	good := film(layout{tracks: both(), cues: lines(), video: 3 << 20})
	cuesAt := strings.LastIndex(string(good), "\x1C\x53\xBB\x6B")
	hugeCues := append([]byte{}, good...)
	binary.BigEndian.PutUint64(hugeCues[cuesAt+4:], 1<<40|1<<56)
	openCues := append([]byte{}, good...)
	binary.BigEndian.PutUint64(openCues[cuesAt+4:], 1<<57-1)
	wrongPlace := append([]byte{}, good...)
	copy(wrongPlace[cuesAt:], "\x1F\x43\xB6\x75")
	inside := append([]byte{}, good...)
	inside[cuesAt+12+1] = 0x7F // the size of the first point
	for name, c := range map[string]struct {
		file []byte
		want error
	}{
		"empty":                {nil, ErrBroken},
		"cut before the index": {good[:cuesAt-10], ErrBroken},
		"cut in the index":     {good[:cuesAt+40], ErrBroken},
		"huge index":           {hugeCues, ErrBroken},
		"open index":           {openCues, ErrBroken},
		"no index where said":  {wrongPlace, ErrBroken},
		"broken point":         {inside, ErrBroken},
		"only the magic":       {ebml[:4], ErrBroken},
		"no segment":           {ebml, ErrBroken},
		"no tracks":            {film(layout{cues: lines()}), ErrBroken},
	} {
		if _, err := Read(context.Background(), &memory{b: c.file}, int64(len(c.file))); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCaps(t *testing.T) {
	big := film(layout{tracks: both(), cues: el(idCues, make([]byte, MaxBytes)), video: 2 << 20})
	m := &memory{b: big}
	x, err := Read(context.Background(), m, int64(len(big)))
	if !errors.Is(err, ErrTooLarge) || x.Bytes > MaxBytes || m.reads > 2 {
		t.Errorf("err %v after %d reads, %d bytes", err, m.reads, x.Bytes)
	}
	many := make([]byte, 0, 18<<20)
	entry := []byte{idCueTrack, 0x81, 3}
	entry = append([]byte{idCuePositions, 0x83}, entry...)
	for range maxLines + 1 {
		many = append(many, entry...)
	}
	file := film(layout{tracks: both(), cues: el(idCues, el(idCuePoint, num(idCueTime, 1), many)), video: 2 << 20})
	if _, err := Read(context.Background(), &memory{b: file}, int64(len(file))); !errors.Is(err, ErrTooLarge) {
		t.Errorf("too many lines: %v", err)
	}
}

func TestHTTP(t *testing.T) {
	file := film(layout{tracks: both(), cues: lines(), video: 3 << 20})
	var asked, sent atomic.Int64
	mode := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := asked.Add(1)
		switch {
		case mode == "ignores range":
			for range 1 << 12 { // 16 GiB if nobody stops it
				k, err := w.Write(make([]byte, 4<<20))
				sent.Add(int64(k))
				if err != nil {
					return
				}
			}
			return
		case mode == "gone":
			w.WriteHeader(http.StatusGone)
			return
		case mode == "flaky" && n%2 == 1:
			w.WriteHeader(http.StatusBadGateway)
			return
		case mode == "other part":
			w.Header().Set("Content-Range", "bytes 5-9/100")
			w.WriteHeader(http.StatusPartialContent)
			return
		}
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(string(file)))
	}))
	defer srv.Close()
	run := func(m string) (Index, error) {
		mode = m
		asked.Store(0)
		r := &HTTPReader{Client: srv.Client(), URL: srv.URL + "/file?token=secret", Wait: time.Millisecond}
		return Read(context.Background(), r, int64(len(file)))
	}
	if x, err := run("fine"); err != nil || x.State != HasLines || asked.Load() != 2 {
		t.Errorf("fine: %v %s %d requests", err, x.State, asked.Load())
	}
	if x, err := run("flaky"); err != nil || x.State != HasLines || asked.Load() != 4 {
		t.Errorf("flaky: %v %s %d requests", err, x.State, asked.Load())
	}
	if _, err := run("ignores range"); !errors.Is(err, ErrNoRange) || asked.Load() != 1 {
		t.Errorf("ignores range: %v %d requests", err, asked.Load())
	}
	if _, err := run("other part"); !errors.Is(err, ErrNoRange) {
		t.Errorf("other part: %v", err)
	}
	if _, err := run("gone"); !errors.Is(err, ErrStatus) || asked.Load() != 1 {
		t.Errorf("gone: %v %d requests", err, asked.Load())
	}
	srv.CloseClientConnections()
	srv.Close()
	if _, err := run(""); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("closed server: %v", err)
	}
	if n := sent.Load(); n > 64<<20 {
		t.Errorf("a server that ignores ranges sent %d bytes", n)
	}
}

func FuzzRead(f *testing.F) {
	f.Add(film(layout{tracks: both(), cues: lines()}))
	f.Add(film(layout{tracks: both(), cues: lines(), second: true, openSize: true}))
	f.Add(film(layout{tracks: both(), cues: lines(), beforeSeg: pad(100)}))
	f.Add([]byte("RIFF....AVI "))
	f.Fuzz(func(t *testing.T, b []byte) {
		// The film goes on after the bytes the fuzzer wrote, so that far positions are reached too.
		for _, size := range []int{len(b), len(b) + 1000, 1 << 40} {
			m := &memory{b: b, size: size}
			x, err := Read(context.Background(), m, int64(size))
			if x.Reads != m.reads || x.Reads > MaxReads || x.Bytes > MaxBytes {
				t.Fatalf("%d reads counted, %d made, %d bytes", x.Reads, m.reads, x.Bytes)
			}
			n := 0
			for _, k := range x.Tracks {
				for _, l := range k.Lines {
					n++
					if math.IsNaN(l.Start) || math.IsInf(l.Start, 0) || l.Start < 0 || l.End != UnknownEnd && l.End < l.Start ||
						l.Cluster >= int64(size) || l.Cluster < -1 || l.Relative >= int64(size) || l.Relative < -1 {
						t.Fatalf("line %+v in %d bytes", l, size)
					}
				}
			}
			if err == nil && (n > 0) != (x.State == HasLines) {
				t.Fatalf("%d lines, %s", n, x.State)
			}
		}
	})
}

// pictures lists n pictures by when they come, and when they go too: some follow each other at once.
func pictures(n int, gone bool) (all []Line, starts []float64) {
	at := 10.
	for i := range n {
		starts = append(starts, at)
		all = append(all, Line{Start: at, End: UnknownEnd})
		end := at + 2
		if gone {
			all = append(all, Line{Start: end, End: UnknownEnd})
		}
		switch {
		case i%9 == 8:
			at = end + 20 // a pause
		case i%4 == 0:
			at = end + .04
		default:
			at = end + 1.5
		}
	}
	return all, starts
}

func TestPicturesGoingAwayAreNoLines(t *testing.T) {
	check := func(name string, in Track, want []float64) {
		t.Helper()
		pairPictures(&in)
		if got := in.Starts(); !slices.Equal(got, want) {
			t.Errorf("%s: %d lines, want %d", name, len(got), len(want))
		}
	}
	all, starts := pictures(300, true)
	pgs := Track{Codec: "S_HDMV/PGS", Lines: slices.Clone(all)}
	check("both listed", pgs, starts)
	pgs.Lines = slices.Concat(all[:41], all[42:]) // one going away is missing: a pause puts it right
	pairPictures(&pgs)
	missing := 0
	for _, s := range starts {
		if !slices.Contains(pgs.Starts(), s) {
			missing++
		}
	}
	if missing > 9 || len(pgs.Lines) > len(starts) {
		t.Errorf("after a hole: %d of %d lines missing, %d lines", missing, len(starts), len(pgs.Lines))
	}
	one, starts := pictures(300, false)
	check("only the pictures listed", Track{Codec: "S_HDMV/PGS", Lines: one}, starts)
	text := Track{Codec: "S_TEXT/UTF8", Lines: slices.Clone(all)}
	check("text", text, text.Starts())
	timed := Track{Codec: "S_HDMV/PGS", Lines: slices.Clone(all)}
	timed.Lines[0].End = 12
	check("lengths known", timed, timed.Starts())
}
