package db_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/obra/edition/internal/db"
)

func testContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

func queryInt64(t *testing.T, ctx context.Context, d *db.DB, query string, args ...any) int64 {
	t.Helper()
	var v int64
	if err := d.QueryRow(ctx, query, args...).Scan(&v); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return v
}

func queryString(t *testing.T, ctx context.Context, d *db.DB, query string, args ...any) string {
	t.Helper()
	var v string
	if err := d.QueryRow(ctx, query, args...).Scan(&v); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return v
}

func insertFeed(t *testing.T, ctx context.Context, d *db.DB, url, title string) int64 {
	t.Helper()
	var id int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (kind, url, title) VALUES ('rss', ?, ?) RETURNING id`,
		url, title).Scan(&id); err != nil {
		t.Fatalf("insert feed %s: %v", url, err)
	}
	return id
}

func insertArticle(t *testing.T, ctx context.Context, d *db.DB, feedID int64, guid, title, publishedAt string) int64 {
	t.Helper()
	var id int64
	if err := d.WriteQueryRow(ctx, `
		INSERT INTO articles (feed_id, guid, url, title, published_at)
		VALUES (?, ?, ?, ?, ?)
		RETURNING id`,
		feedID, guid, "https://example.com/articles/"+guid, title, publishedAt).Scan(&id); err != nil {
		t.Fatalf("insert article %s: %v", guid, err)
	}
	return id
}

func TestOpenRejectsEmptyPath(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	d, err := db.Open(ctx, "")
	if err == nil {
		_ = d.Close()
		t.Fatal("db.Open accepted an empty path")
	}
	if !errors.Is(db.ErrNoRows, sql.ErrNoRows) {
		t.Error("db.ErrNoRows is not sql.ErrNoRows")
	}
}

func TestOpenCreatesDirectoriesAndConfiguresPools(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	// Spaces, URI delimiters (#, ?), and a literal percent must all survive
	// DSN escaping as filesystem characters.
	path := filepath.Join(t.TempDir(), "nested # dir", "100% deeper", "edition ? test.db")
	d, err := db.Open(ctx, path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	if got := d.Path(); got != path {
		t.Fatalf("Path() = %q, want %q", got, path)
	}
	if err := d.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	// Read pool: WAL, foreign keys enforced, query-only.
	if got := queryString(t, ctx, d, `PRAGMA journal_mode`); !strings.EqualFold(got, "wal") {
		t.Errorf("read journal_mode = %q, want wal", got)
	}
	if got := queryInt64(t, ctx, d, `PRAGMA foreign_keys`); got != 1 {
		t.Errorf("read foreign_keys = %d, want 1", got)
	}
	if got := queryInt64(t, ctx, d, `PRAGMA query_only`); got != 1 {
		t.Errorf("read query_only = %d, want 1", got)
	}
	if got := queryInt64(t, ctx, d, `PRAGMA busy_timeout`); got != 10000 {
		t.Errorf("read busy_timeout = %d, want 10000", got)
	}
	if got := queryInt64(t, ctx, d, `PRAGMA cache_size`); got != -65536 {
		t.Errorf("read cache_size = %d, want -65536", got)
	}
	if got := queryInt64(t, ctx, d, `PRAGMA temp_store`); got != 2 {
		t.Errorf("read temp_store = %d, want 2 (MEMORY)", got)
	}

	// Write pool: WAL, NORMAL synchronous, foreign keys, not query-only.
	var queryOnly int
	if err := d.WriteQueryRow(ctx, `PRAGMA query_only`).Scan(&queryOnly); err != nil {
		t.Fatalf("write PRAGMA query_only: %v", err)
	}
	if queryOnly != 0 {
		t.Errorf("write query_only = %d, want 0", queryOnly)
	}
	var synchronous int
	if err := d.WriteQueryRow(ctx, `PRAGMA synchronous`).Scan(&synchronous); err != nil {
		t.Fatalf("write PRAGMA synchronous: %v", err)
	}
	if synchronous != 1 {
		t.Errorf("write synchronous = %d, want 1 (NORMAL)", synchronous)
	}
	var journalMode string
	if err := d.WriteQueryRow(ctx, `PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatalf("write PRAGMA journal_mode: %v", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Errorf("write journal_mode = %q, want wal", journalMode)
	}
}

func TestOpenFileURI(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	dir := filepath.Join(t.TempDir(), "uri dir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, "uri test.db")

	d, err := db.Open(ctx, "file:"+path)
	if err != nil {
		t.Fatalf("db.Open(file:...): %v", err)
	}
	defer d.Close()
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO categories (name) VALUES ('uri')`); err != nil {
		t.Fatalf("insert category: %v", err)
	}
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM categories`); got != 1 {
		t.Errorf("category count = %d, want 1", got)
	}
}

func TestOpenMemoryDatabase(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	d, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("db.Open(:memory:): %v", err)
	}
	defer d.Close()

	if err := db.Migrate(ctx, d); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO categories (name) VALUES ('memory')`); err != nil {
		t.Fatalf("insert category: %v", err)
	}
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM categories`); got != 1 {
		t.Fatalf("category count = %d, want 1", got)
	}
}

