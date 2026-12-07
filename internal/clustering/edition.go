package clustering

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"

	"github.com/obra/edition/internal/db"
	"github.com/obra/edition/internal/model"
)

// ErrEditionEmpty reports that there are no active topics with stories in the
// lookback window to include in a dated edition.
var ErrEditionEmpty = errors.New("generate edition: no stories available")

const (
	editionPrimaryWindow       = 48 * time.Hour
	editionMinimumWindow       = 6 * time.Hour
	editionWidenedWindow       = 7 * 24 * time.Hour
	editionMaxStoriesPerTopic  = 8
	editionMaxTopicWorkers     = 6
	editionTopicTimeout        = 90 * time.Second
	editionBlurbTimeout        = 90 * time.Second
	editionCandidateLimit      = 100
	editionMaxClusterMembers   = 4
	editionArticleExcerptRunes = 280
	editionOverviewRunes       = 400
)

var (
	editionTopicInstructions = defaultPromptInstructions(model.PromptEditionTopicBrief)
	editionBlurbInstructions = defaultPromptInstructions(model.PromptEditionBlurb)
)

const editionActiveTopicExistsSQL = `EXISTS (
	SELECT 1
	FROM visible_topics t
	LEFT JOIN feedback f ON f.target_type = 'topic' AND f.target_id = t.id
	WHERE t.status = 'active' AND COALESCE(f.value, 0) <> -1
)`

// EditionGenerator builds dated Front Page editions from the active topic
// briefs, filtering every cited article against the exact inputs supplied to
// the language model.
type EditionGenerator struct {
	db           *db.DB
	llm          model.TextGenerator
	modelName    string
	timezone     string
	sanitizeHTML func(string) string
	prompts      model.PromptResolver
}

// NewEditionGenerator returns a generator. A nil sanitizer installs the same
// UGC allowlist policy as OverviewGenerator, with target="_blank" on fully
// qualified links. An empty timezone falls back to UTC.
func NewEditionGenerator(d *db.DB, llm model.TextGenerator, modelName, timezone string, sanitizeHTML func(string) string) *EditionGenerator {
	if sanitizeHTML == nil {
		policy := bluemonday.UGCPolicy()
		policy.AddTargetBlankToFullyQualifiedLinks(true)
		sanitizeHTML = policy.Sanitize
	}
	if timezone == "" {
		timezone = "UTC"
	}
	return &EditionGenerator{
		db:           d,
		llm:          llm,
		modelName:    modelName,
		timezone:     timezone,
		sanitizeHTML: sanitizeHTML,
	}
}

// WithPromptResolver attaches a resolver for user-edited prompt overrides.
// When it is nil the built-in default instructions are used.
func (g *EditionGenerator) WithPromptResolver(prompts model.PromptResolver) *EditionGenerator {
	g.prompts = prompts
	return g
}

type editionTopicBriefOutput struct {
	SummaryMD       string  `json:"summary_md"`
	CitedArticleIDs []int64 `json:"cited_article_ids"`
}

type editionBlurbOutput struct {
	SummaryMD string `json:"summary_md"`
}

type editionTopic struct {
	ID          int64
	Slug        string
	Name        string
	Source      string
	Criteria    string
	Feedback    int
	UnreadCount int
	SortScore   float64
}

type editionStoryArticle struct {
	ID          int64
	FeedTitle   string
	Title       string
	URL         string
	PublishedAt time.Time
	Excerpt     string
}

type editionStory struct {
	Kind        string
	ID          int64
	Headline    string
	URL         string
	PublishedAt time.Time
	Excerpt     string
	RankScore   float64
	Articles    []editionStoryArticle
}

func (s editionStory) articleIDs() []int64 {
	ids := make([]int64, 0, len(s.Articles))
	for _, article := range s.Articles {
		ids = append(ids, article.ID)
	}
	return ids
}

