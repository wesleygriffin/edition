package service

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/obra/edition/internal/db"
)

type IgnoreRule struct {
	ID        int64  `json:"id,omitempty"`
	Phrase    string `json:"phrase"`
	FeedID    int64  `json:"feed_id,omitempty"`
	ArticleID int64  `json:"article_id,omitempty"`
	Title     string `json:"title,omitempty"`
}

func (s *StreamService) IgnoreRules(ctx context.Context) ([]IgnoreRule, error) {
	rows, err := s.db.Query(ctx, `
        SELECT r.id, r.phrase, coalesce(r.feed_id, 0), coalesce(r.article_id, 0), coalesce(a.title, '')
        FROM ignore_rules r LEFT JOIN articles a ON a.id = r.article_id
        ORDER BY r.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rules := []IgnoreRule{}
	for rows.Next() {
		var r IgnoreRule
		if err := rows.Scan(&r.ID, &r.Phrase, &r.FeedID, &r.ArticleID, &r.Title); err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	return rules, rows.Err()
}

func (s *StreamService) AddIgnoreRule(ctx context.Context, r IgnoreRule) error {
	r.Phrase = strings.TrimSpace(r.Phrase)
	if r.FeedID < 0 || r.ArticleID < 0 || utf8.RuneCountInString(r.Phrase) > 512 || strings.ContainsRune(r.Phrase, 0) ||
		(r.ArticleID == 0 && r.Phrase == "") || (r.ArticleID != 0 && (r.Phrase != "" || r.FeedID != 0)) {
		return ErrInvalidInput
	}
	return s.changeIgnoreRules(ctx, func(tx *db.Tx) error {
		var valid bool
		if err := tx.QueryRow(ctx, `
            SELECT (? = 0 OR EXISTS (SELECT 1 FROM feeds WHERE id = ? AND kind != 'manual'))
               AND (? = 0 OR EXISTS (SELECT 1 FROM articles WHERE id = ? AND NOT is_saved))`, r.FeedID, r.FeedID, r.ArticleID, r.ArticleID).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return ErrInvalidInput
		}
		_, err := tx.Exec(ctx, `
            INSERT INTO ignore_rules(phrase, feed_id, article_id)
            VALUES (?, nullif(?, 0), nullif(?, 0)) ON CONFLICT DO NOTHING`, r.Phrase, r.FeedID, r.ArticleID)
		return err
	})
}

func (s *StreamService) RemoveIgnoreRule(ctx context.Context, id int64) error {
	return s.changeIgnoreRules(ctx, func(tx *db.Tx) error {
		_, err := tx.Exec(ctx, "DELETE FROM ignore_rules WHERE id=?", id)
		return err
	})
}

func (s *StreamService) changeIgnoreRules(ctx context.Context, change func(*db.Tx) error) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := change(tx); err != nil {
		return err
	}
	// Only resume processing for newly restored items that missed ingestion.
	for _, query := range []string{
		`INSERT INTO jobs(kind,payload)
         SELECT 'hydrate', json_object('article_id', id) FROM ignored_articles i
         WHERE NOT EXISTS (SELECT 1 FROM matching_ignored_articles m WHERE m.id = i.id)
           AND NOT EXISTS (SELECT 1 FROM article_embeddings e WHERE e.article_id = i.id)`,
		"DELETE FROM ignored_articles",
		"INSERT INTO ignored_articles SELECT id FROM matching_ignored_articles",
		"DELETE FROM previous_coverage_cache",
	} {
		if _, err := tx.Exec(ctx, query); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app_settings(key,value,updated_at) VALUES ('ignore_changed','',?)
        ON CONFLICT(key) DO UPDATE SET updated_at=excluded.updated_at`, db.Now()); err != nil {
		return err
	}
	return tx.Commit()
}
