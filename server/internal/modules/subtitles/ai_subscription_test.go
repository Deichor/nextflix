package subtitles

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeClaude writes a program that records how it was called and prints answer.
func fakeClaude(t *testing.T, answer string, exit string) (bin, dir string) {
	t.Helper()
	root := t.TempDir()
	bin, dir = filepath.Join(root, "claude"), filepath.Join(root, "home")
	script := "#!/bin/sh\ncat > stdin.txt\nenv > env.txt\nprintf '%s\\n' \"$@\" > args.txt\ncat <<'JSON'\n" + answer + "\nJSON\nexit " + exit + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, dir
}

func TestClaudeCodeCall(t *testing.T) {
	t.Setenv("TMDB_API_KEY", "TMDBSECRET")
	bin, dir := fakeClaude(t, `{"is_error":false,"stop_reason":"tool_use","structured_output":{"lines":[{"id":1,"src":"a","text":"b"}]},"result":"x","usage":{"input_tokens":2,"cache_creation_input_tokens":10,"output_tokens":7}}`, "0")
	out, used, err := newClaudeCode(bin, "TOKEN", dir).call(context.Background(), aiSubscription, "SYSTEM", "-- $(touch bad) `line`")
	if err != nil || out != `{"lines":[{"id":1,"src":"a","text":"b"}]}` || used.In != 12 || used.Out != 7 {
		t.Fatalf("%q %+v %v", out, used, err)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := read("stdin.txt"); got != "-- $(touch bad) `line`" {
		t.Fatalf("prompt %q", got)
	}
	if env := read("env.txt"); !strings.Contains(env, "CLAUDE_CODE_OAUTH_TOKEN=TOKEN") || strings.Contains(env, "TMDBSECRET") {
		t.Fatal("the program must get the token and none of the server's secrets")
	}
	args := read("args.txt")
	if strings.Contains(args, "TOKEN") || !strings.Contains(args, "--tools\n\n") || !strings.Contains(args, "--strict-mcp-config") {
		t.Fatalf("args %s", args)
	}
}

func TestClaudeCodeErrors(t *testing.T) {
	kind := func(answer string) string {
		_, _, err := parseClaudeCode([]byte(answer))
		var ke AIKeyError
		if errors.As(err, &ke) {
			return ke.Kind
		}
		if err == nil {
			return "none"
		}
		return "retry"
	}
	// The first two are recorded answers of Claude Code 2.1.358
	for answer, want := range map[string]string{
		`{"is_error":true,"stop_reason":"stop_sequence","api_error_status":401,"result":"Failed to authenticate. API Error: 401 OAuth access token is invalid."}`: aiErrLogin,
		`{"is_error":true,"stop_reason":"stop_sequence","api_error_status":null,"api_error":"no_credential","result":"Not logged in · Please run /login"}`:        aiErrLogin,
		`{"is_error":true,"api_error_status":429,"result":"You've hit your session limit · resets 3pm"}`:                                                          aiErrLimit,
		`{"is_error":true,"api_error_status":529,"result":"API Error: 529 Overloaded"}`:                                                                           "retry",
		`{"is_error":true,"api_error_status":429,"result":"API Error: 429 rate limited"}`:                                                                         "retry",
		`not json`: "retry",
	} {
		if got := kind(answer); got != want {
			t.Errorf("%s: %s, want %s", answer, got, want)
		}
	}
	if _, _, err := parseClaudeCode([]byte(`{"stop_reason":"refusal"}`)); !errors.Is(err, errAIRefused) {
		t.Fatal(err)
	}
	if _, _, err := parseClaudeCode([]byte(`{"stop_reason":"max_tokens","result":"{"}`)); !errors.Is(err, errAITruncated) {
		t.Fatal(err)
	}
	var ke AIKeyError
	if _, _, err := newClaudeCode("/no/such/claude", "T", t.TempDir()).call(context.Background(), "", "s", "u"); !errors.As(err, &ke) {
		t.Fatalf("missing program: %v", err)
	}
}

func TestClaudeCodeStopsWithTheRequest(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, _, err := newClaudeCode(bin, "T", t.TempDir()).call(ctx, "", "s", "u"); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 10*time.Second {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
}

// With a subscription no API key is needed, and the settings say which one is used.
func TestSubscriptionReplacesTheKey(t *testing.T) {
	bin, dir := fakeClaude(t, `{"is_error":false,"structured_output":{"lines":[]}}`, "0")
	s := NewService(nil, Config{CacheDir: t.TempDir(), AIDir: t.TempDir(), ClaudeToken: "TOKEN", ClaudeBin: bin, ClaudeDir: dir})
	if err := s.TestAIKey(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if v := s.Settings(); !v.AI.Subscription || v.AI.APIKeySet {
		t.Fatalf("%+v", v.AI)
	}
	if got := s.aiTargets(Settings{AITranslateEnabled: true, AITranslateLangs: "tr"}, Query{}); len(got) != 1 {
		t.Fatalf("targets %v", got)
	}
	if s := NewService(nil, Config{CacheDir: t.TempDir(), AIDir: t.TempDir()}); s.aiKey(Settings{AnthropicAPIKey: "K"}) != "K" || s.aiKey(Settings{}) != "" {
		t.Fatal("without a subscription the stored key counts")
	}
}
