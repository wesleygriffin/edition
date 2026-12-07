package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"

	"github.com/obra/edition/internal/db"
)

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantPG     string
		wantSQLite string
		wantBatch  int
		wantOver   bool
		wantErr    bool
	}{
		{
			name:       "defaults",
			args:       []string{"--pg", "postgres://localhost/edition", "--sqlite", "out.db"},
			wantPG:     "postgres://localhost/edition",
			wantSQLite: "out.db",
			wantBatch:  defaultBatchSize,
		},
		{
			name:       "custom",
			args:       []string{"--pg=postgres://p/db", "--sqlite=target.db", "--batch-size", "50", "--overwrite"},
			wantPG:     "postgres://p/db",
			wantSQLite: "target.db",
			wantBatch:  50,
			wantOver:   true,
		},
		{name: "missing pg", args: []string{"--sqlite", "out.db"}, wantErr: true},
		{name: "missing sqlite", args: []string{"--pg", "postgres://p/db"}, wantErr: true},
		{name: "blank pg", args: []string{"--pg", "  ", "--sqlite", "out.db"}, wantErr: true},
		{name: "zero batch", args: []string{"--pg", "p", "--sqlite", "out.db", "--batch-size", "0"}, wantErr: true},
		{name: "negative batch", args: []string{"--pg", "p", "--sqlite", "out.db", "--batch-size", "-1"}, wantErr: true},
		{name: "unknown flag", args: []string{"--pg", "p", "--sqlite", "out.db", "--nope"}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			pg, sqlitePath, opts, err := parseArgs(tc.args, &stderr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseArgs(%v) = nil error, want usage error", tc.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseArgs(%v): %v\nstderr: %s", tc.args, err, stderr.String())
			}
			if pg != tc.wantPG || sqlitePath != tc.wantSQLite || opts.BatchSize != tc.wantBatch || opts.Overwrite != tc.wantOver {
				t.Fatalf("parseArgs(%v) = (%q, %q, batch=%d, overwrite=%v), want (%q, %q, batch=%d, overwrite=%v)",
					tc.args, pg, sqlitePath, opts.BatchSize, opts.Overwrite,
					tc.wantPG, tc.wantSQLite, tc.wantBatch, tc.wantOver)
			}
		})
	}
}

func TestMigrateRefusesExistingTarget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.db")
	original := []byte("this file must not be touched")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatalf("write existing target: %v", err)
	}

	_, err := Migrate(context.Background(),
		"postgres://127.0.0.1:1/edition_test?sslmode=disable&connect_timeout=1",
		path,
		Options{BatchSize: 10, Progress: io.Discard, Summary: io.Discard})
	if !errors.Is(err, ErrTargetExists) {
		t.Fatalf("Migrate error = %v, want ErrTargetExists", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read preserved target: %v", err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("existing target was modified without --overwrite: got %q", got)
	}
}

func TestTargetExistsAndRemoveSQLiteFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "target.db")

	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if err := os.WriteFile(path+suffix, []byte("x"), 0o600); err != nil {
			t.Fatalf("write %s: %v", suffix, err)
		}
	}
	present, err := targetExists(path)
	if err != nil || !present {
		t.Fatalf("targetExists = (%v, %v), want (true, nil)", present, err)
	}
	if err := removeSQLiteFiles(path); err != nil {
		t.Fatalf("removeSQLiteFiles: %v", err)
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if _, err := os.Stat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s still exists (err=%v)", path+suffix, err)
		}
	}
	present, err = targetExists(path)
	if err != nil || present {
		t.Fatalf("targetExists after removal = (%v, %v), want (false, nil)", present, err)
	}
}

func TestConvertColumn(t *testing.T) {
	ts := time.Date(2025, 3, 4, 7, 6, 7, 123456000, time.FixedZone("CET", 2*3600))
	vec := []float32{1, -0.5, 0.25}

	tests := []struct {
		name    string
		table   string
		column  string
		value   any
		dims    sql.NullInt64
		want    any
		wantErr bool
	}{
		{name: "timestamp", column: "created_at", value: ts, want: db.FormatTime(ts)},
		{name: "period_start", column: "period_start", value: ts, want: db.FormatTime(ts)},
		{name: "run_after", column: "run_after", value: ts, want: db.FormatTime(ts)},
		{name: "last_modified stays text", column: "last_modified", value: "Wed, 21 Oct 2015 07:28:00 GMT", want: "Wed, 21 Oct 2015 07:28:00 GMT"},
		{name: "nullable timestamp nil", column: "read_at", value: nil, want: nil},
		{name: "bool true", column: "is_read", value: true, want: 1},
		{name: "bool false", column: "paused", value: false, want: 0},
		{name: "nullable bool nil", column: "is_dimmed", value: nil, want: nil},
		{name: "job running resets", table: "jobs", column: "status", value: "running", want: "pending"},
		{name: "other job status kept", table: "jobs", column: "status", value: "failed", want: "failed"},
		{name: "topic status kept", table: "topics", column: "status", value: "active", want: "active"},
		{name: "linked urls", column: "linked_urls", value: []any{"https://a.example", "https://b.example"}, want: `["https://a.example","https://b.example"]`},
		{name: "linked urls empty", column: "linked_urls", value: []any{}, want: `[]`},
		{name: "linked urls skip null element", column: "linked_urls", value: []any{"https://a.example", nil, "https://b.example"}, want: `["https://a.example","https://b.example"]`},
		{name: "cited ids", column: "cited_article_ids", value: []any{int64(10), int64(20)}, want: `[10,20]`},
		{name: "cited ids empty", column: "cited_article_ids", value: []any{}, want: `[]`},
		{name: "cited ids skip null element", column: "cited_article_ids", value: []any{int64(10), nil, int64(20)}, want: `[10,20]`},
		{name: "json text passthrough", column: "source_meta", value: `{"lang": "en"}`, want: `{"lang": "en"}`},
		{
			name: "embedding", column: "embedding", value: "[1,-0.5,0.25]",
			dims: sql.NullInt64{Int64: 3, Valid: true}, want: db.EncodeVector(vec),
		},
		{
			name: "embedding dims mismatch", column: "embedding", value: "[1,0]",
			dims: sql.NullInt64{Int64: 3, Valid: true}, wantErr: true,
		},
		{
			name: "embedding missing dims", column: "embedding", value: "[1,0,0]", wantErr: true,
		},
		{
			name: "centroid", column: "centroid", value: "[0.5,-0.25,0.125]",
			dims: sql.NullInt64{Int64: 3, Valid: true}, want: db.EncodeVector([]float32{0.5, -0.25, 0.125}),
		},
		{
			name: "centroid without dims", column: "centroid", value: "[0.5,-0.25,0.125]",
			want: db.EncodeVector([]float32{0.5, -0.25, 0.125}),
		},
		{
			name: "centroid dims mismatch", column: "centroid", value: "[0.5]",
			dims: sql.NullInt64{Int64: 3, Valid: true}, wantErr: true,
		},
		{name: "malformed vector", column: "embedding", value: "not-a-vector", dims: sql.NullInt64{Int64: 3, Valid: true}, wantErr: true},
		{name: "integer passthrough", column: "article_count", value: int32(12), want: int32(12)},
		{name: "string passthrough", column: "title", value: "hi", want: "hi"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := convertColumn(tc.table, tc.column, tc.value, tc.dims)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("convertColumn(%q, %q, %v) = %v, want error", tc.table, tc.column, tc.value, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("convertColumn(%q, %q): %v", tc.table, tc.column, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("convertColumn(%q, %q, %v) = %#v, want %#v", tc.table, tc.column, tc.value, got, tc.want)
			}
		})
	}
}