// GenerateEdition builds and persists one dated edition covering everything
// since the previous edition, clamped to a six-to-forty-eight hour window.
func (g *EditionGenerator) GenerateEdition(ctx context.Context, now time.Time) (*model.Edition, error) {
	periodStart, periodEnd, err := g.editionWindow(ctx, now)
	if err != nil {
		return nil, err
	}

	topics, err := g.loadEditionTopics(ctx)
	if err != nil {
		return nil, err
	}
	if len(topics) == 0 {
		return nil, fmt.Errorf("%w: no active non-dimmed topics", ErrEditionEmpty)
	}

	included := make([]editionTopic, 0, len(topics))
	storiesByTopic := make(map[int64][]editionStory, len(topics))
	widenedByTopic := make(map[int64]bool, len(topics))
	for _, topic := range topics {
		stories, widened, err := g.loadTopicStories(ctx, topic.ID, periodStart, periodEnd, periodEnd)
		if err != nil {
			return nil, err
		}
		if len(stories) == 0 {
			continue
		}
		included = append(included, topic)
		storiesByTopic[topic.ID] = stories
		widenedByTopic[topic.ID] = widened
	}
	if len(included) == 0 {
		return nil, fmt.Errorf("%w: no stories for active topics in the last seven days", ErrEditionEmpty)
	}

	briefs, sourceArticleCount, err := g.generateTopicBriefs(ctx, included, storiesByTopic, widenedByTopic, periodStart, periodEnd)
	if err != nil {
		return nil, err
	}

	summaryMD, summaryHTML, err := g.generateBlurb(ctx, briefs, periodStart, periodEnd)
	if err != nil {
		return nil, err
	}

	return g.persistEdition(ctx, model.Edition{
		EditionSummary: model.EditionSummary{
			Cadence:            "edition",
			Title:              editionTitle(periodEnd, g.timezone),
			PeriodStart:        periodStart,
			PeriodEnd:          periodEnd,
			SourceArticleCount: sourceArticleCount,
		},
		SummaryMD:   summaryMD,
		SummaryHTML: summaryHTML,
		TopicBriefs: briefs,
	})
}

// HasNewArticlesSinceLatest reports whether an edition would have fresh
// material: an article after the latest period_end (or in the last 48 hours
// when no edition exists yet) plus at least one active non-dimmed topic.
func (g *EditionGenerator) HasNewArticlesSinceLatest(ctx context.Context) (bool, error) {
	latest, found, err := g.latestEditionPeriodEnd(ctx)
	if err != nil {
		return false, err
	}

	var hasNew bool
	if !found {
		cutoff := time.Now().UTC().Add(-48 * time.Hour)
		err = g.db.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM visible_articles a
				JOIN feeds f ON f.id = a.feed_id
				WHERE a.published_at >= ? AND f.kind != 'manual' AND f.unsubscribed_at IS NULL
			) AND `+editionActiveTopicExistsSQL, db.FormatTime(cutoff)).Scan(&hasNew)
	} else {
		err = g.db.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM visible_articles a
				JOIN feeds f ON f.id = a.feed_id
				WHERE a.published_at > ? AND f.kind != 'manual' AND f.unsubscribed_at IS NULL
			) AND `+editionActiveTopicExistsSQL, db.FormatTime(latest)).Scan(&hasNew)
	}
	if err != nil {
		return false, fmt.Errorf("check for new articles since the latest edition: %w", err)
	}
	return hasNew, nil
}

func (g *EditionGenerator) latestEditionPeriodEnd(ctx context.Context) (time.Time, bool, error) {
	var periodEnd time.Time
	err := g.db.QueryRow(ctx, `
		SELECT period_end
		FROM editions
		WHERE cadence = 'edition'
		ORDER BY period_end DESC, id DESC
		LIMIT 1`).Scan(db.ScanTime(&periodEnd))
	if errors.Is(err, db.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("load latest edition period_end: %w", err)
	}
	return periodEnd.UTC(), true, nil
}

func (g *EditionGenerator) editionWindow(ctx context.Context, now time.Time) (time.Time, time.Time, error) {
	periodEnd := now.UTC()
	latest, found, err := g.latestEditionPeriodEnd(ctx)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if !found {
		return periodEnd.Add(-editionPrimaryWindow), periodEnd, nil
	}

	periodStart := latest
	earliest := periodEnd.Add(-editionPrimaryWindow)
	latestAllowed := periodEnd.Add(-editionMinimumWindow)
	if periodStart.Before(earliest) {
		periodStart = earliest
	}
	if periodStart.After(latestAllowed) {
		periodStart = latestAllowed
	}
	return periodStart, periodEnd, nil
}

