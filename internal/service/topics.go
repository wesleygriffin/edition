package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/obra/edition/internal/db"
	"github.com/obra/edition/internal/jobs"
	"github.com/obra/edition/internal/model"
)

const (
	defaultCustomTopicBackfillDays = 14
	topicPreviewTimeout            = 60 * time.Second
)

// TopicPreviewer evaluates a draft custom topic against recent articles without
// persisting it.
type TopicPreviewer interface {
	PreviewTopic(ctx context.Context, name, prompt string, lookbackDays int) (*model.TopicPreview, error)
}

// TopicService manages user-defined prompt-driven topics and lists active topics.
type TopicService struct {
	db        *db.DB
	queue     model.JobEnqueuer
	previewer TopicPreviewer
}

// NewTopicService builds a TopicService. queue may be nil when background
// backfill is not configured (for example in unit tests without a worker loop).
func NewTopicService(d *db.DB, queue model.JobEnqueuer) *TopicService {
	return &TopicService{db: d, queue: queue}
}

// WithPreviewer attaches a TopicPreviewer used by PreviewTopic.
func (s *TopicService) WithPreviewer(previewer TopicPreviewer) *TopicService {
	s.previewer = previewer
	return s
}

// PreviewTopic returns recent posts that would match a draft custom topic name
// and clustering prompt without creating or modifying any topic row.
func (s *TopicService) PreviewTopic(ctx context.Context, name, prompt string) (*model.TopicPreview, error) {
	name = strings.TrimSpace(name)
	prompt = strings.TrimSpace(prompt)
	if name == "" || prompt == "" {
		return nil, ErrInvalidInput
	}
	if s.previewer == nil {
		return nil, ErrUnavailable
	}
	previewCtx, cancel := context.WithTimeout(ctx, topicPreviewTimeout)
	defer cancel()
	return s.previewer.PreviewTopic(previewCtx, name, prompt, defaultCustomTopicBackfillDays)
}

// TopicUpdate carries the optional fields to apply in UpdateTopic.
type TopicUpdate struct {
	Name   *string
	Prompt *string
}

