package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/obra/edition/internal/db"
	"github.com/obra/edition/internal/model"
)

// MutationService applies user state changes — read, saved, and feedback — to
// Edition's canonical SQLite tables. Methods return domain sentinel errors
// when a target does not exist or a request is malformed.
type MutationService struct {
	db     *db.DB
	ranker model.ScoreRecomputer
}

// NewMutationService returns a mutation service backed by d. ranker may be
// nil, in which case feedback changes skip score recomputation.
func NewMutationService(d *db.DB, ranker model.ScoreRecomputer) *MutationService {
	return &MutationService{db: d, ranker: ranker}
}

// SetArticleRead marks one article read or unread, updating read_at and
// state_updated_at. It returns ErrNotFound when the article does not exist.
func (s *MutationService) SetArticleRead(ctx context.Context, articleID int64, isRead bool) error {
	now := db.Now()
	var readAt any
	if isRead {
		readAt = now
	}
	tag, err := s.db.Exec(ctx, `
		UPDATE articles
		SET is_read = ?,
			read_at = ?,
			state_updated_at = ?
		WHERE id = ?`, isRead, readAt, now, articleID)
	if err != nil {
		return fmt.Errorf("set article %d read=%t: %w", articleID, isRead, err)
	}
	n, err := tag.RowsAffected()
	if err != nil {
		return fmt.Errorf("set article %d read=%t: %w", articleID, isRead, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetClusterRead marks every article in a story cluster read or unread in one
// transaction and returns the member article ids sorted ascending. It returns
// ErrNotFound when the cluster does not exist.
func (s *MutationService) SetClusterRead(ctx context.Context, clusterID int64, isRead bool) ([]int64, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin cluster %d read transaction: %w", clusterID, err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var exists bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM story_clusters WHERE id = ?)`, clusterID).
		Scan(&exists); err != nil {
		return nil, fmt.Errorf("check cluster %d exists: %w", clusterID, err)
	}
	if !exists {
		return nil, ErrNotFound
	}

	now := db.Now()
	var readAt any
	if isRead {
		readAt = now
	}
	rows, err := tx.WriteQuery(ctx, `
		UPDATE articles
		SET is_read = ?,
			read_at = ?,
			state_updated_at = ?
		WHERE id IN (SELECT article_id FROM visible_story_cluster_articles WHERE cluster_id = ?)
		RETURNING id`, isRead, readAt, now, clusterID)
	if err != nil {
		return nil, fmt.Errorf("set cluster %d read=%t: %w", clusterID, isRead, err)
	}
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan cluster %d article id: %w", clusterID, err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cluster %d articles: %w", clusterID, err)
	}
	slices.Sort(ids)

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit cluster %d read transaction: %w", clusterID, err)
	}
	return ids, nil
}

// MarkStreamRead marks currently unread articles at or before before as read
// for the given stream and returns the newly marked article ids sorted
// ascending. A zero before means now. Scope is "all", "topic", or "feed";
// "topic" and "feed" require a positive scopeID. Anything else returns
// ErrInvalidInput.
//
// The topic scope also clears every unread member of a story cluster that has
// at least one member assigned to the topic, including members not tagged with
// the topic themselves.
func (s *MutationService) MarkStreamRead(ctx context.Context, scope string, scopeID int64, before time.Time) ([]int64, error) {
	return s.markStreamRead(ctx, scope, scopeID, before, true)
}

// MarkStreamReadAll marks every currently unread article in the given stream
// read regardless of published_at, including future-dated articles with
// timestamps skewed ahead of the server clock. It returns the newly marked
// article ids sorted ascending. Scope and scopeID follow MarkStreamRead.
func (s *MutationService) MarkStreamReadAll(ctx context.Context, scope string, scopeID int64) ([]int64, error) {
	return s.markStreamRead(ctx, scope, scopeID, time.Time{}, false)
}

