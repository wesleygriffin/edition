package config_test

import (
	"strings"
	"testing"

	"github.com/obra/edition/internal/config"
)

var allEnvVars = []string{
	"EDITION_DB_PATH",
	"EDITION_ADDR",
	"EDITION_PASSWORD",
	"EDITION_PASSWORD_HASH",
	"EDITION_SESSION_SECRET",
	"EDITION_API_TOKEN",
	"OPENAI_BASE_URL",
	"OPENAI_API_KEY",
	"EDITION_EMBED_MODEL",
	"EDITION_DECIDER_MODEL",
	"EDITION_LLM_MODEL",
	"EDITION_ALLOW_PRIVATE_FEEDS",
	"EDITION_POLLER_WORKERS",
	"EDITION_CLUSTER_WINDOW_DAYS",
	"EDITION_STORY_SIM_THRESHOLD",
	"EDITION_STORY_DECIDE_THRESHOLD",
	"EDITION_TOPIC_DECIDE_THRESHOLD",
	"EDITION_DIM_THRESHOLD",
	"EDITION_EMBED_BACKFILL",
	"EDITION_TIMEZONE",
	"EDITION_AUTH_DISABLED",
	"EDITION_PUBLIC_URL",
	"EDITION_RP_ID",
	"EDITION_RP_ORIGINS",
}

func clearEnv(t *testing.T) {
	t.Helper()
	for _, key := range allEnvVars {
		t.Setenv(key, "")
	}
}

func TestLoadDefaults(t *testing.T) {
	clearEnv(t)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() with no overrides: %v", err)
	}

	if want := "edition.db"; cfg.DatabasePath != want {
		t.Errorf("DatabasePath = %q, want %q", cfg.DatabasePath, want)
	}
	if want := ":8080"; cfg.Addr != want {
		t.Errorf("Addr = %q, want %q", cfg.Addr, want)
	}
	if want := "https://api.openai.com/v1"; cfg.OpenAIBaseURL != want {
		t.Errorf("OpenAIBaseURL = %q, want %q", cfg.OpenAIBaseURL, want)
	}
	if want := "text-embedding-3-small"; cfg.EmbedModel != want {
		t.Errorf("EmbedModel = %q, want %q", cfg.EmbedModel, want)
	}
	if want := "gpt-6-luna"; cfg.DeciderModel != want {
		t.Errorf("DeciderModel = %q, want %q", cfg.DeciderModel, want)
	}
	if want := "gpt-6-luna"; cfg.LLMModel != want {
		t.Errorf("LLMModel = %q, want %q", cfg.LLMModel, want)
	}
	if cfg.AllowPrivateFeeds {
		t.Error("AllowPrivateFeeds = true, want false")
	}
	if want := 8; cfg.PollerWorkers != want {
		t.Errorf("PollerWorkers = %d, want %d", cfg.PollerWorkers, want)
	}
	if want := 30; cfg.ClusterWindowDays != want {
		t.Errorf("ClusterWindowDays = %d, want %d", cfg.ClusterWindowDays, want)
	}
	if want := float32(0.72); cfg.StorySimThreshold != want {
		t.Errorf("StorySimThreshold = %v, want %v", cfg.StorySimThreshold, want)
	}
	if want := 0.70; cfg.StoryDecideThreshold != want {
		t.Errorf("StoryDecideThreshold = %v, want %v", cfg.StoryDecideThreshold, want)
	}
	if want := 0.65; cfg.TopicDecideThreshold != want {
		t.Errorf("TopicDecideThreshold = %v, want %v", cfg.TopicDecideThreshold, want)
	}
	if want := -0.35; cfg.DimThreshold != want {
		t.Errorf("DimThreshold = %v, want %v", cfg.DimThreshold, want)
	}
	for name, got := range map[string]string{
		"Password":      cfg.Password,
		"PasswordHash":  cfg.PasswordHash,
		"SessionSecret": cfg.SessionSecret,
		"APIToken":      cfg.APIToken,
		"OpenAIAPIKey":  cfg.OpenAIAPIKey,
		"PublicURL":     cfg.PublicURL,
		"RPID":          cfg.RPID,
	} {
		if got != "" {
			t.Errorf("%s = %q, want empty", name, got)
		}
	}
	if cfg.AuthDisabled {
		t.Error("AuthDisabled = true, want false")
	}
	if len(cfg.RPOrigins) != 0 {
		t.Errorf("RPOrigins = %v, want empty", cfg.RPOrigins)
	}
}