// ListTopics returns all active topics ordered with manual topics first, then
// alphabetically by name.
func (s *TopicService) ListTopics(ctx context.Context) ([]model.Topic, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, slug, name, description, source, prompt, status, created_at, updated_at
		FROM visible_topics
		WHERE status = 'active'
		ORDER BY (source = 'manual') DESC, lower(name), id`)
	if err != nil {
		return nil, fmt.Errorf("list topics: %w", err)
	}
	defer rows.Close()

	topics := make([]model.Topic, 0)
	for rows.Next() {
		var topic model.Topic
		if err := rows.Scan(
			&topic.ID, &topic.Slug, &topic.Name, &topic.Description,
			&topic.Source, &topic.Prompt, &topic.Status,
			db.ScanTime(&topic.CreatedAt), db.ScanTime(&topic.UpdatedAt),
		); err != nil {
			return nil, fmt.Errorf("scan topic: %w", err)
		}
		topics = append(topics, topic)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate topics: %w", err)
	}
	return topics, nil
}

// CreateTopic creates a user-defined prompt-driven topic and enqueues a
// background backfill job to score recent articles against it.
func (s *TopicService) CreateTopic(ctx context.Context, name, prompt string) (*model.Topic, error) {
	name = strings.TrimSpace(name)
	prompt = strings.TrimSpace(prompt)
	if name == "" || prompt == "" {
		return nil, ErrInvalidInput
	}

	baseSlug := slugifyTopicName(name)
	var topic model.Topic
	for attempt := 0; attempt < 20; attempt++ {
		candidateSlug := baseSlug
		if attempt > 0 {
			candidateSlug = fmt.Sprintf("%s-%d", baseSlug, attempt+1)
		}
		err := s.db.WriteQueryRow(ctx, `
			INSERT INTO topics (slug, name, description, source, prompt, status)
			VALUES (?, ?, ?, 'manual', ?, 'active')
			RETURNING id, slug, name, description, source, prompt, status, created_at, updated_at`,
			candidateSlug, name, prompt, prompt).Scan(
			&topic.ID, &topic.Slug, &topic.Name, &topic.Description,
			&topic.Source, &topic.Prompt, &topic.Status,
			db.ScanTime(&topic.CreatedAt), db.ScanTime(&topic.UpdatedAt),
		)
		if err == nil {
			break
		}
		if db.IsUniqueViolation(err) {
			continue
		}
		return nil, fmt.Errorf("create custom topic: %w", err)
	}
	if topic.ID == 0 {
		return nil, ErrConflict
	}

	if err := s.enqueueBackfill(ctx, topic.ID); err != nil {
		return nil, fmt.Errorf("enqueue backfill for topic %d: %w", topic.ID, err)
	}
	return &topic, nil
}

// UpdateTopic modifies a user-defined topic's name and/or prompt. Auto-discovered
// topics cannot be edited through this endpoint. Changing the prompt triggers a
// fresh background backfill.
func (s *TopicService) UpdateTopic(ctx context.Context, id int64, patch TopicUpdate) (*model.Topic, error) {
	var newName string
	nameSet := patch.Name != nil
	if nameSet {
		newName = strings.TrimSpace(*patch.Name)
		if newName == "" {
			return nil, ErrInvalidInput
		}
	}

	var newPrompt string
	promptSet := patch.Prompt != nil
	if promptSet {
		newPrompt = strings.TrimSpace(*patch.Prompt)
		if newPrompt == "" {
			return nil, ErrInvalidInput
		}
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin topic update: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var currentSource, currentPrompt string
	if err := tx.QueryRow(ctx,
		`SELECT source, prompt FROM topics WHERE id = ?`, id).
		Scan(&currentSource, &currentPrompt); err != nil {
		if errors.Is(err, db.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("lock topic %d: %w", id, err)
	}
	if currentSource != "manual" {
		return nil, ErrInvalidInput
	}

	promptChanged := promptSet && newPrompt != currentPrompt

	var topic model.Topic
	if err := tx.WriteQueryRow(ctx, `
		UPDATE topics SET
			name = CASE WHEN ? THEN ? ELSE name END,
			prompt = CASE WHEN ? THEN ? ELSE prompt END,
			description = CASE WHEN ? THEN ? ELSE description END,
			updated_at = ?
		WHERE id = ?
		RETURNING id, slug, name, description, source, prompt, status, created_at, updated_at`,
		nameSet, newName, promptSet, newPrompt, promptSet, newPrompt, db.Now(), id).Scan(
		&topic.ID, &topic.Slug, &topic.Name, &topic.Description,
		&topic.Source, &topic.Prompt, &topic.Status,
		db.ScanTime(&topic.CreatedAt), db.ScanTime(&topic.UpdatedAt),
	); err != nil {
		return nil, fmt.Errorf("update topic %d: %w", id, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit topic update %d: %w", id, err)
	}

	if promptChanged {
		if err := s.enqueueBackfill(ctx, topic.ID); err != nil {
			return nil, fmt.Errorf("enqueue backfill for topic %d: %w", topic.ID, err)
		}
	}
	return &topic, nil
}

// DeleteTopic permanently deletes a user-defined topic along with its topic
// assignments (by cascade) and any topic feedback rows.
func (s *TopicService) DeleteTopic(ctx context.Context, id int64) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin topic delete: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var source string
	if err := tx.QueryRow(ctx, `SELECT source FROM topics WHERE id = ?`, id).Scan(&source); err != nil {
		if errors.Is(err, db.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("lock topic %d: %w", id, err)
	}
	if source != "manual" {
		return ErrInvalidInput
	}

	if _, err := tx.Exec(ctx,
		`DELETE FROM feedback WHERE target_type = 'topic' AND target_id = ?`, id); err != nil {
		return fmt.Errorf("delete feedback for topic %d: %w", id, err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM topics WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete topic %d: %w", id, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit topic delete %d: %w", id, err)
	}
	return nil
}

func (s *TopicService) enqueueBackfill(ctx context.Context, topicID int64) error {
	if s.queue == nil {
		return nil
	}
	// Coalesce rapid prompt edits when a backfill for this topic is already pending,
	// while using a NULL dedupe key so future edits after completion still re-run.
	var alreadyPending bool
	if err := s.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM jobs
			WHERE kind = ?
			  AND status = 'pending'
			  AND CAST(json_extract(payload, '$.topic_id') AS INTEGER) = ?
		)`, jobs.KindTopicBackfill, topicID).Scan(&alreadyPending); err != nil {
		return fmt.Errorf("check pending backfill for topic %d: %w", topicID, err)
	}
	if alreadyPending {
		return nil
	}
	return s.queue.Enqueue(ctx, jobs.KindTopicBackfill, "", map[string]any{
		"topic_id":      topicID,
		"lookback_days": defaultCustomTopicBackfillDays,
	})
}

func slugifyTopicName(name string) string {
	var b strings.Builder
	b.WriteString("custom-")
	prevDash := true
	for _, r := range strings.ToLower(name) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			prevDash = false
		case !prevDash:
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.TrimRight(b.String(), "-")
	if slug == "custom" || slug == "" {
		return "custom-topic"
	}
	return slug
}
