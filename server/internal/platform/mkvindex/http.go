package mkvindex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrNoRange: the server answers with the whole file. Nothing of it was read.
	ErrNoRange = errors.New("mkvindex: server does not serve parts of the file")
	// ErrStatus: the server refused the request, usually because the link has expired.
	ErrStatus = errors.New("mkvindex: server refused")
)

// HTTPReader reads a file with range requests. Its errors never contain the URL, which for a CDN
// link is a secret.
type HTTPReader struct {
	Client *http.Client // http.DefaultClient when nil
	URL    string
	Header http.Header

	Tries   int           // per read, 3 when 0
	Timeout time.Duration // of one try, 30 s when 0
	Wait    time.Duration // before the second try, doubled for each one after it, 1 s when 0
}

func (r *HTTPReader) ReadAt(ctx context.Context, offset, length int64) ([]byte, error) {
	if length <= 0 {
		return nil, nil
	}
	tries, wait := r.Tries, r.Wait
	if tries <= 0 {
		tries = 3
	}
	if wait <= 0 {
		wait = time.Second
	}
	for try := 1; ; try++ {
		b, err := r.once(ctx, offset, length)
		if err == nil || errors.Is(err, ErrNoRange) || errors.Is(err, ErrStatus) {
			return b, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if try >= tries {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
			wait *= 2
		}
	}
}

func (r *HTTPReader) once(ctx context.Context, offset, length int64) ([]byte, error) {
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: bad URL", ErrStatus)
	}
	if r.Header != nil {
		req.Header = r.Header.Clone()
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset+length-1))
	// A compressed answer would not be the bytes that were asked for.
	req.Header.Set("Accept-Encoding", "identity")
	client := r.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		if u := (*url.Error)(nil); errors.As(err, &u) {
			err = u.Err
		}
		return nil, fmt.Errorf("mkvindex: %w", err)
	}
	// Closing an unread body drops the connection, so a server that sends the whole film stops.
	defer resp.Body.Close()
	switch c := resp.StatusCode; {
	case c == http.StatusPartialContent:
	case c == http.StatusOK:
		return nil, ErrNoRange
	case c == http.StatusTooManyRequests || c == http.StatusRequestTimeout || c >= 500:
		return nil, fmt.Errorf("mkvindex: status %d", c)
	default:
		return nil, fmt.Errorf("%w: status %d", ErrStatus, c)
	}
	if from, ok := rangeStart(resp.Header.Get("Content-Range")); !ok || from != offset {
		return nil, fmt.Errorf("%w: got another part than asked for", ErrNoRange)
	}
	b := make([]byte, length)
	if _, err := io.ReadFull(resp.Body, b); err != nil {
		return nil, fmt.Errorf("mkvindex: body cut off: %w", err)
	}
	return b, nil
}

// rangeStart reads the first number of "bytes 0-99/1000".
func rangeStart(s string) (int64, bool) {
	s, ok := strings.CutPrefix(s, "bytes ")
	if !ok {
		return 0, false
	}
	from, _, ok := strings.Cut(s, "-")
	n, err := strconv.ParseInt(from, 10, 64)
	return n, ok && err == nil
}