func TestLoadOverrides(t *testing.T) {
	clearEnv(t)

	overrides := map[string]string{
		"EDITION_DB_PATH":                "/var/lib/edition/edition.db",
		"EDITION_ADDR":                   "0.0.0.0:9090",
		"EDITION_PASSWORD":               "hunter2",
		"EDITION_PASSWORD_HASH":          "$2a$10$abcdefghijklmnopqrstuv",
		"EDITION_SESSION_SECRET":         "session-secret",
		"EDITION_API_TOKEN":              "ed_shortcut_token",
		"OPENAI_BASE_URL":                "https://openai.example/v1",
		"OPENAI_API_KEY":                 "api-key",
		"EDITION_EMBED_MODEL":            "emb-granite",
		"EDITION_DECIDER_MODEL":          "djev",
		"EDITION_LLM_MODEL":              "another-model",
		"EDITION_ALLOW_PRIVATE_FEEDS":    "true",
		"EDITION_POLLER_WORKERS":         "3",
		"EDITION_CLUSTER_WINDOW_DAYS":    "7",
		"EDITION_STORY_SIM_THRESHOLD":    "0.81",
		"EDITION_STORY_DECIDE_THRESHOLD": "0.61",
		"EDITION_TOPIC_DECIDE_THRESHOLD": "0.51",
		"EDITION_DIM_THRESHOLD":          "-0.55",
	}
	for key, value := range overrides {
		t.Setenv(key, value)
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() with overrides: %v", err)
	}

	if got, want := cfg.DatabasePath, overrides["EDITION_DB_PATH"]; got != want {
		t.Errorf("DatabasePath = %q, want %q", got, want)
	}
	if got, want := cfg.Addr, overrides["EDITION_ADDR"]; got != want {
		t.Errorf("Addr = %q, want %q", got, want)
	}
	if got, want := cfg.Password, overrides["EDITION_PASSWORD"]; got != want {
		t.Errorf("Password = %q, want %q", got, want)
	}
	if got, want := cfg.PasswordHash, overrides["EDITION_PASSWORD_HASH"]; got != want {
		t.Errorf("PasswordHash = %q, want %q", got, want)
	}
	if got, want := cfg.SessionSecret, overrides["EDITION_SESSION_SECRET"]; got != want {
		t.Errorf("SessionSecret = %q, want %q", got, want)
	}
	if got, want := cfg.APIToken, overrides["EDITION_API_TOKEN"]; got != want {
		t.Errorf("APIToken = %q, want %q", got, want)
	}
	if got, want := cfg.OpenAIBaseURL, overrides["OPENAI_BASE_URL"]; got != want {
		t.Errorf("OpenAIBaseURL = %q, want %q", got, want)
	}
	if got, want := cfg.OpenAIAPIKey, overrides["OPENAI_API_KEY"]; got != want {
		t.Errorf("OpenAIAPIKey = %q, want %q", got, want)
	}
	if got, want := cfg.EmbedModel, overrides["EDITION_EMBED_MODEL"]; got != want {
		t.Errorf("EmbedModel = %q, want %q", got, want)
	}
	if got, want := cfg.DeciderModel, overrides["EDITION_DECIDER_MODEL"]; got != want {
		t.Errorf("DeciderModel = %q, want %q", got, want)
	}
	if got, want := cfg.LLMModel, overrides["EDITION_LLM_MODEL"]; got != want {
		t.Errorf("LLMModel = %q, want %q", got, want)
	}
	if !cfg.AllowPrivateFeeds {
		t.Error("AllowPrivateFeeds = false, want true")
	}
	if want := 3; cfg.PollerWorkers != want {
		t.Errorf("PollerWorkers = %d, want %d", cfg.PollerWorkers, want)
	}
	if want := 7; cfg.ClusterWindowDays != want {
		t.Errorf("ClusterWindowDays = %d, want %d", cfg.ClusterWindowDays, want)
	}
	if want := float32(0.81); cfg.StorySimThreshold != want {
		t.Errorf("StorySimThreshold = %v, want %v", cfg.StorySimThreshold, want)
	}
	if want := 0.61; cfg.StoryDecideThreshold != want {
		t.Errorf("StoryDecideThreshold = %v, want %v", cfg.StoryDecideThreshold, want)
	}
	if want := 0.51; cfg.TopicDecideThreshold != want {
		t.Errorf("TopicDecideThreshold = %v, want %v", cfg.TopicDecideThreshold, want)
	}
	if want := -0.55; cfg.DimThreshold != want {
		t.Errorf("DimThreshold = %v, want %v", cfg.DimThreshold, want)
	}
}