func TestMigrateIsIdempotentAndCreatesSchema(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	d := db.NewTestDB(t)

	// NewTestDB already ran Migrate once.
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}

	rows, err := d.Query(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	var versions []string
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			t.Fatalf("scan version: %v", err)
		}
		versions = append(versions, version)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate versions: %v", err)
	}
	wantVersions := []string{
		"001_init.sql", "002_custom_topics.sql", "003_editions_and_coverage.sql",
		"004_prompt_settings.sql", "005_read_it_later.sql", "006_feed_unsubscribe.sql",
		"007_auth_passkeys_device_codes.sql",
		"008_ignore_rules.sql",
	}
	if len(versions) != len(wantVersions) {
		t.Fatalf("applied migrations = %v, want %v", versions, wantVersions)
	}
	for i := range wantVersions {
		if versions[i] != wantVersions[i] {
			t.Fatalf("applied migrations = %v, want %v", versions, wantVersions)
		}
	}

	tables := []string{
		"categories", "feeds", "articles", "article_links", "articles_fts",
		"article_embeddings", "article_embedding_stats",
		"story_clusters", "story_cluster_articles",
		"topics", "article_topics", "feedback", "article_scores", "jobs",
		"editions", "edition_topic_briefs", "previous_coverage_cache",
		"prompt_overrides", "api_tokens",
		"app_settings", "users", "passkeys", "webauthn_challenges", "device_auth_codes",
		"schema_migrations",
	}
	for _, table := range tables {
		if got := queryInt64(t, ctx, d,
			`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table); got != 1 {
			t.Errorf("table %s missing from schema", table)
		}
	}
	// AUTOINCREMENT tables create sqlite_sequence.
	if got := queryInt64(t, ctx, d,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'sqlite_sequence'`); got != 1 {
		t.Errorf("sqlite_sequence missing; an AUTOINCREMENT table was not created")
	}

	indexes := []string{
		"idx_articles_unread_published",
		"idx_articles_unread_fetched",
		"idx_articles_state_updated",
		"idx_articles_feed_unread_published",
		"idx_articles_saved",
		"idx_articles_canonical_url",
		"idx_article_links_url",
		"idx_article_embeddings_model_dims",
		"idx_story_clusters_last_published",
		"idx_article_topics_topic",
		"idx_jobs_pending",
		"idx_editions_cadence_period",
		"idx_edition_topic_briefs_edition",
		"idx_articles_saved_queue",
		"idx_feeds_active",
		"idx_passkeys_user",
		"idx_webauthn_challenges_expires",
		"idx_device_auth_codes_expires",
	}
	for _, index := range indexes {
		if got := queryInt64(t, ctx, d,
			`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, index); got != 1 {
			t.Errorf("index %s missing from schema", index)
		}
	}

	triggers := []string{
		"articles_links_after_insert",
		"articles_links_after_update",
		"articles_fts_after_insert",
		"articles_fts_after_delete",
		"articles_fts_after_update",
		"article_embeddings_stats_ai",
		"article_embeddings_stats_au_same",
		"article_embeddings_stats_au_move",
		"article_embeddings_stats_ad",
	}
	for _, trigger := range triggers {
		if got := queryInt64(t, ctx, d,
			`SELECT count(*) FROM sqlite_master WHERE type = 'trigger' AND name = ?`, trigger); got != 1 {
			t.Errorf("trigger %s missing from schema", trigger)
		}
	}

	ftsSQL := queryString(t, ctx, d,
		`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'articles_fts'`)
	if !strings.Contains(ftsSQL, "porter unicode61") {
		t.Errorf("articles_fts tokenizer = %q, want porter unicode61", ftsSQL)
	}
	if !strings.Contains(ftsSQL, "content='articles'") || !strings.Contains(ftsSQL, "content_rowid='id'") {
		t.Errorf("articles_fts is not external-content over articles: %q", ftsSQL)
	}
	savedSQL := queryString(t, ctx, d,
		`SELECT sql FROM sqlite_master WHERE type = 'index' AND name = 'idx_articles_saved'`)
	if !strings.Contains(strings.ToLower(savedSQL), "where is_saved = 1") {
		t.Errorf("idx_articles_saved = %q, want a partial index on is_saved = 1", savedSQL)
	}
	if got := queryInt64(t, ctx, d, `SELECT length(applied_at) FROM schema_migrations LIMIT 1`); got != 30 {
		t.Errorf("schema_migrations.applied_at length = %d, want 30", got)
	}

	feedID := insertFeed(t, ctx, d, "https://example.com/feed.xml", "Example Feed")
	articleID := insertArticle(t, ctx, d, feedID, "defaults", "Defaults", "2026-11-27T12:00:00.000000000Z")

	var extractionStatus, linkedURLs string
	var isRead, isSaved int
	var fetchedLen, stateLen int
	if err := d.QueryRow(ctx, `
		SELECT extraction_status, linked_urls, is_read, is_saved,
		       length(fetched_at), length(state_updated_at)
		FROM articles WHERE id = ?`, articleID).
		Scan(&extractionStatus, &linkedURLs, &isRead, &isSaved, &fetchedLen, &stateLen); err != nil {
		t.Fatalf("read article defaults: %v", err)
	}
	if extractionStatus != "none" {
		t.Errorf("extraction_status = %q, want none", extractionStatus)
	}
	if linkedURLs != "[]" {
		t.Errorf("linked_urls = %q, want []", linkedURLs)
	}
	if isRead != 0 || isSaved != 0 {
		t.Errorf("is_read/is_saved = %d/%d, want 0/0", isRead, isSaved)
	}
	if fetchedLen != 30 || stateLen != 30 {
		t.Errorf("default timestamp lengths = %d/%d, want 30/30", fetchedLen, stateLen)
	}

	var topicSource, prompt string
	var topicID int64
	if err := d.WriteQueryRow(ctx, `
		INSERT INTO topics (slug, name, description) VALUES ('custom', 'Custom', 'A custom topic')
		RETURNING id, source, prompt`).Scan(&topicID, &topicSource, &prompt); err != nil {
		t.Fatalf("insert topic: %v", err)
	}
	if topicSource != "auto" || prompt != "" {
		t.Errorf("topic defaults source/prompt = %q/%q, want auto/empty", topicSource, prompt)
	}
}

func TestMigrationSeedsManualFeedIdempotently(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	d := db.NewTestDB(t)

	var kind, url, title string
	var paused, pollInterval int
	if err := d.QueryRow(ctx, `
		SELECT kind, url, title, paused, poll_interval_sec
		FROM feeds WHERE url = 'edition://saved-urls'`).
		Scan(&kind, &url, &title, &paused, &pollInterval); err != nil {
		t.Fatalf("read seeded manual feed: %v", err)
	}
	if kind != "manual" {
		t.Errorf("manual feed kind = %q, want %q", kind, "manual")
	}
	if title != "Saved URLs" {
		t.Errorf("manual feed title = %q, want %q", title, "Saved URLs")
	}
	if paused != 1 {
		t.Errorf("manual feed paused = %d, want 1", paused)
	}
	if pollInterval != 86400 {
		t.Errorf("manual feed poll_interval_sec = %d, want 86400", pollInterval)
	}

	// Re-running the migration must not duplicate the system feed.
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	if got := queryInt64(t, ctx, d,
		`SELECT count(*) FROM feeds WHERE kind = 'manual' OR url = 'edition://saved-urls'`); got != 1 {
		t.Errorf("manual feed rows after re-migrate = %d, want 1", got)
	}

	indexSQL := queryString(t, ctx, d,
		`SELECT sql FROM sqlite_master WHERE type = 'index' AND name = 'idx_articles_saved_queue'`)
	for _, want := range []string{"is_saved", "is_read", "saved_at DESC", "id DESC", "WHERE is_saved = 1"} {
		if !strings.Contains(indexSQL, want) {
			t.Errorf("idx_articles_saved_queue = %q, want it to contain %q", indexSQL, want)
		}
	}
}

func TestConstraintClassifiers(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	d := db.NewTestDB(t)
	feedID := insertFeed(t, ctx, d, "https://example.com/feed.xml", "Example")
	articleID := insertArticle(t, ctx, d, feedID, "a1", "Article", db.Now())

	// CHECK violation: feedback value must be -1 or 1.
	_, err := d.Exec(ctx, `INSERT INTO feedback (target_type, target_id, value) VALUES ('article', ?, 0)`, articleID)
	if err == nil {
		t.Fatal("feedback accepted value 0")
	}
	if !db.IsCheckViolation(err) {
		t.Errorf("feedback value error = %v, IsCheckViolation = false", err)
	}
	if !db.IsCheckViolation(fmt.Errorf("wrapped: %w", err)) {
		t.Errorf("wrapped check error not recognized")
	}
	if db.IsUniqueViolation(err) || db.IsForeignKeyViolation(err) {
		t.Errorf("check error misclassified as unique/foreign key: %v", err)
	}

	// CHECK violation: target_type enum.
	_, err = d.Exec(ctx, `INSERT INTO feedback (target_type, target_id, value) VALUES ('bogus', ?, 1)`, articleID)
	if err == nil || !db.IsCheckViolation(err) {
		t.Errorf("feedback target_type error = %v, want check violation", err)
	}

	// UNIQUE violation.
	if _, err := d.Exec(ctx, `INSERT INTO feedback (target_type, target_id, value) VALUES ('article', ?, 1)`, articleID); err != nil {
		t.Fatalf("insert valid feedback: %v", err)
	}
	_, err = d.Exec(ctx, `INSERT INTO feedback (target_type, target_id, value) VALUES ('article', ?, -1)`, articleID)
	if err == nil {
		t.Fatal("feedback accepted duplicate (target_type, target_id)")
	}
	if !db.IsUniqueViolation(err) {
		t.Errorf("feedback duplicate error = %v, IsUniqueViolation = false", err)
	}
	if !db.IsUniqueViolation(fmt.Errorf("wrapped: %w", err)) {
		t.Errorf("wrapped unique error not recognized")
	}

	// PRIMARY KEY violation also counts as unique.
	if _, err := d.Exec(ctx,
		`INSERT INTO article_embeddings (article_id, model, dims, embedding) VALUES (?, 'm', 2, ?)`,
		articleID, []byte{0, 0, 0, 0, 0, 0, 0, 0}); err != nil {
		t.Fatalf("insert embedding: %v", err)
	}
	_, err = d.Exec(ctx,
		`INSERT INTO article_embeddings (article_id, model, dims, embedding) VALUES (?, 'm', 2, ?)`,
		articleID, []byte{0, 0, 0, 0, 0, 0, 0, 0})
	if err == nil || !db.IsUniqueViolation(err) {
		t.Errorf("embedding primary key error = %v, want unique violation", err)
	}

	// FOREIGN KEY violation.
	_, err = d.Exec(ctx, `
		INSERT INTO articles (feed_id, guid, url, title, published_at)
		VALUES (999999, 'missing', 'https://example.com/missing', 'Missing', ?)`, db.Now())
	if err == nil {
		t.Fatal("article accepted a nonexistent feed")
	}
	if !db.IsForeignKeyViolation(err) {
		t.Errorf("article feed error = %v, IsForeignKeyViolation = false", err)
	}
	if db.IsUniqueViolation(err) || db.IsCheckViolation(err) {
		t.Errorf("foreign key error misclassified: %v", err)
	}

	// UNIQUE violation on feeds.url.
	_, err = d.Exec(ctx, `INSERT INTO feeds (url, title) VALUES ('https://example.com/feed.xml', 'Dup')`)
	if err == nil || !db.IsUniqueViolation(err) {
		t.Errorf("duplicate feed error = %v, want unique violation", err)
	}

	checkCases := []struct {
		name  string
		query string
		args  []any
	}{
		{
			"feeds.kind",
			`INSERT INTO feeds (kind, url, title) VALUES ('pigeon', 'https://pigeon.example/feed', 'Pigeon')`,
			nil,
		},
		{
			"articles.extraction_status",
			`INSERT INTO articles (feed_id, guid, url, title, extraction_status, published_at)
			 VALUES (?, 'bad-status', 'https://example.com/bad-status', 'Bad', 'bogus', ?)`,
			[]any{feedID, db.Now()},
		},
		{
			"articles.is_read",
			`UPDATE articles SET is_read = 2 WHERE id = ?`,
			[]any{articleID},
		},
		{
			"feeds.paused",
			`UPDATE feeds SET paused = 2 WHERE id = ?`,
			[]any{feedID},
		},
		{
			"article_scores.is_dimmed",
			`INSERT INTO article_scores (article_id, is_dimmed) VALUES (?, 2)`,
			[]any{articleID},
		},
		{
			"topics.status",
			`INSERT INTO topics (slug, name, description, status) VALUES ('arch', 'Arch', 'desc', 'bogus')`,
			nil,
		},
		{
			"topics.source",
			`INSERT INTO topics (slug, name, description, source) VALUES ('manual-bad', 'M', 'desc', 'bogus')`,
			nil,
		},
	}
	for _, tc := range checkCases {
		_, err = d.Exec(ctx, tc.query, tc.args...)
		if err == nil {
			t.Errorf("%s accepted an invalid value", tc.name)
			continue
		}
		if !db.IsCheckViolation(err) {
			t.Errorf("%s error = %v, want check violation", tc.name, err)
		}
	}

	if db.IsUniqueViolation(nil) || db.IsForeignKeyViolation(nil) || db.IsCheckViolation(nil) {
		t.Error("nil error classified as a constraint violation")
	}
	if db.IsUniqueViolation(errors.New("plain error")) {
		t.Error("plain error classified as a constraint violation")
	}
}

func TestSchemaColumnInventory(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	d := db.NewTestDB(t)
	want := map[string][]string{
		"categories": {"id", "name", "freshrss_id", "created_at"},
		"feeds": {
			"id", "kind", "url", "title", "site_url", "description", "category_id",
			"freshrss_id", "etag", "last_modified", "poll_interval_sec", "next_poll_at",
			"last_polled_at", "last_error", "error_count", "paused", "unsubscribed_at",
		},
		"articles": {
			"id", "feed_id", "guid", "url", "canonical_url", "linked_urls", "title",
			"author", "content_html", "content_text", "extracted_html", "extracted_text",
			"extraction_status", "source_meta", "published_at", "fetched_at", "is_read",
			"read_at", "is_saved", "saved_at", "state_updated_at", "freshrss_id",
		},
		"article_links":           {"article_id", "url"},
		"article_embeddings":      {"article_id", "model", "dims", "embedding", "created_at"},
		"article_embedding_stats": {"model", "dims", "row_count", "max_rowid", "update_gen"},
		"story_clusters": {
			"id", "headline", "overview_md", "overview_html", "embedding_model",
			"centroid_dims", "centroid", "first_published_at", "last_published_at",
			"article_count", "distinct_feed_count", "overview_article_count",
			"overview_updated_at", "created_at", "updated_at",
		},
		"story_cluster_articles": {"cluster_id", "article_id", "match_score", "added_at"},
		"topics": {
			"id", "slug", "name", "description", "embedding_model", "centroid_dims",
			"centroid", "status", "created_at", "updated_at", "source", "prompt",
		},
		"article_topics": {"article_id", "topic_id", "confidence", "assigned_at"},
		"feedback":       {"id", "target_type", "target_id", "value", "created_at", "updated_at"},
		"article_scores": {"article_id", "affinity_score", "is_dimmed", "updated_at"},
		"jobs":           {"id", "kind", "dedupe_key", "payload", "status", "attempts", "run_after", "last_error", "created_at"},
		"editions":       {"id", "cadence", "title", "period_start", "period_end", "summary_md", "summary_html", "source_article_count", "created_at"},
		"edition_topic_briefs": {
			"id", "edition_id", "topic_id", "topic_name", "topic_slug", "topic_source",
			"sort_order", "summary_md", "summary_html", "cited_article_ids", "story_count",
			"created_at",
		},
		"previous_coverage_cache": {"target_type", "target_id", "embedding_model", "items_json", "generated_at"},
		"prompt_overrides":        {"key", "prompt", "updated_at"},
		"api_tokens":              {"id", "name", "token_prefix", "token_hash", "created_at", "last_used_at", "user_id"},
		"app_settings":            {"key", "value", "updated_at"},
		"users": {
			"id", "username", "display_name", "password_hash", "role",
			"session_version", "created_at", "updated_at",
		},
		"passkeys": {
			"id", "user_id", "name", "credential_id", "public_key",
			"attestation_type", "aaguid", "sign_count", "transports_json",
			"backup_eligible", "backup_state", "created_at", "last_used_at",
		},
		"webauthn_challenges": {
			"id", "kind", "user_id", "session_json", "expires_at", "created_at",
		},
		"device_auth_codes": {
			"id", "device_code_hash", "user_code", "client_name", "status",
			"approved_by_user_id", "poll_interval_sec", "last_polled_at",
			"expires_at", "created_at", "updated_at",
		},
	}

	for table, wantColumns := range want {
		rows, err := d.Query(ctx, `PRAGMA table_info(`+table+`)`)
		if err != nil {
			t.Fatalf("table_info(%s): %v", table, err)
		}
		got := map[string]bool{}
		for rows.Next() {
			var (
				cid        int
				name       string
				typ        string
				notNull    int
				defaultV   sql.NullString
				primaryKey int
			)
			if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultV, &primaryKey); err != nil {
				rows.Close()
				t.Fatalf("scan table_info(%s): %v", table, err)
			}
			got[name] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate table_info(%s): %v", table, err)
		}
		for _, column := range wantColumns {
			if !got[column] {
				t.Errorf("table %s missing column %s", table, column)
			}
		}
		if len(got) != len(wantColumns) {
			t.Errorf("table %s has %d columns, want %d (%v)", table, len(got), len(wantColumns), got)
		}
	}

	// Representative storage types: fixed width TEXT timestamps, INTEGER
	// booleans, and BLOB vectors.
	type columnType struct {
		table   string
		column  string
		typ     string
		notNull int
	}
	typeChecks := []columnType{
		{"articles", "published_at", "TEXT", 1},
		{"articles", "fetched_at", "TEXT", 1},
		{"articles", "is_read", "INTEGER", 1},
		{"articles", "linked_urls", "TEXT", 1},
		{"article_embeddings", "embedding", "BLOB", 1},
		{"story_clusters", "centroid", "BLOB", 0},
		{"topics", "centroid", "BLOB", 0},
		{"feeds", "paused", "INTEGER", 1},
		{"jobs", "payload", "TEXT", 1},
	}
	for _, check := range typeChecks {
		var (
			cid        int
			name       string
			typ        string
			notNull    int
			defaultV   sql.NullString
			primaryKey int
		)
		found := false
		rows, err := d.Query(ctx, `PRAGMA table_info(`+check.table+`)`)
		if err != nil {
			t.Fatalf("table_info(%s): %v", check.table, err)
		}
		for rows.Next() {
			if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultV, &primaryKey); err != nil {
				rows.Close()
				t.Fatalf("scan table_info(%s): %v", check.table, err)
			}
			if name != check.column {
				continue
			}
			found = true
			if typ != check.typ || notNull != check.notNull {
				t.Errorf("%s.%s = type %s notnull %d, want type %s notnull %d",
					check.table, check.column, typ, notNull, check.typ, check.notNull)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate table_info(%s): %v", check.table, err)
		}
		if !found {
			t.Errorf("%s.%s missing", check.table, check.column)
		}
	}
}

func TestCascadeAndSetNullForeignKeys(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	d := db.NewTestDB(t)

	var categoryID int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO categories (name) VALUES ('Tech') RETURNING id`).Scan(&categoryID); err != nil {
		t.Fatalf("insert category: %v", err)
	}
	var categoryFeedID int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (url, title, category_id) VALUES ('https://cat.example/feed', 'Cat Feed', ?) RETURNING id`,
		categoryID).Scan(&categoryFeedID); err != nil {
		t.Fatalf("insert categorized feed: %v", err)
	}

	feedID := insertFeed(t, ctx, d, "https://example.com/feed.xml", "Example")
	articleID := insertArticle(t, ctx, d, feedID, "cascade", "Cascade", db.Now())

	var topicID int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO topics (slug, name, description) VALUES ('topic', 'Topic', 'desc') RETURNING id`).Scan(&topicID); err != nil {
		t.Fatalf("insert topic: %v", err)
	}
	if _, err := d.Exec(ctx,
		`INSERT INTO article_topics (article_id, topic_id, confidence) VALUES (?, ?, 0.9)`,
		articleID, topicID); err != nil {
		t.Fatalf("insert article_topic: %v", err)
	}
	if _, err := d.Exec(ctx,
		`INSERT INTO article_embeddings (article_id, model, dims, embedding) VALUES (?, 'm', 1, ?)`,
		articleID, []byte{0, 0, 0, 0}); err != nil {
		t.Fatalf("insert embedding: %v", err)
	}
	if _, err := d.Exec(ctx,
		`INSERT INTO article_scores (article_id, affinity_score) VALUES (?, 1.5)`, articleID); err != nil {
		t.Fatalf("insert article score: %v", err)
	}
	if _, err := d.Exec(ctx,
		`UPDATE articles SET linked_urls = '["https://link.example/a"]' WHERE id = ?`, articleID); err != nil {
		t.Fatalf("set linked urls: %v", err)
	}

	var clusterID int64
	if err := d.WriteQueryRow(ctx, `
		INSERT INTO story_clusters (headline, first_published_at, last_published_at)
		VALUES ('Cluster', ?, ?) RETURNING id`, db.Now(), db.Now()).Scan(&clusterID); err != nil {
		t.Fatalf("insert cluster: %v", err)
	}
	if _, err := d.Exec(ctx,
		`INSERT INTO story_cluster_articles (cluster_id, article_id) VALUES (?, ?)`,
		clusterID, articleID); err != nil {
		t.Fatalf("insert cluster article: %v", err)
	}

	if _, err := d.Exec(ctx, `DELETE FROM feeds WHERE id = ?`, feedID); err != nil {
		t.Fatalf("delete feed: %v", err)
	}
	for _, check := range []struct {
		name  string
		query string
	}{
		{"articles", `SELECT count(*) FROM articles WHERE id = ?`},
		{"article_embeddings", `SELECT count(*) FROM article_embeddings WHERE article_id = ?`},
		{"article_topics", `SELECT count(*) FROM article_topics WHERE article_id = ?`},
		{"article_scores", `SELECT count(*) FROM article_scores WHERE article_id = ?`},
		{"article_links", `SELECT count(*) FROM article_links WHERE article_id = ?`},
		{"story_cluster_articles", `SELECT count(*) FROM story_cluster_articles WHERE article_id = ?`},
	} {
		if got := queryInt64(t, ctx, d, check.query, articleID); got != 0 {
			t.Errorf("%s rows after feed delete = %d, want 0", check.name, got)
		}
	}

	// ON DELETE SET NULL: deleting a category clears feeds.category_id.
	if _, err := d.Exec(ctx, `DELETE FROM categories WHERE id = ?`, categoryID); err != nil {
		t.Fatalf("delete category: %v", err)
	}
	var categoryIDValue *int64
	if err := d.QueryRow(ctx, `SELECT category_id FROM feeds WHERE id = ?`, categoryFeedID).Scan(&categoryIDValue); err != nil {
		t.Fatalf("read feed category: %v", err)
	}
	if categoryIDValue != nil {
		t.Errorf("feeds.category_id = %d after category delete, want NULL", *categoryIDValue)
	}

	// ON DELETE CASCADE: deleting a topic removes article_topics; deleting a
	// cluster removes cluster memberships.
	otherFeedID := insertFeed(t, ctx, d, "https://example.com/other.xml", "Other")
	otherArticleID := insertArticle(t, ctx, d, otherFeedID, "other", "Other", db.Now())
	if _, err := d.Exec(ctx,
		`INSERT INTO article_topics (article_id, topic_id, confidence) VALUES (?, ?, 0.5)`,
		otherArticleID, topicID); err != nil {
		t.Fatalf("insert second article_topic: %v", err)
	}
	if _, err := d.Exec(ctx, `DELETE FROM topics WHERE id = ?`, topicID); err != nil {
		t.Fatalf("delete topic: %v", err)
	}
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM article_topics WHERE topic_id = ?`, topicID); got != 0 {
		t.Errorf("article_topics after topic delete = %d, want 0", got)
	}
	if _, err := d.Exec(ctx, `DELETE FROM story_clusters WHERE id = ?`, clusterID); err != nil {
		t.Fatalf("delete cluster: %v", err)
	}
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM story_cluster_articles WHERE cluster_id = ?`, clusterID); got != 0 {
		t.Errorf("story_cluster_articles after cluster delete = %d, want 0", got)
	}
}

