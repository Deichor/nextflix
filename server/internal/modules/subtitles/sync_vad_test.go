package subtitles

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Speech-like bursts (voiced harmonics with a syllable rhythm) over quiet room noise and a low
// music bed must come out as the speech frames.
func TestSpeechFrames(t *testing.T) {
	const sr = syncSampleRate
	rng := rand.New(rand.NewSource(1))
	lines := []span{{2, 4.5}, {5.2, 6}, {9, 13}, {20, 22.5}, {24, 29}}
	n := 30 * sr
	pcm := make([]int16, n)
	for i := range pcm {
		t := float64(i) / sr
		v := rng.NormFloat64()*40 + 600*math.Sin(2*math.Pi*55*t) // room noise, bass bed
		for _, l := range lines {
			if t >= l.start && t < l.end {
				env := 0.6 + 0.4*math.Sin(2*math.Pi*4*t)
				f0 := 140 + 20*math.Sin(2*math.Pi*0.7*t)
				for h := 1; h <= 12; h++ {
					v += env * 3000 / float64(h) * math.Sin(2*math.Pi*f0*float64(h)*t)
				}
			}
		}
		pcm[i] = int16(math.Max(-32768, math.Min(32767, v)))
	}
	got := speechFrames(pcm, sr)
	if len(got) != 30*syncRate {
		t.Fatalf("%d frames", len(got))
	}
	agree := 0
	for f, v := range got {
		ts := float64(f) / syncRate
		want := byte(0)
		for _, l := range lines {
			if ts >= l.start && ts < l.end {
				want = 1
			}
		}
		if v == want {
			agree++
		}
	}
	if share := float64(agree) / float64(len(got)); share < 0.95 {
		t.Fatalf("only %.2f of the frames right", share)
	}
}

func TestFillRuns(t *testing.T) {
	b := []byte{1, 1, 0, 0, 1, 1, 0, 0, 0, 0, 0, 1}
	fillRuns(b, 0, 3)
	want := []byte{1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0, 1}
	for i := range b {
		if b[i] != want[i] {
			t.Fatalf("got %v", b)
		}
	}
}

func TestParseMediaProbe(t *testing.T) {
	out := []byte(`{"format":{"duration":"2562.048","bit_rate":"7063218"},"streams":[
	 {"index":0,"codec_type":"video","codec_name":"h264","avg_frame_rate":"24000/1001","r_frame_rate":"24000/1001"},
	 {"index":1,"codec_type":"audio","codec_name":"eac3","channels":6,"channel_layout":"5.1(side)","disposition":{"default":1}},
	 {"index":2,"codec_type":"subtitle","codec_name":"subrip","tags":{"language":"chi"}},
	 {"index":3,"codec_type":"subtitle","codec_name":"subrip","tags":{"language":"eng"}},
	 {"index":4,"codec_type":"subtitle","codec_name":"subrip","tags":{"language":"eng","title":"English [SDH]"}},
	 {"index":5,"codec_type":"subtitle","codec_name":"hdmv_pgs_subtitle"}]}`)
	p, err := parseMediaProbe(out)
	if err != nil || p.Duration != 2562.048 || math.Abs(p.FPS-23.976) > 0.001 || p.Audio != 1 || !p.Center || p.OwnSub != 3 ||
		p.SubCodec != "subrip" || p.picture() || p.Bitrate != 7063218.0/8 || p.maxWindows() != 10 {
		t.Fatalf("probe %+v %v", p, err)
	}
	// Without a text track the PGS one (The Mentalist S03E02 d3g: 1940 display sets in 43 min);
	// not a forced-only one (few packets) and none at all: "none", so the file is not probed again
	pgsTagged := func(key, frames string) []byte {
		return []byte(`{"format":{"duration":"2595.456"},"streams":[
		 {"index":0,"codec_type":"video","codec_name":"hevc"},
		 {"index":1,"codec_type":"subtitle","codec_name":"hdmv_pgs_subtitle","tags":{"language":"eng","title":"Forced"}},
		 {"index":2,"codec_type":"subtitle","codec_name":"hdmv_pgs_subtitle","tags":{"language":"eng","` + key + `":"` + frames + `"}},
		 {"index":3,"codec_type":"subtitle","codec_name":"dvd_subtitle","tags":{"language":"eng"}}]}`)
	}
	pgs := func(frames string) []byte { return pgsTagged("NUMBER_OF_FRAMES", frames) }
	if p, _ := parseMediaProbe(pgs("1940")); p.OwnSub != 2 || !p.picture() || !p.subsKnown() {
		t.Fatalf("PGS probe %+v", p)
	}
	if p, _ := parseMediaProbe(pgs("40")); p.OwnSub != -1 || p.SubCodec != "none" || !p.subsKnown() {
		t.Fatalf("forced-only PGS probe %+v", p)
	}
	// Older mkvmerge versions name the tag with its language; any case
	for _, key := range []string{"NUMBER_OF_FRAMES-eng", "number_of_frames"} {
		if p, _ := parseMediaProbe(pgsTagged(key, "40")); p.OwnSub != -1 {
			t.Fatalf("forced-only PGS probe (%s) %+v", key, p)
		}
		if p, _ := parseMediaProbe(pgsTagged(key, "1940")); p.OwnSub != 2 {
			t.Fatalf("PGS probe (%s) %+v", key, p)
		}
	}
	if n := frameCount(map[string]string{"NUMBER_OF_FRAMES-eng": "1744", "NUMBER_OF_FRAMES": "1940", "DURATION-eng": "x"}); n != 1940 {
		t.Fatalf("frame count %d, the plain tag says 1940", n)
	}
	// A probe saved before picture tracks counted
	var old mediaProbe
	if json.Unmarshal([]byte(`{"duration":2595.456,"fps":23.976,"audio":1,"center":true,"text_sub":-1,"bitrate":360178}`), &old) != nil ||
		old.OwnSub != -1 || old.subsKnown() || old.picture() {
		t.Fatalf("old probe %+v", old)
	}
	if json.Unmarshal([]byte(`{"duration":2595.456,"text_sub":3}`), &old) != nil || old.OwnSub != 3 || !old.subsKnown() || old.picture() {
		t.Fatalf("old probe with a text track %+v", old)
	}
}

