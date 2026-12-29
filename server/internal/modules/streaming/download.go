package streaming

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Downloads (modules/downloads): the source a player would get, written to disk as one plain MP4
// that other players open too: indexed at the front, AAC audio, subtitles as text tracks.

const (
	tsDownloadStall    = 3 * time.Minute // the source gave nothing for this long
	tsDownloadAudioMax = 2
)

// DownloadQuery names what to download and what the device plays.
type DownloadQuery struct {
	MediaType, Title      string
	Year, Season, Episode int
	TmdbID, Runtime       int
	MaxQuality            int // 1080 or 720; 0 = no cap
	HEVC, HDR             bool
	Lang                  string
	Avoid                 []string
}

type DownloadSource struct {
	Hash     string
	Index    int
	Release  string
	Quality  string
	Size     int64
	Duration float64
}

// DownloadError is a failure the app has a text for.
type DownloadError struct{ code string }

func (e DownloadError) Error() string        { return "download: " + e.code }
func (e DownloadError) DownloadCode() string { return e.code }

// FindDownload picks the source of a title the way resolve does for a player.
func (s *Service) FindDownload(ctx context.Context, d DownloadQuery) (DownloadSource, error) {
	q := tsResolveQuery{mediaType: d.MediaType, title: strings.TrimSpace(d.Title), year: d.Year, season: d.Season,
		episode: d.Episode, tmdbID: d.TmdbID, runtime: d.Runtime, hevc: d.HEVC, hdr: d.HEVC && d.HDR, lang: d.Lang,
		acodecs: map[string]bool{"aac": true}, avoid: d.Avoid}
	if d.MaxQuality == 1080 || d.MaxQuality == 720 {
		q.maxQ = d.MaxQuality
	}
	if s.offline(ctx) {
		return DownloadSource{}, DownloadError{"offline"}
	}
	s.englishTitle(&q)
	// A title in another script needs TMDB's: without one all such titles share a cache key
	for try := 0; len(tsNormalize(q.title)) == 0; try++ {
		if try == 5 {
			return DownloadSource{}, DownloadError{"not_found"}
		}
		if err := sleepOr(ctx, 2*time.Second); err != nil {
			return DownloadSource{}, err
		}
		s.englishTitle(&q)
	}
	key := tsResolveKey(q)
	// Asked for by a person: the search must not give way to another title's playback until it fails
	w := s.holdWarm(key)
	s.markIntent(w)
	res, ok := s.cachedFor(key, q)
	if ok && tsHashIn(res.Hash, q.avoid) {
		s.forgetSource(key)
		ok = false
	}
	if ok {
		why, _ := s.verifyCached(ctx, q, res, 0, w)
		if ctx.Err() != nil {
			return DownloadSource{}, ctx.Err()
		}
		if why != "" {
			q.avoid = append(q.avoid, strings.ToLower(res.Hash))
			s.forgetSource(key)
			ok = false
		}
	}
	if !ok {
		if _, blocked := s.notOut(q); blocked {
			return DownloadSource{}, DownloadError{"not_out"}
		}
		start := func() (*tsFlight, bool) {
			s.markIntent(s.holdWarm(key))
			return s.startResolve(key, q)
		}
		f, done := tsJoinAvoiding(ctx, start, q.avoid, func(string) { s.forgetSource(key) })
		switch {
		case !done:
			return DownloadSource{}, ctx.Err()
		case f.err != nil && s.offline(ctx):
			return DownloadSource{}, DownloadError{"offline"}
		case errors.Is(f.err, errNoSource):
			return DownloadSource{}, DownloadError{"not_found"}
		case f.err != nil:
			return DownloadSource{}, f.err
		case tsHashIn(f.res.Hash, d.Avoid): // avoided ones are only ranked last
			return DownloadSource{}, DownloadError{"not_found"}
		}
		res = f.res
	}
	return DownloadSource{Hash: strings.ToLower(res.Hash), Index: res.Index, Release: res.TorrentTitle, Quality: res.Quality,
		Size: res.Size, Duration: res.Duration}, nil
}