func TestArticleLinksTriggers(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	d := db.NewTestDB(t)
	feedID := insertFeed(t, ctx, d, "https://example.com/feed.xml", "Example")

	var articleID int64
	if err := d.WriteQueryRow(ctx, `
		INSERT INTO articles (feed_id, guid, url, title, published_at, linked_urls)
		VALUES (?, 'links', 'https://example.com/links', 'Links', ?,
		        '["https://a.example/x", "https://b.example/y", "https://a.example/x"]')
		RETURNING id`, feedID, db.Now()).Scan(&articleID); err != nil {
		t.Fatalf("insert article: %v", err)
	}

	rows, err := d.Query(ctx, `SELECT url FROM article_links WHERE article_id = ? ORDER BY url`, articleID)
	if err != nil {
		t.Fatalf("query article_links: %v", err)
	}
	var urls []string
	for rows.Next() {
		var url string
		if err := rows.Scan(&url); err != nil {
			rows.Close()
			t.Fatalf("scan article link: %v", err)
		}
		urls = append(urls, url)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate article links: %v", err)
	}
	if len(urls) != 2 || urls[0] != "https://a.example/x" || urls[1] != "https://b.example/y" {
		t.Fatalf("article_links after insert = %v, want the two distinct URLs", urls)
	}

	// Update replaces the link set.
	if _, err := d.Exec(ctx,
		`UPDATE articles SET linked_urls = '["https://c.example/z"]' WHERE id = ?`, articleID); err != nil {
		t.Fatalf("update linked_urls: %v", err)
	}
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM article_links WHERE article_id = ?`, articleID); got != 1 {
		t.Errorf("article_links after update = %d, want 1", got)
	}
	if got := queryInt64(t, ctx, d,
		`SELECT count(*) FROM article_links WHERE article_id = ? AND url = 'https://c.example/z'`, articleID); got != 1 {
		t.Errorf("updated URL missing from article_links")
	}

	// A non-linked_urls update leaves the links intact.
	if _, err := d.Exec(ctx, `UPDATE articles SET title = 'Changed' WHERE id = ?`, articleID); err != nil {
		t.Fatalf("update title: %v", err)
	}
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM article_links WHERE article_id = ?`, articleID); got != 1 {
		t.Errorf("article_links after title update = %d, want 1", got)
	}

	// Clearing linked_urls removes all links.
	if _, err := d.Exec(ctx, `UPDATE articles SET linked_urls = '[]' WHERE id = ?`, articleID); err != nil {
		t.Fatalf("clear linked_urls: %v", err)
	}
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM article_links WHERE article_id = ?`, articleID); got != 0 {
		t.Errorf("article_links after clearing linked_urls = %d, want 0", got)
	}
	if _, err := d.Exec(ctx,
		`UPDATE articles SET linked_urls = '["https://c.example/z"]' WHERE id = ?`, articleID); err != nil {
		t.Fatalf("restore linked_urls: %v", err)
	}

	// Deleting the article cascades to links.
	if _, err := d.Exec(ctx, `DELETE FROM articles WHERE id = ?`, articleID); err != nil {
		t.Fatalf("delete article: %v", err)
	}
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM article_links WHERE article_id = ?`, articleID); got != 0 {
		t.Errorf("article_links after article delete = %d, want 0", got)
	}
}

