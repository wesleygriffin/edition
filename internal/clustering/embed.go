// Package clustering groups embedded articles into tight story clusters and
// generates neutral multi-source overviews for them.
package clustering

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/obra/edition/internal/db"
	"github.com/obra/edition/internal/model"
)

const (
	storyEmbedTextRunes    = 1500
	storyEmbedShortMaxRune = 850
	storyShortBodyRunes    = 400
)

// ArticleEmbedder embeds article text and enqueues downstream clustering work.
type ArticleEmbedder struct {
	db        *db.DB
	embedder  model.Embedder
	enqueuer  model.JobEnqueuer
	modelName string
}

// NewArticleEmbedder returns an embedder that writes embeddings for modelName.
func NewArticleEmbedder(d *db.DB, embedder model.Embedder, enqueuer model.JobEnqueuer, modelName string) *ArticleEmbedder {
	return &ArticleEmbedder{
		db:        d,
		embedder:  embedder,
		enqueuer:  enqueuer,
		modelName: modelName,
	}
}

// EmbedArticle embeds one article and enqueues its follow-up jobs unless the
// article belongs to the manual read-it-later feed.
func (e *ArticleEmbedder) EmbedArticle(ctx context.Context, articleID int64) error {
	return e.EmbedBatch(ctx, []int64{articleID})
}

// EmbedBatch embeds every article in one Embed call, stores each vector, and
// enqueues story_cluster and topic_assign jobs for non-manual articles only.
func (e *ArticleEmbedder) EmbedBatch(ctx context.Context, articleIDs []int64) error {
	if len(articleIDs) == 0 {
		return nil
	}

	manualIDs, err := e.manualArticleIDs(ctx, articleIDs)
	if err != nil {
		return err
	}

	texts := make([]string, len(articleIDs))
	for i, articleID := range articleIDs {
		text, err := storyEmbeddingText(ctx, e.db, e.modelName, articleID)
		if err != nil {
			return err
		}
		texts[i] = text
	}

	vectors, err := e.embedder.Embed(ctx, e.modelName, texts)
	if err != nil {
		return fmt.Errorf("embed articles: %w", err)
	}
	if len(vectors) != len(texts) {
		return fmt.Errorf("embedder returned %d vectors for %d texts", len(vectors), len(texts))
	}
	for i, vector := range vectors {
		if len(vector) == 0 {
			return fmt.Errorf("embedder returned an empty vector for article %d", articleIDs[i])
		}
	}

	for i, articleID := range articleIDs {
		if err := db.UpsertArticleEmbedding(ctx, e.db, articleID, e.modelName, vectors[i]); err != nil {
			return fmt.Errorf("store embedding for article %d: %w", articleID, err)
		}
		if _, isManual := manualIDs[articleID]; isManual {
			continue
		}

		payload := map[string]any{"article_id": articleID}
		if err := e.enqueuer.Enqueue(ctx, "story_cluster",
			fmt.Sprintf("story_cluster:%d", articleID), payload); err != nil {
			return fmt.Errorf("enqueue story_cluster for article %d: %w", articleID, err)
		}
		if err := e.enqueuer.Enqueue(ctx, "topic_assign",
			fmt.Sprintf("topic_assign:%d", articleID), payload); err != nil {
			return fmt.Errorf("enqueue topic_assign for article %d: %w", articleID, err)
		}
	}
	return nil
}

// manualArticleIDs returns the subset of articleIDs owned by the manual
// read-it-later feed in one query so batch embedding stays fast.
func (e *ArticleEmbedder) manualArticleIDs(ctx context.Context, articleIDs []int64) (map[int64]struct{}, error) {
	rows, err := e.db.Query(ctx, `
		SELECT a.id
		FROM articles a
		JOIN feeds f ON f.id = a.feed_id
		WHERE a.id IN (SELECT value FROM json_each(?))
		  AND f.kind = 'manual'`, db.JSONInt64s(articleIDs))
	if err != nil {
		return nil, fmt.Errorf("load manual article ids: %w", err)
	}
	defer rows.Close()

	manualIDs := make(map[int64]struct{})
	for rows.Next() {
		var articleID int64
		if err := rows.Scan(&articleID); err != nil {
			return nil, fmt.Errorf("scan manual article id: %w", err)
		}
		manualIDs[articleID] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read manual article ids: %w", err)
	}
	return manualIDs, nil
}

// archiveBatchSize is the default number of historical articles embedded per
// EmbedArchiveBatch call.
const archiveBatchSize = 64