// loadEditionTopics loads active, non-dimmed topics and orders them exactly
// like the sidebar: SortScore DESC, lower(name), id.
func (g *EditionGenerator) loadEditionTopics(ctx context.Context) ([]editionTopic, error) {
	rows, err := g.db.Query(ctx, `
		SELECT t.id, t.slug, t.name, t.source, t.description, t.prompt,
			COALESCE(f.value, 0),
			((
				SELECT count(*)
				FROM visible_story_clusters sc
				WHERE EXISTS (
					SELECT 1
					FROM visible_story_cluster_articles sca
					JOIN visible_articles a ON a.id = sca.article_id
					WHERE sca.cluster_id = sc.id AND a.is_read = 0
				)
				AND EXISTS (
					SELECT 1
					FROM visible_story_cluster_articles sca
					JOIN article_topics at ON at.article_id = sca.article_id
					WHERE sca.cluster_id = sc.id AND at.topic_id = t.id
				)
			) + (
				SELECT count(*)
				FROM visible_articles a
				JOIN feeds f ON f.id = a.feed_id
				WHERE a.is_read = 0
					AND f.kind != 'manual'
					AND f.unsubscribed_at IS NULL
					AND NOT EXISTS (SELECT 1 FROM visible_story_cluster_articles sca WHERE sca.article_id = a.id)
					AND EXISTS (SELECT 1 FROM article_topics at WHERE at.article_id = a.id AND at.topic_id = t.id)
			)) AS unread_count
		FROM visible_topics t
		LEFT JOIN feedback f ON f.target_type = 'topic' AND f.target_id = t.id
		WHERE t.status = 'active' AND COALESCE(f.value, 0) <> -1`)
	if err != nil {
		return nil, fmt.Errorf("load active edition topics: %w", err)
	}
	defer rows.Close()

	topics := make([]editionTopic, 0)
	for rows.Next() {
		var (
			topic       editionTopic
			description string
			prompt      string
		)
		if err := rows.Scan(&topic.ID, &topic.Slug, &topic.Name, &topic.Source,
			&description, &prompt, &topic.Feedback, &topic.UnreadCount); err != nil {
			return nil, fmt.Errorf("scan active edition topic: %w", err)
		}
		topic.Criteria = strings.TrimSpace(prompt)
		if topic.Criteria == "" {
			topic.Criteria = strings.TrimSpace(description)
		}
		topic.SortScore = 100*float64(topic.Feedback) + float64(topic.UnreadCount)
		topics = append(topics, topic)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active edition topics: %w", err)
	}

	sort.Slice(topics, func(i, j int) bool {
		if topics[i].SortScore != topics[j].SortScore {
			return topics[i].SortScore > topics[j].SortScore
		}
		leftName := strings.ToLower(topics[i].Name)
		rightName := strings.ToLower(topics[j].Name)
		if leftName != rightName {
			return leftName < rightName
		}
		return topics[i].ID < topics[j].ID
	})
	return topics, nil
}

// loadTopicStories loads up to twelve ranked stories for one topic, widening
// the lookback to seven days when the primary edition window is empty.
func (g *EditionGenerator) loadTopicStories(ctx context.Context, topicID int64, periodStart, periodEnd, now time.Time) ([]editionStory, bool, error) {
	stories, err := g.loadTopicStoriesInWindow(ctx, topicID, periodStart, periodEnd, now)
	if err != nil {
		return nil, false, err
	}
	if len(stories) > 0 {
		return stories, false, nil
	}
	stories, err = g.loadTopicStoriesInWindow(ctx, topicID, periodEnd.Add(-editionWidenedWindow), periodEnd, now)
	if err != nil {
		return nil, false, err
	}
	return stories, true, nil
}