func TestArticleEmbeddingStatsTriggers(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	d := db.NewTestDB(t)
	feedID := insertFeed(t, ctx, d, "https://example.com/feed.xml", "Example")
	articleA := insertArticle(t, ctx, d, feedID, "stats-a", "Stats A", db.Now())
	articleB := insertArticle(t, ctx, d, feedID, "stats-b", "Stats B", db.Now())

	stats := func(dims int) (count, maxRowID, gen int64) {
		t.Helper()
		if err := d.QueryRow(ctx, `
			SELECT row_count, max_rowid, update_gen
			FROM article_embedding_stats WHERE model = 'stats-model' AND dims = ?`, dims).
			Scan(&count, &maxRowID, &gen); err != nil {
			t.Fatalf("read stats for dims %d: %v", dims, err)
		}
		return count, maxRowID, gen
	}

	blob2 := db.EncodeVector([]float32{1, 0})
	blob4 := db.EncodeVector([]float32{1, 0, 0, 0})
	if _, err := d.Exec(ctx, `
		INSERT INTO article_embeddings (article_id, model, dims, embedding)
		VALUES (?, 'stats-model', 2, ?)`, articleA, blob2); err != nil {
		t.Fatalf("insert embedding A: %v", err)
	}
	var rowA int64
	if err := d.QueryRow(ctx, `
		SELECT rowid FROM article_embeddings WHERE article_id = ? AND model = 'stats-model'`,
		articleA).Scan(&rowA); err != nil {
		t.Fatalf("read rowid A: %v", err)
	}
	count, maxRowID, gen := stats(2)
	if count != 1 || maxRowID != rowA || gen != 0 {
		t.Errorf("stats after first insert = (%d, %d, %d), want (1, %d, 0)", count, maxRowID, gen, rowA)
	}

	if _, err := d.Exec(ctx, `
		INSERT INTO article_embeddings (article_id, model, dims, embedding)
		VALUES (?, 'stats-model', 2, ?)`, articleB, blob2); err != nil {
		t.Fatalf("insert embedding B: %v", err)
	}
	var rowB int64
	if err := d.QueryRow(ctx, `
		SELECT rowid FROM article_embeddings WHERE article_id = ? AND model = 'stats-model'`,
		articleB).Scan(&rowB); err != nil {
		t.Fatalf("read rowid B: %v", err)
	}
	count, maxRowID, gen = stats(2)
	if count != 2 || maxRowID != rowB || gen != 0 {
		t.Errorf("stats after second insert = (%d, %d, %d), want (2, %d, 0)", count, maxRowID, gen, rowB)
	}

	// An in-place update moves update_gen but leaves count and max_rowid alone.
	if _, err := d.Exec(ctx, `
		UPDATE article_embeddings SET embedding = ?
		WHERE article_id = ? AND model = 'stats-model'`, blob2, articleA); err != nil {
		t.Fatalf("update embedding A: %v", err)
	}
	count, maxRowID, gen = stats(2)
	if count != 2 || maxRowID != rowB || gen != 1 {
		t.Errorf("stats after in-place update = (%d, %d, %d), want (2, %d, 1)", count, maxRowID, gen, rowB)
	}

	// Moving a row to another dimensions bucket decrements the old bucket and
	// creates or increments the new one, bumping both update generations.
	if _, err := d.Exec(ctx, `
		UPDATE article_embeddings SET dims = 4, embedding = ?
		WHERE article_id = ? AND model = 'stats-model'`, blob4, articleA); err != nil {
		t.Fatalf("move embedding A to 4 dims: %v", err)
	}
	count, _, gen = stats(2)
	if count != 1 || gen != 2 {
		t.Errorf("dims 2 stats after move = (%d, %d, ...), want (1, 2, ...)", count, gen)
	}
	count, maxRowID, gen = stats(4)
	if count != 1 || maxRowID != rowA || gen != 1 {
		t.Errorf("dims 4 stats after move = (%d, %d, %d), want (1, %d, 1)", count, maxRowID, gen, rowA)
	}

	// Deleting the last row of a bucket zeroes its count and bumps update_gen.
	if _, err := d.Exec(ctx, `
		DELETE FROM article_embeddings WHERE article_id = ? AND model = 'stats-model'`,
		articleB); err != nil {
		t.Fatalf("delete embedding B: %v", err)
	}
	count, maxRowID, gen = stats(2)
	if count != 0 || maxRowID != rowB || gen != 3 {
		t.Errorf("dims 2 stats after delete = (%d, %d, %d), want (0, %d, 3)", count, maxRowID, gen, rowB)
	}
}

