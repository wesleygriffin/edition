package feeds

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/obra/edition/internal/db"
)

// pollerTestJob is one recorded enqueue call.
type pollerTestJob struct {
	kind      string
	dedupeKey string
	payload   any
}

// pollerTestEnqueuer records jobs in memory for assertions.
type pollerTestEnqueuer struct {
	mu   sync.Mutex
	jobs []pollerTestJob
}

func (f *pollerTestEnqueuer) Enqueue(ctx context.Context, kind, dedupeKey string, payload any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobs = append(f.jobs, pollerTestJob{kind: kind, dedupeKey: dedupeKey, payload: payload})
	return nil
}

// snapshot returns a copy of the jobs recorded so far.
func (f *pollerTestEnqueuer) snapshot() []pollerTestJob {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pollerTestJob(nil), f.jobs...)
}

// pollerTestFailingEnqueuer always fails so tests can prove enqueue errors
// reach the PollFeedNow caller.
type pollerTestFailingEnqueuer struct {
	err error
}

func (f *pollerTestFailingEnqueuer) Enqueue(context.Context, string, string, any) error {
	return f.err
}

// pollerTestArticle is the subset of an article row the poller tests inspect.
type pollerTestArticle struct {
	id           int64
	guid         string
	url          string
	canonicalURL string
	linkedURLs   []string
	title        string
	contentHTML  string
	contentText  string
	publishedAt  time.Time
	fetchedAt    time.Time
}

func pollerTestLoadArticles(t *testing.T, d *db.DB, feedID int64) []pollerTestArticle {
	t.Helper()
	rows, err := d.Query(context.Background(), `
		SELECT id, guid, url, COALESCE(canonical_url, ''), linked_urls, title,
		       COALESCE(content_html, ''), COALESCE(content_text, ''),
		       published_at, fetched_at
		FROM articles
		WHERE feed_id = ?
		ORDER BY id`, feedID)
	if err != nil {
		t.Fatalf("query articles for feed %d: %v", feedID, err)
	}
	defer rows.Close()

	articles := []pollerTestArticle{}
	for rows.Next() {
		var article pollerTestArticle
		if err := rows.Scan(
			&article.id, &article.guid, &article.url, &article.canonicalURL,
			db.ScanStringSlice(&article.linkedURLs), &article.title, &article.contentHTML,
			&article.contentText, db.ScanTime(&article.publishedAt), db.ScanTime(&article.fetchedAt),
		); err != nil {
			t.Fatalf("scan article for feed %d: %v", feedID, err)
		}
		articles = append(articles, article)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read articles for feed %d: %v", feedID, err)
	}
	return articles
}

func pollerTestFindArticle(t *testing.T, articles []pollerTestArticle, guid string) pollerTestArticle {
	t.Helper()
	for _, article := range articles {
		if article.guid == guid {
			return article
		}
	}
	t.Fatalf("article with guid %q not found among %d articles", guid, len(articles))
	return pollerTestArticle{}
}

func pollerTestCountArticles(t *testing.T, d *db.DB, feedID int64) int {
	t.Helper()
	var count int
	if err := d.QueryRow(context.Background(),
		`SELECT count(*) FROM articles WHERE feed_id = ?`, feedID,
	).Scan(&count); err != nil {
		t.Fatalf("count articles for feed %d: %v", feedID, err)
	}
	return count
}

// pollerTestFeedState is the subset of a feed row the poller tests inspect.
type pollerTestFeedState struct {
	etag            string
	lastModified    string
	siteURL         string
	pollIntervalSec int
	nextPollAt      *time.Time
	lastPolledAt    *time.Time
	lastError       string
	errorCount      int
}

func pollerTestLoadFeed(t *testing.T, d *db.DB, feedID int64) pollerTestFeedState {
	t.Helper()
	var state pollerTestFeedState
	err := d.QueryRow(context.Background(), `
		SELECT COALESCE(etag, ''), COALESCE(last_modified, ''), COALESCE(site_url, ''),
		       poll_interval_sec, next_poll_at, last_polled_at,
		       COALESCE(last_error, ''), error_count
		FROM feeds
		WHERE id = ?`, feedID,
	).Scan(
		&state.etag, &state.lastModified, &state.siteURL, &state.pollIntervalSec,
		db.ScanNullTime(&state.nextPollAt), db.ScanNullTime(&state.lastPolledAt),
		&state.lastError, &state.errorCount,
	)
	if err != nil {
		t.Fatalf("query feed %d: %v", feedID, err)
	}
	return state
}