// EmbedArchiveBatch embeds up to batchSize articles that have no embedding for
// the active model, newest first, and stores every vector in one transaction.
// It enqueues no downstream jobs so historical backfill cannot flood the live
// clustering queue. A non-positive batchSize uses the default of 64.
func (e *ArticleEmbedder) EmbedArchiveBatch(ctx context.Context, batchSize int) (int, error) {
	if batchSize <= 0 {
		batchSize = archiveBatchSize
	}

	type archiveArticle struct {
		id            int64
		title         string
		contentText   string
		extractedText string
	}

	rows, err := e.db.Query(ctx, `
		SELECT a.id, a.title, COALESCE(a.content_text, ''), COALESCE(a.extracted_text, '')
		FROM visible_articles a
		LEFT JOIN article_embeddings e
			ON e.article_id = a.id AND e.model = ?
		WHERE e.article_id IS NULL
		ORDER BY a.published_at DESC, a.id DESC
		LIMIT ?`, e.modelName, batchSize)
	if err != nil {
		return 0, fmt.Errorf("load unembedded articles: %w", err)
	}
	defer rows.Close()

	articles := make([]archiveArticle, 0, batchSize)
	for rows.Next() {
		var article archiveArticle
		if err := rows.Scan(&article.id, &article.title, &article.contentText, &article.extractedText); err != nil {
			return 0, fmt.Errorf("scan unembedded article: %w", err)
		}
		articles = append(articles, article)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("load unembedded articles: %w", err)
	}
	rows.Close()
	if len(articles) == 0 {
		return 0, nil
	}

	texts := make([]string, len(articles))
	for i, article := range articles {
		texts[i] = formatEmbeddingInput(e.modelName, article.title, article.contentText, article.extractedText)
	}

	vectors, err := e.embedder.Embed(ctx, e.modelName, texts)
	if err != nil {
		return 0, fmt.Errorf("embed archive batch: %w", err)
	}
	if len(vectors) != len(texts) {
		return 0, fmt.Errorf("embedder returned %d vectors for %d texts", len(vectors), len(texts))
	}
	for i, vector := range vectors {
		if len(vector) == 0 {
			return 0, fmt.Errorf("embedder returned an empty vector for article %d", articles[i].id)
		}
	}

	tx, err := e.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin archive embedding transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for i, article := range articles {
		if err := db.UpsertArticleEmbedding(ctx, tx, article.id, e.modelName, vectors[i]); err != nil {
			return 0, fmt.Errorf("store archive embedding for article %d: %w", article.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit archive embeddings: %w", err)
	}
	return len(articles), nil
}

func storyEmbeddingText(ctx context.Context, d *db.DB, modelName string, articleID int64) (string, error) {
	var (
		title         string
		contentText   string
		extractedText string
	)
	err := d.QueryRow(ctx, `
		SELECT title, COALESCE(content_text, ''), COALESCE(extracted_text, '')
		FROM articles
		WHERE id = ?`, articleID).Scan(&title, &contentText, &extractedText)
	if errors.Is(err, db.ErrNoRows) {
		return "", fmt.Errorf("article %d not found", articleID)
	}
	if err != nil {
		return "", fmt.Errorf("load article %d: %w", articleID, err)
	}

	return formatEmbeddingInput(modelName, title, contentText, extractedText), nil
}

// formatEmbeddingInput builds the title + best-body text for embedding,
// respecting 512-token context ceilings on models like emb-nomic-moe and
// emb-granite while preserving 1500-rune bodies for longer-context models.
func formatEmbeddingInput(modelName, title, contentText, extractedText string) string {
	body := storyBestBody(contentText, extractedText)
	lower := strings.ToLower(strings.TrimSpace(modelName))
	if strings.Contains(lower, "nomic-moe") || strings.Contains(lower, "granite") {
		combined := strings.TrimSpace(title)
		if body != "" {
			combined = combined + "\n" + body
		}
		return storyTruncateRunes(combined, storyEmbedShortMaxRune)
	}
	body = storyTruncateRunes(body, storyEmbedTextRunes)
	return title + "\n" + body
}

// storyBestBody prefers substantive content text, supplementing it with
// extracted text when the feed content is short or missing.
func storyBestBody(contentText, extractedText string) string {
	body := strings.TrimSpace(contentText)
	if len([]rune(body)) >= storyShortBodyRunes {
		return body
	}
	extracted := strings.TrimSpace(extractedText)
	if extracted == "" {
		return body
	}
	if body == "" {
		return extracted
	}
	return strings.TrimSpace(body + "\n" + extracted)
}

func storyTruncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}