// DownloadSub is a subtitle track of the download: a WebVTT file, or number Own of the written
// file's own ones (DownloadWrite.OwnSubs) when Path is empty.
type DownloadSub struct {
	Lang string
	Path string
	Own  int
}

type DownloadWrite struct {
	Hash       string
	Index      int
	Title      string
	HEVC       bool
	AudioLangs []string // most wanted first; "original" stands for OrigLang
	OrigLang   string
	OwnSubs    []int // text streams of the source to keep
	Out        string
	Progress   func(share float64)
}

// DownloadOrigLang is the original language of a title (ISO 639-1, "" unknown).
func (s *Service) DownloadOrigLang(d DownloadQuery) string {
	return s.originalLanguage(tsResolveQuery{mediaType: d.MediaType, title: d.Title, tmdbID: d.TmdbID})
}

// WriteDownload writes video and audio to d.Out, for FinishDownload to complete. The subtitle timing
// then hears all of the dialogue. While somebody watches it takes only what their streams leave
// of the line.
func (s *Service) WriteDownload(ctx context.Context, d DownloadWrite) (audio []string, err error) {
	s.adoptSaved(d.Hash)
	s.thumbBegin(d.Hash) // keeps the torrent loaded without counting as a player
	defer s.thumbEnd(d.Hash)
	probe, err := s.probeFile(ctx, d.Hash, d.Index)
	if err != nil {
		return nil, fmt.Errorf("probe: %w", err)
	}
	plan := probe.videoPlan(d.HEVC)
	tracks := probe.downloadAudio(d.AudioLangs, d.OrigLang)
	for _, n := range tracks {
		audio = append(audio, tsLangCode(tsTag(probe.audioStream(n), "language")))
	}
	total := probe.duration()
	frames := 0.0
	if fd := probe.frameDuration(); fd > 0 {
		frames = total / fd
	}
	if err := s.runDownload(ctx, d, func(src string) []string {
		return downloadArgs(src, d, probe, plan, tracks)
	}, frames); err != nil {
		return nil, err
	}
	// ffmpeg also ends without an error when the source breaks off
	got, err := downloadLength(ctx, d.Out)
	if err != nil {
		return nil, err
	}
	if total > 0 && got < total*0.98-5 {
		return nil, fmt.Errorf("incomplete: %.0f of %.0f s", got, total)
	}
	if len(tracks) > 0 {
		st := *probe.audioStream(tracks[0])
		if a := probe.audioPlan(tracks[0], map[string]bool{"aac": true}); !a.copy {
			st = tsProbeStream{ChannelLayout: a.layout}
		}
		if err := s.hearDownload(ctx, d, &st); err != nil {
			log.Printf("download %s:%d: speech for the subtitle timing: %v", tsShortHash(d.Hash), d.Index, err)
		}
	}
	return audio, ctx.Err()
}