func pollerTestJobArticleID(t *testing.T, job pollerTestJob) int64 {
	t.Helper()
	payload, ok := job.payload.(map[string]int64)
	if !ok {
		t.Fatalf("job payload type = %T, want map[string]int64", job.payload)
	}
	articleID, ok := payload["article_id"]
	if !ok {
		t.Fatalf("job payload missing article_id: %v", payload)
	}
	return articleID
}

const pollerTestLastModified = "Wed, 27 Nov 2026 10:00:00 GMT"

const pollerTestConditionalFeed = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Test Feed</title>
    <link>%s</link>
    <description>Conditional polling fixture</description>
    <item>
      <title>Short story</title>
      <link>%s/short-story</link>
      <guid>short-story-guid</guid>
      <pubDate>Wed, 27 Nov 2026 09:00:00 GMT</pubDate>
      <description><![CDATA[<p>Short teaser with a <a href="https://example.org/story">story link</a>.<script>alert("xss")</script></p>]]></description>
    </item>
    <item>
      <title>Long story</title>
      <link>%s/long-story</link>
      <guid>long-story-guid</guid>
      <pubDate>Wed, 27 Nov 2026 09:05:00 GMT</pubDate>
      <description><![CDATA[<p>%s</p>]]></description>
    </item>
  </channel>
</rss>
`

func TestPollerConditionalGETAndUpsert(t *testing.T) {
	d := db.NewTestDB(t)
	ctx := context.Background()

	var (
		mu                 sync.Mutex
		requestCount       int
		feedBody           string
		sawIfNoneMatch     string
		sawIfModifiedSince string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requestCount++
		attempt := requestCount
		body := feedBody
		mu.Unlock()

		if attempt == 1 {
			w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
			w.Header().Set("ETag", `"test-etag"`)
			w.Header().Set("Last-Modified", pollerTestLastModified)
			fmt.Fprint(w, body)
			return
		}

		mu.Lock()
		sawIfNoneMatch = r.Header.Get("If-None-Match")
		sawIfModifiedSince = r.Header.Get("If-Modified-Since")
		mu.Unlock()
		w.WriteHeader(http.StatusNotModified)
	}))
	defer srv.Close()

	longText := strings.Repeat("Long form sentence text. ", 30)
	mu.Lock()
	feedBody = fmt.Sprintf(pollerTestConditionalFeed, srv.URL, srv.URL, srv.URL, longText)
	mu.Unlock()

	var feedID int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (url, title) VALUES (?, 'Test Feed') RETURNING id`,
		srv.URL+"/feed",
	).Scan(&feedID); err != nil {
		t.Fatalf("insert feed: %v", err)
	}

	enqueuer := &pollerTestEnqueuer{}
	poller := NewPoller(d, srv.Client(), enqueuer, 1)

	if err := poller.PollFeedNow(ctx, feedID); err != nil {
		t.Fatalf("first PollFeedNow: %v", err)
	}

	articles := pollerTestLoadArticles(t, d, feedID)
	if len(articles) != 2 {
		t.Fatalf("article count after first poll = %d, want 2", len(articles))
	}
	short := pollerTestFindArticle(t, articles, "short-story-guid")
	long := pollerTestFindArticle(t, articles, "long-story-guid")

	if short.canonicalURL == "" {
		t.Error("short article canonical_url is empty")
	}
	if !slices.Contains(short.linkedURLs, "https://example.org/story") {
		t.Errorf("short article linked_urls = %v, want it to contain %q", short.linkedURLs, "https://example.org/story")
	}
	for _, article := range articles {
		if strings.Contains(strings.ToLower(article.contentHTML), "<script") {
			t.Errorf("article %q content_html still contains script markup: %q", article.guid, article.contentHTML)
		}
	}

	feedState := pollerTestLoadFeed(t, d, feedID)
	if feedState.etag != `"test-etag"` {
		t.Errorf("feed etag = %q, want %q", feedState.etag, `"test-etag"`)
	}
	if feedState.lastModified != pollerTestLastModified {
		t.Errorf("feed last_modified = %q, want %q", feedState.lastModified, pollerTestLastModified)
	}
	if feedState.siteURL != srv.URL {
		t.Errorf("feed site_url = %q, want %q", feedState.siteURL, srv.URL)
	}

	jobs := enqueuer.snapshot()
	if len(jobs) != 2 {
		t.Fatalf("job count after first poll = %d, want 2", len(jobs))
	}
	seen := make(map[int64]bool, len(jobs))
	for _, job := range jobs {
		articleID := pollerTestJobArticleID(t, job)
		seen[articleID] = true
		var wantKind string
		switch articleID {
		case short.id:
			wantKind = "hydrate"
		case long.id:
			wantKind = "embed"
		default:
			t.Fatalf("job references unknown article id %d", articleID)
		}
		if job.kind != wantKind {
			t.Errorf("job for article %d kind = %q, want %q", articleID, job.kind, wantKind)
		}
		if wantKey := fmt.Sprintf("%s:%d", wantKind, articleID); job.dedupeKey != wantKey {
			t.Errorf("job for article %d dedupe key = %q, want %q", articleID, job.dedupeKey, wantKey)
		}
	}
	if !seen[short.id] || !seen[long.id] {
		t.Errorf("jobs reference articles %v, want both %d and %d", seen, short.id, long.id)
	}

	if err := poller.PollFeedNow(ctx, feedID); err != nil {
		t.Fatalf("second PollFeedNow: %v", err)
	}

	mu.Lock()
	gotIfNoneMatch := sawIfNoneMatch
	gotIfModifiedSince := sawIfModifiedSince
	mu.Unlock()
	if gotIfNoneMatch != `"test-etag"` {
		t.Errorf("If-None-Match = %q, want %q", gotIfNoneMatch, `"test-etag"`)
	}
	if gotIfModifiedSince != pollerTestLastModified {
		t.Errorf("If-Modified-Since = %q, want %q", gotIfModifiedSince, pollerTestLastModified)
	}
	if got := pollerTestCountArticles(t, d, feedID); got != 2 {
		t.Errorf("article count after 304 = %d, want 2", got)
	}
	if got := len(enqueuer.snapshot()); got != 2 {
		t.Errorf("job count after 304 = %d, want 2", got)
	}
	feedState = pollerTestLoadFeed(t, d, feedID)
	if feedState.lastPolledAt == nil {
		t.Error("last_polled_at is NULL after 304")
	}
}

