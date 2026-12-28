// Package mkvindex reads the subtitle tracks of a Matroska file, and the start and end of each of
// their lines, from the headers and the index (Cues) of the file: a few megabytes in a handful of
// reads, whatever the size of the film. Files come from strangers, so nothing in them is believed.
package mkvindex

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
)

// Reader reads parts of a file. It returns exactly length bytes or an error.
type Reader interface {
	ReadAt(ctx context.Context, offset, length int64) ([]byte, error)
}

const (
	// MaxBytes and MaxReads cap what Read asks of the Reader for one file.
	MaxBytes = 24 << 20
	MaxReads = 12

	headBytes = 1 << 20   // holds everything up to the first picture in nearly all files
	peekBytes = 256 << 10 // first part of an element whose size is not known yet
	partBytes = 4 << 20   // largest single read
	maxTracks = 512

	defaultScale = 1e6 // nanoseconds
	videoType    = 1
	audioType    = 2
	subtitleType = 17
	maxLines     = 1_500_000 // of all tracks together; files with karaoke reach 650,000
)

var (
	// ErrBroken: the file breaks the format, or was cut off.
	ErrBroken = errors.New("mkvindex: broken file")
	// ErrTooLarge: the headers and the index exceed the caps.
	ErrTooLarge = errors.New("mkvindex: index too large")
)

// State says what the index of the file has to say about its subtitles.
type State int

const (
	// NotMatroska: another container; only Kind is set.
	NotMatroska State = iota
	// NoSubtitles: the file has no subtitle track. Its index was not read.
	NoSubtitles
	// NoIndex: there are subtitle tracks, but the file has no index.
	NoIndex
	// NoLines: the index lists only video, or audio. The lines exist, but only reading the whole
	// film would find them.
	NoLines
	// HasLines: the index lists lines of at least one subtitle track.
	HasLines
)

func (s State) String() string {
	switch s {
	case NotMatroska:
		return "not matroska"
	case NoSubtitles:
		return "no subtitle tracks"
	case NoIndex:
		return "no index"
	case NoLines:
		return "no subtitle lines in the index"
	case HasLines:
		return "has lines"
	}
	return "unknown"
}

// UnknownEnd is Line.End when the index does not tell how long the line stays.
const UnknownEnd = -1

// Line is one entry of the index for a subtitle track. Times are in seconds.
type Line struct {
	Start, End float64
	Cluster    int64 // where in the file the cluster with the line starts, -1 when the index is wrong about it
	Relative   int64 // position of the line's block in the body of the cluster, -1 when not told
}

// Track is a subtitle track.
type Track struct {
	Number          int
	Stream          int    // its place among all streams of the file, as ffmpeg counts them
	Codec           string // S_TEXT/UTF8, S_TEXT/ASS, S_HDMV/PGS, ...
	Language        string // ISO 639-2; "eng" when the file says nothing, as the format has it
	BCP47           string // may be empty; more precise than Language and goes before it
	Name            string
	Default         bool
	Forced          bool
	HearingImpaired bool
	Encoded         bool   // blocks are compressed or encrypted
	Lines           []Line // in the order of the index; pictures by start, without the entries of them going away
}

// Lang is the language tag to go by.
func (t Track) Lang() string {
	if t.BCP47 != "" {
		return t.BCP47
	}
	return t.Language
}

// Starts are the starts of the lines, in the order of Lines.
func (t Track) Starts() []float64 {
	s := make([]float64, len(t.Lines))
	for i, l := range t.Lines {
		s[i] = l.Start
	}
	return s
}

// Index is what Read found.
type Index struct {
	Kind     string // "matroska", "webm", "mp4", "avi", "mpegts" or "unknown"
	State    State
	Duration float64 // seconds, 0 when the file does not say
	Tracks   []Track // subtitle tracks by number
	Reads    int     // what it took
	Bytes    int64
}

// Read reads the index of a file of size bytes. A file that has no index, or one without subtitle
// lines, is not an error: see State. With an error the Index still tells the cost.
func Read(ctx context.Context, r Reader, size int64) (Index, error) {
	f := &file{ctx: ctx, r: r, size: size, scale: defaultScale}
	x, err := f.index()
	x.Reads, x.Bytes = f.reads, f.bytes
	return x, err
}

