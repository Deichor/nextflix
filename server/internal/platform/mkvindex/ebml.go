package mkvindex

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/bits"
	"strings"
)

// Matroska element ids.
const (
	idEBML           = 0x1A45DFA3
	idDocType        = 0x4282
	idVoid           = 0xEC
	idCRC            = 0xBF
	idSegment        = 0x18538067
	idSeekHead       = 0x114D9B74
	idSeek           = 0x4DBB
	idSeekID         = 0x53AB
	idSeekPosition   = 0x53AC
	idInfo           = 0x1549A966
	idTimestampScale = 0x2AD7B1
	idDuration       = 0x4489
	idTracks         = 0x1654AE6B
	idTrackEntry     = 0xAE
	idTrackNumber    = 0xD7
	idTrackType      = 0x83
	idFlagDefault    = 0x88
	idFlagForced     = 0x55AA
	idFlagHearing    = 0x55AB
	idName           = 0x536E
	idLanguage       = 0x22B59C
	idLanguageBCP47  = 0x22B59D
	idCodecID        = 0x86
	idEncodings      = 0x6D80
	idCluster        = 0x1F43B675
	idCues           = 0x1C53BB6B
	idCuePoint       = 0xBB
	idCueTime        = 0xB3
	idCuePositions   = 0xB7
	idCueTrack       = 0xF7
	idCueCluster     = 0xF1
	idCueRelative    = 0xF0
	idCueDuration    = 0xB2
	maxElementHeader = 12
	maxString        = 512
	unknownSize      = -1
)

// header is the id and size of an element; the size is unknownSize when the file leaves it open.
type header struct {
	id   uint32
	size int64
	len  int // bytes the header itself takes
}

// parseHeader needs maxElementHeader bytes, or all that is left of the parent.
func parseHeader(b []byte) (header, error) {
	if len(b) == 0 {
		return header{}, fmt.Errorf("%w: element cut off", ErrBroken)
	}
	n := bits.LeadingZeros8(b[0]) + 1
	if n > 4 || len(b) <= n {
		return header{}, fmt.Errorf("%w: bad element id", ErrBroken)
	}
	h := header{id: uint32(number(b[:n]))}
	b = b[n:]
	m := bits.LeadingZeros8(b[0]) + 1
	if m > 8 || len(b) < m {
		return header{}, fmt.Errorf("%w: bad size of element %X", ErrBroken, h.id)
	}
	size := number(b[:m]) & (1<<(7*m) - 1)
	h.len, h.size = n+m, int64(size)
	if size == 1<<(7*m)-1 {
		h.size = unknownSize
	}
	return h, nil
}

// number reads up to 8 bytes, high byte first.
func number(b []byte) uint64 {
	var v uint64
	for _, x := range b {
		v = v<<8 | uint64(x)
	}
	return v
}

// children calls f with the id and body of every element in b.
func children(b []byte, f func(id uint32, body []byte) error) error {
	for len(b) > 0 {
		h, err := parseHeader(b)
		if err != nil {
			return err
		}
		b = b[h.len:]
		if h.size < 0 || h.size > int64(len(b)) {
			return fmt.Errorf("%w: element %X is larger than what holds it", ErrBroken, h.id)
		}
		if err := f(h.id, b[:h.size]); err != nil {
			return err
		}
		b = b[h.size:]
	}
	return nil
}

func uintBody(b []byte) (uint64, error) {
	if len(b) > 8 {
		return 0, fmt.Errorf("%w: number of %d bytes", ErrBroken, len(b))
	}
	return number(b), nil
}

func floatBody(b []byte) (float64, error) {
	v := 0.
	switch len(b) {
	case 0:
	case 4:
		v = float64(math.Float32frombits(binary.BigEndian.Uint32(b)))
	case 8:
		v = math.Float64frombits(binary.BigEndian.Uint64(b))
	default:
		return 0, fmt.Errorf("%w: float of %d bytes", ErrBroken, len(b))
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		v = 0
	}
	return v, nil
}

// stringBody ends at the first zero byte, which files use as padding.
func stringBody(b []byte) string {
	s, _, _ := strings.Cut(string(b[:min(len(b), maxString)]), "\x00")
	return strings.ToValidUTF8(s, "\uFFFD")
}
