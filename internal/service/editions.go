package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/obra/edition/internal/db"
	"github.com/obra/edition/internal/jobs"
	"github.com/obra/edition/internal/model"
)

const (
	editionListDefaultLimit = 30
	editionListMaxLimit     = 100
)

// EditionService reads dated Front Page editions and queues new ones. Edition
// topic briefs are immutable snapshots; live unread and feedback state is
// joined in at read time so a historical edition still renders after its topic
// is renamed, archived, or deleted.
type EditionService struct {
	db        *db.DB
	queue     model.JobEnqueuer
	aiEnabled bool
}

// NewEditionService returns an EditionService. queue may be nil when background
// generation is not wired; RequestRefresh then reports ErrUnavailable.
func NewEditionService(d *db.DB, queue model.JobEnqueuer, aiEnabled bool) *EditionService {
	return &EditionService{db: d, queue: queue, aiEnabled: aiEnabled}
}

const editionSelectSQL = `
SELECT id, cadence, title, period_start, period_end,
	summary_md, summary_html, source_article_count, created_at
FROM editions`

// editionBriefsSQL joins each immutable brief to its still-active topic and
// computes the same live unread count as GetSidebar. A deleted or archived
// topic leaves the snapshot fields untouched and reports zero live state.
const editionBriefsSQL = `
SELECT b.id, b.edition_id, b.topic_id, b.topic_name, b.topic_slug, b.topic_source,
	b.sort_order, b.summary_md, b.summary_html, b.cited_article_ids, b.story_count,
	b.created_at, COALESCE(fb.value, 0),
	COALESCE((
		(
			SELECT count(*)
			FROM visible_story_clusters sc
			WHERE EXISTS (
				SELECT 1
				FROM visible_story_cluster_articles sca
				JOIN visible_articles a ON a.id = sca.article_id
				WHERE sca.cluster_id = sc.id AND NOT a.is_read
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
			WHERE NOT a.is_read
				AND NOT EXISTS (SELECT 1 FROM visible_story_cluster_articles sca WHERE sca.article_id = a.id)
				AND EXISTS (SELECT 1 FROM article_topics at WHERE at.article_id = a.id AND at.topic_id = t.id)
		)
	), 0) AS unread_count
FROM edition_topic_briefs b
LEFT JOIN visible_topics t ON t.id = b.topic_id AND t.status = 'active'
LEFT JOIN feedback fb ON fb.target_type = 'topic' AND fb.target_id = t.id
WHERE b.edition_id = ?
ORDER BY b.sort_order, b.id`

// GetLatest returns the uniform latest-edition envelope: the newest edition or
// nil, whether a generation job is pending or running, and whether AI is
// configured on this server.
func (s *EditionService) GetLatest(ctx context.Context) (*model.LatestEditionResponse, error) {
	generating, err := s.editionGenerating(ctx)
	if err != nil {
		return nil, err
	}
	edition, err := s.loadLatestEdition(ctx)
	if err != nil {
		return nil, err
	}
	return &model.LatestEditionResponse{
		Edition:    edition,
		Generating: generating,
		AIEnabled:  s.aiEnabled,
	}, nil
}

// GetLatestEditionIfNewer returns the latest edition when since is nil or the
// edition was created at or after since. It is used to keep /api/sync deltas
// small while still delivering a new edition promptly.
func (s *EditionService) GetLatestEditionIfNewer(ctx context.Context, since *time.Time) (*model.Edition, error) {
	edition, err := s.loadLatestEdition(ctx)
	if err != nil {
		return nil, err
	}
	if edition == nil {
		return nil, nil
	}
	if since != nil && edition.CreatedAt.Before(since.UTC()) {
		return nil, nil
	}
	return edition, nil
}

