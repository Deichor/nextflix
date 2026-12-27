package localtranslate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type request struct {
	From, To string
	Lines    []string
}

// fake answers every line with "<to>:<line>" and records the size of each request.
func fake(t *testing.T) (*Client, *[]int) {
	t.Helper()
	parts := &[]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.URL.Path != "/translate" || r.Method != http.MethodPost {
			t.Errorf("bad request %s %s: %v", r.Method, r.URL.Path, err)
		}
		*parts = append(*parts, len(req.Lines))
		for i, l := range req.Lines {
			if l != "" {
				req.Lines[i] = req.To + ":" + l
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"lines": req.Lines})
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL + "/"), parts
}

func answering(t *testing.T, status int, body string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL)
}

func TestTranslateKeepsOrderAcrossParts(t *testing.T) {
	c, parts := fake(t)
	lines := make([]string, 2*maxLines+1)
	for i := range lines {
		if i%5 != 0 {
			lines[i] = fmt.Sprintf("line %d", i)
		}
	}
	got, err := c.Translate(context.Background(), "en", "tr", lines)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(*parts) != fmt.Sprint([]int{maxLines, maxLines, 1}) {
		t.Fatalf("parts = %v", *parts)
	}
	if len(got) != len(lines) {
		t.Fatalf("%d lines, want %d", len(got), len(lines))
	}
	for i, l := range lines {
		if l != "" {
			l = "tr:" + l
		}
		if got[i] != l {
			t.Fatalf("line %d = %q, want %q", i, got[i], l)
		}
	}
}

func TestTranslateSplitsBySize(t *testing.T) {
	c, parts := fake(t)
	lines := make([]string, 1000)
	for i := range lines {
		lines[i] = strings.Repeat("ş", maxLineChars/2) // 2 bytes each
	}
	if _, err := c.Translate(context.Background(), "en", "tr", lines); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(*parts) != fmt.Sprint([]int{262, 262, 262, 214}) {
		t.Fatalf("parts = %v", *parts)
	}
}

func TestTranslateNothing(t *testing.T) {
	c, parts := fake(t)
	got, err := c.Translate(context.Background(), "en", "tr", nil)
	if err != nil || len(got) != 0 || len(*parts) != 0 {
		t.Fatalf("got %v, %v after %d requests", got, err, len(*parts))
	}
}

func TestTranslateRefusesLongLine(t *testing.T) {
	c, parts := fake(t)
	_, err := c.Translate(context.Background(), "en", "tr", []string{"a", strings.Repeat("a", maxLineChars+1)})
	if err == nil || errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "line 1") || len(*parts) != 0 {
		t.Fatalf("err = %v", err)
	}
}

func TestTranslateErrors(t *testing.T) {
	stopped := httptest.NewServer(http.NotFoundHandler())
	stopped.Close()
	for name, tc := range map[string]struct {
		c           *Client
		unavailable bool
		text        string
	}{
		"nil client":    {nil, true, "no address"},
		"no address":    {New(""), true, "no address"},
		"not running":   {New(stopped.URL), true, ""},
		"busy":          {answering(t, 503, `{"error":"busy"}`), true, "busy"},
		"worker failed": {answering(t, 500, `{"error":"translation worker ended"}`), true, "worker ended"},
		"no model":      {answering(t, 404, `{"error":"no model for \"xx\" to \"tr\""}`), true, "no model"},
		"not JSON 502":  {answering(t, 502, `<html>`), true, "502"},
		"refused":       {answering(t, 413, `{"error":"more than 4000 lines"}`), false, "more than 4000"},
		"bad answer":    {answering(t, 200, `{"lines":`), false, "bad answer"},
		"line missing":  {answering(t, 200, `{"lines":["a"]}`), false, "1 lines for 2"},
	} {
		got, err := tc.c.Translate(context.Background(), "en", "tr", []string{"a", "b"})
		if err == nil || got != nil || errors.Is(err, ErrUnavailable) != tc.unavailable || !strings.Contains(err.Error(), tc.text) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

func TestTranslateStopsWithContext(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := New(srv.URL).Translate(ctx, "en", "tr", []string{"a"})
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}
