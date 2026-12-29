package streaming

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func dlProbe(tracks ...tsProbeStream) *tsProbe {
	p := &tsProbe{}
	for _, t := range tracks {
		t.CodecType = "audio"
		p.Streams = append(p.Streams, t)
	}
	return p
}

func dlTrack(lang, title string, def int) tsProbeStream {
	return tsProbeStream{CodecName: "eac3", Channels: 6, Tags: map[string]string{"language": lang, "title": title},
		Disposition: map[string]int{"default": def}}
}

func TestDownloadAudio(t *testing.T) {
	p := dlProbe(dlTrack("eng", "Commentary", 0), dlTrack("spa", "", 1), dlTrack("eng", "", 0), dlTrack("tur", "Dublaj", 0))
	for _, c := range []struct {
		langs []string
		orig  string
		want  []int
	}{
		{[]string{"tr", "original"}, "en", []int{3, 2}},
		{[]string{"original"}, "en", []int{2}},
		{[]string{"en", "original"}, "en", []int{2}},
		{[]string{"ja", "original"}, "ko", []int{1}}, // nothing matches: the default track
	} {
		if got := p.downloadAudio(c.langs, c.orig); !slices.Equal(got, c.want) {
			t.Errorf("%v (%s): %v, want %v", c.langs, c.orig, got, c.want)
		}
	}
	if got := dlProbe().downloadAudio([]string{"en"}, "en"); got != nil {
		t.Errorf("no audio: %v", got)
	}
}

func TestDownloadFeedGoesOnElsewhere(t *testing.T) {
	defer func(d time.Duration) { tsFeedAgain = d }(tsFeedAgain)
	tsFeedAgain = time.Millisecond
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer broken.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "swarm") }))
	defer good.Close()
	asked := 0
	f := &downloadFeed{dead: func(err error) { t.Error(err) }, room: func() (float64, bool) { return 0, false },
		src: func() string {
			if asked++; asked < 3 {
				return broken.URL
			}
			return good.URL
		}}
	url, stop, err := f.start()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if b, _ := io.ReadAll(res.Body); string(b) != "swarm" {
		t.Fatalf("%d %q", res.StatusCode, b)
	}
}

func TestDownloadFeed(t *testing.T) {
	body := bytes.Repeat([]byte("0123456789"), 100_000)
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
	}))
	defer src.Close()
	var held atomic.Bool
	f := &downloadFeed{src: func() string { return src.URL }, dead: func(err error) { t.Error(err) },
		room: func() (float64, bool) {
			if held.Load() {
				return 0, true
			}
			return 1_000_000, true
		}}
	url, stop, err := f.start()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	get := func(from int) ([]byte, time.Duration) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", from))
		start := time.Now()
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != http.StatusPartialContent {
			t.Fatalf("status %d: %v", res.StatusCode, err)
		}
		return b, time.Since(start)
	}
	if b, d := get(500_000); !bytes.Equal(b, body[500_000:]) || d < 400*time.Millisecond || d > 900*time.Millisecond {
		t.Errorf("%d bytes in %s, want 500000 in about 0.5 s", len(b), d)
	}
	// Held while a stream starts, then at the same speed again
	held.Store(true)
	time.Sleep(tsFeedCheck)
	time.AfterFunc(1500*time.Millisecond, func() { held.Store(false) })
	if b, d := get(500_000); len(b) != 500_000 || d < 1900*time.Millisecond || d > 3500*time.Millisecond {
		t.Errorf("held: %d bytes in %s", len(b), d)
	}
}

type heardSpeech struct {
	bytes  int64
	closed bool
}

func (h *heardSpeech) Open(string, int, float64) SpeechSink { return h }
func (h *heardSpeech) Write(_ int64, pcm []byte)            { h.bytes += int64(len(pcm)) }
func (h *heardSpeech) Close()                               { h.closed = true }

// A real run: a Matroska file over HTTP with an embedded and an external subtitle.
func TestWriteDownload(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	srt := filepath.Join(dir, "in.srt")
	vtt := filepath.Join(dir, "tr.vtt")
	os.WriteFile(srt, []byte("1\n00:00:01,000 --> 00:00:02,000\nHello\n"), 0o600)
	os.WriteFile(vtt, []byte("WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nMerhaba\n"), 0o600)
	src := filepath.Join(dir, "src.mkv")
	// The first track changes from stereo to 5.1 after 4 s
	var parts []byte
	for _, ch := range []string{"2", "6"} {
		part, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=d=4:r=48000", "-ac", ch, "-c:a", "ac3", "-f", "ac3", "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, part...)
	}
	mixed := filepath.Join(dir, "mixed.ac3")
	os.WriteFile(mixed, parts, 0o600)
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=s=320x180:d=8:r=24", "-i", mixed,
		"-f", "lavfi", "-i", "sine=d=8:f=880", "-i", srt, "-map", "0", "-map", "1", "-map", "2", "-map", "3", "-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-c:a:0", "copy", "-c:a:1", "ac3", "-c:s", "srt", "-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=tur", src).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, src) }))
	defer ts.Close()
	s := NewService(nil, Config{TorrServerURL: ts.URL})
	hash := strings.Repeat("a", 40)
	raw, out := filepath.Join(dir, "raw.mp4"), filepath.Join(dir, "out.mp4")
	heard := &heardSpeech{}
	s.SetSpeechTap(heard)
	var last float64
	audio, err := s.WriteDownload(context.Background(), DownloadWrite{Hash: hash, Index: 1, Title: "Film", AudioLangs: []string{"en", "tr"},
		OrigLang: "en", OwnSubs: []int{3}, Out: raw,
		Progress: func(p float64) { last = p }})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(audio, []string{"en", "tr"}) || last < 0.9 {
		t.Fatalf("audio %v, progress %v", audio, last)
	}
	if sec := float64(heard.bytes) / 16000; !heard.closed || sec < 7.9 || sec > 8.2 {
		t.Fatalf("the timing heard %.1f s, closed %v", sec, heard.closed)
	}
	if err := s.FinishDownload(context.Background(), raw, out, []DownloadSub{{Lang: "tr", Path: vtt}, {Lang: "en"}}, true); err != nil {
		t.Fatal(err)
	}
	got, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name:stream_tags=language:stream_disposition=default",
		"-of", "csv=p=0", out).CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(got))
	want := []string{"h264", "aac", "aac", "mov_text", "mov_text"}
	if len(lines) != len(want) {
		t.Fatalf("streams: %s", got)
	}
	for i, w := range want {
		if !strings.HasPrefix(lines[i], w) {
			t.Errorf("stream %d: %s, want %s", i, lines[i], w)
		}
	}
	if !strings.Contains(lines[3], "1") || !strings.Contains(lines[3], "tur") || !strings.Contains(lines[4], "eng") ||
		!strings.Contains(lines[1], "eng") || !strings.Contains(lines[2], "tur") {
		t.Errorf("languages: %v", lines)
	}
	head := make([]byte, 64)
	f, _ := os.Open(out)
	f.Read(head)
	f.Close()
	if !strings.Contains(string(head), "moov") {
		t.Error("the index is not at the front")
	}
}