// A window read never pulls more than its cap, whatever ffmpeg asks for.
func TestCappedURL(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abcdef"), 1<<20/16*10) // 10 MB
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "f.mkv", time.Time{}, bytes.NewReader(data))
	}))
	defer up.Close()
	url, used, stop, err := cappedURL(up.URL, 1<<20, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Range", "bytes=100-")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || len(got) > 1<<20 || !bytes.Equal(got, data[100:100+len(got)]) {
		t.Fatalf("status %d, %d bytes", resp.StatusCode, len(got))
	}
	if n := used(); n < 1<<20 || n > 1<<20+64<<10 {
		t.Fatalf("used %d", n)
	}
	resp, err = http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("after the cap: %d", resp.StatusCode)
	}

	// A pre-timing read keeps to its rate: 4 MB at 8 MB/s
	slow, used, stopSlow, err := cappedURL(up.URL, 4<<20, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer stopSlow()
	start := time.Now()
	if resp, err = http.Get(slow); err != nil {
		t.Fatal(err)
	}
	got, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if took := time.Since(start); took < 400*time.Millisecond || len(got) < 3<<20 || used() > 4<<20+64<<10 {
		t.Fatalf("%d bytes in %s (used %d)", len(got), took, used())
	}
}

// A window at the very start of a file is read whole; one whose source stops sending says what stopped it.
func TestShortSpeechWindowSaysWhy(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	mkv := filepath.Join(t.TempDir(), "f.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=s=320x180:d=90:r=24",
		"-f", "lavfi", "-i", "sine=frequency=300:duration=90", "-vf", "noise=alls=60:allf=t", "-c:v", "mpeg4", "-q:v", "4",
		"-c:a", "aac", mkv).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	data, err := os.ReadFile(mkv)
	if err != nil {
		t.Fatal(err)
	}
	var stall atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		from := 0
		_, _ = fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &from)
		if ends := len(data) / 10; stall.Load() && from < ends { // the index at the end still comes
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(data)-1, len(data)))
			w.Header().Set("Content-Length", strconv.Itoa(len(data)-from))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(data[from:ends])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		http.ServeContent(w, r, "f.mkv", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	p, err := probeMedia(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	p.OwnSub = -1
	if w, err := ffmpegSyncWindow(context.Background(), srv.URL, p, 0, 60); err != nil || len(w.Speech) < 5900 {
		t.Fatalf("at 0 s: %d frames, %v", len(w.Speech), err)
	}
	stall.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	w, err := ffmpegSyncWindow(ctx, srv.URL, p, 0, 60)
	if err == nil || !strings.Contains(err.Error(), "s of 60 read") || !strings.Contains(err.Error(), "ffmpeg:") || w.Read < int64(len(data)/20) {
		t.Fatalf("stalled: %d bytes, %v", w.Read, err)
	}
	t.Log(err)
}