type file struct {
	ctx   context.Context
	r     Reader
	size  int64
	reads int
	bytes int64

	head    []byte
	segment int64            // start of the segment's body, which positions in the file count from
	at      map[uint32]int64 // where the elements of the segment are
	scale   uint64
	length  float64 // duration in units of scale
	tracks  []Track
}

// read counts every byte against the caps before it asks for it.
func (f *file) read(offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 || offset > f.size || length > f.size-offset {
		return nil, fmt.Errorf("%w: something lies past the end of the file", ErrBroken)
	}
	if length > MaxBytes-f.bytes {
		return nil, fmt.Errorf("%w: %d bytes asked after %d", ErrTooLarge, length, f.bytes)
	}
	var out []byte
	for length > 0 {
		n := min(length, partBytes)
		if f.reads >= MaxReads {
			return nil, fmt.Errorf("%w: more than %d reads", ErrTooLarge, MaxReads)
		}
		f.reads++
		f.bytes += n
		b, err := f.r.ReadAt(f.ctx, offset, n)
		if err != nil {
			return nil, err
		}
		if int64(len(b)) != n {
			return nil, fmt.Errorf("mkvindex: reader gave %d bytes instead of %d", len(b), n)
		}
		if out == nil {
			if n == length {
				return b, nil
			}
			out = make([]byte, 0, length)
		}
		out = append(out, b...)
		offset, length = offset+n, length-n
	}
	return out, nil
}

// element reads the body of the element with this id at offset.
func (f *file) element(id uint32, offset int64) ([]byte, error) {
	if offset < 0 || offset >= f.size {
		return nil, fmt.Errorf("%w: element %X lies past the end of the file", ErrBroken, id)
	}
	b := f.fromHead(offset)
	if len(b) < maxElementHeader {
		var err error
		if b, err = f.read(offset, min(peekBytes, f.size-offset)); err != nil {
			return nil, err
		}
	}
	h, err := parseHeader(b)
	if err != nil {
		return nil, err
	}
	if h.id != id {
		return nil, fmt.Errorf("%w: found element %X in the place of %X", ErrBroken, h.id, id)
	}
	b = b[h.len:]
	if h.size < 0 {
		return nil, fmt.Errorf("%w: element %X has no size", ErrBroken, id)
	}
	if h.size <= int64(len(b)) {
		return b[:h.size], nil
	}
	rest, err := f.read(offset+int64(h.len)+int64(len(b)), h.size-int64(len(b)))
	if err != nil {
		return nil, err
	}
	return append(bytes.Clone(b), rest...), nil
}

func (f *file) fromHead(offset int64) []byte {
	if offset >= int64(len(f.head)) {
		return nil
	}
	return f.head[offset:]
}

func (f *file) index() (Index, error) {
	x := Index{Kind: "unknown"}
	if f.size <= 0 {
		return x, fmt.Errorf("%w: empty", ErrBroken)
	}
	var err error
	if f.head, err = f.read(0, min(headBytes, f.size)); err != nil {
		return x, err
	}
	if x.Kind, err = f.open(); err != nil || x.Kind != "matroska" && x.Kind != "webm" {
		return x, err
	}
	x.State = NoSubtitles
	if err := f.meta(); err != nil {
		return x, err
	}
	x.Duration = f.length * float64(f.scale) / 1e9
	x.Tracks = f.tracks
	if len(f.tracks) == 0 {
		return x, nil
	}
	x.State = NoIndex
	at, ok := f.at[idCues]
	if !ok {
		return x, nil
	}
	cues, err := f.element(idCues, at)
	if err != nil {
		return x, fmt.Errorf("reading the index: %w", err)
	}
	n, err := f.cues(cues)
	if err != nil {
		return x, fmt.Errorf("reading the index: %w", err)
	}
	for i := range f.tracks {
		pairPictures(&f.tracks[i])
	}
	x.State = NoLines
	if n > 0 {
		x.State = HasLines
	}
	return x, nil
}

