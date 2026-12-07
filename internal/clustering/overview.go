package clustering

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/microcosm-cc/bluemonday"
	"github.com/obra/edition/internal/db"
	"github.com/obra/edition/internal/model"
	"github.com/yuin/goldmark"
)

const storyOverviewExcerptRunes = 1500

// defaultPromptInstructions returns the registry default for key. The key is
// a package constant, so an unknown key is a programming error.
func defaultPromptInstructions(key string) string {
	prompt, ok := model.DefaultPrompt(key)
	if !ok {
		panic("clustering: unknown prompt key " + key)
	}
	return prompt
}

var storyOverviewInstructions = defaultPromptInstructions(model.PromptStoryOverview)

// OverviewGenerator renders neutral multi-source overviews for story clusters.
type OverviewGenerator struct {
	db           *db.DB
	llm          model.TextGenerator
	modelName    string
	sanitizeHTML func(string) string
	prompts      model.PromptResolver
}

// NewOverviewGenerator returns a generator. A nil sanitizer installs the
// default allowlist policy with target="_blank" on fully qualified links.
func NewOverviewGenerator(d *db.DB, llm model.TextGenerator, modelName string, sanitizeHTML func(string) string) *OverviewGenerator {
	if sanitizeHTML == nil {
		policy := bluemonday.UGCPolicy()
		policy.AddTargetBlankToFullyQualifiedLinks(true)
		sanitizeHTML = policy.Sanitize
	}
	return &OverviewGenerator{
		db:           d,
		llm:          llm,
		modelName:    modelName,
		sanitizeHTML: sanitizeHTML,
	}
}

// WithPromptResolver attaches a resolver for user-edited prompt overrides.
// When it is nil the built-in default instructions are used.
func (g *OverviewGenerator) WithPromptResolver(prompts model.PromptResolver) *OverviewGenerator {
	g.prompts = prompts
	return g
}

type storyOverviewOutput struct {
	Headline   string `json:"headline"`
	OverviewMD string `json:"overview_md"`
}

// GenerateOverview asks the language model for a neutral overview of clusterID
// and persists the sanitized result. It leaves the row untouched on any
// generation or validation error.
func (g *OverviewGenerator) GenerateOverview(ctx context.Context, clusterID int64) error {
	var exists bool
	if err := g.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM story_clusters WHERE id = ?)`,
		clusterID).Scan(&exists); err != nil {
		return fmt.Errorf("load cluster %d: %w", clusterID, err)
	}
	if !exists {
		return fmt.Errorf("cluster %d not found", clusterID)
	}

	rows, err := g.db.Query(ctx, `
		SELECT f.title, a.published_at, a.title, a.url,
			COALESCE(a.content_text, ''), COALESCE(a.extracted_text, '')
		FROM story_cluster_articles sca
		JOIN visible_articles a ON a.id = sca.article_id
		JOIN feeds f ON f.id = a.feed_id
		WHERE sca.cluster_id = ?
		ORDER BY a.published_at ASC, a.id ASC`, clusterID)
	if err != nil {
		return fmt.Errorf("load members of cluster %d: %w", clusterID, err)
	}

	var input strings.Builder
	first := true
	for rows.Next() {
		var (
			feedTitle     string
			publishedAt   time.Time
			title         string
			articleURL    string
			contentText   string
			extractedText string
		)
		if err := rows.Scan(&feedTitle, db.ScanTime(&publishedAt), &title, &articleURL,
			&contentText, &extractedText); err != nil {
			rows.Close()
			return fmt.Errorf("scan member of cluster %d: %w", clusterID, err)
		}
		if !first {
			input.WriteString("\n\n")
		}
		first = false
		fmt.Fprintf(&input, "Source: %s\nPublished: %s\nHeadline: %s\nURL: %s\nExcerpt: %s",
			feedTitle,
			publishedAt.UTC().Format(time.RFC3339),
			title,
			articleURL,
			storyPreferredExcerpt(contentText, extractedText, storyOverviewExcerptRunes),
		)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read members of cluster %d: %w", clusterID, err)
	}

	instructions := storyOverviewInstructions
	if g.prompts != nil {
		resolved, err := g.prompts.ResolvePrompt(ctx, model.PromptStoryOverview)
		if err != nil {
			return fmt.Errorf("resolve overview prompt for cluster %d: %w", clusterID, err)
		}
		instructions = resolved
	}

	var out storyOverviewOutput
	if err := g.llm.GenerateJSON(ctx, g.modelName, instructions, input.String(), &out); err != nil {
		return fmt.Errorf("generate overview for cluster %d: %w", clusterID, err)
	}

	headline := strings.TrimSpace(out.Headline)
	overviewMD := strings.TrimSpace(out.OverviewMD)
	if headline == "" {
		return fmt.Errorf("generate overview for cluster %d: empty headline", clusterID)
	}
	if overviewMD == "" {
		return fmt.Errorf("generate overview for cluster %d: empty overview", clusterID)
	}
	headline = storyTruncateRunes(headline, 90)

	var rendered bytes.Buffer
	if err := goldmark.New().Convert([]byte(overviewMD), &rendered); err != nil {
		return fmt.Errorf("render overview for cluster %d: %w", clusterID, err)
	}
	overviewHTML := g.sanitizeHTML(rendered.String())

	now := db.Now()
	if _, err := g.db.Exec(ctx, `
		UPDATE story_clusters
		SET headline = ?,
			overview_md = ?,
			overview_html = ?,
			overview_article_count = article_count,
			overview_updated_at = ?,
			updated_at = ?
		WHERE id = ?`,
		headline, overviewMD, overviewHTML, now, now, clusterID); err != nil {
		return fmt.Errorf("store overview for cluster %d: %w", clusterID, err)
	}
	return nil
}

func storyPreferredExcerpt(contentText, extractedText string, limit int) string {
	return storyTruncateRunes(storyBestBody(contentText, extractedText), limit)
}
