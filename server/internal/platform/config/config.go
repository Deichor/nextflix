package config

import (
	"os"
	"strings"
)

type Config struct {
	Port           string
	DatabaseURL    string
	RedisURL       string
	TMDBAPIKey     string
	TorrServerURL  string
	JackettURL     string
	JackettAPIKey  string
	TranslateURL   string
	AllowedOrigins []string
	// Extra Host names the server answers to (LAN names and IPs are always allowed)
	AllowedHosts []string
	// Secret the packaged TV app (file://, "Origin: null") sends; empty refuses that origin
	TVAppKey string
	// Token of `claude setup-token`: AI translation through the owner's Claude subscription
	ClaudeToken string
}

func Load() Config {
	return Config{
		Port:           getEnv("PORT", "8252"),
		DatabaseURL:    getEnv("DATABASE_URL", "./nextflix.db"),
		RedisURL:       os.Getenv("REDIS_URL"), // empty disables the cache and notifications
		TMDBAPIKey:     os.Getenv("TMDB_API_KEY"),
		TorrServerURL:  getEnv("TORRSERVER_URL", "http://localhost:8090"),
		JackettURL:     getEnv("JACKETT_URL", "http://localhost:9117"),
		JackettAPIKey:  os.Getenv("JACKETT_API_KEY"),
		TranslateURL:   os.Getenv("TRANSLATE_URL"), // empty: no offline subtitle translation
		AllowedOrigins: splitList(os.Getenv("ALLOWED_ORIGINS")),
		AllowedHosts:   splitList(os.Getenv("ALLOWED_HOSTS")),
		TVAppKey:       strings.TrimSpace(os.Getenv("TV_APP_KEY")),
		ClaudeToken:    takeSecret("CLAUDE_CODE_OAUTH_TOKEN"),
	}
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// takeSecret reads a variable and removes it, so no child process inherits it.
func takeSecret(key string) string {
	v := strings.TrimSpace(os.Getenv(key))
	_ = os.Unsetenv(key)
	return v
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