// open finds out the container and, for Matroska, where the segment starts.
func (f *file) open() (string, error) {
	b := f.head
	if len(b) < 4 || number(b[:4]) != idEBML {
		return sniff(b), nil
	}
	kind := "matroska"
	h, err := parseHeader(b)
	if err != nil {
		return kind, err
	}
	if h.size < 0 || h.size > int64(len(b)-h.len) {
		return kind, fmt.Errorf("%w: bad EBML header", ErrBroken)
	}
	pos := int64(h.len) + h.size
	err = children(b[h.len:pos], func(id uint32, body []byte) error {
		if id == idDocType && stringBody(body) == "webm" {
			kind = "webm"
		}
		return nil
	})
	for err == nil {
		if h, err = parseHeader(f.fromHead(pos)); err != nil {
			break
		}
		pos += int64(h.len)
		if h.id == idSegment {
			f.segment = pos
			return kind, nil
		}
		if h.id != idVoid && h.id != idCRC || h.size < 0 || h.size > int64(len(b)) {
			return kind, fmt.Errorf("%w: no segment", ErrBroken)
		}
		pos += h.size
	}
	return kind, err
}

func sniff(b []byte) string {
	switch {
	case len(b) >= 8 && slices.Contains([]string{"ftyp", "moov", "mdat"}, string(b[4:8])):
		return "mp4"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:11]) == "AVI":
		return "avi"
	case len(b) > 188 && b[0] == 0x47 && b[188] == 0x47, len(b) > 196 && b[4] == 0x47 && b[196] == 0x47:
		return "mpegts"
	}
	return "unknown"
}

// meta reads the length of the film and the tracks, and finds out where the index is.
func (f *file) meta() error {
	f.at = map[uint32]int64{}
	for pos := f.segment; ; {
		b := f.fromHead(pos)
		h, err := parseHeader(b)
		if err != nil || h.id == idCluster || h.size < 0 {
			break // the rest is where the seek head says
		}
		switch h.id {
		case idCues, idInfo, idTracks:
			f.at[h.id] = pos
		case idSeekHead:
			if h.size <= int64(len(b)-h.len) {
				if err := f.seekHead(b[h.len:][:h.size]); err != nil {
					return err
				}
			}
		}
		if h.size > f.size-pos {
			break
		}
		pos += int64(h.len) + h.size
	}
	if _, ok := f.at[idCues]; !ok && f.at[idSeekHead] > 0 {
		b, err := f.element(idSeekHead, f.at[idSeekHead])
		if err == nil {
			err = f.seekHead(b)
		}
		if err != nil {
			return err
		}
	}
	if at, ok := f.at[idInfo]; ok {
		b, err := f.element(idInfo, at)
		if err == nil {
			err = f.info(b)
		}
		if err != nil {
			return fmt.Errorf("reading the info: %w", err)
		}
	}
	at, ok := f.at[idTracks]
	if !ok {
		return fmt.Errorf("%w: no track list", ErrBroken)
	}
	b, err := f.element(idTracks, at)
	if err == nil {
		err = f.trackList(b)
	}
	if err != nil {
		return fmt.Errorf("reading the tracks: %w", err)
	}
	return nil
}

// seekHead notes what the walk over the first elements has not found itself.
func (f *file) seekHead(b []byte) error {
	return children(b, func(id uint32, body []byte) error {
		if id != idSeek {
			return nil
		}
		var target, pos uint64
		err := children(body, func(id uint32, b []byte) (err error) {
			switch id {
			case idSeekID:
				target, err = uintBody(b)
			case idSeekPosition:
				pos, err = uintBody(b)
			}
			return err
		})
		if err != nil || target > 1<<32-1 || pos > uint64(f.size) {
			return err
		}
		if _, ok := f.at[uint32(target)]; !ok {
			f.at[uint32(target)] = f.segment + int64(pos)
		}
		return nil
	})
}

func (f *file) info(b []byte) error {
	return children(b, func(id uint32, b []byte) (err error) {
		switch id {
		case idTimestampScale:
			if f.scale, err = uintBody(b); f.scale == 0 {
				f.scale = defaultScale
			}
		case idDuration:
			f.length, err = floatBody(b)
		}
		return err
	})
}

