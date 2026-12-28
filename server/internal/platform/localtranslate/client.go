// Package localtranslate is the client of the offline translation service (deploy/translate).
package localtranslate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// Limits of deploy/translate/server.mjs. A film normally fits one part; the service
// translates in groups of 8, so where a text is cut can change a few words.
const (
	maxLines     = 4000
	maxLineChars = 2000
	maxPartBytes = 512 << 10 // of text; the service takes 1 MiB of JSON
	maxAnswer    = 8 << 20
)

// ErrUnavailable: no answer to expect from the service now (not configured, not running, busy,
// failing, or without a model for the languages). Callers go on without it.
var ErrUnavailable = errors.New("localtranslate: not available")

type Client struct {
	base string
	http *http.Client
}

// New returns a client for the service at base. With an empty base every call gives ErrUnavailable.
func New(base string) *Client {
	return &Client{
		base: strings.TrimSuffix(base, "/"),
		http: &http.Client{
			Timeout: 130 * time.Second, // the service ends a request after 120 s
			Transport: &http.Transport{
				DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
				// Requests are rare; a POST on a connection the service just closed would fail
				DisableKeepAlives: true,
			},
		},
	}
}

// Translate returns one line for every line, in the same order. Empty lines stay empty.
func (c *Client) Translate(ctx context.Context, from, to string, lines []string) ([]string, error) {
	if c == nil || c.base == "" {
		return nil, fmt.Errorf("%w: no address", ErrUnavailable)
	}
	for i, l := range lines {
		if len(l) > maxLineChars && utf8.RuneCountInString(l) > maxLineChars {
			return nil, fmt.Errorf("localtranslate: line %d is over %d characters", i, maxLineChars)
		}
	}
	out := make([]string, 0, len(lines))
	for len(lines) > 0 {
		n := partLen(lines)
		part, err := c.translatePart(ctx, from, to, lines[:n])
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
		lines = lines[n:]
	}
	return out, nil
}

// partLen is how many of the first lines go into one request.
func partLen(lines []string) int {
	size := 0
	for i, l := range lines {
		size += len(l)
		if i == maxLines || (i > 0 && size > maxPartBytes) {
			return i
		}
	}
	return len(lines)
}

func (c *Client) translatePart(ctx context.Context, from, to string, lines []string) ([]string, error) {
	body, err := json.Marshal(map[string]any{"from": from, "to": to, "lines": lines})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/translate", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return nil, unavailable(ctx, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return nil, unavailable(ctx, err)
	}

	var answer struct {
		Lines []string `json:"lines"`
		Error string   `json:"error"`
	}
	err = json.Unmarshal(raw, &answer)
	switch {
	case res.StatusCode >= 500 || res.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%w: status %d %s", ErrUnavailable, res.StatusCode, answer.Error)
	case res.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("localtranslate: status %d %s", res.StatusCode, answer.Error)
	case err != nil:
		return nil, fmt.Errorf("localtranslate: bad answer: %w", err)
	case len(answer.Lines) != len(lines):
		return nil, fmt.Errorf("localtranslate: %d lines for %d", len(answer.Lines), len(lines))
	}
	return answer.Lines, nil
}

// unavailable keeps a cancelled or expired ctx apart from a service that does not answer.
func unavailable(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w: %v", ErrUnavailable, err)
}