func TestDropAndRestoreTriggers(t *testing.T) {
	ctx := context.Background()
	d := db.NewTestDB(t)

	before, err := readTriggers(ctx, d)
	if err != nil {
		t.Fatalf("readTriggers before: %v", err)
	}
	if len(before) == 0 {
		t.Fatal("canonical schema has no triggers")
	}

	dropped, err := dropTriggers(ctx, d)
	if err != nil {
		t.Fatalf("dropTriggers: %v", err)
	}
	if len(dropped) != len(before) {
		t.Fatalf("dropTriggers saved %d triggers, want %d", len(dropped), len(before))
	}
	after, err := readTriggers(ctx, d)
	if err != nil {
		t.Fatalf("readTriggers after drop: %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("triggers remain after drop: %v", after)
	}

	if err := restoreTriggers(ctx, d, dropped); err != nil {
		t.Fatalf("restoreTriggers: %v", err)
	}
	restored, err := readTriggers(ctx, d)
	if err != nil {
		t.Fatalf("readTriggers after restore: %v", err)
	}
	if !reflect.DeepEqual(restored, dropped) {
		t.Fatalf("restored triggers differ:\ngot  %v\nwant %v", restored, dropped)
	}

	// The link trigger must actually be live again.
	if _, err := d.Exec(ctx, `INSERT INTO feeds (id, url, title) VALUES (10, 'https://feed.example', 'Feed')`); err != nil {
		t.Fatalf("insert feed: %v", err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO articles (id, feed_id, guid, url, title, linked_urls, published_at)
		VALUES (1, 10, 'g', 'https://article.example', 'Title', '["https://link.example"]', ?)`, db.Now()); err != nil {
		t.Fatalf("insert article: %v", err)
	}
	var links int64
	if err := d.QueryRow(ctx, `SELECT count(*) FROM article_links WHERE article_id = 1 AND url = 'https://link.example'`).Scan(&links); err != nil {
		t.Fatalf("count article_links: %v", err)
	}
	if links != 1 {
		t.Fatalf("restored link trigger inserted %d links, want 1", links)
	}
}

// derivedSQLiteTables are rebuilt from copied rows or are SQLite
// bookkeeping, so copySpecs must not copy them.
var derivedSQLiteTables = map[string]bool{
	"article_links":           true, // rebuilt from articles.linked_urls
	"article_embedding_stats": true, // rebuilt from article_embeddings
	"schema_migrations":       true, // migration bookkeeping
	"prompt_overrides":        true, // SQLite-only settings; Postgres has no source rows
	"api_tokens":              true, // SQLite-only API tokens; Postgres has no source rows
	"app_settings":            true, // SQLite-only settings; Postgres has no source rows
	"users":                   true, // SQLite-only accounts; Postgres has no source rows
	"passkeys":                true, // SQLite-only credentials; Postgres has no source rows
	"webauthn_challenges":     true, // ephemeral WebAuthn state; Postgres has no source rows
	"device_auth_codes":       true, // ephemeral device codes; Postgres has no source rows
}

// sqliteOnlyColumns are columns the SQLite schema adds for local behavior and
// that Postgres has no source column for, so copySpecs must not copy them.
var sqliteOnlyColumns = map[string]map[string]bool{
	"feeds": {"unsubscribed_at": true}, // soft-unsubscribe state
}

// sqliteUserTables lists the real user tables in the canonical SQLite schema,
// excluding SQLite internals, FTS tables and their shadow tables, and derived
// tables.
func sqliteUserTables(t *testing.T, ctx context.Context, d *db.DB) []string {
	t.Helper()
	rows, err := d.Query(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if err != nil {
		t.Fatalf("list sqlite tables: %v", err)
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan sqlite table name: %v", err)
		}
		if strings.HasPrefix(name, "sqlite_") || strings.HasPrefix(name, "articles_fts") ||
			derivedSQLiteTables[name] {
			continue
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate sqlite tables: %v", err)
	}
	return tables
}

// sqliteTableColumns returns the column names of table.
func sqliteTableColumns(t *testing.T, ctx context.Context, d *db.DB, table string) map[string]bool {
	t.Helper()
	rows, err := d.Query(ctx, `PRAGMA table_info(`+quoteIdentifier(table)+`)`)
	if err != nil {
		t.Fatalf("table_info %s: %v", table, err)
	}
	defer rows.Close()
	columns := make(map[string]bool)
	for rows.Next() {
		var (
			cid          int
			name         string
			columnType   string
			notNull      int
			defaultValue sql.NullString
			pk           int
		)
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			t.Fatalf("scan table_info %s: %v", table, err)
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate table_info %s: %v", table, err)
	}
	return columns
}

// TestCopySpecsMatchSQLiteSchema proves copySpecs covers exactly the real user
// tables in the canonical SQLite schema and names every one of their columns.
// A schema change that adds or removes a copied table or column fails here
// instead of silently dropping data during a migration. It needs no Postgres.
func TestCopySpecsMatchSQLiteSchema(t *testing.T) {
	ctx := context.Background()
	d := db.NewTestDB(t)

	userTables := sqliteUserTables(t, ctx, d)
	userTableSet := make(map[string]bool, len(userTables))
	for _, table := range userTables {
		userTableSet[table] = true
	}

	specs := copySpecs()
	// Ignore rules and their match index are local to the SQLite fork.
	covered := map[string]bool{"ignore_rules": true, "ignored_articles": true}
	for _, spec := range specs {
		if covered[spec.table] {
			t.Errorf("copySpecs lists table %s twice", spec.table)
		}
		covered[spec.table] = true
		if !userTableSet[spec.table] {
			t.Errorf("copySpecs table %s does not exist in the SQLite schema", spec.table)
			continue
		}

		sqliteColumns := sqliteTableColumns(t, ctx, d, spec.table)
		specColumns := make(map[string]bool, len(spec.columns))
		for _, column := range spec.columns {
			name := columnName(column)
			if !sqliteColumns[name] {
				t.Errorf("copySpecs column %s.%s does not exist in the SQLite schema", spec.table, name)
			}
			specColumns[name] = true
		}
		for name := range sqliteColumns {
			if sqliteOnlyColumns[spec.table][name] {
				continue
			}
			if !specColumns[name] {
				t.Errorf("SQLite column %s.%s is not copied by copySpecs", spec.table, name)
			}
		}
	}

	for _, table := range userTables {
		if !covered[table] {
			t.Errorf("SQLite table %s is not covered by copySpecs", table)
		}
	}
}

// TestVerifySequences proves the migration rejects an AUTOINCREMENT counter
// that trails the largest stored id, which would let the next insert collide.
func TestVerifySequences(t *testing.T) {
	ctx := context.Background()
	d := db.NewTestDB(t)

	if err := verifySequences(ctx, d); err != nil {
		t.Fatalf("verifySequences on an empty schema: %v", err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO categories (id, name) VALUES (7, 'Seven')`); err != nil {
		t.Fatalf("insert category 7: %v", err)
	}
	if err := verifySequences(ctx, d); err != nil {
		t.Fatalf("verifySequences after a fresh insert: %v", err)
	}
	if _, err := d.Exec(ctx, `UPDATE sqlite_sequence SET seq = 3 WHERE name = 'categories'`); err != nil {
		t.Fatalf("rewind sqlite_sequence: %v", err)
	}
	if err := verifySequences(ctx, d); err == nil {
		t.Fatal("verifySequences accepted sqlite_sequence 3 behind MAX(id) 7")
	}
}

// TestFailedFillRemovesPartialTarget proves a failure after the target SQLite
// file is created closes it and deletes the partial database and every
// sidecar, so no trigger-less artifact survives a failed migration.
func TestFailedFillRemovesPartialTarget(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "partial.db")
	failure := errors.New("simulated copy failure")

	_, err := buildTarget(ctx, path, func(target *db.DB) (*Stats, error) {
		if err := db.Migrate(ctx, target); err != nil {
			return nil, err
		}
		if _, err := target.Exec(ctx, `INSERT INTO categories (name) VALUES ('partial')`); err != nil {
			return nil, err
		}
		return nil, failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("buildTarget error = %v, want %v", err, failure)
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if _, err := os.Stat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("partial target %s still exists (err=%v)", path+suffix, err)
		}
	}
}

// --- End-to-end Postgres -> SQLite test ---

const defaultTestDSN = "postgres://edition:edition@127.0.0.1:55433/edition_test?sslmode=disable"

var (
	tsA = time.Date(2025, 3, 4, 7, 6, 7, 123456000, time.FixedZone("CET", 2*3600))
	tsB = time.Date(2025, 4, 5, 8, 9, 10, 654321000, time.UTC)

	vecA = []float32{1, 0, 0, 0}
	vecB = []float32{0, 0.5, -0.25, 0.125}
	vecC = []float32{0.5, -0.25, 0.125}
)

func testDSN() string {
	if dsn := os.Getenv("PG2SQLITE_TEST_DSN"); dsn != "" {
		return dsn
	}
	return defaultTestDSN
}

// requireTestPostgres skips only when no server accepts TCP connections at
// the test DSN. Authentication or missing-database failures are fatal.
func requireTestPostgres(t *testing.T) string {
	t.Helper()
	dsn := testDSN()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse test postgres DSN: %v", err)
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port)))
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Skipf("test postgres unreachable at %s: %v", addr, err)
	}
	_ = conn.Close()
	return dsn
}