func (g *EditionGenerator) loadTopicStoriesInWindow(ctx context.Context, topicID int64, start, end, now time.Time) ([]editionStory, error) {
	type clusterCandidate struct {
		ID            int64
		Headline      string
		LastPublished time.Time
		OverviewMD    string
		DistinctFeeds int
		Feedback      int
	}

	clusterRows, err := g.db.Query(ctx, `
		SELECT sc.id, sc.headline, sc.last_published_at, COALESCE(sc.overview_md, ''),
			sc.distinct_feed_count, COALESCE(cf.value, 0)
		FROM visible_story_clusters sc
		LEFT JOIN feedback cf ON cf.target_type = 'cluster' AND cf.target_id = sc.id
		WHERE sc.last_published_at >= ? AND sc.last_published_at < ?
			AND EXISTS (
				SELECT 1
				FROM visible_story_cluster_articles sca
				JOIN article_topics at ON at.article_id = sca.article_id
				WHERE sca.cluster_id = sc.id AND at.topic_id = ?
			)
		ORDER BY sc.last_published_at DESC, sc.id DESC
		LIMIT ?`, db.FormatTime(start), db.FormatTime(end), topicID, editionCandidateLimit)
	if err != nil {
		return nil, fmt.Errorf("load edition cluster candidates for topic %d: %w", topicID, err)
	}
	defer clusterRows.Close()

	clusters := make([]clusterCandidate, 0)
	clusterIDs := make([]int64, 0)
	for clusterRows.Next() {
		var cluster clusterCandidate
		if err := clusterRows.Scan(&cluster.ID, &cluster.Headline, db.ScanTime(&cluster.LastPublished),
			&cluster.OverviewMD, &cluster.DistinctFeeds, &cluster.Feedback); err != nil {
			return nil, fmt.Errorf("scan edition cluster candidate: %w", err)
		}
		clusters = append(clusters, cluster)
		clusterIDs = append(clusterIDs, cluster.ID)
	}
	if err := clusterRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate edition cluster candidates: %w", err)
	}

	membersByCluster, err := g.loadEditionClusterMembers(ctx, clusterIDs)
	if err != nil {
		return nil, err
	}

	stories := make([]editionStory, 0, len(clusters)+editionMaxStoriesPerTopic)
	for _, cluster := range clusters {
		members := membersByCluster[cluster.ID]
		if len(members) == 0 {
			continue
		}
		if len(members) > editionMaxClusterMembers {
			members = members[:editionMaxClusterMembers]
		}
		stories = append(stories, editionStory{
			Kind:        "cluster",
			ID:          cluster.ID,
			Headline:    cluster.Headline,
			URL:         members[0].URL,
			PublishedAt: cluster.LastPublished,
			Excerpt:     storyTruncateRunes(strings.TrimSpace(cluster.OverviewMD), editionOverviewRunes),
			RankScore:   editionRankScore(float32(cluster.Feedback), cluster.LastPublished, cluster.DistinctFeeds, now),
			Articles:    members,
		})
	}

	articleRows, err := g.db.Query(ctx, `
		SELECT a.id, f.title, a.title, a.url, a.published_at,
			COALESCE(a.content_text, ''), COALESCE(a.extracted_text, ''),
			COALESCE(fb.value, s.affinity_score, 0)
		FROM visible_articles a
		JOIN feeds f ON f.id = a.feed_id
		JOIN article_topics at ON at.article_id = a.id AND at.topic_id = ?
		LEFT JOIN article_scores s ON s.article_id = a.id
		LEFT JOIN feedback fb ON fb.target_type = 'article' AND fb.target_id = a.id
		WHERE a.published_at >= ? AND a.published_at < ?
			AND f.kind != 'manual'
			AND f.unsubscribed_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM visible_story_cluster_articles sca WHERE sca.article_id = a.id)
		ORDER BY a.published_at DESC, a.id DESC
		LIMIT ?`, topicID, db.FormatTime(start), db.FormatTime(end), editionCandidateLimit)
	if err != nil {
		return nil, fmt.Errorf("load edition article candidates for topic %d: %w", topicID, err)
	}
	defer articleRows.Close()

	for articleRows.Next() {
		var (
			article       editionStoryArticle
			contentText   string
			extractedText string
			affinity      float64
		)
		if err := articleRows.Scan(&article.ID, &article.FeedTitle, &article.Title, &article.URL,
			db.ScanTime(&article.PublishedAt), &contentText, &extractedText, &affinity); err != nil {
			return nil, fmt.Errorf("scan edition article candidate: %w", err)
		}
		article.Excerpt = storyPreferredExcerpt(contentText, extractedText, editionArticleExcerptRunes)
		stories = append(stories, editionStory{
			Kind:        "article",
			ID:          article.ID,
			Headline:    article.Title,
			URL:         article.URL,
			PublishedAt: article.PublishedAt,
			Excerpt:     article.Excerpt,
			RankScore:   editionRankScore(float32(affinity), article.PublishedAt, 1, now),
			Articles:    []editionStoryArticle{article},
		})
	}
	if err := articleRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate edition article candidates: %w", err)
	}

	sort.Slice(stories, func(i, j int) bool {
		if stories[i].RankScore != stories[j].RankScore {
			return stories[i].RankScore > stories[j].RankScore
		}
		if !stories[i].PublishedAt.Equal(stories[j].PublishedAt) {
			return stories[i].PublishedAt.After(stories[j].PublishedAt)
		}
		if stories[i].Kind != stories[j].Kind {
			return stories[i].Kind < stories[j].Kind
		}
		return stories[i].ID < stories[j].ID
	})
	if len(stories) > editionMaxStoriesPerTopic {
		stories = stories[:editionMaxStoriesPerTopic]
	}
	return stories, nil
}

