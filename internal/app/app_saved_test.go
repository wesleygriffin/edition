package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/obra/edition/internal/config"
	"github.com/obra/edition/internal/db"
	"github.com/obra/edition/internal/jobs"
	"github.com/obra/edition/internal/model"
)

// appSavedEmbedder records the model it was asked to embed with and returns a
// fixed vector for every input text.
type appSavedEmbedder struct {
	model string
	texts []string
	vec   []float32
}

func (e *appSavedEmbedder) Embed(_ context.Context, model string, texts []string) ([][]float32, error) {
	e.model = model
	e.texts = append(e.texts, texts...)
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = e.vec
	}
	return out, nil
}

// appSavedDecider accepts every prompt with zero confidence. The saved
// pipeline never calls it, but aiReady requires a non-nil Decider.
type appSavedDecider struct{}

func (d *appSavedDecider) Decide(_ context.Context, _ string, _ string, prompts map[string]string) (map[string]float64, error) {
	out := make(map[string]float64, len(prompts))
	for name := range prompts {
		out[name] = 0
	}
	return out, nil
}

// appSavedLLM is an inert TextGenerator for app wiring.
type appSavedLLM struct{}

func (l *appSavedLLM) GenerateJSON(_ context.Context, _ string, _ string, _ string, _ any) error {
	return nil
}