func (f *file) trackList(b []byte) error {
	entries, streams := 0, 0
	err := children(b, func(id uint32, body []byte) error {
		if id != idTrackEntry {
			return nil
		}
		if entries++; entries > maxTracks {
			return fmt.Errorf("%w: more than %d tracks", ErrBroken, maxTracks)
		}
		t, kind, err := parseTrack(body)
		if err == nil && (kind == videoType || kind == audioType || kind == subtitleType) && t.Codec != "" {
			t.Stream = streams
			streams++
		}
		if err != nil || kind != subtitleType || t.Number == 0 {
			return err
		}
		if !slices.ContainsFunc(f.tracks, func(o Track) bool { return o.Number == t.Number }) {
			f.tracks = append(f.tracks, t)
		}
		return nil
	})
	slices.SortFunc(f.tracks, func(a, b Track) int { return cmp.Compare(a.Number, b.Number) })
	return err
}

func parseTrack(b []byte) (Track, uint64, error) {
	t := Track{Language: "eng", Default: true}
	var kind uint64
	err := children(b, func(id uint32, b []byte) error {
		var v uint64
		switch id {
		case idTrackNumber, idTrackType, idFlagDefault, idFlagForced, idFlagHearing:
			var err error
			if v, err = uintBody(b); err != nil {
				return err
			}
		}
		switch id {
		case idTrackNumber:
			if v <= math.MaxInt32 {
				t.Number = int(v)
			}
		case idTrackType:
			kind = v
		case idFlagDefault:
			t.Default = v != 0
		case idFlagForced:
			t.Forced = v != 0
		case idFlagHearing:
			t.HearingImpaired = v != 0
		case idCodecID:
			t.Codec = stringBody(b)
		case idLanguage:
			t.Language = stringBody(b)
		case idLanguageBCP47:
			t.BCP47 = stringBody(b)
		case idName:
			t.Name = stringBody(b)
		case idEncodings:
			t.Encoded = true
		}
		return nil
	})
	return t, kind, err
}

// cues fills in the lines of the tracks and returns how many there are.
func (f *file) cues(b []byte) (int, error) {
	count, total := make([]int, len(f.tracks)), 0
	err := f.eachLine(b, func(track int, _ Line) error {
		count[track]++
		if total++; total > maxLines {
			return fmt.Errorf("%w: more than %d lines", ErrTooLarge, maxLines)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for i, n := range count {
		f.tracks[i].Lines = make([]Line, 0, n)
	}
	return total, f.eachLine(b, func(track int, l Line) error {
		f.tracks[track].Lines = append(f.tracks[track].Lines, l)
		return nil
	})
}

// eachLine calls add with every entry for a subtitle track, and the track's place in f.tracks.
func (f *file) eachLine(b []byte, add func(track int, l Line) error) error {
	place := map[uint64]int{}
	for i, t := range f.tracks {
		place[uint64(t.Number)] = i
	}
	second := float64(f.scale) / 1e9
	return children(b, func(id uint32, point []byte) error {
		if id != idCuePoint {
			return nil
		}
		var time uint64
		return children(point, func(id uint32, b []byte) (err error) {
			switch id {
			case idCueTime: // always the first
				time, err = uintBody(b)
			case idCuePositions:
				var p positions
				if p, err = parsePositions(b); err != nil {
					return err
				}
				track, ok := place[p.track]
				if !ok {
					return nil
				}
				l := Line{Start: float64(time) * second, End: UnknownEnd, Cluster: -1, Relative: -1}
				if p.hasDuration {
					l.End = (float64(time) + float64(p.duration)) * second
				}
				if p.hasCluster && p.cluster < uint64(f.size-f.segment) {
					l.Cluster = f.segment + int64(p.cluster)
				}
				if p.hasRelative && p.relative < uint64(f.size) {
					l.Relative = int64(p.relative)
				}
				return add(track, l)
			}
			return err
		})
	})
}

type positions struct {
	track, cluster, relative, duration   uint64
	hasCluster, hasRelative, hasDuration bool
}

func parsePositions(b []byte) (p positions, err error) {
	err = children(b, func(id uint32, b []byte) (err error) {
		switch id {
		case idCueTrack:
			p.track, err = uintBody(b)
		case idCueCluster:
			p.cluster, err = uintBody(b)
			p.hasCluster = true
		case idCueRelative:
			p.relative, err = uintBody(b)
			p.hasRelative = true
		case idCueDuration:
			p.duration, err = uintBody(b)
			p.hasDuration = true
		}
		return err
	})
	return p, err
}