func (g *EditionGenerator) loadEditionClusterMembers(ctx context.Context, clusterIDs []int64) (map[int64][]editionStoryArticle, error) {
	members := make(map[int64][]editionStoryArticle, len(clusterIDs))
	if len(clusterIDs) == 0 {
		return members, nil
	}

	rows, err := g.db.Query(ctx, `
		SELECT sca.cluster_id, a.id, f.title, a.title, a.url, a.published_at,
			COALESCE(a.content_text, ''), COALESCE(a.extracted_text, '')
		FROM visible_story_cluster_articles sca
		JOIN visible_articles a ON a.id = sca.article_id
		JOIN feeds f ON f.id = a.feed_id
		WHERE sca.cluster_id IN (SELECT value FROM json_each(?))
			AND f.kind != 'manual'
			AND f.unsubscribed_at IS NULL
		ORDER BY sca.cluster_id, a.published_at DESC, a.id ASC`, db.JSONInt64s(clusterIDs))
	if err != nil {
		return nil, fmt.Errorf("load edition cluster members: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			clusterID     int64
			article       editionStoryArticle
			contentText   string
			extractedText string
		)
		if err := rows.Scan(&clusterID, &article.ID, &article.FeedTitle, &article.Title,
			&article.URL, db.ScanTime(&article.PublishedAt), &contentText, &extractedText); err != nil {
			return nil, fmt.Errorf("scan edition cluster member: %w", err)
		}
		article.Excerpt = storyPreferredExcerpt(contentText, extractedText, editionArticleExcerptRunes)
		if len(members[clusterID]) >= editionMaxClusterMembers {
			continue
		}
		members[clusterID] = append(members[clusterID], article)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate edition cluster members: %w", err)
	}
	return members, nil
}

func editionTopicInput(topic editionTopic, stories []editionStory, start, end time.Time, widened bool) string {
	var input strings.Builder
	fmt.Fprintf(&input, "Topic: %s\n", topic.Name)
	if topic.Criteria != "" {
		fmt.Fprintf(&input, "Criteria: %s\n", topic.Criteria)
	}
	fmt.Fprintf(&input, "Window: %s to %s\n",
		start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339))
	if widened {
		input.WriteString("Note: no stories were published inside the edition window, so the lookback widened to seven days. Describe only what the stories actually say.\n")
	}
	input.WriteString("\nStories:\n")
	for i, story := range stories {
		fmt.Fprintf(&input, "\nStory %d (%s)\n", i+1, story.Kind)
		fmt.Fprintf(&input, "Headline: %s\n", story.Headline)
		fmt.Fprintf(&input, "Published: %s\n", story.PublishedAt.UTC().Format(time.RFC3339))
		if story.Excerpt != "" {
			fmt.Fprintf(&input, "Overview: %s\n", story.Excerpt)
		}
		for _, article := range story.Articles {
			fmt.Fprintf(&input, "- Article ID %d | %s | %s | %s\n",
				article.ID, article.FeedTitle, article.PublishedAt.UTC().Format(time.RFC3339), article.URL)
			// When a cluster already has a synthesized overview, omit per-member
			// excerpts so topic prompts stay compact and fast on background LLMs.
			if (story.Kind != "cluster" || story.Excerpt == "") && article.Excerpt != "" {
				fmt.Fprintf(&input, "  Excerpt: %s\n", article.Excerpt)
			}
		}
	}
	return input.String()
}

