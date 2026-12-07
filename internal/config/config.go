// Package config loads Edition's runtime configuration from environment
// variables. Unset or empty variables fall back to the documented defaults.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config holds Edition's runtime configuration.
type Config struct {
	DatabasePath         string
	Addr                 string
	Password             string
	PasswordHash         string
	SessionSecret        string
	APIToken             string
	AuthDisabled         bool
	PublicURL            string
	RPID                 string
	RPOrigins            []string
	OpenAIBaseURL        string
	OpenAIAPIKey         string
	EmbedModel           string
	DeciderModel         string
	LLMModel             string
	AllowPrivateFeeds    bool
	PollerWorkers        int
	ClusterWindowDays    int
	StorySimThreshold    float32
	StoryDecideThreshold float64
	TopicDecideThreshold float64
	DimThreshold         float64
	EmbedBackfill        bool
	Timezone             string
}

const (
	defaultDatabasePath  = "edition.db"
	defaultAddr          = ":8080"
	defaultOpenAIBaseURL = "https://api.openai.com/v1"
	defaultEmbedModel    = "text-embedding-3-small"
	defaultDeciderModel  = "gpt-6-luna"
	defaultLLMModel      = "gpt-6-luna"
	defaultTimezone      = "UTC"
)

// Load reads the configuration from the environment.
func Load() (Config, error) {
	cfg := Config{
		DatabasePath:  stringEnv("EDITION_DB_PATH", defaultDatabasePath),
		Addr:          stringEnv("EDITION_ADDR", defaultAddr),
		Password:      os.Getenv("EDITION_PASSWORD"),
		PasswordHash:  os.Getenv("EDITION_PASSWORD_HASH"),
		SessionSecret: os.Getenv("EDITION_SESSION_SECRET"),
		APIToken:      os.Getenv("EDITION_API_TOKEN"),
		PublicURL:     strings.TrimRight(os.Getenv("EDITION_PUBLIC_URL"), "/"),
		RPID:          os.Getenv("EDITION_RP_ID"),
		RPOrigins:     stringListEnv("EDITION_RP_ORIGINS"),
		OpenAIBaseURL: stringEnv("OPENAI_BASE_URL", defaultOpenAIBaseURL),
		OpenAIAPIKey:  os.Getenv("OPENAI_API_KEY"),
		EmbedModel:    stringEnv("EDITION_EMBED_MODEL", defaultEmbedModel),
		DeciderModel:  stringEnv("EDITION_DECIDER_MODEL", defaultDeciderModel),
		LLMModel:      stringEnv("EDITION_LLM_MODEL", defaultLLMModel),
		Timezone:      stringEnv("EDITION_TIMEZONE", defaultTimezone),
	}

	var err error
	if cfg.AuthDisabled, err = boolEnv("EDITION_AUTH_DISABLED", false); err != nil {
		return Config{}, err
	}
	if cfg.AllowPrivateFeeds, err = boolEnv("EDITION_ALLOW_PRIVATE_FEEDS", false); err != nil {
		return Config{}, err
	}
	if cfg.PollerWorkers, err = intEnv("EDITION_POLLER_WORKERS", 8); err != nil {
		return Config{}, err
	}
	if cfg.ClusterWindowDays, err = intEnv("EDITION_CLUSTER_WINDOW_DAYS", 30); err != nil {
		return Config{}, err
	}
	if cfg.StorySimThreshold, err = float32Env("EDITION_STORY_SIM_THRESHOLD", 0.72); err != nil {
		return Config{}, err
	}
	if cfg.StoryDecideThreshold, err = float64Env("EDITION_STORY_DECIDE_THRESHOLD", 0.70); err != nil {
		return Config{}, err
	}
	if cfg.TopicDecideThreshold, err = float64Env("EDITION_TOPIC_DECIDE_THRESHOLD", 0.65); err != nil {
		return Config{}, err
	}
	if cfg.DimThreshold, err = float64Env("EDITION_DIM_THRESHOLD", -0.35); err != nil {
		return Config{}, err
	}
	if cfg.EmbedBackfill, err = boolEnv("EDITION_EMBED_BACKFILL", true); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

func stringEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// stringListEnv splits a comma-separated environment variable into trimmed,
// non-empty values. An unset or blank variable yields a nil slice.
func stringListEnv(key string) []string {
	raw := os.Getenv(key)
	if raw == "" {
		return nil
	}
	var values []string
	for _, part := range strings.Split(raw, ",") {
		if value := strings.TrimSpace(part); value != "" {
			values = append(values, value)
		}
	}
	return values
}

func boolEnv(key string, fallback bool) (bool, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s: %w", key, err)
	}
	return value, nil
}

func intEnv(key string, fallback int) (int, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return value, nil
}

func float32Env(key string, fallback float32) (float32, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseFloat(raw, 32)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return float32(value), nil
}

func float64Env(key string, fallback float64) (float64, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return value, nil
}