// hearDownload gives the timing the dialogue of the written file. Not of the source while it is
// written: where a source changes its channels, ffmpeg starts the filter again and pads it anew.
func (s *Service) hearDownload(ctx context.Context, d DownloadWrite, a *tsProbeStream) error {
	if s.speech == nil {
		return nil
	}
	sink := s.speech.Open(d.Hash, d.Index, 0)
	if sink == nil {
		return nil
	}
	defer sink.Close()
	args := append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-i", d.Out}, speechTapArgs(0, a)...)
	cmd := exec.CommandContext(ctx, "ffmpeg", append(args, "pipe:1")...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	for at := int64(0); ; {
		buf := make([]byte, tsTapChunk)
		n, err := io.ReadFull(out, buf)
		if n > 0 {
			sink.Write(at, buf[:n])
			at += int64(n)
		}
		if err != nil {
			return cmd.Wait()
		}
	}
}

var tsCommentary = regexp.MustCompile(`(?i)comment|yorum|коммент|descri`)

// downloadAudio picks the audio tracks (n of 0:a:n) for the wanted languages, at most
// tsDownloadAudioMax; without a match the file's default track.
func (p *tsProbe) downloadAudio(langs []string, orig string) []int {
	type track struct {
		n    int
		lang string
		def  bool
	}
	var tracks []track
	n := 0
	for i := range p.Streams {
		st := &p.Streams[i]
		if st.CodecType != "audio" {
			continue
		}
		if !tsCommentary.MatchString(tsTag(st, "title")) {
			tracks = append(tracks, track{n, tsLangCode(tsTag(st, "language")), st.Disposition["default"] == 1})
		}
		n++
	}
	if len(tracks) == 0 {
		if n > 0 {
			return []int{0}
		}
		return nil
	}
	var out []int
	seen := map[string]bool{}
	for _, l := range langs {
		if l == "original" {
			l = orig
		}
		if l == "" || seen[l] || len(out) == tsDownloadAudioMax {
			continue
		}
		seen[l] = true
		for _, t := range tracks {
			if t.lang == l {
				out = append(out, t.n)
				break
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, t := range tracks {
		if t.def {
			return []int{t.n}
		}
	}
	return []int{tracks[0].n}
}

// MP4 names languages by their ISO 639-2/T code
var tsLang3 = map[string]string{"tr": "tur", "en": "eng", "de": "deu", "fr": "fra", "es": "spa", "it": "ita", "pt": "por",
	"ru": "rus", "ja": "jpn", "ko": "kor", "zh": "zho", "ar": "ara", "nl": "nld", "pl": "pol", "uk": "ukr"}

// mp4Lang is the three-letter code of a tsLangCode, "" when unknown.
func mp4Lang(code string) string {
	if l := tsLang3[code]; l != "" || code == "" {
		return l
	}
	best := ""
	for three, two := range tsISO6392 {
		if two == code && (best == "" || three < best) {
			best = three
		}
	}
	if best == "" && len(code) == 3 {
		return code
	}
	return best
}

func downloadArgs(src string, d DownloadWrite, p *tsProbe, plan tsVideoPlan, audio []int) []string {
	args := append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}, tsInputGuard()...)
	args = append(args, "-fflags", "+genpts",
		"-reconnect", "1", "-reconnect_on_network_error", "1", "-reconnect_delay_max", "5", "-i", src)
	args = append(args, "-map", "0:v:0")
	for _, n := range audio {
		args = append(args, "-map", fmt.Sprintf("0:a:%d", n))
	}
	for _, n := range d.OwnSubs {
		args = append(args, "-map", fmt.Sprintf("0:%d", n))
	}
	args = append(args, "-dn", "-map_chapters", "-1", "-map_metadata", "-1", "-metadata", "title="+d.Title)
	args = append(args, plan.args()...)
	for i, n := range audio {
		// AAC plays everywhere; the players that open the file are not known
		a := p.audioPlan(n, map[string]bool{"aac": true})
		spec := ":a:" + strconv.Itoa(i)
		if a.copy {
			args = append(args, "-c"+spec, "copy")
		} else {
			args = append(args, "-c"+spec, a.encoder, "-b"+spec, a.bitrate, "-ar"+spec, "48000",
				"-filter"+spec, "aresample=async=1,aformat=channel_layouts="+a.layout)
		}
		if l := mp4Lang(tsLangCode(tsTag(p.audioStream(n), "language"))); l != "" {
			args = append(args, "-metadata:s"+spec, "language="+l)
		}
		args = append(args, "-disposition"+spec, map[bool]string{true: "default", false: "0"}[i == 0])
	}
	if len(d.OwnSubs) > 0 {
		args = append(args, "-c:s", "mov_text")
	}
	return append(args, "-max_muxing_queue_size", "4096", "-progress", "pipe:1", "-nostats", "-f", "mp4", d.Out)
}

// FinishDownload writes the file of WriteDownload to out with its subtitles, the index at the
// front. subOn: players show the first subtitle by themselves.
func (s *Service) FinishDownload(ctx context.Context, in, out string, subs []DownloadSub, subOn bool) error {
	cmd := exec.CommandContext(ctx, "ffmpeg", finishArgs(in, out, subs, subOn)...)
	var stderr limitedText
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(string(stderr)))
	}
	return nil
}