func (g *EditionGenerator) generateTopicBriefs(
	ctx context.Context,
	topics []editionTopic,
	storiesByTopic map[int64][]editionStory,
	widenedByTopic map[int64]bool,
	periodStart, periodEnd time.Time,
) ([]model.EditionTopicBrief, int, error) {
	instructions := editionTopicInstructions
	if g.prompts != nil {
		resolved, err := g.prompts.ResolvePrompt(ctx, model.PromptEditionTopicBrief)
		if err != nil {
			return nil, 0, fmt.Errorf("resolve edition topic prompt: %w", err)
		}
		instructions = resolved
	}

	slots := make([]*model.EditionTopicBrief, len(topics))
	sourceIDs := make(map[int64]struct{})

	var (
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
	)
	sem := make(chan struct{}, editionMaxTopicWorkers)

	for i := range topics {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			topic := topics[i]
			stories := storiesByTopic[topic.ID]
			validIDs := make(map[int64]struct{})
			for _, story := range stories {
				for _, id := range story.articleIDs() {
					validIDs[id] = struct{}{}
				}
			}

			input := editionTopicInput(topic, stories, periodStart, periodEnd, widenedByTopic[topic.ID])
			var (
				out     editionTopicBriefOutput
				callErr error
			)
			for attempt := 0; attempt < 2; attempt++ {
				if ctx.Err() != nil {
					return
				}
				callCtx, callCancel := context.WithTimeout(ctx, editionTopicTimeout)
				out = editionTopicBriefOutput{}
				callErr = g.llm.GenerateJSON(callCtx, g.modelName, instructions, input, &out)
				callCancel()
				if callErr == nil && strings.TrimSpace(out.SummaryMD) != "" {
					break
				}
				if callErr == nil {
					callErr = fmt.Errorf("empty summary")
				}
			}
			if callErr != nil {
				slog.Warn("skipping topic brief after generation failure",
					"topic", topic.Name, "error", callErr)
				mu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("generate brief for topic %q: %w", topic.Name, callErr)
				}
				mu.Unlock()
				return
			}

			summaryMD := strings.TrimSpace(out.SummaryMD)
			summaryHTML, err := renderEditionMarkdown(g.sanitizeHTML, summaryMD)
			if err != nil {
				slog.Warn("skipping topic brief after markdown render failure",
					"topic", topic.Name, "error", err)
				mu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("render brief for topic %q: %w", topic.Name, err)
				}
				mu.Unlock()
				return
			}

			topicID := topic.ID
			brief := model.EditionTopicBrief{
				TopicID:         &topicID,
				TopicName:       topic.Name,
				TopicSlug:       topic.Slug,
				TopicSource:     topic.Source,
				SummaryMD:       summaryMD,
				SummaryHTML:     summaryHTML,
				CitedArticleIDs: editionFilterCitations(out.CitedArticleIDs, validIDs),
				StoryCount:      len(stories),
			}
			mu.Lock()
			slots[i] = &brief
			for id := range validIDs {
				sourceIDs[id] = struct{}{}
			}
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}

	briefs := make([]model.EditionTopicBrief, 0, len(topics))
	for _, slot := range slots {
		if slot == nil {
			continue
		}
		slot.SortOrder = len(briefs)
		briefs = append(briefs, *slot)
	}
	if len(briefs) == 0 {
		if firstErr != nil {
			return nil, 0, firstErr
		}
		return nil, 0, fmt.Errorf("generate edition: no topic briefs produced")
	}
	return briefs, len(sourceIDs), nil
}

// editionRankScore mirrors the reading stream's rank score so a topic brief
// surfaces the same stories the reader would see first. It lives here rather
// than in service because clustering cannot depend on the service layer.
func editionRankScore(affinity float32, publishedAt time.Time, distinctFeedCount int, now time.Time) float64 {
	clamped := float64(affinity)
	if clamped > 1 {
		clamped = 1
	} else if clamped < -1 {
		clamped = -1
	}
	ageHours := now.Sub(publishedAt).Hours()
	if ageHours < 0 {
		ageHours = 0
	}
	feeds := distinctFeedCount
	if feeds < 1 {
		feeds = 1
	}
	return 2.0*clamped + math.Exp(-ageHours/36.0) + 0.35*math.Log(float64(feeds))
}