// ListEditions returns the most recent dated edition headers. The limit
// defaults to 30 and is clamped to 100.
func (s *EditionService) ListEditions(ctx context.Context, limit int) ([]model.EditionSummary, error) {
	if limit <= 0 {
		limit = editionListDefaultLimit
	}
	if limit > editionListMaxLimit {
		limit = editionListMaxLimit
	}

	rows, err := s.db.Query(ctx, `
		SELECT id, cadence, title, period_start, period_end, source_article_count, created_at
		FROM editions
		WHERE cadence = 'edition'
		ORDER BY period_end DESC, id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list editions: %w", err)
	}
	defer rows.Close()

	editions := make([]model.EditionSummary, 0)
	for rows.Next() {
		var edition model.EditionSummary
		if err := rows.Scan(&edition.ID, &edition.Cadence, &edition.Title,
			db.ScanTime(&edition.PeriodStart), db.ScanTime(&edition.PeriodEnd), &edition.SourceArticleCount,
			db.ScanTime(&edition.CreatedAt)); err != nil {
			return nil, fmt.Errorf("scan edition summary: %w", err)
		}
		editions = append(editions, edition)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate editions: %w", err)
	}
	return editions, nil
}

// GetEdition returns one dated edition with its topic briefs. ErrNotFound
// reports a missing edition.
func (s *EditionService) GetEdition(ctx context.Context, id int64) (*model.Edition, error) {
	edition, err := scanEdition(s.db.QueryRow(ctx, editionSelectSQL+`
		WHERE id = ?`, id))
	if errors.Is(err, db.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get edition %d: %w", id, err)
	}
	if err := s.loadEditionBriefs(ctx, edition); err != nil {
		return nil, err
	}
	return edition, nil
}

// RequestRefresh queues an edition generation job unless one is already
// pending or running. It returns "queued" or "already_running", and
// ErrUnavailable when AI or the job queue is not configured.
func (s *EditionService) RequestRefresh(ctx context.Context) (string, error) {
	if !s.aiEnabled || s.queue == nil {
		return "", ErrUnavailable
	}
	generating, err := s.editionGenerating(ctx)
	if err != nil {
		return "", err
	}
	if generating {
		return "already_running", nil
	}
	if err := s.queue.Enqueue(ctx, jobs.KindEditionGenerate, "", struct{}{}); err != nil {
		return "", fmt.Errorf("enqueue edition generation: %w", err)
	}
	return "queued", nil
}

func (s *EditionService) editionGenerating(ctx context.Context) (bool, error) {
	var generating bool
	if err := s.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM jobs
			WHERE kind = ? AND status IN ('pending', 'running')
		)`, jobs.KindEditionGenerate).Scan(&generating); err != nil {
		return false, fmt.Errorf("check edition generation job: %w", err)
	}
	return generating, nil
}

func (s *EditionService) loadLatestEdition(ctx context.Context) (*model.Edition, error) {
	edition, err := scanEdition(s.db.QueryRow(ctx, editionSelectSQL+`
		WHERE cadence = 'edition'
		ORDER BY period_end DESC, id DESC
		LIMIT 1`))
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load latest edition: %w", err)
	}
	if err := s.loadEditionBriefs(ctx, edition); err != nil {
		return nil, err
	}
	return edition, nil
}

func scanEdition(row rowScanner) (*model.Edition, error) {
	var edition model.Edition
	if err := row.Scan(&edition.ID, &edition.Cadence, &edition.Title,
		db.ScanTime(&edition.PeriodStart), db.ScanTime(&edition.PeriodEnd), &edition.SummaryMD,
		&edition.SummaryHTML, &edition.SourceArticleCount, db.ScanTime(&edition.CreatedAt)); err != nil {
		return nil, err
	}
	return &edition, nil
}

func (s *EditionService) loadEditionBriefs(ctx context.Context, edition *model.Edition) error {
	rows, err := s.db.Query(ctx, editionBriefsSQL, edition.ID)
	if err != nil {
		return fmt.Errorf("load edition %d topic briefs: %w", edition.ID, err)
	}
	defer rows.Close()

	briefs := make([]model.EditionTopicBrief, 0)
	for rows.Next() {
		var (
			brief    model.EditionTopicBrief
			feedback int
		)
		if err := rows.Scan(&brief.ID, &brief.EditionID, &brief.TopicID, &brief.TopicName,
			&brief.TopicSlug, &brief.TopicSource, &brief.SortOrder, &brief.SummaryMD,
			&brief.SummaryHTML, db.ScanInt64Slice(&brief.CitedArticleIDs), &brief.StoryCount, db.ScanTime(&brief.CreatedAt),
			&feedback, &brief.UnreadCount); err != nil {
			return fmt.Errorf("scan edition %d topic brief: %w", edition.ID, err)
		}
		brief.FeedbackValue = int16(feedback)
		brief.IsDimmed = brief.FeedbackValue == -1
		briefs = append(briefs, brief)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate edition %d topic briefs: %w", edition.ID, err)
	}
	edition.TopicBriefs = briefs
	return nil
}