const pollerTestUndatedFeed = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Undated Feed</title>
    <link>%s</link>
    <description>No dates in this feed</description>
    <item>
      <title>Undated story</title>
      <link>https://example.com/nodate</link>
      <description><![CDATA[<p>Undated <script>alert(1)</script> story.</p>]]></description>
    </item>
  </channel>
</rss>
`

func TestPollerMalformedDatesAndBackoff(t *testing.T) {
	d := db.NewTestDB(t)
	ctx := context.Background()

	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		fmt.Fprintf(w, pollerTestUndatedFeed, "http://"+r.Host)
	})
	mux.HandleFunc("/broken", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	var healthyFeedID, brokenFeedID int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (url, title) VALUES (?, 'Undated Feed') RETURNING id`,
		srv.URL+"/ok",
	).Scan(&healthyFeedID); err != nil {
		t.Fatalf("insert healthy feed: %v", err)
	}
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (url, title) VALUES (?, 'Broken Feed') RETURNING id`,
		srv.URL+"/broken",
	).Scan(&brokenFeedID); err != nil {
		t.Fatalf("insert broken feed: %v", err)
	}

	poller := NewPoller(d, srv.Client(), &pollerTestEnqueuer{}, 1)

	if err := poller.PollFeedNow(ctx, healthyFeedID); err != nil {
		t.Fatalf("PollFeedNow(healthy feed): %v", err)
	}

	articles := pollerTestLoadArticles(t, d, healthyFeedID)
	if len(articles) != 1 {
		t.Fatalf("article count for undated feed = %d, want 1", len(articles))
	}
	article := articles[0]
	if article.guid != "https://example.com/nodate" {
		t.Errorf("guid = %q, want link fallback %q", article.guid, "https://example.com/nodate")
	}
	if article.publishedAt.IsZero() || article.fetchedAt.IsZero() {
		t.Fatalf("published_at = %v, fetched_at = %v; want both set", article.publishedAt, article.fetchedAt)
	}
	if skew := article.publishedAt.Sub(article.fetchedAt); skew < -5*time.Second || skew > 5*time.Second {
		t.Errorf("published_at differs from fetched_at by %v, want at most 5s", skew)
	}
	if strings.Contains(strings.ToLower(article.contentHTML), "<script") {
		t.Errorf("content_html still contains script markup: %q", article.contentHTML)
	}

	beforeBrokenPolls := pollerTestLoadArticles(t, d, healthyFeedID)

	firstPollStart := time.Now()
	if err := poller.PollFeedNow(ctx, brokenFeedID); err != nil {
		t.Fatalf("PollFeedNow(broken feed) returned error instead of recording it: %v", err)
	}
	stateAfterFirst := pollerTestLoadFeed(t, d, brokenFeedID)
	if stateAfterFirst.errorCount != 1 {
		t.Errorf("error_count after first 500 = %d, want 1", stateAfterFirst.errorCount)
	}
	if stateAfterFirst.lastError == "" {
		t.Error("last_error after first 500 is empty")
	}
	if stateAfterFirst.nextPollAt == nil {
		t.Fatal("next_poll_at after first 500 is NULL")
	}
	if !stateAfterFirst.nextPollAt.After(firstPollStart.Add(10 * time.Minute)) {
		t.Errorf("next_poll_at after first 500 = %v, want more than 10 minutes after %v",
			*stateAfterFirst.nextPollAt, firstPollStart)
	}
	if stateAfterFirst.nextPollAt.After(firstPollStart.Add(24*time.Hour + time.Minute)) {
		t.Errorf("next_poll_at after first 500 = %v, want at most 24h+1m after %v",
			*stateAfterFirst.nextPollAt, firstPollStart)
	}

	if err := poller.PollFeedNow(ctx, brokenFeedID); err != nil {
		t.Fatalf("second PollFeedNow(broken feed) returned error instead of recording it: %v", err)
	}
	stateAfterSecond := pollerTestLoadFeed(t, d, brokenFeedID)
	if stateAfterSecond.errorCount != 2 {
		t.Errorf("error_count after second 500 = %d, want 2", stateAfterSecond.errorCount)
	}
	if stateAfterSecond.nextPollAt == nil {
		t.Fatal("next_poll_at after second 500 is NULL")
	}
	if !stateAfterSecond.nextPollAt.After(*stateAfterFirst.nextPollAt) {
		t.Errorf("next_poll_at after second 500 = %v, want later than %v",
			*stateAfterSecond.nextPollAt, *stateAfterFirst.nextPollAt)
	}

	afterBrokenPolls := pollerTestLoadArticles(t, d, healthyFeedID)
	if len(afterBrokenPolls) != len(beforeBrokenPolls) {
		t.Fatalf("healthy feed article count changed from %d to %d after broken-feed polls",
			len(beforeBrokenPolls), len(afterBrokenPolls))
	}
	for i := range beforeBrokenPolls {
		before, after := beforeBrokenPolls[i], afterBrokenPolls[i]
		if after.id != before.id || after.guid != before.guid ||
			after.contentHTML != before.contentHTML || after.contentText != before.contentText ||
			!after.publishedAt.Equal(before.publishedAt) {
			t.Errorf("healthy feed article %d changed after broken-feed polls", before.id)
		}
	}
}

func TestPollerReturnsEnqueueError(t *testing.T) {
	d := db.NewTestDB(t)
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Enqueue Error Feed</title>
    <link>http://%s</link>
    <description>fixture</description>
    <item>
      <title>Long enough</title>
      <link>http://%s/one</link>
      <guid>one-guid</guid>
      <description><![CDATA[<p>%s</p>]]></description>
    </item>
  </channel>
</rss>
`, r.Host, r.Host, strings.Repeat("Readable prose. ", 40))
	}))
	defer srv.Close()

	var feedID int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (url, title) VALUES (?, 'Enqueue Error Feed') RETURNING id`,
		srv.URL+"/feed",
	).Scan(&feedID); err != nil {
		t.Fatalf("insert feed: %v", err)
	}

	enqueueErr := errors.New("queue unavailable")
	poller := NewPoller(d, srv.Client(), &pollerTestFailingEnqueuer{err: enqueueErr}, 1)
	if err := poller.PollFeedNow(ctx, feedID); !errors.Is(err, enqueueErr) {
		t.Fatalf("PollFeedNow error = %v, want %v", err, enqueueErr)
	}
	if got := pollerTestCountArticles(t, d, feedID); got != 1 {
		t.Errorf("article count after enqueue failure = %d, want 1", got)
	}
}

func TestPollerErrorBackoffDoublesAndCaps(t *testing.T) {
	cases := []struct {
		errorCount int
		want       int
	}{
		{0, 900},
		{1, 900},
		{2, 1800},
		{3, 3600},
		{4, 7200},
		{5, 14400},
		{6, 28800},
		{7, 57600},
		{8, 86400},
		{9, 86400},
		{64, 86400},
	}
	for _, tc := range cases {
		if got := pollerErrorBackoffSeconds(tc.errorCount); got != tc.want {
			t.Errorf("pollerErrorBackoffSeconds(%d) = %d, want %d", tc.errorCount, got, tc.want)
		}
	}
}

func TestPollerRunCancelledContext(t *testing.T) {
	d := db.NewTestDB(t)

	poller := NewPoller(d, http.DefaultClient, &pollerTestEnqueuer{}, 2)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan error, 1)
	go func() {
		done <- poller.Run(ctx)
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Run returned nil error for an already-cancelled context")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return within 5s of context cancellation")
	}
}

// TestPollerPollsOnlyDueFeeds proves the due-feed query skips paused feeds and
// feeds scheduled for the future while polling feeds with no schedule or a
// schedule in the past.
func TestPollerPollsOnlyDueFeeds(t *testing.T) {
	d := db.NewTestDB(t)
	ctx := context.Background()

	var mu sync.Mutex
	requested := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requested[r.URL.Path]++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>%s</title>
    <link>http://%s</link>
    <description>fixture</description>
  </channel>
</rss>
`, r.URL.Path, r.Host)
	}))
	defer srv.Close()

	insertFeed := func(path string, nextPollAt any, paused int) {
		t.Helper()
		if _, err := d.Exec(ctx,
			`INSERT INTO feeds (url, title, next_poll_at, paused) VALUES (?, ?, ?, ?)`,
			srv.URL+path, path, nextPollAt, paused,
		); err != nil {
			t.Fatalf("insert feed %s: %v", path, err)
		}
	}
	insertFeed("/unscheduled", nil, 0)
	insertFeed("/past", db.FormatTime(time.Now().Add(-time.Hour)), 0)
	insertFeed("/future", db.FormatTime(time.Now().Add(time.Hour)), 0)
	insertFeed("/paused", nil, 1)

	poller := NewPoller(d, srv.Client(), &pollerTestEnqueuer{}, 2)
	poller.pollDueFeeds(ctx)

	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{"/unscheduled", "/past"} {
		if requested[path] != 1 {
			t.Errorf("requests to %s = %d, want 1", path, requested[path])
		}
	}
	for _, path := range []string{"/future", "/paused"} {
		if requested[path] != 0 {
			t.Errorf("requests to %s = %d, want 0", path, requested[path])
		}
	}
}

