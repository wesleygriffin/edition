package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/obra/edition/internal/api"
	"github.com/obra/edition/internal/app"
	"github.com/obra/edition/internal/config"
	"github.com/obra/edition/internal/db"
	"github.com/obra/edition/internal/jobs"
	"github.com/obra/edition/internal/model"
	"github.com/obra/edition/internal/service"
)

// fixtureSite serves two RSS feeds and the readable story pages their
// linkblog entries point at. Feed URLs use the server's 127.0.0.1 address
// while story links use localhost so ExtractLinkedURLs treats them as
// external.
type fixtureSite struct {
	server *httptest.Server
	base   string
	alias  string
}

type rssItem struct {
	title       string
	link        string
	guid        string
	description string
	published   time.Time
}

func newFixtureSite(t *testing.T) *fixtureSite {
	t.Helper()

	now := time.Now().UTC().Truncate(time.Second)
	site := &fixtureSite{}

	alphaItems := []rssItem{
		{
			title: "Planet Labs unveils AGI-7 imaging satellite",
			link:  "http://127.0.0.1/articles/planet-agi7",
			guid:  "alpha-agi7",
			description: "<p>" + strings.Repeat(
				"Planet Labs said its new AGI-7 imaging satellite will double the resolution of its current fleet and collect daily imagery of every landmass. ", 3,
			) + "</p><p>Read the <a href=\"ALIAS/story/planet-agi7\">full report</a>.</p>",
			published: now.Add(-2 * time.Hour),
		},
		{
			title: "Harbor Coffee opens new roastery downtown",
			link:  "http://127.0.0.1/articles/coffee",
			guid:  "alpha-coffee",
			description: "<p>" + strings.Repeat(
				"Harbor Coffee opened a new roastery downtown this week, adding a tasting bar, a cupping lab, and a small-batch roasting line for its wholesale customers. ", 3,
			) + "</p>",
			published: now.Add(-90 * time.Minute),
		},
		{
			title: "Planet Labs wins Pelican-9 weather contract",
			link:  "http://127.0.0.1/articles/planet-pelican",
			guid:  "alpha-pelican",
			description: "<p>" + strings.Repeat(
				"Planet Labs won a Pelican-9 weather contract that covers three years of daily atmospheric measurements for a national forecasting agency. ", 3,
			) + "</p><p>Read the <a href=\"ALIAS/story/planet-pelican\">full report</a>.</p>",
			published: now.Add(-80 * time.Minute),
		},
		{
			title: "Planet Labs expands AGI-5 ground station network",
			link:  "http://127.0.0.1/articles/planet-agi5",
			guid:  "alpha-agi5",
			description: "<p>" + strings.Repeat(
				"Planet Labs is expanding the AGI-5 ground station network with four new antennas to shorten downlink times for its imaging satellites. ", 3,
			) + "</p>",
			published: now.Add(-70 * time.Minute),
		},
	}

	betaItems := []rssItem{
		{
			title:       "Planet Labs' AGI-7 launch, explained",
			link:        "http://127.0.0.1/linkblog/agi7",
			guid:        "beta-agi7",
			description: "<p>Planet Labs' AGI-7 imaging satellite is the talk of the industry. <a href=\"ALIAS/story/planet-agi7\">Read the full report</a>.</p>",
			published:   now.Add(-60 * time.Minute),
		},
		{
			title:       "Planet Labs lands Pelican-9 weather deal",
			link:        "http://127.0.0.1/linkblog/pelican",
			guid:        "beta-pelican",
			description: "<p>Planet Labs signed a Pelican-9 weather contract with a forecasting agency. <a href=\"ALIAS/story/planet-pelican\">Details here</a>.</p>",
			published:   now.Add(-50 * time.Minute),
		},
		{
			title:       "Morning coffee roundup: roastery openings",
			link:        "http://127.0.0.1/linkblog/coffee",
			guid:        "beta-coffee",
			description: "<p>Harbor Coffee and two other roasters opened new tasting rooms this week. <a href=\"ALIAS/story/coffee\">Read the roundup</a>.</p>",
			published:   now.Add(-40 * time.Minute),
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /feeds/alpha.xml", func(w http.ResponseWriter, r *http.Request) {
		writeRSS(t, w, site.base, site.alias, "Alpha Ledger", alphaItems)
	})
	mux.HandleFunc("GET /feeds/beta.xml", func(w http.ResponseWriter, r *http.Request) {
		writeRSS(t, w, site.base, site.alias, "Beta Linkblog", betaItems)
	})
	mux.HandleFunc("GET /story/planet-agi7", func(w http.ResponseWriter, r *http.Request) {
		writeStoryPage(t, w, "Planet Labs unveils AGI-7 imaging satellite",
			"Planet Labs announced the AGI-7 imaging satellite, saying it will double the resolution of its current fleet. "+
				"Executives said the satellite collects daily imagery of every landmass and supports disaster response customers. "+
				"The AGI-7 launch is scheduled for later this year, and the company expects the satellite to remain operational for seven years.")
	})
	mux.HandleFunc("GET /story/planet-pelican", func(w http.ResponseWriter, r *http.Request) {
		writeStoryPage(t, w, "Planet Labs wins Pelican-9 weather contract",
			"Planet Labs won the Pelican-9 weather contract covering three years of daily atmospheric measurements. "+
				"The forecasting agency said the contract extends a pilot program that started last spring. "+
				"Planet Labs will deliver the first Pelican-9 data products in the next quarter.")
	})
	mux.HandleFunc("GET /story/coffee", func(w http.ResponseWriter, r *http.Request) {
		writeStoryPage(t, w, "Harbor Coffee opens new roastery downtown",
			"Harbor Coffee opened a new roastery downtown with a tasting bar and a cupping lab. "+
				"The company said the roastery adds a small-batch roasting line for wholesale customers. "+
				"Harbor Coffee plans to host public cuppings every weekend.")
	})

	site.server = httptest.NewServer(mux)
	t.Cleanup(site.server.Close)
	site.base = site.server.URL
	parsed, err := url.Parse(site.server.URL)
	if err != nil {
		t.Fatalf("parse fixture server URL: %v", err)
	}
	site.alias = "http://localhost:" + parsed.Port()
	return site
}

func (s *fixtureSite) alphaFeedURL() string { return s.base + "/feeds/alpha.xml" }
func (s *fixtureSite) betaFeedURL() string  { return s.base + "/feeds/beta.xml" }

func writeRSS(t *testing.T, w http.ResponseWriter, base, alias, title string, items []rssItem) {
	t.Helper()

	var body strings.Builder
	body.WriteString(`<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel>`)
	fmt.Fprintf(&body, "<title>%s</title><link>%s</link><description>%s</description>", title, base, title)
	for _, item := range items {
		fmt.Fprintf(&body, "<item><title>%s</title><link>%s</link><guid isPermaLink=\"false\">%s</guid><pubDate>%s</pubDate><description><![CDATA[%s]]></description></item>",
			item.title,
			item.link,
			item.guid,
			item.published.Format(time.RFC1123Z),
			strings.ReplaceAll(item.description, "ALIAS", alias),
		)
	}
	body.WriteString("</channel></rss>")

	w.Header().Set("Content-Type", "application/rss+xml")
	if _, err := io.WriteString(w, body.String()); err != nil {
		t.Errorf("write RSS feed: %v", err)
	}
}

