package streaming

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"
)

// downloadFeed hands a download's source to ffmpeg over loopback at an even speed: at most
// Config.DownloadMbit, and beside playing streams only what they leave of the line. Pausing ffmpeg
// instead fills the line in bursts, which others at home notice as lag.
type downloadFeed struct {
	src  func() string // asked for each request: a TorBox file that breaks goes on from the swarm
	room func() (bytesPerSec float64, limited bool)
	dead func(error) // the source went silent

	mu     sync.Mutex
	next   time.Time // when the next piece may be read
	rate   float64   // bytes/s, 0 = wait, negative = no limit
	rateAt time.Time

	// Time spent waiting for the source and what it gave, since the last check
	waited time.Duration
	given  int64
	breaks int // times in a row it broke off early
}

const (
	tsFeedPiece = 32 << 10
	tsFeedCheck = time.Second // how long a rate holds before room is asked again
	tsFeedHeld  = 250 * time.Millisecond
	tsFeedMin   = 32 << 10 // bytes/s; a source below this would hold up the queue for days
	tsFeedOK    = 4 << 20  // a connection that gave this much was not a failed one
	tsFeedTries = 10
)

var tsFeedAgain = 3 * time.Second

var tsFeedClient = &http.Client{Transport: &http.Transport{DisableCompression: true, ResponseHeaderTimeout: tsDownloadStall}}

// start serves the source until stop is called; url is what ffmpeg reads.
func (f *downloadFeed) start() (url string, stop func(), err error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	srv := &http.Server{Handler: f, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(l)
	return "http://" + l.Addr().String() + "/", func() { srv.Close() }, nil
}

func (f *downloadFeed) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	res, err := f.open(r)
	if err != nil {
		http.Error(w, "source unavailable", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := res.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(res.StatusCode)
	buf := make([]byte, tsFeedPiece)
	var total int64
	for {
		if f.wait(r.Context(), len(buf)) != nil {
			return
		}
		silent := time.AfterFunc(tsDownloadStall, func() { f.dead(errors.New("the source stalled")) })
		asked := time.Now()
		n, err := res.Body.Read(buf)
		silent.Stop()
		total += int64(n)
		f.judge(time.Since(asked), int64(n))
		if n > 0 {
			f.refund(len(buf) - n)
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			if err != io.EOF && r.Context().Err() == nil {
				log.Printf("download: the source broke off: %v", err)
				f.broke(total)
				panic(http.ErrAbortHandler) // ffmpeg reconnects where it was
			}
			return
		}
	}
}

// open asks the source, again while it cannot answer: ffmpeg itself gives up within seconds.
func (f *downloadFeed) open(r *http.Request) (*http.Response, error) {
	for try := 1; ; try++ {
		req, err := http.NewRequestWithContext(r.Context(), r.Method, f.src(), nil)
		if err != nil {
			return nil, err
		}
		if v := r.Header.Get("Range"); v != "" {
			req.Header.Set("Range", v)
		}
		res, err := tsFeedClient.Do(req)
		if err == nil && res.StatusCode < http.StatusInternalServerError {
			return res, nil
		}
		if err == nil {
			res.Body.Close()
			err = errors.New(res.Status)
		}
		if try == tsFeedTries {
			return nil, err
		}
		if err := sleepOr(r.Context(), tsFeedAgain); err != nil {
			return nil, err
		}
	}
}

// judge gives up on a source that is too slow; time the feed itself held back does not count.
func (f *downloadFeed) judge(waited time.Duration, n int64) {
	f.mu.Lock()
	f.waited += waited
	f.given += n
	due := f.waited >= tsDownloadStall
	slow := due && float64(f.given) < tsFeedMin*f.waited.Seconds()
	if due {
		f.waited, f.given = 0, 0
	}
	f.mu.Unlock()
	if slow {
		f.dead(errors.New("the source is too slow"))
	}
}

func (f *downloadFeed) broke(total int64) {
	f.mu.Lock()
	if f.breaks++; total >= tsFeedOK {
		f.breaks = 0
	}
	often := f.breaks >= tsFeedTries
	f.mu.Unlock()
	if often {
		f.dead(errors.New("the source keeps breaking off"))
	}
}

// wait blocks until n more bytes fit the rate.
func (f *downloadFeed) wait(ctx context.Context, n int) error {
	for {
		f.mu.Lock()
		now := time.Now()
		if now.Sub(f.rateAt) > tsFeedCheck {
			f.rateAt, f.rate = now, -1
			if room, limited := f.room(); limited {
				f.rate = max(room, 0)
			}
		}
		if f.rate < 0 {
			f.mu.Unlock()
			return ctx.Err()
		}
		d := tsFeedHeld
		ready := f.rate > 0
		if ready {
			if f.next.Before(now) {
				f.next = now // time not used does not add up to a burst
			}
			d = f.next.Sub(now)
			f.next = f.next.Add(f.cost(n))
		}
		f.mu.Unlock()
		if err := sleepOr(ctx, d); err != nil || ready {
			return err
		}
	}
}

func (f *downloadFeed) cost(n int) time.Duration {
	return time.Duration(float64(n) / f.rate * float64(time.Second))
}

// refund gives back what a short read left of its piece.
func (f *downloadFeed) refund(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rate > 0 && n > 0 {
		f.next = f.next.Add(-f.cost(n))
	}
}

func sleepOr(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