// TestPollerRejectsUnsafeArticleURLs proves a feed item whose link uses a
// script or data scheme is never stored as the article URL.
func TestPollerRejectsUnsafeArticleURLs(t *testing.T) {
	d := db.NewTestDB(t)
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Unsafe Links</title>
    <link>http://%s</link>
    <description>fixture</description>
    <item>
      <title>Script link</title>
      <link>javascript:alert(1)</link>
      <guid>script-link</guid>
      <description><![CDATA[<p>%s</p>]]></description>
    </item>
    <item>
      <title>Data link</title>
      <link>data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==</link>
      <guid>data-link</guid>
      <description><![CDATA[<p>%s</p>]]></description>
    </item>
  </channel>
</rss>
`, r.Host, strings.Repeat("Readable prose. ", 40), strings.Repeat("Readable prose. ", 40))
	}))
	defer srv.Close()

	var feedID int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (url, title) VALUES (?, 'Unsafe Links') RETURNING id`,
		srv.URL+"/feed",
	).Scan(&feedID); err != nil {
		t.Fatalf("insert feed: %v", err)
	}

	poller := NewPoller(d, srv.Client(), &pollerTestEnqueuer{}, 1)
	if err := poller.PollFeedNow(ctx, feedID); err != nil {
		t.Fatalf("PollFeedNow: %v", err)
	}

	articles := pollerTestLoadArticles(t, d, feedID)
	if len(articles) != 2 {
		t.Fatalf("article count = %d, want 2", len(articles))
	}
	for _, article := range articles {
		lowerURL := strings.ToLower(article.url)
		if strings.HasPrefix(lowerURL, "javascript:") || strings.HasPrefix(lowerURL, "data:") {
			t.Errorf("article %q stored unsafe url %q", article.guid, article.url)
		}
		if !strings.HasPrefix(lowerURL, "http://") && !strings.HasPrefix(lowerURL, "https://") {
			t.Errorf("article %q url = %q, want an http(s) fallback or empty", article.guid, article.url)
		}
		if article.canonicalURL != "" && !strings.HasPrefix(strings.ToLower(article.canonicalURL), "http") {
			t.Errorf("article %q canonical_url = %q, want empty or http(s)", article.guid, article.canonicalURL)
		}
	}
}