func writeStoryPage(t *testing.T, w http.ResponseWriter, title, paragraph string) {
	t.Helper()

	page := "<!doctype html><html><head><meta charset=\"utf-8\"><title>" + title + "</title></head><body><article><h1>" +
		title + "</h1><p>" + paragraph + "</p></article></body></html>"
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if _, err := io.WriteString(w, page); err != nil {
		t.Errorf("write story page: %v", err)
	}
}

// newFakeOpenAI serves deterministic embeddings, model decisions, and
// JSON model responses from the exact paths the OpenAI client uses.
func newFakeOpenAI(t *testing.T) *httptest.Server {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/embeddings", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		data := make([]map[string]any, len(request.Input))
		for i, text := range request.Input {
			data[i] = map[string]any{"index": i, "embedding": fakeEmbedding(text)}
		}
		writeFakeJSON(t, w, map[string]any{"data": data})
	})

	mux.HandleFunc("POST /v1/responses", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model        string `json:"model"`
			Instructions string `json:"instructions"`
			Input        string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		var payload any
		switch {
		case strings.Contains(request.Instructions, "Score each question"):
			var input struct {
				State     string
				Questions map[string]string
			}
			if err := json.Unmarshal([]byte(request.Input), &input); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			scores := make(map[string]float64)
			for key := range input.Questions {
				scores[key] = fakeDecisionScore(input.State, key)
			}
			payload = scores
		case strings.Contains(request.Instructions, "sidebar topic feeds"):
			plan, err := fakeTopicPlan(strings.TrimPrefix(request.Input, "Return a JSON object.\n\n"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			payload = plan
		case strings.Contains(request.Instructions, "neutral journalistic"):
			payload = map[string]string{
				"headline": "Planet Labs' AGI-7 imaging satellite launch",
				"overview_md": "## Two sources agree\n\n" +
					"Planet Labs announced the AGI-7 imaging satellite, according to " +
					"[Alpha Ledger](http://alpha.example) and [Beta Linkblog](http://beta.example).\n\n" +
					"- Alpha Ledger emphasized the instrument specifications.\n" +
					"- Beta Linkblog emphasized the launch timing.",
			}
		default:
			payload = map[string]string{
				"headline":    "Synthetic story",
				"overview_md": "## Summary\n\nA synthetic neutral overview.",
			}
		}

		text, err := json.Marshal(payload)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeFakeJSON(t, w, map[string]any{
			"output": []any{
				map[string]any{
					"type": "message",
					"content": []any{
						map[string]any{"type": "output_text", "text": string(text)},
					},
				},
			},
		})
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func writeFakeJSON(t *testing.T, w http.ResponseWriter, payload any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		t.Errorf("encode fake OpenAI response: %v", err)
	}
}

// fakeEmbedding maps the fixture story themes onto orthogonal basis vectors.
func fakeEmbedding(text string) []float32 {
	vector := make([]float32, 8)
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "coffee"), strings.Contains(lower, "roastery"), strings.Contains(lower, "cupping"):
		vector[1] = 1
	case strings.Contains(lower, "planet"), strings.Contains(lower, "satellite"),
		strings.Contains(lower, "orbital"), strings.Contains(lower, "agi-"),
		strings.Contains(lower, "pelican"):
		vector[0] = 1
	default:
		vector[2] = 1
	}
	return vector
}

// fakeDecisionScore answers production story clustering, evaluation story
// clustering, and topic assignment prompts deterministically. Only the AGI-7
// pair is judged the same specific news event.
func fakeDecisionScore(state, key string) float64 {
	switch {
	case strings.HasPrefix(state, "New article\n"):
		newArticle, candidates, ok := strings.Cut(state, "\nCandidates\n")
		if !ok || !strings.Contains(newArticle, "AGI-7") {
			return 0.05
		}
		number := strings.TrimPrefix(key, "cand_")
		for _, block := range strings.Split(candidates, "\nCandidate ") {
			block = strings.TrimPrefix(block, "Candidate ")
			if strings.HasPrefix(block, number+" ") && strings.Contains(block, "AGI-7") {
				return 0.95
			}
		}
		return 0.05
	case strings.HasPrefix(state, "New article:"):
		return 0.9
	default:
		// Topic assignment state starts with "Article title:".
		if strings.Contains(state, "Planet") {
			return 0.9
		}
		return 0.05
	}
}

func fakeTopicPlan(input string) (map[string]any, error) {
	var request struct {
		Clusters []struct {
			Index int `json:"index"`
			Size  int `json:"size"`
		} `json:"clusters"`
	}
	if err := json.Unmarshal([]byte(input), &request); err != nil {
		return nil, fmt.Errorf("decode topic discovery input: %w", err)
	}

	plan := map[string]any{"keep": []any{}, "create": []any{}, "archive": []any{}}
	if len(request.Clusters) == 0 {
		return plan, nil
	}
	best := request.Clusters[0]
	for _, cluster := range request.Clusters[1:] {
		if cluster.Size > best.Size {
			best = cluster
		}
	}
	plan["create"] = []any{
		map[string]any{
			"slug":            "space",
			"name":            "Space",
			"description":     "Spaceflight, satellites, and orbital imaging",
			"cluster_indices": []int{best.Index},
		},
	}
	return plan, nil
}

func testConfig() config.Config {
	return config.Config{
		Addr:                 "127.0.0.1:0",
		AuthDisabled:         true,
		OpenAIAPIKey:         "test-openai-key",
		EmbedModel:           "text-embedding-3-small",
		DeciderModel:         "gpt-6-luna",
		LLMModel:             "gpt-6-luna",
		PollerWorkers:        4,
		ClusterWindowDays:    30,
		StorySimThreshold:    0.72,
		StoryDecideThreshold: 0.70,
		TopicDecideThreshold: 0.65,
		DimThreshold:         -0.35,
		// The fixture feeds and story pages run on 127.0.0.1.
		AllowPrivateFeeds: true,
	}
}

