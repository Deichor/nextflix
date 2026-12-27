package subtitles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Claude through the owner's own subscription: the unmodified Claude Code program signs in with the
// token of `claude setup-token` (CLAUDE_CODE_OAUTH_TOKEN in server.env). The token goes to that
// program only: it is never stored, shown, accepted over HTTP or sent to the API from here.

// aiSubscription stands in for the API key while the subscription is used.
const aiSubscription = "subscription"

// aiSubscriptionParallel: every request is a process of its own (about 300 MB of memory).
const aiSubscriptionParallel = 2

const (
	aiErrLogin = "login" // the subscription token is not valid (any more)
	aiErrLimit = "limit" // the subscription's usage limit is reached
)

type claudeCode struct {
	bin   string
	token string
	dir   string // empty home and working directory of the program
	sem   chan struct{}
}

func newClaudeCode(bin, token, dir string) *claudeCode {
	return &claudeCode{bin: bin, token: token, dir: dir, sem: make(chan struct{}, aiSubscriptionParallel)}
}

// claudeCodeAnswer is the part of `--output-format json` used here.
type claudeCodeAnswer struct {
	IsError        bool            `json:"is_error"`
	Result         string          `json:"result"`
	Structured     json.RawMessage `json:"structured_output"`
	StopReason     string          `json:"stop_reason"`
	APIErrorStatus int             `json:"api_error_status"`
	APIError       string          `json:"api_error"`
	Usage          struct {
		In         int64 `json:"input_tokens"`
		CacheWrite int64 `json:"cache_creation_input_tokens"`
		CacheRead  int64 `json:"cache_read_input_tokens"`
		Out        int64 `json:"output_tokens"`
	} `json:"usage"`
}

// call is an aiCallFunc. The key is not used: the program signs in itself.
func (c *claudeCode) call(ctx context.Context, _, system, user string) (string, aiTokens, error) {
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return "", aiTokens{}, ctx.Err()
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return "", aiTokens{}, err
	}
	schema, err := json.Marshal(aiSchema)
	if err != nil {
		return "", aiTokens{}, err
	}
	// Subtitle text is untrusted, so the model gets no tools, no MCP servers and no settings
	cmd := exec.CommandContext(ctx, c.bin, "-p", "--model", aiModel, "--effort", "medium",
		"--tools", "", "--disallowedTools", "mcp__*", "--strict-mcp-config", "--setting-sources", "",
		"--no-session-persistence", "--system-prompt", system, "--json-schema", string(schema),
		"--output-format", "json")
	cmd.Dir = c.dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + c.dir,
		"CLAUDE_CONFIG_DIR=" + c.dir,
		"CLAUDE_CODE_OAUTH_TOKEN=" + c.token,
		fmt.Sprintf("CLAUDE_CODE_MAX_OUTPUT_TOKENS=%d", aiMaxTokens),
		"MAX_THINKING_TOKENS=0",
		"DISABLE_AUTOUPDATER=1",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	}
	cmd.Stdin = strings.NewReader(user)
	cmd.WaitDelay = 5 * time.Second
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return "", aiTokens{}, ctx.Err()
	}
	if errors.Is(runErr, exec.ErrNotFound) || errors.Is(runErr, os.ErrNotExist) {
		return "", aiTokens{}, AIKeyError{"Claude Code is not installed on the server", aiErrLogin}
	}
	answer, used, err := parseClaudeCode(out.Bytes())
	if errors.Is(err, errClaudeCodeAnswer) && runErr != nil {
		err = fmt.Errorf("%w: %v %s", err, runErr, truncateString(strings.TrimSpace(stderr.String()), 200))
	}
	return answer, used, err
}

var errClaudeCodeAnswer = errors.New("Claude Code gave no readable answer")

func parseClaudeCode(out []byte) (string, aiTokens, error) {
	var a claudeCodeAnswer
	if err := json.Unmarshal(bytes.TrimSpace(out), &a); err != nil {
		return "", aiTokens{}, errClaudeCodeAnswer
	}
	used := aiTokens{In: a.Usage.In + a.Usage.CacheWrite + a.Usage.CacheRead, Out: a.Usage.Out}
	switch {
	case a.StopReason == "refusal":
		return "", used, errAIRefused
	case a.StopReason == "max_tokens":
		return a.Result, used, errAITruncated
	case a.IsError:
		return "", used, claudeCodeError(a)
	case len(a.Structured) > 0 && string(a.Structured) != "null":
		return string(a.Structured), used, nil
	}
	return a.Result, used, nil
}

// claudeCodeError tells a sign-in problem and a used-up limit (both hold every translation) from a
// passing one, which is tried again.
func claudeCodeError(a claudeCodeAnswer) error {
	text := strings.ToLower(a.Result)
	switch {
	case a.APIErrorStatus == 401, a.APIErrorStatus == 403, a.APIError == "no_credential",
		strings.Contains(text, "not logged in"), strings.Contains(text, "login expired"):
		return AIKeyError{"the Claude subscription token is not valid", aiErrLogin}
	case strings.Contains(text, "hit your") && strings.Contains(text, "limit"),
		strings.Contains(text, "usage limit"):
		return AIKeyError{"the Claude subscription's usage limit is reached", aiErrLimit}
	}
	return fmt.Errorf("Claude Code: %s", truncateString(a.Result, 200))
}

// aiKey is what the translation signs in with: the subscription when the server has one, else the
// stored API key; empty means neither.
func (s *Service) aiKey(st Settings) string {
	if s.cfg.ClaudeToken != "" {
		return aiSubscription
	}
	return st.AnthropicAPIKey
}