// brokenWriter fails every write, standing in for a closed stdout pipe.
type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestMigratePostgresToSQLiteEndToEnd(t *testing.T) {
	baseDSN := requireTestPostgres(t)
	ctx := context.Background()

	setupConn, err := pgx.Connect(ctx, baseDSN)
	if err != nil {
		t.Fatalf("connect to test postgres: %v", err)
	}
	t.Cleanup(func() { _ = setupConn.Close(context.Background()) })

	schema := fmt.Sprintf("pg2sqlite_test_%d_%d", os.Getpid(), time.Now().UnixNano())
	mustExec(t, ctx, setupConn, `CREATE SCHEMA "`+schema+`"`)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if _, err := setupConn.Exec(cleanupCtx, `DROP SCHEMA IF EXISTS "`+schema+`" CASCADE`); err != nil {
			t.Errorf("drop test schema %s: %v", schema, err)
		}
	})
	mustExec(t, ctx, setupConn, `SET search_path TO "`+schema+`", public`)
	mustExec(t, ctx, setupConn, postgresSchemaSQL)
	seedFixtures(t, ctx, setupConn)

	migrateDSN := dsnWithSearchPath(t, baseDSN, schema)
	targetPath := filepath.Join(t.TempDir(), "migrated.db")
	if err := os.WriteFile(targetPath, []byte("stale target"), 0o600); err != nil {
		t.Fatalf("seed stale target: %v", err)
	}
	if err := os.WriteFile(targetPath+"-wal", []byte("stale wal"), 0o600); err != nil {
		t.Fatalf("seed stale wal: %v", err)
	}
	var progress, summary bytes.Buffer
	stats, err := Migrate(ctx, migrateDSN, targetPath, Options{
		BatchSize: 2,
		Overwrite: true,
		Progress:  &progress,
		Summary:   &summary,
	})
	if err != nil {
		t.Fatalf("Migrate: %v\nprogress:\n%s", err, progress.String())
	}

	if !strings.Contains(progress.String(), "copied 3 rows from articles") {
		t.Errorf("progress missing articles total:\n%s", progress.String())
	}
	wantCounts := map[string]int64{
		"categories": 2, "feeds": 2, "articles": 3, "article_embeddings": 3,
		"story_clusters": 2, "story_cluster_articles": 2, "topics": 2,
		"article_topics": 2, "feedback": 2, "article_scores": 2, "jobs": 3,
		"editions": 2, "edition_topic_briefs": 2, "previous_coverage_cache": 2,
	}
	if !reflect.DeepEqual(stats.Tables, wantCounts) {
		t.Fatalf("Stats.Tables = %v, want %v", stats.Tables, wantCounts)
	}
	var printed Stats
	if err := json.Unmarshal(summary.Bytes(), &printed); err != nil {
		t.Fatalf("summary is not valid JSON: %v\n%s", err, summary.String())
	}
	if !reflect.DeepEqual(printed.Tables, wantCounts) {
		t.Fatalf("printed summary tables = %v, want %v", printed.Tables, wantCounts)
	}

	// A failed summary write must not delete the already-verified database.
	if _, err := Migrate(ctx, migrateDSN, targetPath, Options{
		BatchSize: 2, Overwrite: true, Progress: io.Discard, Summary: brokenWriter{},
	}); err == nil {
		t.Fatal("Migrate succeeded with a broken summary writer")
	}
	if _, err := os.Stat(targetPath); err != nil {
		t.Fatalf("verified sqlite target was removed after summary failure: %v", err)
	}

	d, err := db.Open(ctx, targetPath)
	if err != nil {
		t.Fatalf("reopen migrated sqlite: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	for table, want := range wantCounts {
		var got int64
		if err := d.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&got); err != nil {
			t.Fatalf("count sqlite %s: %v", table, err)
		}
		if got != want {
			t.Fatalf("sqlite %s count = %d, want %d", table, got, want)
		}
	}
	assertMigratedContent(t, ctx, d)
	assertRemainingTables(t, ctx, d)
	assertMigratedSearch(t, ctx, d)
	assertMigratedVectors(t, ctx, d)
	assertMigratedDerivedTables(t, ctx, d)
	assertNextIDAndRestoredTriggers(t, ctx, d)
	assertSQLiteIntegrity(t, ctx, d)
	assertReadOnlySource(t, ctx, migrateDSN)
}