func finishArgs(in, out string, subs []DownloadSub, subOn bool) []string {
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y", "-i", in}
	for _, sub := range subs {
		if sub.Path != "" {
			args = append(args, "-protocol_whitelist", "file", "-f", "webvtt", "-i", sub.Path)
		}
	}
	args = append(args, "-map", "0:v", "-map", "0:a?")
	input := 0
	for _, sub := range subs {
		if sub.Path != "" {
			input++
			args = append(args, "-map", fmt.Sprintf("%d:0", input))
		} else {
			args = append(args, "-map", fmt.Sprintf("0:s:%d", sub.Own))
		}
	}
	args = append(args, "-c", "copy")
	if len(subs) > 0 {
		args = append(args, "-c:s", "mov_text")
	}
	for i, sub := range subs {
		if l := mp4Lang(sub.Lang); l != "" {
			args = append(args, fmt.Sprintf("-metadata:s:s:%d", i), "language="+l)
		}
		args = append(args, fmt.Sprintf("-disposition:s:%d", i), map[bool]string{true: "default", false: "0"}[i == 0 && subOn])
	}
	return append(args, "-movflags", "+faststart", "-f", "mp4", out)
}

// runDownload runs ffmpeg on the source, fed at the speed downloadRoom allows.
func (s *Service) runDownload(ctx context.Context, d DownloadWrite, args func(src string) []string, frames float64) error {
	err := s.feedDownload(ctx, d, args, frames)
	if err != nil && ctx.Err() == nil && s.offline(ctx) {
		log.Printf("download: no internet: %v", err)
		return DownloadError{"offline"}
	}
	return err
}

func (s *Service) feedDownload(ctx context.Context, d DownloadWrite, args func(src string) []string, frames float64) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	feed := &downloadFeed{src: func() string { return s.fileURL(d.Hash, d.Index) }, dead: cancel,
		room: func() (float64, bool) { return s.downloadRoom(d.Hash) }}
	src, stop, err := feed.start()
	if err != nil {
		return err
	}
	defer stop()
	// Not counted as a transcode slot (those are for viewers), so it gets out of their way
	cmd := exec.CommandContext(ctx, "nice", append([]string{"-n", "15", "ffmpeg"}, args(src)...)...)
	var stderr limitedText
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	readProgress(out, func(frame float64) {
		if frames > 0 && d.Progress != nil {
			d.Progress(min(1, frame/frames))
		}
	})
	err = cmd.Wait()
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if err != nil {
		return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(string(stderr)))
	}
	return nil
}

// readProgress reports the written video frames; ffmpeg's out_time follows the sparse subtitle tracks.
func readProgress(r io.Reader, at func(frame float64)) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "frame="); ok {
			if n, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && n > 0 {
				at(n)
			}
		}
	}
}

// downloadRoom is the bytes/s a download may read now; limited is false when nothing limits it.
func (s *Service) downloadRoom(hash string) (room float64, limited bool) {
	limit := float64(s.cfg.DownloadMbit) * 1e6 / 8
	if len(s.startingStreams("")) > 0 {
		return 0, true
	}
	s.warmMu.Lock()
	watching := len(s.activePlayLocked(time.Now())) > 0
	s.warmMu.Unlock()
	if !watching {
		return limit, limit > 0
	}
	room = s.RoomToRead(hash)
	if limit > 0 {
		room = min(room, limit)
	}
	return room, true
}

func downloadLength(ctx context.Context, path string) (float64, error) {
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=duration",
		"-of", "json", path).Output()
	if err != nil {
		return 0, fmt.Errorf("ffprobe: %w", err)
	}
	var p struct {
		Streams []struct {
			Duration string `json:"duration"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &p); err != nil || len(p.Streams) == 0 {
		return 0, errors.New("no video in the written file")
	}
	return strconv.ParseFloat(p.Streams[0].Duration, 64)
}

// limitedText keeps the first 2 KB written to it.
type limitedText []byte

func (l *limitedText) Write(b []byte) (int, error) {
	if room := 2048 - len(*l); room > 0 {
		*l = append(*l, b[:min(room, len(b))]...)
	}
	return len(b), nil
}