// markStreamRead applies the stream update shared by MarkStreamRead and
// MarkStreamReadAll. When applyBefore is true the update keeps the
// published_at cutoff, with a zero before meaning now; when false every
// unread article in the scope is marked.
func (s *MutationService) markStreamRead(ctx context.Context, scope string, scopeID int64, before time.Time, applyBefore bool) ([]int64, error) {
	now := db.Now()
	var cutoff string
	args := []any{now, now}
	if applyBefore {
		if before.IsZero() {
			before = time.Now().UTC()
		}
		cutoff = "AND published_at <= ?"
		args = append(args, db.FormatTime(before))
	}
	var predicate string
	switch scope {
	case "all":
		predicate = "true"
	case "topic":
		if scopeID <= 0 {
			return nil, ErrInvalidInput
		}
		predicate = `(
			EXISTS (
				SELECT 1 FROM article_topics direct_topic
				WHERE direct_topic.article_id = articles.id AND direct_topic.topic_id = ?
			)
			OR EXISTS (
				SELECT 1 FROM visible_story_cluster_articles member_cluster
				WHERE member_cluster.article_id = articles.id
				  AND EXISTS (
					SELECT 1
					FROM visible_story_cluster_articles tagged
					JOIN article_topics tagged_topic ON tagged_topic.article_id = tagged.article_id
					WHERE tagged.cluster_id = member_cluster.cluster_id
					  AND tagged_topic.topic_id = ?
				  )
			)
		)`
		args = append(args, scopeID, scopeID)
	case "feed":
		if scopeID <= 0 {
			return nil, ErrInvalidInput
		}
		predicate = "articles.feed_id = ?"
		args = append(args, scopeID)
	default:
		return nil, ErrInvalidInput
	}

	rows, err := s.db.WriteQuery(ctx, `
		UPDATE articles
		SET is_read = true,
			read_at = ?,
			state_updated_at = ?
		WHERE is_read = false
		  AND articles.id NOT IN (SELECT id FROM ignored_articles)
		  AND articles.feed_id NOT IN (SELECT id FROM feeds WHERE kind = 'manual')
		  `+cutoff+`
		  AND `+predicate+`
		RETURNING id`, args...)
	if err != nil {
		return nil, fmt.Errorf("mark %s stream read: %w", scope, err)
	}
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan %s stream article id: %w", scope, err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s stream articles: %w", scope, err)
	}
	slices.Sort(ids)
	return ids, nil
}

// SetArticlesReadBulk marks exactly the given articles read or unread and
// returns the number of rows affected. An empty id list is a no-op returning
// zero.
func (s *MutationService) SetArticlesReadBulk(ctx context.Context, articleIDs []int64, isRead bool) (int, error) {
	if len(articleIDs) == 0 {
		return 0, nil
	}
	now := db.Now()
	var readAt any
	if isRead {
		readAt = now
	}
	tag, err := s.db.Exec(ctx, `
		UPDATE articles
		SET is_read = ?,
			read_at = ?,
			state_updated_at = ?
		WHERE id IN (SELECT value FROM json_each(?))`,
		isRead, readAt, now, db.JSONInt64s(articleIDs))
	if err != nil {
		return 0, fmt.Errorf("set %d articles read=%t: %w", len(articleIDs), isRead, err)
	}
	n, err := tag.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("set %d articles read=%t: %w", len(articleIDs), isRead, err)
	}
	return int(n), nil
}