// TestPollerPreservesCustomFeedTitle proves a successful poll only auto-titles
// feeds that still carry their URL fallback title.
func TestPollerPreservesCustomFeedTitle(t *testing.T) {
	d := db.NewTestDB(t)
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Publisher Original Name</title>
    <link>http://%s</link>
    <description>fixture</description>
    <item>
      <title>Title story</title>
      <link>http://%s/title-story</link>
      <guid>title-guid</guid>
      <description><![CDATA[<p>Short teaser.</p>]]></description>
    </item>
  </channel>
</rss>
`, r.Host, r.Host)
	}))
	defer srv.Close()

	var customFeedID, defaultFeedID int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (url, title) VALUES (?, 'My Custom Feed Name') RETURNING id`,
		srv.URL+"/custom",
	).Scan(&customFeedID); err != nil {
		t.Fatalf("insert custom-titled feed: %v", err)
	}
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (url, title) VALUES (?, ?) RETURNING id`,
		srv.URL+"/default", srv.URL+"/default",
	).Scan(&defaultFeedID); err != nil {
		t.Fatalf("insert default-titled feed: %v", err)
	}

	poller := NewPoller(d, srv.Client(), &pollerTestEnqueuer{}, 1)
	for _, feedID := range []int64{customFeedID, defaultFeedID} {
		if err := poller.PollFeedNow(ctx, feedID); err != nil {
			t.Fatalf("PollFeedNow(%d): %v", feedID, err)
		}
	}

	var customTitle, defaultTitle string
	if err := d.QueryRow(ctx, `SELECT title FROM feeds WHERE id = ?`, customFeedID).Scan(&customTitle); err != nil {
		t.Fatalf("read custom feed title: %v", err)
	}
	if customTitle != "My Custom Feed Name" {
		t.Errorf("custom feed title = %q, want %q", customTitle, "My Custom Feed Name")
	}
	if err := d.QueryRow(ctx, `SELECT title FROM feeds WHERE id = ?`, defaultFeedID).Scan(&defaultTitle); err != nil {
		t.Fatalf("read default feed title: %v", err)
	}
	if defaultTitle != "Publisher Original Name" {
		t.Errorf("default feed title = %q, want %q", defaultTitle, "Publisher Original Name")
	}
}

// TestPollerStoresMissingValidatorsAsNull proves a 200 response without ETag
// or Last-Modified leaves those columns NULL, so a later conditional request
// treats them as absent rather than as empty strings.
func TestPollerStoresMissingValidatorsAsNull(t *testing.T) {
	d := db.NewTestDB(t)
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Validatorless Feed</title>
    <link>http://%s</link>
    <description>fixture</description>
  </channel>
</rss>
`, r.Host)
	}))
	defer srv.Close()

	var feedID int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (url, title) VALUES (?, 'Validatorless Feed') RETURNING id`,
		srv.URL+"/feed",
	).Scan(&feedID); err != nil {
		t.Fatalf("insert feed: %v", err)
	}

	poller := NewPoller(d, srv.Client(), &pollerTestEnqueuer{}, 1)
	if err := poller.PollFeedNow(ctx, feedID); err != nil {
		t.Fatalf("PollFeedNow: %v", err)
	}

	var etagNull, lastModifiedNull bool
	if err := d.QueryRow(ctx,
		`SELECT etag IS NULL, last_modified IS NULL FROM feeds WHERE id = ?`, feedID,
	).Scan(&etagNull, &lastModifiedNull); err != nil {
		t.Fatalf("read validator columns for feed %d: %v", feedID, err)
	}
	if !etagNull {
		t.Error("feed etag = '', want NULL when the response has no ETag header")
	}
	if !lastModifiedNull {
		t.Error("feed last_modified = '', want NULL when the response has no Last-Modified header")
	}
}

// TestPollerSkipsManualFeeds proves the due-feed query and PollFeedNow never
// fetch a manual read-it-later feed, even when it is unpaused and due.
func TestPollerSkipsManualFeeds(t *testing.T) {
	d := db.NewTestDB(t)
	ctx := context.Background()

	var mu sync.Mutex
	requests := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests[r.URL.Path]++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Manual Feed</title>
    <link>http://%s</link>
    <description>fixture</description>
  </channel>
</rss>
`, r.Host)
	}))
	defer srv.Close()

	var dueFeedID, nowFeedID int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (kind, url, title, paused, next_poll_at)
		 VALUES ('manual', ?, 'Manual Due', 0, NULL)
		 RETURNING id`,
		srv.URL+"/manual-due",
	).Scan(&dueFeedID); err != nil {
		t.Fatalf("insert due manual feed: %v", err)
	}
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (kind, url, title, paused)
		 VALUES ('manual', ?, 'Manual Now', 1)
		 RETURNING id`,
		srv.URL+"/manual-now",
	).Scan(&nowFeedID); err != nil {
		t.Fatalf("insert manual feed for PollFeedNow: %v", err)
	}

	poller := NewPoller(d, srv.Client(), &pollerTestEnqueuer{}, 1)
	poller.pollDueFeeds(ctx)

	state := pollerTestLoadFeed(t, d, dueFeedID)
	if state.lastPolledAt != nil || state.lastError != "" || state.errorCount != 0 {
		t.Errorf("pollDueFeeds touched manual feed: last_polled_at=%v last_error=%q error_count=%d",
			state.lastPolledAt, state.lastError, state.errorCount)
	}

	if err := poller.PollFeedNow(ctx, nowFeedID); err != nil {
		t.Fatalf("PollFeedNow(manual feed): %v", err)
	}
	state = pollerTestLoadFeed(t, d, nowFeedID)
	if state.lastPolledAt != nil || state.lastError != "" || state.errorCount != 0 || state.nextPollAt != nil {
		t.Errorf("PollFeedNow touched manual feed: last_polled_at=%v last_error=%q error_count=%d next_poll_at=%v",
			state.lastPolledAt, state.lastError, state.errorCount, state.nextPollAt)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{"/manual-due", "/manual-now"} {
		if requests[path] != 0 {
			t.Errorf("HTTP requests to %s = %d, want 0", path, requests[path])
		}
	}
}