// appSavedPage is a readable article with rich markup, unsafe markup, and a
// sentinel word for the full-text index.
func appSavedPage() string {
	const paragraph = "The workshop shelves are crowded with half-finished radios, brass fittings, and glass tubes that glow with a warm orange light. Every clock on the bench tells a slightly different story about the passage of time."
	var body strings.Builder
	for i := 0; i < 8; i++ {
		fmt.Fprintf(&body, "<p>%s</p>\n", paragraph)
	}
	body.WriteString("<p>The saved bookmark is called zorblaxsentinel.</p>\n")
	body.WriteString(`<figure><img src="/images/figure.png" alt="bench"><figcaption>A bench full of clocks</figcaption></figure>`)
	body.WriteString(`<blockquote>Time is a river.</blockquote>`)
	body.WriteString(`<pre><code>fmt.Println("tick")</code></pre>`)
	body.WriteString(`<p>Read <a href="/related/story">the related story</a> and <a href="javascript:alert(2)">a bad link</a>.</p>`)
	body.WriteString(`<script>alert("xss")</script>`)
	body.WriteString(`<img src="x" onerror="alert(3)">`)

	return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Real Extracted Title</title>
<meta property="og:site_name" content="Example Site">
<meta property="og:image" content="/cover.jpg">
</head>
<body>
<nav>Menu chrome should be dropped.</nav>
<article>
<h1>Real Extracted Title</h1>
` + body.String() + `
</article>
<footer>Footer chrome should be dropped.</footer>
</body>
</html>`
}

// appSavedRefetchedPage is appSavedPage with distinct body and title text so a
// refetch is observable.
func appSavedRefetchedPage() string {
	return strings.NewReplacer(
		"zorblaxsentinel", "refetchedsentinel",
		"Real Extracted Title", "Refetched Extracted Title",
	).Replace(appSavedPage())
}

// appSavedRequest sends one authenticated JSON request to the app server and
// decodes a successful response into out.
func appSavedRequest(t *testing.T, client *http.Client, method, url, token string, body any, out any) int {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s %s body: %v", method, url, err)
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, url, err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("%s %s: read body: %v", method, url, err)
	}
	if out != nil && response.StatusCode >= 200 && response.StatusCode < 300 {
		if err := json.Unmarshal(payload, out); err != nil {
			t.Fatalf("%s %s: decode %q: %v", method, url, payload, err)
		}
	}
	return response.StatusCode
}

// TestSavedURLWaitFalsePipelineEndToEnd proves the whole read-it-later worker
// path through the real app wiring: Bearer-authenticated POST /api/saved with
// wait:false returns immediately, the hydrate job extracts readable content and
// enqueues embed, the embed job stores a vector without enqueueing clustering
// or topic work, and the saved stream plus article endpoint serve the result.
func TestSavedURLWaitFalsePipelineEndToEnd(t *testing.T) {
	ctx := context.Background()

	articleServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/story" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, appSavedPage())
	}))
	defer articleServer.Close()

	d := db.NewTestDB(t)
	embedder := &appSavedEmbedder{vec: []float32{0.11, 0.25, 0.37, 0.49}}
	application, err := New(ctx, config.Config{
		Password:          "hunter2",
		SessionSecret:     "app-saved-test-session-secret",
		APIToken:          "ed_app_saved_e2e_token",
		OpenAIBaseURL:     "http://127.0.0.1:1",
		EmbedModel:        "test-embed",
		DeciderModel:      "test-decider",
		LLMModel:          "test-llm",
		AllowPrivateFeeds: true,
		Timezone:          "UTC",
	},
		WithDB(d),
		WithOpenAIClients(embedder, &appSavedDecider{}, &appSavedLLM{}),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	apiServer := httptest.NewServer(application.Handler)
	defer apiServer.Close()
	client := apiServer.Client()

	var saved struct {
		Article      model.Article `json:"article"`
		Created      bool          `json:"created"`
		Deduplicated bool          `json:"deduplicated"`
	}
	status := appSavedRequest(t, client, http.MethodPost, apiServer.URL+"/api/saved",
		"ed_app_saved_e2e_token",
		map[string]any{
			"url":       articleServer.URL + "/story",
			"saved_via": "api",
			"wait":      false,
		},
		&saved)
	if status != http.StatusCreated {
		t.Fatalf("POST /api/saved status = %d, want 201", status)
	}
	if !saved.Created || saved.Deduplicated {
		t.Errorf("created/deduplicated = %v/%v, want true/false", saved.Created, saved.Deduplicated)
	}
	article := saved.Article
	if article.ID <= 0 {
		t.Fatalf("saved article id = %d, want positive", article.ID)
	}
	if article.ExtractionStatus != "none" {
		t.Errorf("wait=false extraction_status = %q, want none", article.ExtractionStatus)
	}
	if !article.IsSaved || article.IsRead {
		t.Errorf("is_saved/is_read = %v/%v, want true/false", article.IsSaved, article.IsRead)
	}
	if article.FeedKind != "manual" {
		t.Errorf("feed_kind = %q, want manual", article.FeedKind)
	}
	before := savedSourceMeta(t, article.SourceMeta)
	if before["title_source"] != "fallback" {
		t.Errorf("title_source before hydrate = %v, want fallback", before["title_source"])
	}
	if article.Title != "127.0.0.1/story" {
		t.Errorf("fallback title = %q, want 127.0.0.1/story", article.Title)
	}

	// The immediate response leaves exactly one pending hydrate job.
	var hydrateKind string
	if err := d.QueryRow(ctx,
		`SELECT kind FROM jobs WHERE status = 'pending' ORDER BY id LIMIT 1`).Scan(&hydrateKind); err != nil {
		t.Fatalf("load pending job: %v", err)
	}
	if hydrateKind != "hydrate" {
		t.Fatalf("pending job kind = %q, want hydrate", hydrateKind)
	}
	if hydrateKind != jobs.KindHydrate {
		t.Fatalf("pending job kind = %q, want jobs.KindHydrate %q", hydrateKind, jobs.KindHydrate)
	}

	// Run the hydrate worker.
	ran, err := application.Queue.RunOnce(ctx)
	if err != nil {
		t.Fatalf("run hydrate job: %v", err)
	}
	if !ran {
		t.Fatal("hydrate job was not claimed")
	}

	var (
		extractedHTML   string
		extractedText   string
		title           string
		extractionState string
		sourceMetaRaw   string
		stateUpdatedAt  string
	)
	if err := d.QueryRow(ctx, `
		SELECT COALESCE(extracted_html, ''), COALESCE(extracted_text, ''), title,
		       extraction_status, COALESCE(source_meta, 'null'), state_updated_at
		FROM articles WHERE id = ?`, article.ID).Scan(
		&extractedHTML, &extractedText, &title, &extractionState,
		&sourceMetaRaw, &stateUpdatedAt); err != nil {
		t.Fatalf("load hydrated article: %v", err)
	}
	if extractionState != "ok" {
		t.Fatalf("extraction_status after hydrate = %q, want ok (html %q)", extractionState, extractedHTML)
	}
	if title != "Real Extracted Title" {
		t.Errorf("title after hydrate = %q, want Real Extracted Title", title)
	}
	if !strings.Contains(extractedText, "zorblaxsentinel") {
		t.Errorf("extracted_text missing page body: %q", extractedText)
	}
	if !strings.Contains(extractedHTML, "<figure>") || !strings.Contains(extractedHTML, "<figcaption>") {
		t.Errorf("extracted_html lost figure markup: %q", extractedHTML)
	}
	if !strings.Contains(extractedHTML, articleServer.URL+"/images/figure.png") {
		t.Errorf("extracted_html did not resolve the relative image: %q", extractedHTML)
	}
	if strings.Contains(extractedHTML, "<script") || strings.Contains(extractedHTML, "onerror") ||
		strings.Contains(extractedHTML, "javascript:") {
		t.Errorf("extracted_html kept unsafe markup: %q", extractedHTML)
	}
	meta := savedSourceMeta(t, json.RawMessage(sourceMetaRaw))
	if meta["title_source"] != "extracted" {
		t.Errorf("title_source after hydrate = %v, want extracted", meta["title_source"])
	}
	if meta["site_name"] != "Example Site" {
		t.Errorf("site_name after hydrate = %v, want Example Site", meta["site_name"])
	}
	if _, present := meta["extraction_error"]; present {
		t.Errorf("extraction_error persisted after successful hydrate: %v", meta["extraction_error"])
	}
	if stateUpdatedAt <= article.StateUpdatedAt.Format(db.TimeFormat) {
		t.Errorf("state_updated_at = %q did not advance past %q",
			stateUpdatedAt, article.StateUpdatedAt.Format(db.TimeFormat))
	}
	var ftsCount int
	if err := d.QueryRow(ctx,
		`SELECT count(*) FROM articles_fts WHERE articles_fts MATCH 'zorblaxsentinel'`).Scan(&ftsCount); err != nil {
		t.Fatalf("query articles_fts: %v", err)
	}
	if ftsCount != 1 {
		t.Errorf("articles_fts matches for zorblaxsentinel = %d, want 1", ftsCount)
	}

	// Hydrate enqueues embed for manual articles because the app has AI wiring.
	var embedKind string
	if err := d.QueryRow(ctx,
		`SELECT kind FROM jobs WHERE status = 'pending' ORDER BY id LIMIT 1`).Scan(&embedKind); err != nil {
		t.Fatalf("load pending job after hydrate: %v", err)
	}
	if embedKind != jobs.KindEmbed {
		t.Fatalf("pending job after hydrate = %q, want jobs.KindEmbed %q", embedKind, jobs.KindEmbed)
	}

	// Run the embed worker.
	ran, err = application.Queue.RunOnce(ctx)
	if err != nil {
		t.Fatalf("run embed job: %v", err)
	}
	if !ran {
		t.Fatal("embed job was not claimed")
	}
	if embedder.model != "test-embed" {
		t.Errorf("embed model = %q, want test-embed", embedder.model)
	}
	if len(embedder.texts) != 1 || !strings.Contains(embedder.texts[0], "Real Extracted Title") {
		t.Errorf("embedding input = %q, want the hydrated title", embedder.texts)
	}

	var (
		dims   int
		vector []byte
	)
	if err := d.QueryRow(ctx, `
		SELECT dims, embedding FROM article_embeddings
		WHERE article_id = ? AND model = ?`, article.ID, "test-embed").Scan(&dims, &vector); err != nil {
		t.Fatalf("load stored embedding: %v", err)
	}
	if dims != 4 {
		t.Errorf("stored embedding dims = %d, want 4", dims)
	}
	decoded, err := db.DecodeVector(vector)
	if err != nil {
		t.Fatalf("decode stored embedding: %v", err)
	}
	if len(decoded) != 4 || decoded[0] != embedder.vec[0] || decoded[3] != embedder.vec[3] {
		t.Errorf("stored embedding = %v, want %v", decoded, embedder.vec)
	}

	var downstreamCount int
	if err := d.QueryRow(ctx,
		`SELECT count(*) FROM jobs WHERE kind IN ('story_cluster', 'topic_assign')`).Scan(&downstreamCount); err != nil {
		t.Fatalf("count downstream jobs: %v", err)
	}
	if downstreamCount != 0 {
		t.Errorf("manual embed enqueued %d clustering/topic jobs, want 0", downstreamCount)
	}
	var pendingCount int
	if err := d.QueryRow(ctx,
		`SELECT count(*) FROM jobs WHERE status = 'pending'`).Scan(&pendingCount); err != nil {
		t.Fatalf("count pending jobs: %v", err)
	}
	if pendingCount != 0 {
		t.Errorf("pending jobs after embed = %d, want 0", pendingCount)
	}

	// GET /api/stream?scope=saved&filter=unread serves the hydrated bookmark.
	var page model.StreamPage
	status = appSavedRequest(t, client, http.MethodGet,
		apiServer.URL+"/api/stream?scope=saved&filter=unread&sort=chrono",
		"ed_app_saved_e2e_token", nil, &page)
	if status != http.StatusOK {
		t.Fatalf("GET /api/stream status = %d, want 200", status)
	}
	var found *model.StreamItem
	for i := range page.Items {
		if page.Items[i].Kind == "article" && page.Items[i].ID == article.ID {
			found = &page.Items[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("saved stream missing article %d: %+v", article.ID, page.Items)
	}
	if found.Headline != "Real Extracted Title" {
		t.Errorf("stream headline = %q, want Real Extracted Title", found.Headline)
	}
	if found.FeedKind != "manual" || !found.IsSaved || found.IsRead {
		t.Errorf("stream item feed_kind/is_saved/is_read = %q/%v/%v, want manual/true/false",
			found.FeedKind, found.IsSaved, found.IsRead)
	}

	// GET /api/articles/{id} serves the sanitized readable copy.
	var fetched model.Article
	status = appSavedRequest(t, client, http.MethodGet,
		fmt.Sprintf("%s/api/articles/%d", apiServer.URL, article.ID),
		"ed_app_saved_e2e_token", nil, &fetched)
	if status != http.StatusOK {
		t.Fatalf("GET /api/articles/%d status = %d, want 200", article.ID, status)
	}
	if fetched.ExtractedHTML != extractedHTML {
		t.Errorf("article extracted_html differs from stored row")
	}
	if !strings.Contains(fetched.ExtractedHTML, "zorblaxsentinel") {
		t.Errorf("article extracted_html missing body text: %q", fetched.ExtractedHTML)
	}
	if strings.Contains(fetched.ExtractedHTML, "javascript:") {
		t.Errorf("article extracted_html kept a javascript: link: %q", fetched.ExtractedHTML)
	}
	if fetched.ExtractionStatus != "ok" {
		t.Errorf("article extraction_status = %q, want ok", fetched.ExtractionStatus)
	}
}

// TestSavedRefetchEnqueuesFreshEmbed proves a refetch is not suppressed by the
// completed embed job's dedupe key: the refetched body is stored, a second embed
// job is claimed by the real queue, and article_embeddings changes.
func TestSavedRefetchEnqueuesFreshEmbed(t *testing.T) {
	ctx := context.Background()

	var pageBody atomic.Value
	pageBody.Store(appSavedPage())
	articleServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/story" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, pageBody.Load().(string))
	}))
	defer articleServer.Close()

	d := db.NewTestDB(t)
	firstVector := []float32{0.11, 0.25, 0.37, 0.49}
	secondVector := []float32{0.91, 0.82, 0.73, 0.64}
	embedder := &appSavedEmbedder{vec: firstVector}
	application, err := New(ctx, config.Config{
		Password:          "hunter2",
		SessionSecret:     "app-saved-test-session-secret",
		APIToken:          "ed_app_refetch_e2e_token",
		OpenAIBaseURL:     "http://127.0.0.1:1",
		EmbedModel:        "test-embed",
		DeciderModel:      "test-decider",
		LLMModel:          "test-llm",
		AllowPrivateFeeds: true,
		Timezone:          "UTC",
	},
		WithDB(d),
		WithOpenAIClients(embedder, &appSavedDecider{}, &appSavedLLM{}),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	apiServer := httptest.NewServer(application.Handler)
	defer apiServer.Close()
	client := apiServer.Client()

	var saved struct {
		Article model.Article `json:"article"`
		Created bool          `json:"created"`
	}
	status := appSavedRequest(t, client, http.MethodPost, apiServer.URL+"/api/saved",
		"ed_app_refetch_e2e_token",
		map[string]any{
			"url":          articleServer.URL + "/story",
			"content_html": appSavedPage(),
		},
		&saved)
	if status != http.StatusCreated || !saved.Created {
		t.Fatalf("POST /api/saved status/created = %d/%v, want 201/true", status, saved.Created)
	}
	articleID := saved.Article.ID
	if articleID <= 0 {
		t.Fatalf("saved article id = %d, want positive", articleID)
	}

	ran, err := application.Queue.RunOnce(ctx)
	if err != nil {
		t.Fatalf("run initial embed job: %v", err)
	}
	if !ran {
		t.Fatal("initial embed job was not claimed")
	}
	var embedJobs int
	if err := d.QueryRow(ctx,
		`SELECT count(*) FROM jobs WHERE kind = ? AND status = 'done'`, jobs.KindEmbed).Scan(&embedJobs); err != nil {
		t.Fatalf("count completed embed jobs: %v", err)
	}
	if embedJobs != 1 {
		t.Fatalf("completed embed jobs after initial save = %d, want 1", embedJobs)
	}
	stored := loadStoredEmbedding(t, d, articleID)
	if stored[0] != firstVector[0] || stored[3] != firstVector[3] {
		t.Fatalf("initial embedding = %v, want %v", stored, firstVector)
	}

	pageBody.Store(appSavedRefetchedPage())
	embedder.vec = secondVector
	var refetched struct {
		Article model.Article `json:"article"`
	}
	status = appSavedRequest(t, client, http.MethodPost,
		fmt.Sprintf("%s/api/saved/%d/refetch", apiServer.URL, articleID),
		"ed_app_refetch_e2e_token", nil, &refetched)
	if status != http.StatusOK {
		t.Fatalf("POST refetch status = %d, want 200", status)
	}
	if refetched.Article.ExtractionStatus != "ok" ||
		!strings.Contains(refetched.Article.ExtractedText, "refetchedsentinel") {
		t.Fatalf("refetched extraction = %q/%q, want ok with refetchedsentinel",
			refetched.Article.ExtractionStatus, refetched.Article.ExtractedText)
	}

	var pending int
	if err := d.QueryRow(ctx,
		`SELECT count(*) FROM jobs WHERE kind = ? AND status = 'pending'`, jobs.KindEmbed).Scan(&pending); err != nil {
		t.Fatalf("count pending embed jobs: %v", err)
	}
	if pending != 1 {
		t.Fatalf("pending embed jobs after refetch = %d, want 1 (dedupe key must not suppress it)", pending)
	}
	ran, err = application.Queue.RunOnce(ctx)
	if err != nil {
		t.Fatalf("run refetch embed job: %v", err)
	}
	if !ran {
		t.Fatal("refetch embed job was not claimed")
	}
	stored = loadStoredEmbedding(t, d, articleID)
	if stored[0] != secondVector[0] || stored[3] != secondVector[3] {
		t.Fatalf("embedding after refetch = %v, want %v", stored, secondVector)
	}
}

// loadStoredEmbedding decodes the embedding stored for one article in the test
// model.
func loadStoredEmbedding(t *testing.T, d *db.DB, articleID int64) []float32 {
	t.Helper()
	var raw []byte
	if err := d.QueryRow(context.Background(), `
		SELECT embedding FROM article_embeddings
		WHERE article_id = ? AND model = ?`, articleID, "test-embed").Scan(&raw); err != nil {
		t.Fatalf("load stored embedding: %v", err)
	}
	decoded, err := db.DecodeVector(raw)
	if err != nil {
		t.Fatalf("decode stored embedding: %v", err)
	}
	return decoded
}

// savedSourceMeta decodes one article's source_meta JSON into a map.
func savedSourceMeta(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	meta := map[string]any{}
	if len(raw) == 0 || string(raw) == "null" {
		return meta
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatalf("decode source_meta %q: %v", raw, err)
	}
	return meta
}