func (g *EditionGenerator) generateBlurb(ctx context.Context, briefs []model.EditionTopicBrief, periodStart, periodEnd time.Time) (string, string, error) {
	instructions := editionBlurbInstructions
	if g.prompts != nil {
		resolved, err := g.prompts.ResolvePrompt(ctx, model.PromptEditionBlurb)
		if err != nil {
			return "", "", fmt.Errorf("resolve edition blurb prompt: %w", err)
		}
		instructions = resolved
	}

	var input strings.Builder
	fmt.Fprintf(&input, "Edition window: %s to %s\n",
		periodStart.UTC().Format(time.RFC3339), periodEnd.UTC().Format(time.RFC3339))
	for _, brief := range briefs {
		fmt.Fprintf(&input, "\n## %s\n%s\n", brief.TopicName, brief.SummaryMD)
	}

	var out editionBlurbOutput
	blurbCtx, blurbCancel := context.WithTimeout(ctx, editionBlurbTimeout)
	defer blurbCancel()
	if err := g.llm.GenerateJSON(blurbCtx, g.modelName, instructions, input.String(), &out); err != nil {
		return "", "", fmt.Errorf("generate edition blurb: %w", err)
	}
	summaryMD := strings.TrimSpace(out.SummaryMD)
	if summaryMD == "" {
		return "", "", fmt.Errorf("generate edition blurb: empty summary")
	}
	summaryHTML, err := renderEditionMarkdown(g.sanitizeHTML, summaryMD)
	if err != nil {
		return "", "", fmt.Errorf("render edition blurb: %w", err)
	}
	return summaryMD, summaryHTML, nil
}

func renderEditionMarkdown(sanitize func(string) string, markdown string) (string, error) {
	var rendered bytes.Buffer
	if err := goldmark.New().Convert([]byte(markdown), &rendered); err != nil {
		return "", err
	}
	return sanitize(rendered.String()), nil
}

// editionFilterCitations keeps only IDs that were actually supplied in the
// topic prompt, preserving order and dropping duplicates.
func editionFilterCitations(ids []int64, valid map[int64]struct{}) []int64 {
	filtered := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := valid[id]; !ok {
			continue
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		filtered = append(filtered, id)
	}
	return filtered
}

func editionTitle(periodEnd time.Time, timezone string) string {
	location, err := time.LoadLocation(timezone)
	if err != nil {
		location = time.UTC
	}
	local := periodEnd.In(location)
	bucket := "Overnight"
	switch hour := local.Hour(); {
	case hour >= 5 && hour < 12:
		bucket = "Morning"
	case hour >= 12 && hour < 17:
		bucket = "Afternoon"
	case hour >= 17 && hour < 22:
		bucket = "Evening"
	}
	return local.Format("Monday, Jan 2") + " · " + bucket + " Edition"
}

func (g *EditionGenerator) persistEdition(ctx context.Context, edition model.Edition) (*model.Edition, error) {
	tx, err := g.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin edition transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := tx.QueryRow(ctx, `
		INSERT INTO editions (
			cadence, title, period_start, period_end,
			summary_md, summary_html, source_article_count
		) VALUES (?, ?, ?, ?, ?, ?, ?)
		RETURNING id, created_at`,
		edition.Cadence, edition.Title, db.FormatTime(edition.PeriodStart), db.FormatTime(edition.PeriodEnd),
		edition.SummaryMD, edition.SummaryHTML, edition.SourceArticleCount,
	).Scan(&edition.ID, db.ScanTime(&edition.CreatedAt)); err != nil {
		return nil, fmt.Errorf("insert edition: %w", err)
	}

	briefs := edition.TopicBriefs
	edition.TopicBriefs = make([]model.EditionTopicBrief, 0, len(briefs))
	for _, brief := range briefs {
		brief.EditionID = edition.ID
		citedIDs := brief.CitedArticleIDs
		if citedIDs == nil {
			citedIDs = []int64{}
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO edition_topic_briefs (
				edition_id, topic_id, topic_name, topic_slug, topic_source,
				sort_order, summary_md, summary_html, cited_article_ids, story_count
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			RETURNING id, created_at`,
			edition.ID, brief.TopicID, brief.TopicName, brief.TopicSlug, brief.TopicSource,
			brief.SortOrder, brief.SummaryMD, brief.SummaryHTML, db.JSONInt64s(citedIDs), brief.StoryCount,
		).Scan(&brief.ID, db.ScanTime(&brief.CreatedAt)); err != nil {
			return nil, fmt.Errorf("insert edition brief for topic %q: %w", brief.TopicName, err)
		}
		edition.TopicBriefs = append(edition.TopicBriefs, brief)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit edition transaction: %w", err)
	}
	return &edition, nil
}