// TestPollerSkipsUnsubscribedFeeds proves the due-feed query and PollFeedNow
// never fetch an unsubscribed feed, even when it is unpaused and due.
func TestPollerSkipsUnsubscribedFeeds(t *testing.T) {
	d := db.NewTestDB(t)
	ctx := context.Background()

	var mu sync.Mutex
	requests := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests[r.URL.Path]++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Unsubscribed Feed</title>
    <link>http://%s</link>
    <description>fixture</description>
  </channel>
</rss>
`, r.Host)
	}))
	defer srv.Close()

	unsubscribedAt := db.Now()
	var dueFeedID, nowFeedID int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (url, title, paused, next_poll_at, unsubscribed_at)
		 VALUES (?, 'Unsubscribed Due', 0, NULL, ?)
		 RETURNING id`,
		srv.URL+"/unsubscribed-due", unsubscribedAt,
	).Scan(&dueFeedID); err != nil {
		t.Fatalf("insert due unsubscribed feed: %v", err)
	}
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (url, title, paused, next_poll_at, unsubscribed_at)
		 VALUES (?, 'Unsubscribed Now', 0, NULL, ?)
		 RETURNING id`,
		srv.URL+"/unsubscribed-now", unsubscribedAt,
	).Scan(&nowFeedID); err != nil {
		t.Fatalf("insert unsubscribed feed for PollFeedNow: %v", err)
	}

	poller := NewPoller(d, srv.Client(), &pollerTestEnqueuer{}, 1)
	poller.pollDueFeeds(ctx)
	if err := poller.PollFeedNow(ctx, nowFeedID); err != nil {
		t.Fatalf("PollFeedNow(unsubscribed feed): %v", err)
	}

	for _, feedID := range []int64{dueFeedID, nowFeedID} {
		state := pollerTestLoadFeed(t, d, feedID)
		if state.lastPolledAt != nil || state.lastError != "" || state.errorCount != 0 || state.nextPollAt != nil {
			t.Errorf("unsubscribed feed %d was touched: last_polled_at=%v last_error=%q error_count=%d next_poll_at=%v",
				feedID, state.lastPolledAt, state.lastError, state.errorCount, state.nextPollAt)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{"/unsubscribed-due", "/unsubscribed-now"} {
		if requests[path] != 0 {
			t.Errorf("HTTP requests to %s = %d, want 0", path, requests[path])
		}
	}
}

// TestPollerSkipsInsertAfterUnsubscribeDuringFetch proves a poll that was
// already fetching when the feed was unsubscribed inserts no articles,
// enqueues no follow-up jobs, and leaves the feed's poll metadata untouched.
func TestPollerSkipsInsertAfterUnsubscribeDuringFetch(t *testing.T) {
	d := db.NewTestDB(t)
	ctx := context.Background()

	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		fmt.Fprintf(w, pollerTestUndatedFeed, "http://"+r.Host)
	}))
	defer srv.Close()

	var feedID int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (url, title) VALUES (?, 'Race Feed') RETURNING id`,
		srv.URL+"/feed",
	).Scan(&feedID); err != nil {
		t.Fatalf("insert feed: %v", err)
	}

	enqueuer := &pollerTestEnqueuer{}
	poller := NewPoller(d, srv.Client(), enqueuer, 1)

	pollDone := make(chan error, 1)
	go func() { pollDone <- poller.PollFeedNow(ctx, feedID) }()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("poll fetch did not start")
	}
	if _, err := d.Exec(ctx,
		`UPDATE feeds SET unsubscribed_at = ?, paused = 1 WHERE id = ?`,
		db.Now(), feedID,
	); err != nil {
		t.Fatalf("unsubscribe feed during fetch: %v", err)
	}
	close(release)

	select {
	case err := <-pollDone:
		if err != nil {
			t.Fatalf("PollFeedNow after in-flight unsubscribe: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("PollFeedNow did not finish")
	}

	if got := pollerTestCountArticles(t, d, feedID); got != 0 {
		t.Errorf("article count after in-flight unsubscribe = %d, want 0", got)
	}
	if jobs := enqueuer.snapshot(); len(jobs) != 0 {
		t.Errorf("jobs enqueued after in-flight unsubscribe = %d, want 0: %+v", len(jobs), jobs)
	}
	state := pollerTestLoadFeed(t, d, feedID)
	if state.lastPolledAt != nil {
		t.Errorf("last_polled_at after in-flight unsubscribe = %v, want NULL", state.lastPolledAt)
	}
}

// TestPollerFailureSkipsUnsubscribedFeed proves a failure that arrives after
// the feed was unsubscribed does not increment its error state.
func TestPollerFailureSkipsUnsubscribedFeed(t *testing.T) {
	d := db.NewTestDB(t)
	ctx := context.Background()

	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	var feedID int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (url, title) VALUES (?, 'Failing Race Feed') RETURNING id`,
		srv.URL+"/feed",
	).Scan(&feedID); err != nil {
		t.Fatalf("insert feed: %v", err)
	}

	poller := NewPoller(d, srv.Client(), &pollerTestEnqueuer{}, 1)

	pollDone := make(chan error, 1)
	go func() { pollDone <- poller.PollFeedNow(ctx, feedID) }()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("poll fetch did not start")
	}
	if _, err := d.Exec(ctx,
		`UPDATE feeds SET unsubscribed_at = ?, paused = 1 WHERE id = ?`,
		db.Now(), feedID,
	); err != nil {
		t.Fatalf("unsubscribe feed during failing fetch: %v", err)
	}
	close(release)

	select {
	case err := <-pollDone:
		if err != nil {
			t.Fatalf("PollFeedNow after in-flight unsubscribe: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("PollFeedNow did not finish")
	}

	state := pollerTestLoadFeed(t, d, feedID)
	if state.errorCount != 0 {
		t.Errorf("error_count after in-flight unsubscribe = %d, want 0", state.errorCount)
	}
	if state.lastError != "" {
		t.Errorf("last_error after in-flight unsubscribe = %q, want NULL", state.lastError)
	}
	if state.lastPolledAt != nil {
		t.Errorf("last_polled_at after in-flight unsubscribe = %v, want NULL", state.lastPolledAt)
	}
}

func TestIgnoredFeedItemSkipsProcessing(t *testing.T) {
	ctx := context.Background()
	d := db.NewTestDB(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprint(w, `<rss version="2.0"><channel><title>News</title><item><title>Coupon codes</title><guid>offer</guid></item><item><title>Reporting</title><guid>news</guid></item></channel></rss>`)
	}))
	defer srv.Close()
	var feedID int64
	if err := d.WriteQueryRow(ctx, "INSERT INTO feeds(url,title) VALUES (?, 'News') RETURNING id", srv.URL).Scan(&feedID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, "INSERT INTO ignore_rules(phrase,feed_id) VALUES ('coupon',?)", feedID); err != nil {
		t.Fatal(err)
	}
	queue := &pollerTestEnqueuer{}
	if err := NewPoller(d, srv.Client(), queue, 1).PollFeedNow(ctx, feedID); err != nil {
		t.Fatal(err)
	}
	rows := pollerTestLoadArticles(t, d, feedID)
	if len(rows) != 2 {
		t.Fatal("ignored source must remain recoverable")
	}
	keep := pollerTestFindArticle(t, rows, "news")
	jobs := queue.snapshot()
	if len(jobs) != 1 || !strings.HasSuffix(jobs[0].dedupeKey, fmt.Sprintf(":%d", keep.id)) {
		t.Fatalf("unexpected jobs: %+v", jobs)
	}
}