func TestFTS5InsertUpdateDeleteAndNonTextUpdate(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	d := db.NewTestDB(t)
	feedID := insertFeed(t, ctx, d, "https://example.com/feed.xml", "Example")

	var articleID int64
	if err := d.WriteQueryRow(ctx, `
		INSERT INTO articles (feed_id, guid, url, title, content_text, extracted_text, published_at)
		VALUES (?, 'fts', 'https://example.com/fts', 'Postgres 18 arrives',
		        'vector search ships HNSW by default', 'readability extraction body', ?)
		RETURNING id`, feedID, db.Now()).Scan(&articleID); err != nil {
		t.Fatalf("insert article: %v", err)
	}

	for _, term := range []string{"arrives", "HNSW", "readability"} {
		formatted := db.FormatFTSQuery(term)
		got := queryInt64(t, ctx, d,
			`SELECT count(*) FROM articles_fts WHERE articles_fts MATCH ?`, formatted)
		if got != 1 {
			t.Errorf("FTS match %q = %d rows, want 1", term, got)
		}
	}

	// Updating extracted_text regenerates the FTS row.
	if _, err := d.Exec(ctx, `UPDATE articles SET extracted_text = 'hydration words' WHERE id = ?`, articleID); err != nil {
		t.Fatalf("update extracted_text: %v", err)
	}
	if got := queryInt64(t, ctx, d,
		`SELECT count(*) FROM articles_fts WHERE articles_fts MATCH ?`, db.FormatFTSQuery("hydration")); got != 1 {
		t.Errorf("FTS match hydration after update = %d, want 1", got)
	}
	if got := queryInt64(t, ctx, d,
		`SELECT count(*) FROM articles_fts WHERE articles_fts MATCH ?`, db.FormatFTSQuery("readability")); got != 0 {
		t.Errorf("FTS match old extracted text = %d after update, want 0", got)
	}

	// Updating a non-indexed column must not disturb FTS.
	if _, err := d.Exec(ctx, `UPDATE articles SET is_read = 1 WHERE id = ?`, articleID); err != nil {
		t.Fatalf("update is_read: %v", err)
	}
	if got := queryInt64(t, ctx, d,
		`SELECT count(*) FROM articles_fts WHERE articles_fts MATCH ?`, db.FormatFTSQuery("arrives")); got != 1 {
		t.Errorf("FTS match after is_read update = %d, want 1", got)
	}

	// Updating the title replaces the old tokens.
	if _, err := d.Exec(ctx, `UPDATE articles SET title = 'SQLite takes over' WHERE id = ?`, articleID); err != nil {
		t.Fatalf("update title: %v", err)
	}
	if got := queryInt64(t, ctx, d,
		`SELECT count(*) FROM articles_fts WHERE articles_fts MATCH ?`, db.FormatFTSQuery("SQLite")); got != 1 {
		t.Errorf("FTS match SQLite after title update = %d, want 1", got)
	}
	if got := queryInt64(t, ctx, d,
		`SELECT count(*) FROM articles_fts WHERE articles_fts MATCH ?`, db.FormatFTSQuery("Postgres")); got != 0 {
		t.Errorf("FTS match old title = %d after update, want 0", got)
	}

	// The external-content index stays consistent with articles.
	if _, err := d.Exec(ctx, `INSERT INTO articles_fts (articles_fts) VALUES ('integrity-check')`); err != nil {
		t.Fatalf("FTS integrity-check before delete: %v", err)
	}

	if _, err := d.Exec(ctx, `DELETE FROM articles WHERE id = ?`, articleID); err != nil {
		t.Fatalf("delete article: %v", err)
	}
	if got := queryInt64(t, ctx, d,
		`SELECT count(*) FROM articles_fts WHERE articles_fts MATCH ?`, db.FormatFTSQuery("SQLite")); got != 0 {
		t.Errorf("FTS match after delete = %d, want 0", got)
	}
	if _, err := d.Exec(ctx, `INSERT INTO articles_fts (articles_fts) VALUES ('integrity-check')`); err != nil {
		t.Fatalf("FTS integrity-check after delete: %v", err)
	}

	// NULL content columns exercise coalesce in the FTS triggers.
	var nullArticleID int64
	if err := d.WriteQueryRow(ctx, `
		INSERT INTO articles (feed_id, guid, url, title, published_at)
		VALUES (?, 'fts-null', 'https://example.com/fts-null', 'Null body article', ?)
		RETURNING id`, feedID, db.Now()).Scan(&nullArticleID); err != nil {
		t.Fatalf("insert NULL-text article: %v", err)
	}
	if got := queryInt64(t, ctx, d,
		`SELECT count(*) FROM articles_fts WHERE articles_fts MATCH ?`, db.FormatFTSQuery("Null")); got != 1 {
		t.Errorf("FTS match title with NULL text columns = %d, want 1", got)
	}
	if _, err := d.Exec(ctx,
		`UPDATE articles SET extracted_text = 'hydration words' WHERE id = ?`, nullArticleID); err != nil {
		t.Fatalf("hydrate NULL-text article: %v", err)
	}
	if got := queryInt64(t, ctx, d,
		`SELECT count(*) FROM articles_fts WHERE articles_fts MATCH ?`, db.FormatFTSQuery("hydration")); got != 1 {
		t.Errorf("FTS match hydration after NULL->text update = %d, want 1", got)
	}
	if _, err := d.Exec(ctx,
		`UPDATE articles SET extracted_text = NULL WHERE id = ?`, nullArticleID); err != nil {
		t.Fatalf("clear extracted_text: %v", err)
	}
	if got := queryInt64(t, ctx, d,
		`SELECT count(*) FROM articles_fts WHERE articles_fts MATCH ?`, db.FormatFTSQuery("hydration")); got != 0 {
		t.Errorf("FTS match hydration after text->NULL update = %d, want 0", got)
	}
	if _, err := d.Exec(ctx, `DELETE FROM articles WHERE id = ?`, nullArticleID); err != nil {
		t.Fatalf("delete NULL-text article: %v", err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO articles_fts (articles_fts) VALUES ('integrity-check')`); err != nil {
		t.Fatalf("FTS integrity-check after NULL-text delete: %v", err)
	}
}

func TestFixedWidthTimestampsSortChronologically(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	d := db.NewTestDB(t)
	feedID := insertFeed(t, ctx, d, "https://example.com/feed.xml", "Example")

	base := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	times := []time.Time{
		base.Add(1 * time.Nanosecond),
		base.Add(999 * time.Nanosecond),
		base.Add(1 * time.Microsecond),
		base.Add(999999999 * time.Nanosecond),
		base.Add(1500 * time.Millisecond),
	}
	for i, ts := range times {
		if len(db.FormatTime(ts)) != 30 {
			t.Fatalf("FormatTime(%v) length = %d, want 30", ts, len(db.FormatTime(ts)))
		}
		insertArticle(t, ctx, d, feedID, fmt.Sprintf("time-%d", i), fmt.Sprintf("Time %d", i), db.FormatTime(ts))
	}

	rows, err := d.Query(ctx, `SELECT id, published_at FROM articles ORDER BY published_at`)
	if err != nil {
		t.Fatalf("query ordered articles: %v", err)
	}
	var ordered []time.Time
	for rows.Next() {
		var id int64
		var published time.Time
		if err := rows.Scan(&id, db.ScanTime(&published)); err != nil {
			rows.Close()
			t.Fatalf("scan timestamp: %v", err)
		}
		ordered = append(ordered, published)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate timestamps: %v", err)
	}
	if len(ordered) != len(times) {
		t.Fatalf("ordered timestamps = %d, want %d", len(ordered), len(times))
	}
	for i := range times {
		if !ordered[i].Equal(times[i]) {
			t.Errorf("timestamp %d = %v, want %v", i, ordered[i], times[i])
		}
	}

	// SQLite's default timestamp format round-trips through ParseTime.
	defaultTimestamp := queryString(t, ctx, d, `SELECT fetched_at FROM articles LIMIT 1`)
	if len(defaultTimestamp) != 30 {
		t.Errorf("default timestamp %q length = %d, want 30", defaultTimestamp, len(defaultTimestamp))
	}
	if _, err := db.ParseTime(defaultTimestamp); err != nil {
		t.Errorf("ParseTime(default timestamp %q): %v", defaultTimestamp, err)
	}
}

func TestTxCommitRollbackAndPrepare(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	d := db.NewTestDB(t)
	feedID := insertFeed(t, ctx, d, "https://example.com/feed.xml", "Example")

	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO articles (feed_id, guid, url, title, published_at)
		VALUES (?, 'tx-1', 'https://example.com/tx-1', 'Tx 1', ?)`,
		feedID, db.Now()); err != nil {
		t.Fatalf("tx insert: %v", err)
	}
	// The read pool must not see uncommitted rows.
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM articles`); got != 0 {
		t.Errorf("read pool sees %d uncommitted rows, want 0", got)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Errorf("Rollback after Commit = %v, want nil", err)
	}
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM articles`); got != 1 {
		t.Errorf("article count after commit = %d, want 1", got)
	}

	tx, err = d.Begin(ctx)
	if err != nil {
		t.Fatalf("second Begin: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO articles (feed_id, guid, url, title, published_at)
		VALUES (?, 'tx-2', 'https://example.com/tx-2', 'Tx 2', ?)`,
		feedID, db.Now()); err != nil {
		t.Fatalf("tx insert 2: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM articles`); got != 1 {
		t.Errorf("article count after rollback = %d, want 1", got)
	}

	// RETURNING through the transaction and a prepared statement both work.
	tx, err = d.Begin(ctx)
	if err != nil {
		t.Fatalf("third Begin: %v", err)
	}
	var articleID int64
	if err := tx.WriteQueryRow(ctx, `
		INSERT INTO articles (feed_id, guid, url, title, published_at)
		VALUES (?, 'tx-3', 'https://example.com/tx-3', 'Tx 3', ?) RETURNING id`,
		feedID, db.Now()).Scan(&articleID); err != nil {
		t.Fatalf("tx RETURNING insert: %v", err)
	}
	stmt, err := tx.Prepare(ctx, `UPDATE articles SET is_read = 1 WHERE id = ?`)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if _, err := stmt.ExecContext(ctx, articleID); err != nil {
		t.Fatalf("prepared exec: %v", err)
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatalf("third Commit: %v", err)
	}
	if got := queryInt64(t, ctx, d, `SELECT is_read FROM articles WHERE id = ?`, articleID); got != 1 {
		t.Errorf("prepared update is_read = %d, want 1", got)
	}
}

func TestDualPoolWALConcurrency(t *testing.T) {
	ctx, cancel := testContext(t)
	defer cancel()

	d := db.NewTestDB(t)
	feedID := insertFeed(t, ctx, d, "https://example.com/feed.xml", "Example")

	// Deterministic snapshot check: a WAL reader sees the pre-transaction
	// count while the write transaction is open.
	before := queryInt64(t, ctx, d, `SELECT count(*) FROM articles`)
	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO articles (feed_id, guid, url, title, published_at)
		VALUES (?, 'held', 'https://example.com/held', 'Held', ?)`,
		feedID, db.Now()); err != nil {
		t.Fatalf("held insert: %v", err)
	}
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM articles`); got != before {
		t.Errorf("reader during write tx sees %d rows, want %d", got, before)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("held Commit: %v", err)
	}
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM articles`); got != before+1 {
		t.Errorf("reader after commit sees %d rows, want %d", got, before+1)
	}

	const writers = 4
	const perWriter = 20
	const readers = 4
	const readsPerReader = 30

	var wg sync.WaitGroup
	errCh := make(chan error, writers+readers)

	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				guid := fmt.Sprintf("w%d-%d", w, i)
				if _, err := d.Exec(ctx, `
					INSERT INTO articles (feed_id, guid, url, title, published_at)
					VALUES (?, ?, ?, ?, ?)`,
					feedID, guid, "https://example.com/"+guid, guid, db.Now()); err != nil {
					errCh <- fmt.Errorf("writer %d insert %d: %w", w, i, err)
					return
				}
			}
		}(w)
	}
	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func(r int) {
			defer wg.Done()
			for i := 0; i < readsPerReader; i++ {
				var count int64
				if err := d.QueryRow(ctx, `SELECT count(*) FROM articles`).Scan(&count); err != nil {
					errCh <- fmt.Errorf("reader %d query %d: %w", r, i, err)
					return
				}
				var title string
				if err := d.QueryRow(ctx,
					`SELECT title FROM articles ORDER BY id LIMIT 1`).Scan(&title); err != nil {
					errCh <- fmt.Errorf("reader %d title query %d: %w", r, i, err)
					return
				}
			}
		}(r)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent database error: %v", err)
		}
	}

	want := before + 1 + writers*perWriter
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM articles`); got != want {
		t.Errorf("article count after concurrent writers = %d, want %d", got, want)
	}
	if got := queryInt64(t, ctx, d, `SELECT count(*) FROM articles WHERE is_read = 0`); got != want {
		t.Errorf("unread count = %d, want %d", got, want)
	}
}