// TestEditionEndToEndPipelineAndCLI runs the full backend loop against real
// SQLite and fake HTTP services, then dispatches the import and eval CLI
// subcommands.
func TestEditionEndToEndPipelineAndCLI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	d := db.NewTestDB(t)
	t.Setenv("EDITION_DB_PATH", d.Path())
	site := newFixtureSite(t)
	openaiServer := newFakeOpenAI(t)

	application, err := app.New(ctx, testConfig(),
		app.WithDB(d),
		app.WithOpenAIBaseURL(openaiServer.URL+"/v1"),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	server := httptest.NewServer(application.Handler)
	t.Cleanup(server.Close)
	client := server.Client()

	alphaID := insertFeed(t, ctx, d, site.alphaFeedURL(), "Alpha Ledger")
	betaID := insertFeed(t, ctx, d, site.betaFeedURL(), "Beta Linkblog")

	for _, feedID := range []int64{alphaID, betaID} {
		if err := application.Poller.PollFeedNow(ctx, feedID); err != nil {
			t.Fatalf("poll feed %d: %v", feedID, err)
		}
	}

	var articleCount int
	if err := d.QueryRow(ctx, `SELECT count(*) FROM articles`).Scan(&articleCount); err != nil {
		t.Fatalf("count articles: %v", err)
	}
	if articleCount != 7 {
		t.Fatalf("article count after polling = %d, want 7", articleCount)
	}

	drainQueue(t, ctx, d, application.Queue)
	assertQueueIdle(t, ctx, d)

	var storyArticleIDs []int64
	rows, err := d.Query(ctx, `
		SELECT id FROM articles
		WHERE title IN ('Planet Labs unveils AGI-7 imaging satellite', 'Planet Labs'' AGI-7 launch, explained')
		ORDER BY id`)
	if err != nil {
		t.Fatalf("load story article ids: %v", err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			t.Fatalf("scan story article id: %v", err)
		}
		storyArticleIDs = append(storyArticleIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate story article ids: %v", err)
	}
	if len(storyArticleIDs) != 2 {
		t.Fatalf("story article ids = %v, want 2 ids", storyArticleIDs)
	}

	var (
		clusterCount        int
		clusterID           int64
		clusterArticleAmt   int
		clusterFeedCount    int
		clusterOverviewHTML string
	)
	if err := d.QueryRow(ctx,
		`SELECT count(*) FROM story_clusters`).Scan(&clusterCount); err != nil {
		t.Fatalf("count story clusters: %v", err)
	}
	if clusterCount != 1 {
		t.Fatalf("story cluster count = %d, want 1", clusterCount)
	}
	if err := d.QueryRow(ctx, `
		SELECT id, article_count, distinct_feed_count, COALESCE(overview_html, '')
		FROM story_clusters`).Scan(&clusterID, &clusterArticleAmt, &clusterFeedCount, &clusterOverviewHTML); err != nil {
		t.Fatalf("load story cluster: %v", err)
	}
	if clusterArticleAmt != 2 || clusterFeedCount != 2 {
		t.Fatalf("cluster article_count=%d distinct_feed_count=%d, want 2 and 2", clusterArticleAmt, clusterFeedCount)
	}
	if !strings.Contains(clusterOverviewHTML, "Two sources agree") {
		t.Fatalf("cluster overview_html = %q, want generated neutral overview", clusterOverviewHTML)
	}

	// Topic discovery needs every embedding first, so run it once the initial
	// pipeline has drained. The embed jobs' first topic_assign wave ran before
	// the topic existed, so enqueue a fresh wave afterwards.
	if err := application.Queue.Enqueue(ctx, jobs.KindTopicDiscover, "", map[string]int{"lookback_days": 30}); err != nil {
		t.Fatalf("enqueue topic discovery: %v", err)
	}
	drainQueue(t, ctx, d, application.Queue)
	assertQueueIdle(t, ctx, d)

	var topicCount int
	if err := d.QueryRow(ctx,
		`SELECT count(*) FROM topics WHERE status = 'active'`).Scan(&topicCount); err != nil {
		t.Fatalf("count active topics: %v", err)
	}
	if topicCount != 1 {
		t.Fatalf("active topic count = %d, want 1", topicCount)
	}

	enqueueTopicAssignments(t, ctx, d, application.Queue)
	drainQueue(t, ctx, d, application.Queue)
	assertQueueIdle(t, ctx, d)

	var taggedArticles int
	if err := d.QueryRow(ctx, `SELECT count(*) FROM article_topics`).Scan(&taggedArticles); err != nil {
		t.Fatalf("count article topics: %v", err)
	}
	if taggedArticles != 5 {
		t.Fatalf("tagged article count = %d, want 5", taggedArticles)
	}

	// GET /api/stream must expose the two-source story cluster, its generated
	// neutral overview, and both member articles.
	var ranked model.StreamPage
	getJSON(t, client, server.URL+"/api/stream?scope=all&sort=ranked", &ranked)
	clusterItem, clusterIndex := findStreamItem(t, ranked, "cluster", clusterID)
	if clusterItem.OverviewHTML == "" {
		t.Fatal("cluster overview_html is empty in /api/stream")
	}
	if !strings.Contains(clusterItem.OverviewHTML, "Two sources agree") {
		t.Fatalf("cluster overview_html = %q, want neutral overview", clusterItem.OverviewHTML)
	}
	if len(clusterItem.Articles) != 2 {
		t.Fatalf("cluster member count = %d, want 2", len(clusterItem.Articles))
	}
	memberIDs := make([]int64, len(clusterItem.Articles))
	memberFeeds := make(map[int64]bool, len(clusterItem.Articles))
	hasStoryTopic := false
	for i, article := range clusterItem.Articles {
		memberIDs[i] = article.ID
		memberFeeds[article.FeedID] = true
		for _, badge := range article.Topics {
			if badge.Slug == "space" {
				hasStoryTopic = true
			}
		}
	}
	slices.Sort(memberIDs)
	if !slices.Equal(memberIDs, storyArticleIDs) {
		t.Fatalf("cluster member ids = %v, want %v", memberIDs, storyArticleIDs)
	}
	if !memberFeeds[alphaID] || !memberFeeds[betaID] || len(memberFeeds) != 2 {
		t.Fatalf("cluster member feeds = %v, want both raw feeds", memberFeeds)
	}
	if !hasStoryTopic {
		t.Fatal("cluster members carry no discovered topic badge")
	}
	if ranked.Items[clusterIndex].DistinctFeedCount != 2 || ranked.Items[clusterIndex].ArticleCount != 2 {
		t.Fatalf("cluster stream metadata = feeds %d articles %d, want 2 and 2",
			ranked.Items[clusterIndex].DistinctFeedCount, ranked.Items[clusterIndex].ArticleCount)
	}

	// The sidebar must count triage units, not raw article rows.
	var sidebar model.SidebarData
	getJSON(t, client, server.URL+"/api/sidebar", &sidebar)
	assertSidebar(t, sidebar, 6, 4, map[int64]int{alphaID: 4, betaID: 3})

	var chronoBefore model.StreamPage
	getJSON(t, client, server.URL+"/api/stream?scope=all&sort=chrono", &chronoBefore)
	chronoKeysBefore := streamItemKeys(chronoBefore)

	// Explicit -1 feedback on the cluster soft-dims it without marking it read.
	var feedback struct {
		IsDimmed bool `json:"is_dimmed"`
	}
	postJSONOK(t, client, server.URL+"/api/feedback", map[string]any{
		"target_type": "cluster",
		"target_id":   clusterID,
		"value":       -1,
	}, &feedback)
	if !feedback.IsDimmed {
		t.Fatal("feedback response is_dimmed = false, want true")
	}

	getJSON(t, client, server.URL+"/api/sidebar", &sidebar)
	assertSidebar(t, sidebar, 6, 4, map[int64]int{alphaID: 4, betaID: 3})

	var rankedAfterFeedback model.StreamPage
	getJSON(t, client, server.URL+"/api/stream?scope=all&sort=ranked", &rankedAfterFeedback)
	dimmedCluster, dimmedIndex := findStreamItem(t, rankedAfterFeedback, "cluster", clusterID)
	if !dimmedCluster.IsDimmed {
		t.Fatal("cluster is_dimmed = false after -1 feedback")
	}
	if dimmedIndex != len(rankedAfterFeedback.Items)-1 {
		t.Fatalf("dimmed cluster index = %d, want last of %d", dimmedIndex, len(rankedAfterFeedback.Items))
	}

	var chronoAfter model.StreamPage
	getJSON(t, client, server.URL+"/api/stream?scope=all&sort=chrono", &chronoAfter)
	chronoKeysAfter := streamItemKeys(chronoAfter)
	if !slices.Equal(chronoKeysBefore, chronoKeysAfter) {
		t.Fatalf("chrono order changed after dimming: before %v after %v", chronoKeysBefore, chronoKeysAfter)
	}
	if dimmedClusterItem, _ := findStreamItem(t, chronoAfter, "cluster", clusterID); !dimmedClusterItem.IsDimmed {
		t.Fatal("cluster is_dimmed = false in chrono stream after feedback")
	}

	// Marking the cluster read must clear unread counts everywhere at once.
	var readResponse struct {
		ClusterID          int64   `json:"cluster_id"`
		IsRead             bool    `json:"is_read"`
		AffectedArticleIDs []int64 `json:"affected_article_ids"`
	}
	postJSONOK(t, client, server.URL+fmt.Sprintf("/api/clusters/%d/read", clusterID), map[string]bool{
		"is_read": true,
	}, &readResponse)
	if readResponse.ClusterID != clusterID || !readResponse.IsRead {
		t.Fatalf("cluster read response = %+v, want cluster %d read", readResponse, clusterID)
	}
	slices.Sort(readResponse.AffectedArticleIDs)
	if !slices.Equal(readResponse.AffectedArticleIDs, storyArticleIDs) {
		t.Fatalf("affected article ids = %v, want %v", readResponse.AffectedArticleIDs, storyArticleIDs)
	}

	getJSON(t, client, server.URL+"/api/sidebar", &sidebar)
	assertSidebar(t, sidebar, 5, 3, map[int64]int{alphaID: 3, betaID: 2})

	// CLI dispatch: import and cluster-eval run against the same migrated
	// database through EDITION_DB_PATH.
	t.Setenv("OPENAI_BASE_URL", openaiServer.URL+"/v1")
	t.Setenv("OPENAI_API_KEY", "test-openai-key")

	var stdout, stderr bytes.Buffer
	if code := runCLI([]string{
		"import-freshrss",
		"--db", newFreshRSSSnapshot(t),
		"--cluster-days", "30",
	}, &stdout, &stderr); code != 0 {
		t.Fatalf("runCLI import-freshrss = %d, want 0; stderr = %s", code, stderr.String())
	}
	var importStats struct {
		Categories      int `json:"categories"`
		Feeds           int `json:"feeds"`
		EntriesRead     int `json:"entries_read"`
		EntriesInserted int `json:"entries_inserted"`
		JobsEnqueued    int `json:"jobs_enqueued"`
	}
	firstLine, _, _ := strings.Cut(strings.TrimSpace(stdout.String()), "\n")
	if err := json.Unmarshal([]byte(firstLine), &importStats); err != nil {
		t.Fatalf("decode import stats %q: %v", firstLine, err)
	}
	wantImportStats := struct {
		Categories      int `json:"categories"`
		Feeds           int `json:"feeds"`
		EntriesRead     int `json:"entries_read"`
		EntriesInserted int `json:"entries_inserted"`
		JobsEnqueued    int `json:"jobs_enqueued"`
	}{Categories: 1, Feeds: 1, EntriesRead: 2, EntriesInserted: 2, JobsEnqueued: 2}
	if importStats != wantImportStats {
		t.Fatalf("import stats = %+v, want %+v", importStats, wantImportStats)
	}

	outDir := t.TempDir()
	stdout.Reset()
	stderr.Reset()
	if code := runCLI([]string{
		"cluster-eval",
		"--days", "1",
		"--embed", "text-embedding-3-small",
		"--deciders", "gpt-6-luna",
		"--out", outDir,
		"--max-articles", "0",
		"--llm", "gpt-6-luna",
	}, &stdout, &stderr); code != 0 {
		t.Fatalf("runCLI cluster-eval = %d, want 0; stderr = %s", code, stderr.String())
	}
	for _, name := range []string{"report.md", "report.html"} {
		if _, err := os.Stat(filepath.Join(outDir, name)); err != nil {
			t.Fatalf("cluster-eval did not write %s: %v", name, err)
		}
	}
	if !strings.Contains(stdout.String(), "report.md") {
		t.Fatalf("cluster-eval stdout = %q, want report path", stdout.String())
	}
}

// TestLoginCookieSecureFlag covers the auth cleanup: cookies stay insecure on
// plain HTTP but become Secure behind TLS or X-Forwarded-Proto: https.
func TestLoginCookieSecureFlag(t *testing.T) {
	ctx := context.Background()
	d := db.NewTestDB(t)

	cfg := testConfig()
	cfg.AuthDisabled = false
	cfg.Password = "correct horse battery staple"
	application, err := app.New(ctx, cfg, app.WithDB(d))
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	tests := []struct {
		name           string
		forwardedProto string
		withTLS        bool
		wantSecure     bool
	}{
		{name: "plain http", wantSecure: false},
		{name: "forwarded https", forwardedProto: "https", wantSecure: true},
		{name: "forwarded HTTPS mixed case", forwardedProto: "HTTPS", wantSecure: true},
		{name: "tls", withTLS: true, wantSecure: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/api/auth/login",
				strings.NewReader(`{"password":"correct horse battery staple"}`))
			if tc.forwardedProto != "" {
				request.Header.Set("X-Forwarded-Proto", tc.forwardedProto)
			}
			if tc.withTLS {
				request.TLS = &tls.ConnectionState{}
			}

			recorder := httptest.NewRecorder()
			application.Handler.ServeHTTP(recorder, request)
			if recorder.Code != http.StatusOK {
				t.Fatalf("login status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
			}

			var session *http.Cookie
			for _, cookie := range recorder.Result().Cookies() {
				if cookie.Name == api.SessionCookieName {
					session = cookie
				}
			}
			if session == nil {
				t.Fatalf("no %s cookie in login response", api.SessionCookieName)
			}
			if session.Secure != tc.wantSecure {
				t.Fatalf("cookie Secure = %t, want %t", session.Secure, tc.wantSecure)
			}
		})
	}

	t.Run("configured https public url", func(t *testing.T) {
		secureCfg := testConfig()
		secureCfg.AuthDisabled = false
		secureCfg.Password = "correct horse battery staple"
		secureCfg.PublicURL = "https://edition.example"
		secureApp, err := app.New(ctx, secureCfg, app.WithDB(db.NewTestDB(t)))
		if err != nil {
			t.Fatalf("app.New with EDITION_PUBLIC_URL: %v", err)
		}

		request := httptest.NewRequest(http.MethodPost, "/api/auth/login",
			strings.NewReader(`{"password":"correct horse battery staple"}`))
		recorder := httptest.NewRecorder()
		secureApp.Handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("login status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
		}
		for _, cookie := range recorder.Result().Cookies() {
			if cookie.Name == api.SessionCookieName {
				if !cookie.Secure {
					t.Fatal("cookie Secure = false, want true with an HTTPS EDITION_PUBLIC_URL")
				}
				return
			}
		}
		t.Fatalf("no %s cookie in login response", api.SessionCookieName)
	})
}