func dsnWithSearchPath(t *testing.T, baseDSN, schema string) string {
	t.Helper()
	u, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse DSN %q: %v", baseDSN, err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

func mustExec(t *testing.T, ctx context.Context, conn *pgx.Conn, query string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(ctx, query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func seedFixtures(t *testing.T, ctx context.Context, conn *pgx.Conn) {
	t.Helper()
	mustExec(t, ctx, conn, `INSERT INTO categories (id, name, freshrss_id, created_at) VALUES
		(7, 'Tech', 42, $1), (9, 'News', NULL, $2)`, tsA, tsB)
	mustExec(t, ctx, conn, `INSERT INTO feeds
		(id, kind, url, title, site_url, description, category_id, freshrss_id, etag, last_modified,
		 poll_interval_sec, next_poll_at, last_polled_at, last_error, error_count, paused)
		VALUES
		(100, 'rss', 'https://feed.example/a', 'Alpha', 'https://alpha.example', NULL, 7, 501, '"abc"',
		 'Wed, 21 Oct 2015 07:28:00 GMT', 300, $1, $2, 'timeout', 2, true),
		(102, 'social', 'https://feed.example/b', 'Beta', NULL, 'desc', NULL, NULL, NULL,
		 NULL, 900, NULL, NULL, NULL, 0, false)`, tsA, tsB)
	mustExec(t, ctx, conn, `INSERT INTO articles
		(id, feed_id, guid, url, canonical_url, linked_urls, title, author, content_html, content_text,
		 extracted_html, extracted_text, extraction_status, source_meta, published_at, fetched_at,
		 is_read, read_at, is_saved, saved_at, state_updated_at, freshrss_id)
		VALUES
		(1000, 100, 'guid-1000', 'https://article.example/1000', 'https://canonical.example/1000',
		 $1::text[], 'Distinctive quasar discovery', 'Ada', '<p>html</p>', 'A quasar was found.',
		 '<p>extracted</p>', 'extracted quasar text', 'ok', $2::jsonb, $3, $4, true, $5, false, NULL, $6, 9001),
		(1001, 100, 'guid-1001', 'https://article.example/1001', NULL, $7::text[],
		 'Other story', NULL, NULL, 'Second body', NULL, NULL, 'none', $8::jsonb, $9, $10,
		 false, NULL, true, $11, $12, NULL),
		(1003, 102, 'guid-1003', 'https://article.example/1003', NULL, '{}'::text[],
		 'Third story', NULL, NULL, NULL, NULL, NULL, 'skipped', NULL, $13, $14, false, NULL, false, NULL, $15, NULL)`,
		[]string{"https://example.com/one", "https://example.com/two"},
		`{"lang": "en", "word_count": 12}`,
		tsA, tsB, tsA, tsB,
		[]string{"https://example.com/two"},
		`{"lang": "fr"}`, tsB, tsA, tsA, tsB, tsA, tsB, tsA)
	mustExec(t, ctx, conn, `INSERT INTO article_embeddings (article_id, model, dims, embedding, created_at) VALUES
		(1000, 'test-model', 4, $1::vector, $2),
		(1001, 'test-model', 4, $3::vector, $4),
		(1003, 'alt-model', 3, $5::vector, $6)`,
		pgvector.NewVector(vecA).String(), tsA,
		pgvector.NewVector(vecB).String(), tsB,
		pgvector.NewVector(vecC).String(), tsA)
	mustExec(t, ctx, conn, `INSERT INTO story_clusters
		(id, headline, overview_md, overview_html, embedding_model, centroid_dims, centroid,
		 first_published_at, last_published_at, article_count, distinct_feed_count,
		 overview_article_count, overview_updated_at, created_at, updated_at)
		VALUES
		(20, 'Quasar cluster', 'md', '<p>html</p>', 'test-model', 3, $1::vector, $2, $3, 2, 1, 2, $3, $2, $3),
		(22, 'Empty centroid', NULL, NULL, NULL, NULL, NULL, $3, $3, 0, 0, 0, NULL, $3, $3)`,
		pgvector.NewVector(vecC).String(), tsA, tsB)
	mustExec(t, ctx, conn, `INSERT INTO story_cluster_articles (cluster_id, article_id, match_score, added_at) VALUES
		(20, 1000, 0.9, $1), (22, 1001, NULL, $2)`, tsA, tsB)
	mustExec(t, ctx, conn, `INSERT INTO topics
		(id, slug, name, description, embedding_model, centroid_dims, centroid, status, source, prompt, created_at, updated_at)
		VALUES
		(30, 'tech', 'Technology', 'auto topic', NULL, NULL, NULL, 'active', 'auto', '', $1, $1),
		(31, 'custom', 'Custom', 'manual topic', 'test-model', 3, $2::vector, 'archived', 'manual',
		 'Write about custom things', $3, $3)`,
		tsA, pgvector.NewVector(vecC).String(), tsB)
	mustExec(t, ctx, conn, `INSERT INTO article_topics (article_id, topic_id, confidence, assigned_at) VALUES
		(1000, 30, 0.8, $1), (1001, 31, 0.55, $2)`, tsA, tsB)
	mustExec(t, ctx, conn, `INSERT INTO feedback (id, target_type, target_id, value, created_at, updated_at) VALUES
		(40, 'article', 1000, -1, $1, $2), (41, 'cluster', 20, 1, $2, $2)`, tsA, tsB)
	mustExec(t, ctx, conn, `INSERT INTO article_scores (article_id, affinity_score, is_dimmed, updated_at) VALUES
		(1000, 1.25, true, $1), (1003, -0.5, false, $2)`, tsA, tsB)
	mustExec(t, ctx, conn, `INSERT INTO jobs (id, kind, dedupe_key, payload, status, attempts, run_after, last_error, created_at) VALUES
		(50, 'ingest', 'k1', $1::jsonb, 'running', 3, $2, 'boom', $2),
		(51, 'embed', NULL, $3::jsonb, 'pending', 0, $4, NULL, $4),
		(52, 'cluster', 'k3', '{}'::jsonb, 'failed', 1, $4, 'failed', $4)`,
		`{"url": "https://example.com", "nested": {"n": 1}}`, tsA, `{"ids": [1000, 1001]}`, tsB)
	mustExec(t, ctx, conn, `INSERT INTO editions
		(id, cadence, title, period_start, period_end, summary_md, summary_html, source_article_count, created_at)
		VALUES
		(60, 'edition', 'Today', $1, $2, 'md', '<p>html</p>', 3, $1),
		(61, 'daily', 'Daily', $2, $2, 'daily md', '<p>daily</p>', 0, $2)`, tsA, tsB)
	mustExec(t, ctx, conn, `INSERT INTO edition_topic_briefs
		(id, edition_id, topic_id, topic_name, topic_slug, topic_source, sort_order,
		 summary_md, summary_html, cited_article_ids, story_count, created_at)
		VALUES
		(70, 60, 30, 'Technology', 'tech', 'auto', 0, 'md', '<p>html</p>', $1::bigint[], 2, $2),
		(71, 61, NULL, 'Deleted', 'deleted', 'manual', 1, 'md2', '<p>html2</p>', '{}'::bigint[], 0, $3)`,
		[]int64{1000, 1001}, tsA, tsB)
	mustExec(t, ctx, conn, `INSERT INTO previous_coverage_cache
		(target_type, target_id, embedding_model, items_json, generated_at) VALUES
		('cluster', 20, 'test-model', $1::jsonb, $2),
		('article', 1000, 'test-model', '{}'::jsonb, $3)`,
		`{"items": [{"title": "old"}]}`, tsA, tsB)
}

func assertMigratedContent(t *testing.T, ctx context.Context, d *db.DB) {
	t.Helper()

	var (
		name      string
		freshrss  sql.NullInt64
		createdAt string
	)
	if err := d.QueryRow(ctx, `SELECT name, freshrss_id, created_at FROM categories WHERE id = 7`).
		Scan(&name, &freshrss, &createdAt); err != nil {
		t.Fatalf("category 7: %v", err)
	}
	if name != "Tech" || !freshrss.Valid || freshrss.Int64 != 42 {
		t.Fatalf("category 7 = (%q, %v), want (Tech, 42)", name, freshrss)
	}
	assertTimestamp(t, "categories.created_at", createdAt, tsA)

	var (
		id, feedID          int64
		guid, url, title    string
		canonical, source   sql.NullString
		linked              string
		extraction          string
		published, fetched  string
		stateUpdated        string
		isRead, isSaved     int
		readAt, savedAt     sql.NullString
		freshrssID          sql.NullInt64
		author, contentHTML sql.NullString
		contentText         sql.NullString
		extractedHTML       sql.NullString
		extractedText       sql.NullString
	)
	if err := d.QueryRow(ctx, `SELECT id, feed_id, guid, url, canonical_url, linked_urls, title,
		author, content_html, content_text, extracted_html, extracted_text, extraction_status,
		source_meta, published_at, fetched_at, is_read, read_at, is_saved, saved_at,
		state_updated_at, freshrss_id FROM articles WHERE id = 1000`).
		Scan(&id, &feedID, &guid, &url, &canonical, &linked, &title, &author, &contentHTML,
			&contentText, &extractedHTML, &extractedText, &extraction, &source, &published,
			&fetched, &isRead, &readAt, &isSaved, &savedAt, &stateUpdated, &freshrssID); err != nil {
		t.Fatalf("article 1000: %v", err)
	}
	if id != 1000 || feedID != 100 || guid != "guid-1000" || url != "https://article.example/1000" ||
		title != "Distinctive quasar discovery" || extraction != "ok" || isRead != 1 || isSaved != 0 {
		t.Fatalf("article 1000 scalars = id=%d feed=%d guid=%q url=%q title=%q extraction=%q read=%d saved=%d",
			id, feedID, guid, url, title, extraction, isRead, isSaved)
	}
	if !canonical.Valid || canonical.String != "https://canonical.example/1000" {
		t.Fatalf("article 1000 canonical_url = %v", canonical)
	}
	if !freshrssID.Valid || freshrssID.Int64 != 9001 {
		t.Fatalf("article 1000 freshrss_id = %v", freshrssID)
	}
	assertTimestamp(t, "articles.published_at", published, tsA)
	assertTimestamp(t, "articles.fetched_at", fetched, tsB)
	assertTimestamp(t, "articles.state_updated_at", stateUpdated, tsB)
	if !readAt.Valid {
		t.Fatal("article 1000 read_at is NULL, want timestamp")
	}
	assertTimestamp(t, "articles.read_at", readAt.String, tsA)
	if savedAt.Valid {
		t.Fatalf("article 1000 saved_at = %q, want NULL", savedAt.String)
	}
	assertJSONEqual(t, "articles.source_meta", source.String, `{"lang": "en", "word_count": 12}`)

	var linkedURLs []string
	if err := db.ScanStringSlice(&linkedURLs).Scan(linked); err != nil {
		t.Fatalf("scan linked_urls: %v", err)
	}
	wantLinks := []string{"https://example.com/one", "https://example.com/two"}
	if !slices.Equal(linkedURLs, wantLinks) {
		t.Fatalf("article 1000 linked_urls = %v, want %v", linkedURLs, wantLinks)
	}

	var sourceMeta sql.NullString
	if err := d.QueryRow(ctx, `SELECT source_meta FROM articles WHERE id = 1003`).Scan(&sourceMeta); err != nil {
		t.Fatalf("article 1003 source_meta: %v", err)
	}
	if sourceMeta.Valid {
		t.Fatalf("article 1003 source_meta = %q, want NULL", sourceMeta.String)
	}
}

func assertRemainingTables(t *testing.T, ctx context.Context, d *db.DB) {
	t.Helper()

	var (
		kind, title, etag, nextPoll string
		categoryID                  sql.NullInt64
		paused, errorCount          int
	)
	if err := d.QueryRow(ctx, `SELECT kind, title, category_id, paused, error_count, etag, next_poll_at
		FROM feeds WHERE id = 100`).
		Scan(&kind, &title, &categoryID, &paused, &errorCount, &etag, &nextPoll); err != nil {
		t.Fatalf("feed 100: %v", err)
	}
	if kind != "rss" || title != "Alpha" || !categoryID.Valid || categoryID.Int64 != 7 ||
		paused != 1 || errorCount != 2 || etag != `"abc"` {
		t.Fatalf("feed 100 = kind=%q title=%q category=%v paused=%d errors=%d etag=%q",
			kind, title, categoryID, paused, errorCount, etag)
	}
	assertTimestamp(t, "feeds.next_poll_at", nextPoll, tsA)

	var (
		headline, overviewMD          string
		articleCount, distinctFeeds   int
		overviewCount                 int
		firstPublished, lastPublished string
	)
	if err := d.QueryRow(ctx, `SELECT headline, overview_md, first_published_at, last_published_at,
		article_count, distinct_feed_count, overview_article_count FROM story_clusters WHERE id = 20`).
		Scan(&headline, &overviewMD, &firstPublished, &lastPublished, &articleCount, &distinctFeeds, &overviewCount); err != nil {
		t.Fatalf("story cluster 20: %v", err)
	}
	if headline != "Quasar cluster" || overviewMD != "md" || articleCount != 2 || distinctFeeds != 1 || overviewCount != 2 {
		t.Fatalf("story cluster 20 = %q %q counts=%d/%d/%d", headline, overviewMD, articleCount, distinctFeeds, overviewCount)
	}
	assertTimestamp(t, "story_clusters.first_published_at", firstPublished, tsA)
	assertTimestamp(t, "story_clusters.last_published_at", lastPublished, tsB)

	var (
		matchScore float64
		addedAt    string
	)
	if err := d.QueryRow(ctx, `SELECT match_score, added_at FROM story_cluster_articles
		WHERE cluster_id = 20 AND article_id = 1000`).Scan(&matchScore, &addedAt); err != nil {
		t.Fatalf("story_cluster_articles: %v", err)
	}
	if matchScore < 0.899 || matchScore > 0.901 {
		t.Fatalf("story_cluster_articles.match_score = %v, want ~0.9", matchScore)
	}
	assertTimestamp(t, "story_cluster_articles.added_at", addedAt, tsA)
	var nullScore sql.NullFloat64
	if err := d.QueryRow(ctx, `SELECT match_score FROM story_cluster_articles
		WHERE cluster_id = 22 AND article_id = 1001`).Scan(&nullScore); err != nil || nullScore.Valid {
		t.Fatalf("story_cluster_articles NULL match_score = %v (err %v)", nullScore, err)
	}

	var source, prompt, status string
	if err := d.QueryRow(ctx, `SELECT source, prompt, status FROM topics WHERE id = 31`).
		Scan(&source, &prompt, &status); err != nil {
		t.Fatalf("topic 31: %v", err)
	}
	if source != "manual" || prompt != "Write about custom things" || status != "archived" {
		t.Fatalf("topic 31 = source=%q prompt=%q status=%q", source, prompt, status)
	}
	var topicCentroid []byte
	if err := d.QueryRow(ctx, `SELECT centroid FROM topics WHERE id = 31`).Scan(&topicCentroid); err != nil {
		t.Fatalf("topic 31 centroid: %v", err)
	}
	gotVec, err := db.DecodeVector(topicCentroid)
	if err != nil || !slices.Equal(gotVec, vecC) {
		t.Fatalf("topic 31 centroid = %v (err %v), want %v", gotVec, err, vecC)
	}

	var confidence float64
	if err := d.QueryRow(ctx, `SELECT confidence FROM article_topics
		WHERE article_id = 1000 AND topic_id = 30`).Scan(&confidence); err != nil {
		t.Fatalf("article_topics: %v", err)
	}
	if confidence < 0.799 || confidence > 0.801 {
		t.Fatalf("article_topics.confidence = %v, want ~0.8", confidence)
	}

	var (
		targetType string
		value      int
	)
	if err := d.QueryRow(ctx, `SELECT target_type, value FROM feedback WHERE id = 40`).
		Scan(&targetType, &value); err != nil {
		t.Fatalf("feedback 40: %v", err)
	}
	if targetType != "article" || value != -1 {
		t.Fatalf("feedback 40 = (%q, %d), want (article, -1)", targetType, value)
	}
	if err := d.QueryRow(ctx, `SELECT target_type, value FROM feedback WHERE id = 41`).
		Scan(&targetType, &value); err != nil || targetType != "cluster" || value != 1 {
		t.Fatalf("feedback 41 = (%q, %d) err=%v, want (cluster, 1)", targetType, value, err)
	}

	var affinity float64
	var dimmed int
	if err := d.QueryRow(ctx, `SELECT affinity_score, is_dimmed FROM article_scores
		WHERE article_id = 1000`).Scan(&affinity, &dimmed); err != nil {
		t.Fatalf("article_scores 1000: %v", err)
	}
	if affinity != 1.25 || dimmed != 1 {
		t.Fatalf("article_scores 1000 = (%v, %d), want (1.25, 1)", affinity, dimmed)
	}
	if err := d.QueryRow(ctx, `SELECT affinity_score, is_dimmed FROM article_scores
		WHERE article_id = 1003`).Scan(&affinity, &dimmed); err != nil || affinity != -0.5 || dimmed != 0 {
		t.Fatalf("article_scores 1003 = (%v, %d) err=%v, want (-0.5, 0)", affinity, dimmed, err)
	}

	var (
		cadence, editionTitle, periodStart, periodEnd string
		sourceArticleCount                            int
	)
	if err := d.QueryRow(ctx, `SELECT cadence, title, period_start, period_end, source_article_count
		FROM editions WHERE id = 60`).
		Scan(&cadence, &editionTitle, &periodStart, &periodEnd, &sourceArticleCount); err != nil {
		t.Fatalf("edition 60: %v", err)
	}
	if cadence != "edition" || editionTitle != "Today" || sourceArticleCount != 3 {
		t.Fatalf("edition 60 = (%q, %q, %d)", cadence, editionTitle, sourceArticleCount)
	}
	assertTimestamp(t, "editions.period_start", periodStart, tsA)
	assertTimestamp(t, "editions.period_end", periodEnd, tsB)
}

func assertTimestamp(t *testing.T, label, got string, want time.Time) {
	t.Helper()
	if len(got) != 30 {
		t.Fatalf("%s length = %d, want 30: %q", label, len(got), got)
	}
	parsed, err := db.ParseTime(got)
	if err != nil {
		t.Fatalf("%s parse: %v", label, err)
	}
	if !parsed.Equal(want) || got != db.FormatTime(want) {
		t.Fatalf("%s = %q, want %q", label, got, db.FormatTime(want))
	}
}

func assertJSONEqual(t *testing.T, label, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("%s is not JSON: %v (%q)", label, err, got)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("%s expectation is not JSON: %v", label, err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("%s = %s, want %s", label, got, want)
	}
}

func assertMigratedSearch(t *testing.T, ctx context.Context, d *db.DB) {
	t.Helper()
	var found int64
	if err := d.QueryRow(ctx, `SELECT count(*) FROM articles_fts WHERE articles_fts MATCH ?`,
		db.FormatFTSQuery("quasar")).Scan(&found); err != nil {
		t.Fatalf("FTS MATCH: %v", err)
	}
	if found != 1 {
		t.Fatalf("FTS MATCH quasar found %d rows, want 1", found)
	}
	var rowID int64
	if err := d.QueryRow(ctx, `SELECT rowid FROM articles_fts WHERE articles_fts MATCH ?`,
		db.FormatFTSQuery("quasar")).Scan(&rowID); err != nil {
		t.Fatalf("FTS rowid: %v", err)
	}
	if rowID != 1000 {
		t.Fatalf("FTS rowid = %d, want 1000", rowID)
	}
}

func assertMigratedVectors(t *testing.T, ctx context.Context, d *db.DB) {
	t.Helper()

	var (
		dims   int
		blob   []byte
		centr  []byte
		centDB sql.NullInt64
	)
	if err := d.QueryRow(ctx, `SELECT dims, embedding FROM article_embeddings
		WHERE article_id = 1000 AND model = 'test-model'`).Scan(&dims, &blob); err != nil {
		t.Fatalf("read embedding 1000: %v", err)
	}
	got, err := db.DecodeVector(blob)
	if err != nil {
		t.Fatalf("decode embedding 1000: %v", err)
	}
	if dims != len(vecA) || !slices.Equal(got, vecA) {
		t.Fatalf("embedding 1000 = dims %d %v, want dims %d %v", dims, got, len(vecA), vecA)
	}
	if err := d.QueryRow(ctx, `SELECT dims, embedding FROM article_embeddings
		WHERE article_id = 1001 AND model = 'test-model'`).Scan(&dims, &blob); err != nil {
		t.Fatalf("read embedding 1001: %v", err)
	}
	got, err = db.DecodeVector(blob)
	if err != nil || !slices.Equal(got, vecB) {
		t.Fatalf("embedding 1001 = %v (err %v), want %v", got, err, vecB)
	}

	if err := d.QueryRow(ctx, `SELECT centroid_dims, centroid FROM story_clusters WHERE id = 20`).
		Scan(&centDB, &centr); err != nil {
		t.Fatalf("read cluster 20 centroid: %v", err)
	}
	got, err = db.DecodeVector(centr)
	if err != nil || !centDB.Valid || int(centDB.Int64) != len(vecC) || !slices.Equal(got, vecC) {
		t.Fatalf("cluster 20 centroid = %v dims=%v (err %v), want %v dims %d", got, centDB, err, vecC, len(vecC))
	}
	var nullCentroid sql.NullString
	if err := d.QueryRow(ctx, `SELECT centroid FROM story_clusters WHERE id = 22`).Scan(&nullCentroid); err != nil {
		t.Fatalf("read cluster 22 centroid: %v", err)
	}
	if nullCentroid.Valid {
		t.Fatalf("cluster 22 centroid = %q, want NULL", nullCentroid.String)
	}

	matches, err := d.Vectors().SearchArticles(ctx, db.VectorSearchQuery{
		Model: "test-model", Query: vecA, Limit: 2,
	})
	if err != nil {
		t.Fatalf("vector search: %v", err)
	}
	if len(matches) != 2 || matches[0].ArticleID != 1000 || matches[0].Similarity < 0.999 ||
		matches[1].ArticleID != 1001 || matches[1].Similarity < -1e-6 || matches[1].Similarity > 1e-6 {
		t.Fatalf("vector search matches = %+v, want [(1000 ~1) (1001 ~0)]", matches)
	}
}

func assertMigratedDerivedTables(t *testing.T, ctx context.Context, d *db.DB) {
	t.Helper()

	var linkCount int64
	if err := d.QueryRow(ctx, `SELECT count(*) FROM article_links`).Scan(&linkCount); err != nil {
		t.Fatalf("count article_links: %v", err)
	}
	if linkCount != 3 {
		t.Fatalf("article_links count = %d, want 3", linkCount)
	}
	var specific int64
	if err := d.QueryRow(ctx, `SELECT count(*) FROM article_links WHERE article_id = 1000 AND url = 'https://example.com/one'`).
		Scan(&specific); err != nil || specific != 1 {
		t.Fatalf("article_links specific = %d (err %v), want 1", specific, err)
	}

	var (
		cited    string
		topicID  sql.NullInt64
		items    string
		status   string
		payload  string
		attempts int
		dedupe   sql.NullString
		lastErr  sql.NullString
	)
	if err := d.QueryRow(ctx, `SELECT topic_id, cited_article_ids FROM edition_topic_briefs WHERE id = 70`).
		Scan(&topicID, &cited); err != nil {
		t.Fatalf("read brief 70: %v", err)
	}
	var citedIDs []int64
	if err := db.ScanInt64Slice(&citedIDs).Scan(cited); err != nil {
		t.Fatalf("scan cited_article_ids: %v", err)
	}
	if !slices.Equal(citedIDs, []int64{1000, 1001}) {
		t.Fatalf("brief 70 cited_article_ids = %v, want [1000 1001]", citedIDs)
	}
	if !topicID.Valid || topicID.Int64 != 30 {
		t.Fatalf("brief 70 topic_id = %v, want 30", topicID)
	}
	if err := d.QueryRow(ctx, `SELECT topic_id, cited_article_ids FROM edition_topic_briefs WHERE id = 71`).
		Scan(&topicID, &cited); err != nil {
		t.Fatalf("read brief 71: %v", err)
	}
	if topicID.Valid || cited != "[]" {
		t.Fatalf("brief 71 = topic_id %v cited %q, want NULL and []", topicID, cited)
	}

	if err := d.QueryRow(ctx, `SELECT status, attempts, dedupe_key, last_error, payload FROM jobs WHERE id = 50`).
		Scan(&status, &attempts, &dedupe, &lastErr, &payload); err != nil {
		t.Fatalf("read job 50: %v", err)
	}
	if status != "pending" || attempts != 3 || !dedupe.Valid || dedupe.String != "k1" ||
		!lastErr.Valid || lastErr.String != "boom" {
		t.Fatalf("job 50 = status=%q attempts=%d dedupe=%v last_error=%v", status, attempts, dedupe, lastErr)
	}
	assertJSONEqual(t, "jobs.payload", payload, `{"url": "https://example.com", "nested": {"n": 1}}`)
	if err := d.QueryRow(ctx, `SELECT status FROM jobs WHERE id = 52`).Scan(&status); err != nil || status != "failed" {
		t.Fatalf("job 52 status = %q (err %v), want failed", status, err)
	}

	if err := d.QueryRow(ctx, `SELECT items_json FROM previous_coverage_cache
		WHERE target_type = 'cluster' AND target_id = 20`).Scan(&items); err != nil {
		t.Fatalf("read previous_coverage_cache: %v", err)
	}
	assertJSONEqual(t, "previous_coverage_cache.items_json", items, `{"items": [{"title": "old"}]}`)

	var statsRows int64
	if err := d.QueryRow(ctx, `SELECT count(*) FROM article_embedding_stats`).Scan(&statsRows); err != nil {
		t.Fatalf("count article_embedding_stats: %v", err)
	}
	if statsRows != 2 {
		t.Fatalf("article_embedding_stats buckets = %d, want 2", statsRows)
	}
	if err := d.QueryRow(ctx, `SELECT row_count FROM article_embedding_stats
		WHERE model = 'test-model' AND dims = 4`).Scan(&statsRows); err != nil || statsRows != 2 {
		t.Fatalf("test-model/4 row_count = %d (err %v), want 2", statsRows, err)
	}
	var maxRowID int64
	if err := d.QueryRow(ctx, `SELECT max_rowid FROM article_embedding_stats
		WHERE model = 'test-model' AND dims = 4`).Scan(&maxRowID); err != nil || maxRowID <= 0 {
		t.Fatalf("test-model/4 max_rowid = %d (err %v), want > 0", maxRowID, err)
	}

	wantSequences := map[string]int64{
		"categories": 9, "feeds": 102, "articles": 1003, "story_clusters": 22,
		"topics": 31, "feedback": 41, "jobs": 52, "editions": 61,
		"edition_topic_briefs": 71,
	}
	for table, want := range wantSequences {
		var seq int64
		if err := d.QueryRow(ctx, `SELECT seq FROM sqlite_sequence WHERE name = ?`, table).Scan(&seq); err != nil {
			t.Fatalf("read sqlite_sequence for %s: %v", table, err)
		}
		if seq != want {
			t.Fatalf("sqlite_sequence[%s] = %d, want %d", table, seq, want)
		}
	}
}

func assertNextIDAndRestoredTriggers(t *testing.T, ctx context.Context, d *db.DB) {
	t.Helper()
	var newID int64
	if err := d.WriteQueryRow(ctx, `INSERT INTO articles
		(feed_id, guid, url, title, linked_urls, published_at)
		VALUES (100, 'post-migration', 'https://article.example/new', 'PostMigration sentinel',
			'["https://link.example/new"]', ?) RETURNING id`, db.Now()).Scan(&newID); err != nil {
		t.Fatalf("insert post-migration article: %v", err)
	}
	if newID != 1004 {
		t.Fatalf("next article id = %d, want 1004 (max 1003 + 1)", newID)
	}
	var links int64
	if err := d.QueryRow(ctx, `SELECT count(*) FROM article_links
		WHERE article_id = ? AND url = 'https://link.example/new'`, newID).Scan(&links); err != nil {
		t.Fatalf("count new article_links: %v", err)
	}
	if links != 1 {
		t.Fatalf("restored link trigger inserted %d links for new article, want 1", links)
	}
	var fts int64
	if err := d.QueryRow(ctx, `SELECT count(*) FROM articles_fts WHERE articles_fts MATCH ?`,
		db.FormatFTSQuery("sentinel")).Scan(&fts); err != nil {
		t.Fatalf("FTS MATCH sentinel: %v", err)
	}
	if fts != 1 {
		t.Fatalf("restored FTS trigger indexed %d rows, want 1", fts)
	}
}

func assertSQLiteIntegrity(t *testing.T, ctx context.Context, d *db.DB) {
	t.Helper()
	var integrity string
	if err := d.QueryRow(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil {
		t.Fatalf("integrity_check: %v", err)
	}
	if integrity != "ok" {
		t.Fatalf("integrity_check = %q, want ok", integrity)
	}
	rows, err := d.Query(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("foreign_key_check: %v", err)
	}
	var violations int
	for rows.Next() {
		violations++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("foreign_key_check iterate: %v", err)
	}
	if violations != 0 {
		t.Fatalf("foreign_key_check found %d violations", violations)
	}
	if _, err := d.Exec(ctx, `INSERT INTO articles_fts(articles_fts) VALUES('integrity-check')`); err != nil {
		t.Fatalf("FTS integrity-check: %v", err)
	}
}

// assertReadOnlySource proves the migration pool rejects writes.
func assertReadOnlySource(t *testing.T, ctx context.Context, dsn string) {
	t.Helper()
	pool, err := openPostgres(ctx, dsn)
	if err != nil {
		t.Fatalf("openPostgres: %v", err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `CREATE TABLE pg2sqlite_read_only_probe (id int)`); err == nil {
		t.Fatal("read-only Postgres pool accepted CREATE TABLE")
	}
}

// postgresSchemaSQL is migrations 001-003 at HEAD~1 (the Postgres schema
// pg2sqlite migrates from), kept verbatim for the isolated test schema.
const postgresSchemaSQL = `
CREATE EXTENSION IF NOT EXISTS vector SCHEMA public;

CREATE TABLE categories (
	id BIGSERIAL PRIMARY KEY,
	name TEXT UNIQUE NOT NULL,
	freshrss_id BIGINT UNIQUE,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE feeds (
	id BIGSERIAL PRIMARY KEY,
	kind TEXT NOT NULL DEFAULT 'rss'
		CONSTRAINT feeds_kind_check CHECK (kind IN ('rss', 'atom', 'jsonfeed', 'social', 'whatsapp', 'manual')),
	url TEXT UNIQUE NOT NULL,
	title TEXT NOT NULL,
	site_url TEXT,
	description TEXT,
	category_id BIGINT REFERENCES categories(id) ON DELETE SET NULL,
	freshrss_id BIGINT UNIQUE,
	etag TEXT,
	last_modified TEXT,
	poll_interval_sec INT NOT NULL DEFAULT 900,
	next_poll_at TIMESTAMPTZ,
	last_polled_at TIMESTAMPTZ,
	last_error TEXT,
	error_count INT NOT NULL DEFAULT 0,
	paused BOOLEAN NOT NULL DEFAULT false
);

CREATE TABLE articles (
	id BIGSERIAL PRIMARY KEY,
	feed_id BIGINT NOT NULL REFERENCES feeds(id) ON DELETE CASCADE,
	guid TEXT NOT NULL,
	url TEXT NOT NULL,
	canonical_url TEXT,
	linked_urls TEXT[] NOT NULL DEFAULT '{}',
	title TEXT NOT NULL,
	author TEXT,
	content_html TEXT,
	content_text TEXT,
	extracted_html TEXT,
	extracted_text TEXT,
	extraction_status TEXT NOT NULL DEFAULT 'none'
		CONSTRAINT articles_extraction_status_check CHECK (extraction_status IN ('none', 'ok', 'failed', 'skipped')),
	source_meta JSONB,
	published_at TIMESTAMPTZ NOT NULL,
	fetched_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	is_read BOOLEAN NOT NULL DEFAULT false,
	read_at TIMESTAMPTZ,
	is_saved BOOLEAN NOT NULL DEFAULT false,
	saved_at TIMESTAMPTZ,
	state_updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	freshrss_id BIGINT,
	search_tsv TSVECTOR GENERATED ALWAYS AS (
		to_tsvector(
			'english',
			coalesce(title, '') || ' ' || coalesce(content_text, '') || ' ' || coalesce(extracted_text, '')
		)
	) STORED,
	UNIQUE (feed_id, guid)
);

CREATE INDEX idx_articles_unread_published ON articles (is_read, published_at DESC);
CREATE INDEX idx_articles_unread_fetched ON articles (is_read, fetched_at DESC);
CREATE INDEX idx_articles_state_updated ON articles (state_updated_at DESC);
CREATE INDEX idx_articles_feed_unread_published ON articles (feed_id, is_read, published_at DESC);
CREATE INDEX idx_articles_saved ON articles (is_saved, saved_at DESC) WHERE is_saved = true;
CREATE INDEX idx_articles_canonical_url ON articles (canonical_url);
CREATE INDEX idx_articles_linked_urls ON articles USING gin (linked_urls);
CREATE INDEX idx_articles_search_tsv ON articles USING gin (search_tsv);

CREATE TABLE article_embeddings (
	article_id BIGINT NOT NULL REFERENCES articles(id) ON DELETE CASCADE,
	model TEXT NOT NULL,
	dims INT NOT NULL,
	embedding vector NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (article_id, model)
);

CREATE INDEX idx_article_embeddings_hnsw_768 ON article_embeddings
	USING hnsw ((embedding::vector(768)) vector_cosine_ops)
	WHERE dims = 768;
CREATE INDEX idx_article_embeddings_hnsw_1024 ON article_embeddings
	USING hnsw ((embedding::vector(1024)) vector_cosine_ops)
	WHERE dims = 1024;
CREATE INDEX idx_article_embeddings_hnsw_3584 ON article_embeddings
	USING hnsw ((embedding::halfvec(3584)) halfvec_cosine_ops)
	WHERE dims = 3584;

CREATE TABLE story_clusters (
	id BIGSERIAL PRIMARY KEY,
	headline TEXT NOT NULL,
	overview_md TEXT,
	overview_html TEXT,
	embedding_model TEXT,
	centroid_dims INT,
	centroid vector,
	first_published_at TIMESTAMPTZ NOT NULL,
	last_published_at TIMESTAMPTZ NOT NULL,
	article_count INT NOT NULL DEFAULT 0,
	distinct_feed_count INT NOT NULL DEFAULT 0,
	overview_article_count INT NOT NULL DEFAULT 0,
	overview_updated_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_story_clusters_last_published ON story_clusters (last_published_at DESC);
CREATE INDEX idx_story_clusters_centroid_hnsw_768 ON story_clusters
	USING hnsw ((centroid::vector(768)) vector_cosine_ops)
	WHERE centroid_dims = 768;
CREATE INDEX idx_story_clusters_centroid_hnsw_1024 ON story_clusters
	USING hnsw ((centroid::vector(1024)) vector_cosine_ops)
	WHERE centroid_dims = 1024;
CREATE INDEX idx_story_clusters_centroid_hnsw_3584 ON story_clusters
	USING hnsw ((centroid::halfvec(3584)) halfvec_cosine_ops)
	WHERE centroid_dims = 3584;

CREATE TABLE story_cluster_articles (
	cluster_id BIGINT NOT NULL REFERENCES story_clusters(id) ON DELETE CASCADE,
	article_id BIGINT UNIQUE NOT NULL REFERENCES articles(id) ON DELETE CASCADE,
	match_score REAL,
	added_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (cluster_id, article_id)
);

CREATE TABLE topics (
	id BIGSERIAL PRIMARY KEY,
	slug TEXT UNIQUE NOT NULL,
	name TEXT NOT NULL,
	description TEXT NOT NULL,
	embedding_model TEXT,
	centroid_dims INT,
	centroid vector,
	status TEXT NOT NULL DEFAULT 'active'
		CONSTRAINT topics_status_check CHECK (status IN ('active', 'archived')),
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE topics
	ADD COLUMN source TEXT NOT NULL DEFAULT 'auto'
		CONSTRAINT topics_source_check CHECK (source IN ('auto', 'manual')),
	ADD COLUMN prompt TEXT NOT NULL DEFAULT '';

CREATE TABLE article_topics (
	article_id BIGINT NOT NULL REFERENCES articles(id) ON DELETE CASCADE,
	topic_id BIGINT NOT NULL REFERENCES topics(id) ON DELETE CASCADE,
	confidence REAL NOT NULL,
	assigned_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (article_id, topic_id)
);

CREATE INDEX idx_article_topics_topic ON article_topics (topic_id, article_id);

CREATE TABLE feedback (
	id BIGSERIAL PRIMARY KEY,
	target_type TEXT NOT NULL
		CONSTRAINT feedback_target_type_check CHECK (target_type IN ('article', 'cluster', 'topic')),
	target_id BIGINT NOT NULL,
	value SMALLINT NOT NULL CONSTRAINT feedback_value_check CHECK (value IN (-1, 1)),
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	UNIQUE (target_type, target_id)
);

CREATE TABLE article_scores (
	article_id BIGINT PRIMARY KEY REFERENCES articles(id) ON DELETE CASCADE,
	affinity_score REAL NOT NULL DEFAULT 0,
	is_dimmed BOOLEAN NOT NULL DEFAULT false,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE jobs (
	id BIGSERIAL PRIMARY KEY,
	kind TEXT NOT NULL,
	dedupe_key TEXT UNIQUE,
	payload JSONB NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending',
	attempts INT NOT NULL DEFAULT 0,
	run_after TIMESTAMPTZ NOT NULL DEFAULT now(),
	last_error TEXT,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE editions (
	id BIGSERIAL PRIMARY KEY,
	cadence TEXT NOT NULL DEFAULT 'edition'
		CONSTRAINT editions_cadence_check CHECK (cadence IN ('edition', 'daily', 'weekly', 'monthly')),
	title TEXT NOT NULL,
	period_start TIMESTAMPTZ NOT NULL,
	period_end TIMESTAMPTZ NOT NULL,
	summary_md TEXT NOT NULL,
	summary_html TEXT NOT NULL,
	source_article_count INT NOT NULL DEFAULT 0,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_editions_cadence_period ON editions (cadence, period_end DESC, id DESC);

CREATE TABLE edition_topic_briefs (
	id BIGSERIAL PRIMARY KEY,
	edition_id BIGINT NOT NULL REFERENCES editions(id) ON DELETE CASCADE,
	topic_id BIGINT REFERENCES topics(id) ON DELETE SET NULL,
	topic_name TEXT NOT NULL,
	topic_slug TEXT NOT NULL,
	topic_source TEXT NOT NULL DEFAULT 'auto',
	sort_order INT NOT NULL DEFAULT 0,
	summary_md TEXT NOT NULL,
	summary_html TEXT NOT NULL,
	cited_article_ids BIGINT[] NOT NULL DEFAULT '{}',
	story_count INT NOT NULL DEFAULT 0,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_edition_topic_briefs_edition ON edition_topic_briefs (edition_id, sort_order, id);

CREATE TABLE previous_coverage_cache (
	target_type TEXT NOT NULL
		CONSTRAINT previous_coverage_target_check CHECK (target_type IN ('cluster', 'article')),
	target_id BIGINT NOT NULL,
	embedding_model TEXT NOT NULL,
	items_json JSONB NOT NULL,
	generated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (target_type, target_id)
);
`