func TestLoadInvalidValues(t *testing.T) {
	tests := []struct {
		name    string
		env     string
		value   string
		wantErr string
	}{
		{name: "bad bool", env: "EDITION_ALLOW_PRIVATE_FEEDS", value: "sometimes", wantErr: "EDITION_ALLOW_PRIVATE_FEEDS"},
		{name: "bad workers", env: "EDITION_POLLER_WORKERS", value: "many", wantErr: "EDITION_POLLER_WORKERS"},
		{name: "bad window", env: "EDITION_CLUSTER_WINDOW_DAYS", value: "month", wantErr: "EDITION_CLUSTER_WINDOW_DAYS"},
		{name: "bad sim threshold", env: "EDITION_STORY_SIM_THRESHOLD", value: "high", wantErr: "EDITION_STORY_SIM_THRESHOLD"},
		{name: "bad story threshold", env: "EDITION_STORY_DECIDE_THRESHOLD", value: "x", wantErr: "EDITION_STORY_DECIDE_THRESHOLD"},
		{name: "bad topic threshold", env: "EDITION_TOPIC_DECIDE_THRESHOLD", value: "x", wantErr: "EDITION_TOPIC_DECIDE_THRESHOLD"},
		{name: "bad dim threshold", env: "EDITION_DIM_THRESHOLD", value: "x", wantErr: "EDITION_DIM_THRESHOLD"},
		{name: "bad auth disabled", env: "EDITION_AUTH_DISABLED", value: "maybe", wantErr: "EDITION_AUTH_DISABLED"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv(tt.env, tt.value)

			_, err := config.Load()
			if err == nil {
				t.Fatalf("Load() with %s=%q: expected error, got nil", tt.env, tt.value)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Load() error = %q, want it to mention %s", err, tt.wantErr)
			}
		})
	}
}

func TestLoadEmbedBackfillAndTimezoneDefaults(t *testing.T) {
	clearEnv(t)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() with no overrides: %v", err)
	}
	if !cfg.EmbedBackfill {
		t.Error("EmbedBackfill = false, want true by default")
	}
	if want := "UTC"; cfg.Timezone != want {
		t.Errorf("Timezone = %q, want %q", cfg.Timezone, want)
	}

	t.Setenv("EDITION_EMBED_BACKFILL", "false")
	t.Setenv("EDITION_TIMEZONE", "America/New_York")

	cfg, err = config.Load()
	if err != nil {
		t.Fatalf("Load() with overrides: %v", err)
	}
	if cfg.EmbedBackfill {
		t.Error("EmbedBackfill = true, want false")
	}
	if want := "America/New_York"; cfg.Timezone != want {
		t.Errorf("Timezone = %q, want %q", cfg.Timezone, want)
	}
}

func TestLoadAuthSettings(t *testing.T) {
	clearEnv(t)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() with no overrides: %v", err)
	}
	if cfg.AuthDisabled {
		t.Error("AuthDisabled = true, want false by default")
	}
	if cfg.PublicURL != "" {
		t.Errorf("PublicURL = %q, want empty by default", cfg.PublicURL)
	}
	if cfg.RPID != "" {
		t.Errorf("RPID = %q, want empty by default", cfg.RPID)
	}
	if len(cfg.RPOrigins) != 0 {
		t.Errorf("RPOrigins = %v, want empty by default", cfg.RPOrigins)
	}

	t.Setenv("EDITION_AUTH_DISABLED", "true")
	t.Setenv("EDITION_PUBLIC_URL", "https://magic-kingdom.trout-rigel.ts.net/")
	t.Setenv("EDITION_RP_ID", "magic-kingdom.trout-rigel.ts.net")
	t.Setenv("EDITION_RP_ORIGINS", " https://a.example , https://b.example ,, ")

	cfg, err = config.Load()
	if err != nil {
		t.Fatalf("Load() with auth overrides: %v", err)
	}
	if !cfg.AuthDisabled {
		t.Error("AuthDisabled = false, want true")
	}
	if want := "https://magic-kingdom.trout-rigel.ts.net"; cfg.PublicURL != want {
		t.Errorf("PublicURL = %q, want trimmed %q", cfg.PublicURL, want)
	}
	if want := "magic-kingdom.trout-rigel.ts.net"; cfg.RPID != want {
		t.Errorf("RPID = %q, want %q", cfg.RPID, want)
	}
	wantOrigins := []string{"https://a.example", "https://b.example"}
	if len(cfg.RPOrigins) != len(wantOrigins) {
		t.Fatalf("RPOrigins = %v, want %v", cfg.RPOrigins, wantOrigins)
	}
	for i := range wantOrigins {
		if cfg.RPOrigins[i] != wantOrigins[i] {
			t.Errorf("RPOrigins[%d] = %q, want %q", i, cfg.RPOrigins[i], wantOrigins[i])
		}
	}
}