// TestAppRunsHydrateJobsWithoutAI proves a server with no OpenAI key still
// drains hydrate jobs, skips the follow-up embed enqueue, and treats stray AI
// jobs as clean no-ops.
func TestAppRunsHydrateJobsWithoutAI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	d := db.NewTestDB(t)
	site := newFixtureSite(t)

	cfg := testConfig()
	cfg.OpenAIAPIKey = ""
	cfg.Addr = "127.0.0.1:0"

	application, err := app.New(ctx, cfg,
		app.WithDB(d),
		app.WithHTTPClient(site.server.Client()),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	var feedID int64
	if err := d.WriteQueryRow(ctx, `
		INSERT INTO feeds (kind, url, title, paused)
		VALUES ('rss', ?, 'Hydrate Feed', true)
		RETURNING id`, site.alphaFeedURL()).Scan(&feedID); err != nil {
		t.Fatalf("insert feed: %v", err)
	}

	var articleID int64
	if err := d.WriteQueryRow(ctx, `
		INSERT INTO articles (feed_id, guid, url, title, content_text, published_at)
		VALUES (?, 'hydrate-guid', ?, 'Hydrate me', 'tiny teaser', ?)
		RETURNING id`,
		feedID, site.base+"/story/planet-agi7", db.FormatTime(time.Now().UTC())).Scan(&articleID); err != nil {
		t.Fatalf("insert article: %v", err)
	}

	payload := map[string]int64{"article_id": articleID}
	if err := application.Queue.Enqueue(ctx, jobs.KindHydrate, "", payload); err != nil {
		t.Fatalf("enqueue hydrate job: %v", err)
	}
	// AI job kinds must be skipped cleanly when no key is configured, not
	// retried until they dead-letter.
	if err := application.Queue.Enqueue(ctx, jobs.KindTopicAssign, "", payload); err != nil {
		t.Fatalf("enqueue topic assign job: %v", err)
	}

	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	runErr := make(chan error, 1)
	go func() {
		runErr <- application.RunServer(runCtx)
	}()

	deadline := time.Now().Add(30 * time.Second)
	for {
		var open int
		if err := d.QueryRow(ctx,
			`SELECT count(*) FROM jobs WHERE status <> 'done'`).Scan(&open); err != nil {
			t.Fatalf("count open jobs: %v", err)
		}
		if open == 0 {
			break
		}
		if time.Now().After(deadline) {
			rows, queryErr := d.Query(ctx,
				`SELECT kind, status, attempts, COALESCE(last_error, '') FROM jobs ORDER BY id`)
			if queryErr == nil {
				defer rows.Close()
				for rows.Next() {
					var kind, status, lastError string
					var attempts int
					if err := rows.Scan(&kind, &status, &attempts, &lastError); err == nil {
						t.Logf("job kind=%s status=%s attempts=%d last_error=%q", kind, status, attempts, lastError)
					}
				}
			}
			t.Fatalf("%d background jobs did not finish without an OpenAI key", open)
		}
		time.Sleep(25 * time.Millisecond)
	}
	stop()

	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("RunServer returned %v after cancellation", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("RunServer did not return after cancellation")
	}

	var extractionStatus, extractedText string
	if err := d.QueryRow(ctx, `
		SELECT extraction_status, COALESCE(extracted_text, '')
		FROM articles WHERE id = ?`, articleID).Scan(&extractionStatus, &extractedText); err != nil {
		t.Fatalf("read hydrated article: %v", err)
	}
	if extractionStatus != "ok" || extractedText == "" {
		t.Errorf("hydrated article status = %q extracted_text length = %d, want ok with text",
			extractionStatus, len(extractedText))
	}

	var embedJobs int
	if err := d.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = ?`, jobs.KindEmbed).Scan(&embedJobs); err != nil {
		t.Fatalf("count embed jobs: %v", err)
	}
	if embedJobs != 0 {
		t.Errorf("embed jobs enqueued without AI configured = %d, want 0", embedJobs)
	}

	var topicAttempts int
	if err := d.QueryRow(ctx, `
		SELECT attempts FROM jobs WHERE kind = ?`, jobs.KindTopicAssign).Scan(&topicAttempts); err != nil {
		t.Fatalf("read topic assign job: %v", err)
	}
	if topicAttempts != 0 {
		t.Errorf("AI job attempts without AI configured = %d, want a clean no-op", topicAttempts)
	}
}

// TestReclusterReembedsArticlesMissingConfiguredModel proves recluster keys its
// embedding check on the configured model instead of any model.
func TestReclusterReembedsArticlesMissingConfiguredModel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	d := db.NewTestDB(t)
	t.Setenv("EDITION_DB_PATH", d.Path())
	t.Setenv("EDITION_EMBED_MODEL", "text-embedding-3-small")
	t.Setenv("OPENAI_API_KEY", "")

	var feedID int64
	if err := d.WriteQueryRow(ctx, `
		INSERT INTO feeds (kind, url, title)
		VALUES ('rss', 'https://example.com/feed.xml', 'Recluster Feed')
		RETURNING id`).Scan(&feedID); err != nil {
		t.Fatalf("insert feed: %v", err)
	}
	var articleID int64
	if err := d.WriteQueryRow(ctx, `
		INSERT INTO articles (feed_id, guid, url, title, published_at)
		VALUES (?, 'recluster-guid', 'https://example.com/story', 'Recluster story', ?)
		RETURNING id`, feedID, db.FormatTime(time.Now().UTC())).Scan(&articleID); err != nil {
		t.Fatalf("insert article: %v", err)
	}
	if _, err := d.Exec(ctx, `
		INSERT INTO article_embeddings (article_id, model, dims, embedding)
		VALUES (?, 'emb-nomic-moe', 3, ?)`,
		articleID, db.EncodeVector([]float32{1, 2, 3})); err != nil {
		t.Fatalf("insert embedding: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if code := runCLI([]string{"recluster", "--days", "30"}, &stdout, &stderr); code != 0 {
		t.Fatalf("runCLI recluster = %d, want 0; stderr = %s", code, stderr.String())
	}

	rows, err := d.Query(ctx, `SELECT kind FROM jobs ORDER BY id`)
	if err != nil {
		t.Fatalf("query jobs: %v", err)
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var kind string
		if err := rows.Scan(&kind); err != nil {
			t.Fatalf("scan job kind: %v", err)
		}
		counts[kind]++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate jobs: %v", err)
	}
	if counts[jobs.KindEmbed] != 1 {
		t.Errorf("embed jobs = %d, want 1 for an article embedded only for another model", counts[jobs.KindEmbed])
	}
	if counts[jobs.KindStoryCluster] != 0 {
		t.Errorf("story_cluster jobs = %d, want 0 for an article missing the configured embedding", counts[jobs.KindStoryCluster])
	}
}

func TestEmbedBackfillCLIUsage(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStderr string
	}{
		{
			name:       "help",
			args:       []string{"embed-backfill", "--help"},
			wantCode:   0,
			wantStderr: "Usage of embed-backfill:",
		},
		{
			name:       "zero batch size",
			args:       []string{"embed-backfill", "--batch-size", "0"},
			wantCode:   2,
			wantStderr: "--batch-size must be positive",
		},
		{
			name:       "negative limit",
			args:       []string{"embed-backfill", "--limit", "-1"},
			wantCode:   2,
			wantStderr: "--limit must not be negative",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := runCLI(tc.args, &stdout, &stderr); code != tc.wantCode {
				t.Fatalf("runCLI(%v) = %d, want %d; stderr = %s", tc.args, code, tc.wantCode, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantStderr) {
				t.Fatalf("runCLI(%v) stderr = %q, want it to contain %q", tc.args, stderr.String(), tc.wantStderr)
			}
		})
	}
}

// TestEmbedBackfillCLIEmbedsNewestFirstWithoutJobs runs the embed-backfill
// subcommand against a real migrated schema, proving the loop honors --limit,
// works newest-first, leaves the jobs table empty, and finishes on its own.
func TestEmbedBackfillCLIEmbedsNewestFirstWithoutJobs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	d := db.NewTestDB(t)
	t.Setenv("EDITION_DB_PATH", d.Path())
	openaiServer := newFakeOpenAI(t)
	t.Setenv("OPENAI_BASE_URL", openaiServer.URL+"/v1")
	t.Setenv("OPENAI_API_KEY", "test-openai-key")
	t.Setenv("EDITION_EMBED_MODEL", "text-embedding-3-small")

	feedID := insertFeed(t, ctx, d, "https://example.com/embed-backfill.xml", "Backfill Feed")
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	articleIDs := make([]int64, 4)
	for i := range articleIDs {
		articleIDs[i] = queryID(t, ctx, d, `
			INSERT INTO articles (feed_id, guid, url, title, content_text, published_at)
			VALUES (?, ?, ?, ?, ?, ?)
			RETURNING id`,
			feedID,
			fmt.Sprintf("embed-backfill-%d", i),
			fmt.Sprintf("https://example.com/embed-backfill/%d", i),
			fmt.Sprintf("Backfill article %d", i),
			strings.Repeat(fmt.Sprintf("body %d ", i), 20),
			db.FormatTime(base.Add(time.Duration(i)*time.Hour)),
		)
	}

	var stdout, stderr bytes.Buffer
	if code := runCLI([]string{"embed-backfill", "--batch-size", "2", "--limit", "3"}, &stdout, &stderr); code != 0 {
		t.Fatalf("runCLI embed-backfill --limit 3 = %d, want 0; stderr = %s", code, stderr.String())
	}
	if got := stdout.String(); !strings.Contains(got, "Backfill complete: 3 embedded in this run.") {
		t.Fatalf("embed-backfill --limit 3 stdout = %q, want the run total of 3", got)
	}
	wantFirstRun := []int64{articleIDs[1], articleIDs[2], articleIDs[3]}
	if got := embeddedArticleIDs(t, ctx, d, "text-embedding-3-small"); !slices.Equal(got, wantFirstRun) {
		t.Fatalf("embedded article ids after --limit 3 = %v, want the three newest %v", got, wantFirstRun)
	}
	if got := queryID(t, ctx, d, `SELECT count(*) FROM jobs`); got != 0 {
		t.Fatalf("jobs after embed-backfill = %d, want 0", got)
	}

	stdout.Reset()
	stderr.Reset()
	if code := runCLI([]string{"embed-backfill", "--batch-size", "10"}, &stdout, &stderr); code != 0 {
		t.Fatalf("runCLI embed-backfill without limit = %d, want 0; stderr = %s", code, stderr.String())
	}
	if got := stdout.String(); !strings.Contains(got, "Backfill complete: 1 embedded in this run.") {
		t.Fatalf("second embed-backfill stdout = %q, want the run total of 1", got)
	}
	if got := embeddedArticleIDs(t, ctx, d, "text-embedding-3-small"); !slices.Equal(got, articleIDs) {
		t.Fatalf("embedded article ids after full backfill = %v, want all %v", got, articleIDs)
	}
	if got := queryID(t, ctx, d, `SELECT count(*) FROM jobs`); got != 0 {
		t.Fatalf("jobs after full embed-backfill = %d, want 0", got)
	}
}

// embeddedArticleIDs lists the articles embedded for modelName, ordered by id.
func embeddedArticleIDs(t *testing.T, ctx context.Context, d *db.DB, modelName string) []int64 {
	t.Helper()

	rows, err := d.Query(ctx, `
		SELECT article_id FROM article_embeddings
		WHERE model = ?
		ORDER BY article_id`, modelName)
	if err != nil {
		t.Fatalf("query embedded article ids: %v", err)
	}
	defer rows.Close()

	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan embedded article id: %v", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate embedded article ids: %v", err)
	}
	return ids
}

// queryID runs one id-returning statement and fails the test on error.
func queryID(t *testing.T, ctx context.Context, d *db.DB, sql string, args ...any) int64 {
	t.Helper()

	var id int64
	if err := d.WriteQueryRow(ctx, sql, args...).Scan(&id); err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return id
}

func insertFeed(t *testing.T, ctx context.Context, d *db.DB, rawURL, title string) int64 {
	t.Helper()

	var id int64
	if err := d.WriteQueryRow(ctx,
		`INSERT INTO feeds (kind, url, title) VALUES ('rss', ?, ?) RETURNING id`,
		rawURL, title).Scan(&id); err != nil {
		t.Fatalf("insert feed %q: %v", rawURL, err)
	}
	return id
}

func drainQueue(t *testing.T, ctx context.Context, d *db.DB, queue *jobs.Queue) {
	t.Helper()

	for i := 0; i < 1000; i++ {
		ran, err := queue.RunOnce(ctx)
		if err != nil {
			t.Fatalf("queue RunOnce: %v", err)
		}
		if !ran {
			return
		}
	}
	t.Fatal("queue did not drain after 1000 jobs")
}

func assertQueueIdle(t *testing.T, ctx context.Context, d *db.DB) {
	t.Helper()

	rows, err := d.Query(ctx, `
		SELECT id, kind, status, attempts, COALESCE(last_error, '')
		FROM jobs
		WHERE status <> 'done'
		ORDER BY id`)
	if err != nil {
		t.Fatalf("query non-done jobs: %v", err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			id        int64
			kind      string
			status    string
			attempts  int
			lastError string
		)
		if err := rows.Scan(&id, &kind, &status, &attempts, &lastError); err != nil {
			t.Fatalf("scan non-done job: %v", err)
		}
		t.Fatalf("job %d (%s) status=%s attempts=%d last_error=%q", id, kind, status, attempts, lastError)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate non-done jobs: %v", err)
	}
}

func enqueueTopicAssignments(t *testing.T, ctx context.Context, d *db.DB, queue *jobs.Queue) {
	t.Helper()

	rows, err := d.Query(ctx, `SELECT id FROM articles ORDER BY id`)
	if err != nil {
		t.Fatalf("query article ids: %v", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			t.Fatalf("scan article id: %v", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate article ids: %v", err)
	}
	for _, id := range ids {
		if err := queue.Enqueue(ctx, jobs.KindTopicAssign, "", map[string]int64{"article_id": id}); err != nil {
			t.Fatalf("enqueue topic assignment for article %d: %v", id, err)
		}
	}
}

func getJSON(t *testing.T, client *http.Client, target string, out any) {
	t.Helper()

	response, err := client.Get(target)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read GET %s: %v", target, err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200; body = %s", target, response.StatusCode, body)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			t.Fatalf("decode GET %s body %q: %v", target, body, err)
		}
	}
}

func postJSONOK(t *testing.T, client *http.Client, target string, payload, out any) {
	t.Helper()

	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal POST %s body: %v", target, err)
	}
	response, err := client.Post(target, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", target, err)
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read POST %s: %v", target, err)
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		t.Fatalf("POST %s status = %d, want 2xx; body = %s", target, response.StatusCode, responseBody)
	}
	if out != nil {
		if err := json.Unmarshal(responseBody, out); err != nil {
			t.Fatalf("decode POST %s body %q: %v", target, responseBody, err)
		}
	}
}

func findStreamItem(t *testing.T, page model.StreamPage, kind string, id int64) (model.StreamItem, int) {
	t.Helper()

	for i, item := range page.Items {
		if item.Kind == kind && item.ID == id {
			return item, i
		}
	}
	t.Fatalf("stream has no %s item %d; items = %v", kind, id, streamItemKeys(page))
	return model.StreamItem{}, -1
}

func streamItemKeys(page model.StreamPage) []string {
	keys := make([]string, len(page.Items))
	for i, item := range page.Items {
		keys[i] = fmt.Sprintf("%s:%d", item.Kind, item.ID)
	}
	return keys
}

func assertSidebar(t *testing.T, sidebar model.SidebarData, allUnread, topicUnread int, feedUnread map[int64]int) {
	t.Helper()

	if sidebar.AllUnread != allUnread {
		t.Fatalf("sidebar all_unread = %d, want %d", sidebar.AllUnread, allUnread)
	}
	if sidebar.SavedCount != 0 {
		t.Fatalf("sidebar saved_count = %d, want 0", sidebar.SavedCount)
	}

	var space *model.SidebarTopic
	for i := range sidebar.Topics {
		if sidebar.Topics[i].Slug == "space" {
			space = &sidebar.Topics[i]
		}
	}
	if space == nil {
		t.Fatalf("sidebar topics = %+v, want discovered space topic", sidebar.Topics)
	}
	if space.UnreadCount != topicUnread {
		t.Fatalf("sidebar space unread = %d, want %d", space.UnreadCount, topicUnread)
	}
	if len(sidebar.Topics) != 1 {
		t.Fatalf("sidebar topic count = %d, want 1", len(sidebar.Topics))
	}

	for feedID, want := range feedUnread {
		found := false
		for _, feed := range sidebar.Feeds {
			if feed.ID == feedID {
				found = true
				if feed.UnreadCount != want {
					t.Fatalf("sidebar feed %d unread = %d, want %d", feedID, feed.UnreadCount, want)
				}
			}
		}
		if !found {
			t.Fatalf("sidebar missing feed %d: %+v", feedID, sidebar.Feeds)
		}
	}
	if len(sidebar.Feeds) != len(feedUnread) {
		t.Fatalf("sidebar feed count = %d, want %d", len(sidebar.Feeds), len(feedUnread))
	}
}

// newFreshRSSSnapshot writes a minimal FreshRSS SQLite database with the
// columns the importer reads.
func newFreshRSSSnapshot(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "freshrss.sqlite")
	writer, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open FreshRSS snapshot: %v", err)
	}

	statements := []string{
		`CREATE TABLE category (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`,
		`CREATE TABLE feed (id INTEGER PRIMARY KEY, url TEXT NOT NULL, category INTEGER,
			name TEXT NOT NULL, website TEXT, description TEXT,
			lastUpdate INTEGER, error TEXT, ttl INTEGER)`,
		`CREATE TABLE entry (id INTEGER PRIMARY KEY, guid TEXT, title TEXT, author TEXT,
			content TEXT, link TEXT, date INTEGER, lastSeen INTEGER,
			is_read INTEGER DEFAULT 0, is_favorite INTEGER DEFAULT 0,
			id_feed INTEGER, tags TEXT, UNIQUE (id_feed, guid))`,
		`INSERT INTO category (id, name) VALUES (1, 'Imported News')`,
		`INSERT INTO feed (id, url, category, name, website, description)
			VALUES (10, 'http://import.example/feed.xml', 1, 'Imported Feed', 'http://import.example', NULL)`,
	}
	for _, statement := range statements {
		if _, err := writer.Exec(statement); err != nil {
			writer.Close()
			t.Fatalf("seed FreshRSS snapshot: %v", err)
		}
	}

	now := time.Now().UTC().Truncate(time.Second)
	longBody := "<p>" + strings.Repeat(
		"This imported article body is long enough that the importer enqueues an embedding job directly. ", 6,
	) + "</p>"
	entries := []struct {
		id        int64
		guid      string
		title     string
		content   string
		link      string
		published time.Time
	}{
		{1, "import-1", "Imported long story", longBody, "https://import.example/one", now.Add(-30 * time.Minute)},
		{2, "import-2", "Imported short link", "<p>tiny</p>", "https://import.example/two", now.Add(-20 * time.Minute)},
	}
	for _, entry := range entries {
		if _, err := writer.Exec(`
			INSERT INTO entry (id, guid, title, author, content, link, date, lastSeen,
				is_read, is_favorite, id_feed)
			VALUES (?, ?, ?, NULL, ?, ?, ?, ?, 0, 0, 10)`,
			entry.id, entry.guid, entry.title, entry.content, entry.link,
			entry.published.Unix(), entry.published.Unix(),
		); err != nil {
			writer.Close()
			t.Fatalf("seed FreshRSS entry %d: %v", entry.id, err)
		}
	}

	if err := writer.Close(); err != nil {
		t.Fatalf("close FreshRSS snapshot: %v", err)
	}
	return path
}

// withResetPasswordStdin swaps the CLI input reader and terminal detector used
// by edition reset-password.
func withResetPasswordStdin(t *testing.T, input string, terminal bool) {
	t.Helper()
	oldStdin, oldTerminal := cliStdin, stdinIsTerminal
	cliStdin = strings.NewReader(input)
	stdinIsTerminal = func() bool { return terminal }
	t.Cleanup(func() {
		cliStdin, stdinIsTerminal = oldStdin, oldTerminal
	})
}

func TestResetPasswordCLIEmptyDatabase(t *testing.T) {
	d := db.NewTestDB(t)
	t.Setenv("EDITION_DB_PATH", d.Path())
	withResetPasswordStdin(t, "brand new password\n", false)

	var stdout, stderr bytes.Buffer
	if code := runCLI([]string{"reset-password", "--password-stdin"}, &stdout, &stderr); code != 1 {
		t.Fatalf("runCLI reset-password on an empty database = %d, want 1; stderr = %s", code, stderr.String())
	}
	const want = "no database user exists; complete first-run setup in the web UI or set EDITION_PASSWORD"
	if !strings.Contains(stderr.String(), want) {
		t.Fatalf("reset-password stderr = %q, want it to contain %q", stderr.String(), want)
	}
}

func TestResetPasswordCLIRequiresStdinFlagWhenNotTerminal(t *testing.T) {
	d := db.NewTestDB(t)
	t.Setenv("EDITION_DB_PATH", d.Path())
	withResetPasswordStdin(t, "", false)

	var stdout, stderr bytes.Buffer
	if code := runCLI([]string{"reset-password"}, &stdout, &stderr); code != 2 {
		t.Fatalf("runCLI reset-password without --password-stdin = %d, want 2; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "--password-stdin") {
		t.Fatalf("reset-password stderr = %q, want a --password-stdin hint", stderr.String())
	}
}

func TestResetPasswordCLIUpdatesPassword(t *testing.T) {
	ctx := context.Background()
	d := db.NewTestDB(t)
	t.Setenv("EDITION_DB_PATH", d.Path())

	authService := service.NewAuthService(d)
	user, err := authService.SetupOwner(ctx, "jesse", "old password 123")
	if err != nil {
		t.Fatalf("SetupOwner: %v", err)
	}

	const newPassword = "brand new password 456"
	withResetPasswordStdin(t, newPassword+"\n", false)

	var stdout, stderr bytes.Buffer
	if code := runCLI([]string{"reset-password", "--password-stdin"}, &stdout, &stderr); code != 0 {
		t.Fatalf("runCLI reset-password = %d, want 0; stderr = %s", code, stderr.String())
	}
	const confirmation = "Password updated for jesse; existing sessions invalidated."
	if !strings.Contains(stdout.String(), confirmation) {
		t.Fatalf("reset-password stdout = %q, want %q", stdout.String(), confirmation)
	}
	for _, output := range []string{stdout.String(), stderr.String()} {
		if strings.Contains(output, newPassword) {
			t.Fatalf("reset-password output leaked the new password: %q", output)
		}
	}

	updated, err := authService.GetUserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if updated.SessionVersion != user.SessionVersion+1 {
		t.Fatalf("session_version = %d, want %d", updated.SessionVersion, user.SessionVersion+1)
	}
	if _, err := authService.AuthenticatePassword(ctx, "jesse", newPassword); err != nil {
		t.Fatalf("AuthenticatePassword with the new password: %v", err)
	}
	if _, err := authService.AuthenticatePassword(ctx, "jesse", "old password 123"); !errors.Is(err, service.ErrUnauthorized) {
		t.Fatalf("AuthenticatePassword with the old password error = %v, want ErrUnauthorized", err)
	}
}

func TestResetPasswordCLITerminalReadsHiddenPassword(t *testing.T) {
	ctx := context.Background()
	d := db.NewTestDB(t)
	t.Setenv("EDITION_DB_PATH", d.Path())

	authService := service.NewAuthService(d)
	if _, err := authService.SetupOwner(ctx, "jesse", "old password 123"); err != nil {
		t.Fatalf("SetupOwner: %v", err)
	}

	const newPassword = "hidden terminal password"
	oldRead, oldTerminal, oldStdin := cliReadPassword, stdinIsTerminal, cliStdin
	t.Cleanup(func() { cliReadPassword, stdinIsTerminal, cliStdin = oldRead, oldTerminal, oldStdin })

	readCalled := false
	cliReadPassword = func(fd int) ([]byte, error) {
		readCalled = true
		if fd != int(os.Stdin.Fd()) {
			t.Errorf("ReadPassword fd = %d, want os.Stdin fd %d", fd, int(os.Stdin.Fd()))
		}
		return []byte(newPassword), nil
	}
	stdinIsTerminal = func() bool { return true }
	// Non-empty stdin proves the terminal path never falls back to bufio.
	cliStdin = strings.NewReader("stdin password that must not be used\n")

	var stdout, stderr bytes.Buffer
	if code := runCLI([]string{"reset-password"}, &stdout, &stderr); code != 0 {
		t.Fatalf("runCLI reset-password on a terminal = %d, want 0; stderr = %s", code, stderr.String())
	}
	if !readCalled {
		t.Fatal("reset-password did not call the hidden terminal password reader")
	}
	if !strings.Contains(stderr.String(), "New password: ") {
		t.Fatalf("reset-password stderr = %q, want the password prompt", stderr.String())
	}
	if !strings.HasSuffix(stderr.String(), "\n") {
		t.Fatalf("reset-password stderr = %q, want a trailing newline after hidden input", stderr.String())
	}
	if _, err := authService.AuthenticatePassword(ctx, "jesse", newPassword); err != nil {
		t.Fatalf("AuthenticatePassword with the terminal password: %v", err)
	}
	if _, err := authService.AuthenticatePassword(ctx, "jesse", "stdin password that must not be used"); !errors.Is(err, service.ErrUnauthorized) {
		t.Fatalf("AuthenticatePassword with the unused stdin password error = %v, want ErrUnauthorized", err)
	}
}

func TestResetPasswordCLIUnknownUsername(t *testing.T) {
	d := db.NewTestDB(t)
	t.Setenv("EDITION_DB_PATH", d.Path())
	withResetPasswordStdin(t, "brand new password\n", false)

	var stdout, stderr bytes.Buffer
	if code := runCLI([]string{"reset-password", "--username", "ghost", "--password-stdin"}, &stdout, &stderr); code != 1 {
		t.Fatalf("runCLI reset-password --username ghost = %d, want 1; stderr = %s", code, stderr.String())
	}
	const want = `user "ghost" not found`
	if !strings.Contains(stderr.String(), want) {
		t.Fatalf("reset-password stderr = %q, want it to contain %q", stderr.String(), want)
	}
	if strings.Contains(stderr.String(), "no database user exists") {
		t.Fatalf("reset-password stderr = %q, want a username-specific message", stderr.String())
	}
}

func TestResetPasswordCLIAmbiguousUser(t *testing.T) {
	ctx := context.Background()
	d := db.NewTestDB(t)
	t.Setenv("EDITION_DB_PATH", d.Path())

	authService := service.NewAuthService(d)
	if _, err := authService.SetupOwner(ctx, "jesse", "old password 123"); err != nil {
		t.Fatalf("SetupOwner: %v", err)
	}
	if _, err := d.Exec(ctx,
		`INSERT INTO users (username, password_hash) VALUES ('other', 'x')`); err != nil {
		t.Fatalf("insert second user: %v", err)
	}
	withResetPasswordStdin(t, "brand new password\n", false)

	var stdout, stderr bytes.Buffer
	if code := runCLI([]string{"reset-password", "--password-stdin"}, &stdout, &stderr); code != 2 {
		t.Fatalf("runCLI reset-password with two users = %d, want 2; stderr = %s", code, stderr.String())
	}
	const want = "multiple users exist; pass --username <name>"
	if !strings.Contains(stderr.String(), want) {
		t.Fatalf("reset-password stderr = %q, want it to contain %q", stderr.String(), want)
	}
}