// SetArticleSaved marks one article saved or unsaved, updating saved_at and
// state_updated_at. Unsaving a read-it-later bookmark deletes it rather than
// leaving an invisible orphan; subscribed-feed articles keep their row. It
// returns ErrNotFound when the article does not exist.
func (s *MutationService) SetArticleSaved(ctx context.Context, articleID int64, isSaved bool) error {
	now := db.Now()
	if !isSaved {
		var feedKind string
		err := s.db.QueryRow(ctx, `
			SELECT f.kind
			FROM articles a
			JOIN feeds f ON f.id = a.feed_id
			WHERE a.id = ?`, articleID).Scan(&feedKind)
		if errors.Is(err, db.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load article %d feed kind: %w", articleID, err)
		}
		if feedKind == "manual" {
			tag, err := s.db.Exec(ctx, `DELETE FROM articles WHERE id = ?`, articleID)
			if err != nil {
				return fmt.Errorf("delete manual article %d: %w", articleID, err)
			}
			n, err := tag.RowsAffected()
			if err != nil {
				return fmt.Errorf("delete manual article %d: %w", articleID, err)
			}
			if n == 0 {
				return ErrNotFound
			}
			return nil
		}
	}
	var savedAt any
	if isSaved {
		savedAt = now
	}
	tag, err := s.db.Exec(ctx, `
		UPDATE articles
		SET is_saved = ?,
			saved_at = ?,
			state_updated_at = ?
		WHERE id = ?`, isSaved, savedAt, now, articleID)
	if err != nil {
		return fmt.Errorf("set article %d saved=%t: %w", articleID, isSaved, err)
	}
	n, err := tag.RowsAffected()
	if err != nil {
		return fmt.Errorf("set article %d saved=%t: %w", articleID, isSaved, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetFeedback records an explicit -1/1 vote on an article, cluster, or topic,
// or deletes the vote when value is 0. After the write it recomputes scores
// through the configured ranker, then reports whether the target is currently
// dimmed by its explicit feedback, article scores, or (for clusters) its
// members. SetFeedback never changes articles.is_read.
func (s *MutationService) SetFeedback(ctx context.Context, targetType string, targetID int64, value int) (bool, error) {
	if value < -1 || value > 1 {
		return false, ErrInvalidInput
	}
	switch targetType {
	case "article", "cluster", "topic":
	default:
		return false, ErrInvalidInput
	}

	exists, err := s.feedbackTargetExists(ctx, targetType, targetID)
	if err != nil {
		return false, err
	}
	if !exists {
		return false, ErrNotFound
	}

	if value == 0 {
		if _, err := s.db.Exec(ctx,
			`DELETE FROM feedback WHERE target_type = ? AND target_id = ?`,
			targetType, targetID); err != nil {
			return false, fmt.Errorf("delete %s %d feedback: %w", targetType, targetID, err)
		}
		// Bump target modification timestamps so incremental /api/sync deltas
		// observe cleared votes even on already-read or older items.
		switch targetType {
		case "article":
			if _, err := s.db.Exec(ctx,
				`UPDATE articles SET state_updated_at = ? WHERE id = ?`,
				db.Now(), targetID); err != nil {
				return false, fmt.Errorf("bump article %d state_updated_at: %w", targetID, err)
			}
		case "cluster":
			if _, err := s.db.Exec(ctx,
				`UPDATE story_clusters SET updated_at = ? WHERE id = ?`,
				db.Now(), targetID); err != nil {
				return false, fmt.Errorf("bump cluster %d updated_at: %w", targetID, err)
			}
		}
	} else {
		if _, err := s.db.Exec(ctx, `
			INSERT INTO feedback (target_type, target_id, value)
			VALUES (?, ?, ?)
			ON CONFLICT (target_type, target_id)
			DO UPDATE SET value = EXCLUDED.value, updated_at = ?`,
			targetType, targetID, value, db.Now()); err != nil {
			return false, fmt.Errorf("upsert %s %d feedback: %w", targetType, targetID, err)
		}
	}

	if s.ranker != nil {
		if err := s.ranker.RecomputeRecent(ctx); err != nil {
			return false, fmt.Errorf("recompute recent scores after %s %d feedback: %w", targetType, targetID, err)
		}
	}

	return s.targetIsDimmed(ctx, targetType, targetID)
}

func (s *MutationService) feedbackTargetExists(ctx context.Context, targetType string, targetID int64) (bool, error) {
	var query string
	switch targetType {
	case "article":
		query = `SELECT EXISTS (SELECT 1 FROM articles WHERE id = ?)`
	case "cluster":
		query = `SELECT EXISTS (SELECT 1 FROM story_clusters WHERE id = ?)`
	case "topic":
		query = `SELECT EXISTS (SELECT 1 FROM topics WHERE id = ?)`
	}
	var exists bool
	if err := s.db.QueryRow(ctx, query, targetID).Scan(&exists); err != nil {
		return false, fmt.Errorf("check %s %d exists: %w", targetType, targetID, err)
	}
	return exists, nil
}

func (s *MutationService) targetIsDimmed(ctx context.Context, targetType string, targetID int64) (bool, error) {
	var query string
	var args []any
	switch targetType {
	case "article":
		query = `
			SELECT COALESCE((SELECT is_dimmed FROM article_scores WHERE article_id = ?), false)
			    OR COALESCE((
			        SELECT value = -1 FROM feedback
			        WHERE target_type = 'article' AND target_id = ?
			    ), false)`
		args = []any{targetID, targetID}
	case "cluster":
		query = `
			SELECT COALESCE((
			           SELECT value = -1 FROM feedback
			           WHERE target_type = 'cluster' AND target_id = ?
			       ), false)
			    OR EXISTS (
			           SELECT 1
			           FROM visible_story_cluster_articles sca
			           JOIN article_scores score ON score.article_id = sca.article_id
			           WHERE sca.cluster_id = ? AND score.is_dimmed
			       )
			    OR EXISTS (
			           SELECT 1
			           FROM visible_story_cluster_articles sca
			           JOIN feedback member_feedback
			             ON member_feedback.target_type = 'article'
			            AND member_feedback.target_id = sca.article_id
			           WHERE sca.cluster_id = ? AND member_feedback.value = -1
			       )`
		args = []any{targetID, targetID, targetID}
	case "topic":
		query = `
			SELECT COALESCE((
			    SELECT value = -1 FROM feedback
			    WHERE target_type = 'topic' AND target_id = ?
			), false)`
		args = []any{targetID}
	}
	var isDimmed bool
	if err := s.db.QueryRow(ctx, query, args...).Scan(&isDimmed); err != nil {
		return false, fmt.Errorf("read %s %d dimmed state: %w", targetType, targetID, err)
	}
	return isDimmed, nil
}
