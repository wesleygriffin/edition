package clustering

import (
	"context"
	"fmt"
	"html"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/obra/edition/internal/db"
	"github.com/obra/edition/internal/model"
)

const (
	evalDefaultDays            = 7
	evalDefaultSimThreshold    = 0.72
	evalDefaultDecideThreshold = 0.70
	evalCandidateWindowHours   = 72.0
	evalMaxCandidates          = 5
	evalEmbedBatchSize         = 32
	evalMaxOverviewSamples     = 5
	evalTopicIterations        = 12
	evalStateExcerptRunes      = 400
)

// EvalOptions configures one cluster-eval comparison run.
type EvalOptions struct {
	Days            int
	EmbedModels     []string
	DeciderModels   []string
	LLMModel        string
	OutDir          string
	MaxArticles     int
	SimThreshold    float32
	DecideThreshold float64
}

// EvalRunResult is the outcome of clustering the article window with one
// (embedding model, decision model) pair.
type EvalRunResult struct {
	EmbedModel   string
	DeciderModel string
	ArticleCount int
	ClusterCount int
	// MultiArticleClusters counts clusters with at least two articles, which
	// equals ClusterCount; it is kept separate so reports can distinguish the
	// metric if the definition diverges later.
	MultiArticleClusters int
	LargestCluster       int
	EmbedCalls           int
	EmbeddingMs          int64
	DecideCalls          int
	DecideLatencyMs      int64
	ClusteringMs         int64
	// Clusters holds article-id slices for every multi-article cluster,
	// sorted internally and ordered by their smallest article id.
	Clusters [][]int64
}

// EvalOverviewSample is one generated neutral-POV overview for a multi-feed
// cluster. Err records a failed generation without failing the whole eval.
type EvalOverviewSample struct {
	EmbedModel   string
	DeciderModel string
	Headline     string
	OverviewMD   string
	ArticleIDs   []int64
	Err          string
}

// EvalSummary is the full comparison: per-run metrics, pairwise partition
// agreement, overview samples, topic discovery, and report locations.
type EvalSummary struct {
	ArticleCount      int
	Runs              []EvalRunResult
	PairwiseAgreement map[string]float64
	OverviewSamples   []EvalOverviewSample
	TopicSummary      string
	ReportHTMLPath    string
	ReportMDPath      string
}

type evalArticle struct {
	ID            int64
	FeedID        int64
	Title         string
	URL           string
	PublishedAt   time.Time
	ExtractedText string
	ContentText   string
}

func (a evalArticle) evalBody() string {
	if strings.TrimSpace(a.ExtractedText) != "" {
		return a.ExtractedText
	}
	return a.ContentText
}

type evalModelEmbeddings struct {
	vectors  map[int64][]float32
	calls    int
	duration time.Duration
}

type evalClusterState struct {
	ids             []int64
	sum             []float64
	centroid        []float32
	lastPublishedAt time.Time
	titles          []string
}

type evalCandidate struct {
	cluster *evalClusterState
	sim     float64
}

// RunClusterEval compares embedding and decision models on the recent article
// window. Its only database write is caching article_embeddings; story
// clusters, topics, feedback, and article state are never mutated.
func RunClusterEval(ctx context.Context, d *db.DB, embedder model.Embedder, decider model.Decider, llm model.TextGenerator, opts EvalOptions) (*EvalSummary, error) {
	if strings.TrimSpace(opts.OutDir) == "" {
		return nil, fmt.Errorf("cluster eval: OutDir is required")
	}
	if len(opts.EmbedModels) == 0 {
		return nil, fmt.Errorf("cluster eval: at least one embedding model is required")
	}
	if len(opts.DeciderModels) == 0 {
		return nil, fmt.Errorf("cluster eval: at least one decider model is required")
	}
	if d == nil {
		return nil, fmt.Errorf("cluster eval: database is required")
	}
	if embedder == nil {
		return nil, fmt.Errorf("cluster eval: embedder is required")
	}
	if decider == nil {
		return nil, fmt.Errorf("cluster eval: decider is required")
	}
	if opts.Days <= 0 {
		opts.Days = evalDefaultDays
	}
	if opts.SimThreshold == 0 {
		opts.SimThreshold = evalDefaultSimThreshold
	}
	if opts.DecideThreshold == 0 {
		opts.DecideThreshold = evalDefaultDecideThreshold
	}

	articles, err := evalLoadArticles(ctx, d, opts.Days, opts.MaxArticles)
	if err != nil {
		return nil, err
	}

	embeddings := make(map[string]*evalModelEmbeddings, len(opts.EmbedModels))
	for _, embedModel := range opts.EmbedModels {
		cached, err := evalCacheEmbeddings(ctx, d, embedder, embedModel, articles)
		if err != nil {
			return nil, err
		}
		embeddings[embedModel] = cached
	}

	summary := &EvalSummary{
		ArticleCount:      len(articles),
		PairwiseAgreement: make(map[string]float64),
	}
	partitions := make([]map[int64]int, 0, len(opts.EmbedModels)*len(opts.DeciderModels))
	for _, embedModel := range opts.EmbedModels {
		for _, deciderModel := range opts.DeciderModels {
			result, partition, err := evalRunClustering(ctx, decider, deciderModel, articles, embeddings[embedModel], opts)
			if err != nil {
				return nil, err
			}
			result.EmbedModel = embedModel
			result.DeciderModel = deciderModel
			summary.Runs = append(summary.Runs, result)
			partitions = append(partitions, partition)
		}
	}

	for i := 0; i < len(summary.Runs); i++ {
		for j := i + 1; j < len(summary.Runs); j++ {
			key := fmt.Sprintf("%s|%s vs %s|%s",
				summary.Runs[i].EmbedModel, summary.Runs[i].DeciderModel,
				summary.Runs[j].EmbedModel, summary.Runs[j].DeciderModel)
			summary.PairwiseAgreement[key] = evalJaccard(partitions[i], partitions[j])
		}
	}

	summary.OverviewSamples = evalOverviewSamples(ctx, llm, opts, summary.Runs, articles)
	summary.TopicSummary = evalTopicSummary(articles, embeddings[opts.EmbedModels[0]], opts.EmbedModels[0])

	if err := evalWriteReports(opts.OutDir, summary); err != nil {
		return nil, err
	}
	summary.ReportMDPath = filepath.Join(opts.OutDir, "report.md")
	summary.ReportHTMLPath = filepath.Join(opts.OutDir, "report.html")
	return summary, nil
}

func evalLoadArticles(ctx context.Context, d *db.DB, days, maxArticles int) ([]evalArticle, error) {
	limit := int64(math.MaxInt64)
	if maxArticles > 0 {
		limit = int64(maxArticles)
	}
	cutoff := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	rows, err := d.Query(ctx, `
		SELECT id, feed_id, title, url, published_at,
		       COALESCE(extracted_text, ''), COALESCE(content_text, '')
		FROM visible_articles
		WHERE published_at >= ?
		ORDER BY published_at DESC, id DESC
		LIMIT ?`, db.FormatTime(cutoff), limit)
	if err != nil {
		return nil, fmt.Errorf("cluster eval: load articles: %w", err)
	}
	defer rows.Close()

	var articles []evalArticle
	for rows.Next() {
		var article evalArticle
		if err := rows.Scan(&article.ID, &article.FeedID, &article.Title, &article.URL,
			db.ScanTime(&article.PublishedAt), &article.ExtractedText, &article.ContentText); err != nil {
			return nil, fmt.Errorf("cluster eval: scan article: %w", err)
		}
		articles = append(articles, article)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cluster eval: read articles: %w", err)
	}
	for i, j := 0, len(articles)-1; i < j; i, j = i+1, j-1 {
		articles[i], articles[j] = articles[j], articles[i]
	}
	return articles, nil
}

func evalCacheEmbeddings(ctx context.Context, d *db.DB, embedder model.Embedder, embedModel string, articles []evalArticle) (*evalModelEmbeddings, error) {
	cached := &evalModelEmbeddings{vectors: make(map[int64][]float32, len(articles))}
	ids := make([]int64, len(articles))
	for i, article := range articles {
		ids[i] = article.ID
	}

	if len(ids) > 0 {
		rows, err := d.Query(ctx, `
			SELECT article_id, embedding
			FROM article_embeddings
			WHERE model = ? AND article_id IN (SELECT value FROM json_each(?))`,
			embedModel, db.JSONInt64s(ids))
		if err != nil {
			return nil, fmt.Errorf("cluster eval: load cached %s embeddings: %w", embedModel, err)
		}
		for rows.Next() {
			var articleID int64
			var blob []byte
			if err := rows.Scan(&articleID, &blob); err != nil {
				rows.Close()
				return nil, fmt.Errorf("cluster eval: scan cached embedding: %w", err)
			}
			vector, err := db.DecodeVector(blob)
			if err != nil {
				rows.Close()
				return nil, fmt.Errorf("cluster eval: decode cached embedding %d: %w", articleID, err)
			}
			cached.vectors[articleID] = vector
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("cluster eval: read cached embeddings: %w", err)
		}
		rows.Close()
	}

	var missing []evalArticle
	for _, article := range articles {
		if _, ok := cached.vectors[article.ID]; !ok {
			missing = append(missing, article)
		}
	}

	for start := 0; start < len(missing); start += evalEmbedBatchSize {
		end := start + evalEmbedBatchSize
		if end > len(missing) {
			end = len(missing)
		}
		texts := make([]string, end-start)
		for i := start; i < end; i++ {
			texts[i-start] = evalArticleEmbeddingText(embedModel, missing[i])
		}

		embedStart := time.Now()
		vectors, err := embedder.Embed(ctx, embedModel, texts)
		cached.duration += time.Since(embedStart)
		cached.calls++
		if err != nil {
			return nil, fmt.Errorf("cluster eval: embed with %s: %w", embedModel, err)
		}
		if len(vectors) != len(texts) {
			return nil, fmt.Errorf("cluster eval: embed with %s returned %d vectors for %d texts", embedModel, len(vectors), len(texts))
		}

		for i, vector := range vectors {
			if len(vector) == 0 {
				return nil, fmt.Errorf("cluster eval: embed with %s returned an empty vector", embedModel)
			}
			article := missing[start+i]
			if err := db.UpsertArticleEmbedding(ctx, d, article.ID, embedModel, vector); err != nil {
				return nil, fmt.Errorf("cluster eval: cache %s embedding for article %d: %w", embedModel, article.ID, err)
			}
			cached.vectors[article.ID] = vector
		}
	}

	return cached, nil
}

func evalArticleEmbeddingText(embedModel string, article evalArticle) string {
	return formatEmbeddingInput(embedModel, article.Title, article.ContentText, article.ExtractedText)
}

func evalRunClustering(ctx context.Context, decider model.Decider, deciderModel string, articles []evalArticle, embeddings *evalModelEmbeddings, opts EvalOptions) (EvalRunResult, map[int64]int, error) {
	start := time.Now()
	result := EvalRunResult{
		ArticleCount: len(articles),
		EmbedCalls:   embeddings.calls,
		EmbeddingMs:  embeddings.duration.Milliseconds(),
	}
	partition := make(map[int64]int, len(articles))
	var clusters []*evalClusterState
	var decideDuration time.Duration

	for _, article := range articles {
		vector := embeddings.vectors[article.ID]
		candidates := evalFilterCandidates(clusters, article, vector, opts.SimThreshold)
		if len(vector) == 0 || len(candidates) == 0 {
			clusters = append(clusters, evalNewClusterState(article, vector))
			continue
		}

		state, prompts := evalDecisionPrompts(article, candidates)
		decideStart := time.Now()
		scores, err := decider.Decide(ctx, deciderModel, state, prompts)
		decideDuration += time.Since(decideStart)
		result.DecideCalls++
		if err != nil {
			return result, nil, fmt.Errorf("cluster eval: decide with %s: %w", deciderModel, err)
		}

		bestIndex, bestScore := -1, math.Inf(-1)
		for i := range candidates {
			score, ok := scores[fmt.Sprintf("cand_%d", i+1)]
			if !ok {
				continue
			}
			if score > bestScore {
				bestScore = score
				bestIndex = i
			}
		}
		if bestIndex >= 0 && bestScore >= opts.DecideThreshold {
			candidates[bestIndex].cluster.evalAdd(article, vector)
			continue
		}
		clusters = append(clusters, evalNewClusterState(article, vector))
	}

	result.DecideLatencyMs = decideDuration.Milliseconds()
	result.ClusteringMs = time.Since(start).Milliseconds()

	largest := 0
	multi := make([][]int64, 0, len(clusters))
	for index, cluster := range clusters {
		for _, articleID := range cluster.ids {
			partition[articleID] = index
		}
		if len(cluster.ids) > largest {
			largest = len(cluster.ids)
		}
		if len(cluster.ids) >= 2 {
			ids := append([]int64(nil), cluster.ids...)
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			multi = append(multi, ids)
		}
	}
	sort.Slice(multi, func(i, j int) bool { return multi[i][0] < multi[j][0] })

	result.ClusterCount = len(multi)
	result.MultiArticleClusters = len(multi)
	result.LargestCluster = largest
	result.Clusters = multi
	return result, partition, nil
}

func evalFilterCandidates(clusters []*evalClusterState, article evalArticle, vector []float32, simThreshold float32) []evalCandidate {
	if len(vector) == 0 {
		return nil
	}
	candidates := make([]evalCandidate, 0, len(clusters))
	for _, cluster := range clusters {
		if len(cluster.centroid) != len(vector) {
			continue
		}
		if math.Abs(cluster.lastPublishedAt.Sub(article.PublishedAt).Hours()) > evalCandidateWindowHours {
			continue
		}
		sim := evalCosine(vector, cluster.centroid)
		if sim < float64(simThreshold) {
			continue
		}
		candidates = append(candidates, evalCandidate{cluster: cluster, sim: sim})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].sim > candidates[j].sim })
	if len(candidates) > evalMaxCandidates {
		candidates = candidates[:evalMaxCandidates]
	}
	return candidates
}

func evalDecisionPrompts(article evalArticle, candidates []evalCandidate) (string, map[string]string) {
	var state strings.Builder
	fmt.Fprintf(&state, "New article: %s\n", article.Title)
	if excerpt := evalExcerpt(article.evalBody(), evalStateExcerptRunes); excerpt != "" {
		fmt.Fprintf(&state, "Excerpt: %s\n", excerpt)
	}
	state.WriteString("\nCandidates:\n")
	prompts := make(map[string]string, len(candidates))
	for i, candidate := range candidates {
		title := ""
		if len(candidate.cluster.titles) > 0 {
			title = candidate.cluster.titles[0]
		}
		fmt.Fprintf(&state, "Candidate %d: %s\n", i+1, title)
		key := fmt.Sprintf("cand_%d", i+1)
		prompts[key] = fmt.Sprintf("Are the new article and Candidate %d about the exact same specific news event?", i+1)
	}
	return state.String(), prompts
}

func evalNewClusterState(article evalArticle, vector []float32) *evalClusterState {
	cluster := &evalClusterState{lastPublishedAt: article.PublishedAt}
	cluster.evalAdd(article, vector)
	return cluster
}

func (c *evalClusterState) evalAdd(article evalArticle, vector []float32) {
	c.ids = append(c.ids, article.ID)
	if len(vector) > 0 {
		if c.sum == nil {
			c.sum = make([]float64, len(vector))
		}
		for i := range vector {
			c.sum[i] += float64(vector[i])
		}
		c.centroid = evalNormalizeSum(c.sum)
	}
	if article.PublishedAt.After(c.lastPublishedAt) {
		c.lastPublishedAt = article.PublishedAt
	}
	if len(c.titles) < 3 {
		c.titles = append(c.titles, article.Title)
	}
}

func evalJaccard(a, b map[int64]int) float64 {
	pairsA := evalPairSet(a)
	pairsB := evalPairSet(b)
	if len(pairsA) == 0 && len(pairsB) == 0 {
		return 1.0
	}
	intersection := 0
	for pair := range pairsA {
		if _, ok := pairsB[pair]; ok {
			intersection++
		}
	}
	union := len(pairsA) + len(pairsB) - intersection
	if union == 0 {
		return 1.0
	}
	return float64(intersection) / float64(union)
}

func evalPairSet(partition map[int64]int) map[[2]int64]struct{} {
	members := make(map[int][]int64)
	for articleID, clusterID := range partition {
		members[clusterID] = append(members[clusterID], articleID)
	}
	pairs := make(map[[2]int64]struct{})
	for _, ids := range members {
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for i := 0; i < len(ids); i++ {
			for j := i + 1; j < len(ids); j++ {
				pairs[[2]int64{ids[i], ids[j]}] = struct{}{}
			}
		}
	}
	return pairs
}

func evalOverviewSamples(ctx context.Context, llm model.TextGenerator, opts EvalOptions, runs []EvalRunResult, articles []evalArticle) []EvalOverviewSample {
	byID := make(map[int64]evalArticle, len(articles))
	for _, article := range articles {
		byID[article.ID] = article
	}
	type overviewCandidate struct {
		run  int
		ids  []int64
		size int
	}
	var candidates []overviewCandidate
	for runIndex, run := range runs {
		for _, ids := range run.Clusters {
			feeds := make(map[int64]struct{})
			for _, articleID := range ids {
				if article, ok := byID[articleID]; ok {
					feeds[article.FeedID] = struct{}{}
				}
			}
			if len(feeds) >= 2 {
				candidates = append(candidates, overviewCandidate{run: runIndex, ids: ids, size: len(ids)})
			}
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].size > candidates[j].size })
	if len(candidates) > evalMaxOverviewSamples {
		candidates = candidates[:evalMaxOverviewSamples]
	}

	samples := make([]EvalOverviewSample, 0, len(candidates))
	for _, candidate := range candidates {
		run := runs[candidate.run]
		sample := EvalOverviewSample{
			EmbedModel:   run.EmbedModel,
			DeciderModel: run.DeciderModel,
			ArticleIDs:   append([]int64(nil), candidate.ids...),
		}
		if llm != nil && opts.LLMModel != "" {
			var generated struct {
				Headline   string `json:"headline"`
				OverviewMD string `json:"overview_md"`
			}
			err := llm.GenerateJSON(ctx, opts.LLMModel,
				storyOverviewInstructions,
				evalOverviewInput(byID, candidate.ids), &generated)
			if err != nil {
				sample.Err = err.Error()
			} else {
				sample.Headline = generated.Headline
				sample.OverviewMD = generated.OverviewMD
			}
		}
		samples = append(samples, sample)
	}
	return samples
}

func evalOverviewInput(byID map[int64]evalArticle, ids []int64) string {
	var input strings.Builder
	for i, articleID := range ids {
		article, ok := byID[articleID]
		if !ok {
			continue
		}
		fmt.Fprintf(&input, "Source %d: %s\nURL: %s\n%s\n\n", i+1, article.Title, article.URL,
			evalExcerpt(article.evalBody(), evalStateExcerptRunes))
	}
	return input.String()
}

func evalTopicSummary(articles []evalArticle, embeddings *evalModelEmbeddings, embedModel string) string {
	if len(articles) == 0 {
		return fmt.Sprintf("Topic discovery (%s): no articles in the eval window.", embedModel)
	}
	vectors := make([][]float32, 0, len(articles))
	titles := make([]string, 0, len(articles))
	for _, article := range articles {
		vector := embeddings.vectors[article.ID]
		if len(vector) == 0 {
			continue
		}
		vectors = append(vectors, vector)
		titles = append(titles, article.Title)
	}
	if len(vectors) == 0 {
		return fmt.Sprintf("Topic discovery (%s): no embeddings available.", embedModel)
	}

	k := evalTopicClusterCount(len(vectors))
	assignments, _ := SphericalKMeans(vectors, k, evalTopicIterations, 42)

	groups := make(map[int][]int)
	for i, clusterID := range assignments {
		groups[clusterID] = append(groups[clusterID], i)
	}
	type group struct {
		id      int
		members []int
	}
	ordered := make([]group, 0, len(groups))
	for id, members := range groups {
		ordered = append(ordered, group{id: id, members: members})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if len(ordered[i].members) != len(ordered[j].members) {
			return len(ordered[i].members) > len(ordered[j].members)
		}
		return ordered[i].id < ordered[j].id
	})

	var summary strings.Builder
	fmt.Fprintf(&summary, "Topic discovery (%s): %d articles, k=%d\n", embedModel, len(vectors), len(ordered))
	for i, group := range ordered {
		top := group.members
		if len(top) > 3 {
			top = top[:3]
		}
		topTitles := make([]string, 0, len(top))
		for _, index := range top {
			topTitles = append(topTitles, titles[index])
		}
		fmt.Fprintf(&summary, "- cluster %d (size %d): %s\n", i+1, len(group.members), strings.Join(topTitles, "; "))
	}
	return summary.String()
}

func evalTopicClusterCount(articleCount int) int {
	if articleCount <= 1 {
		return articleCount
	}
	k := int(math.Round(math.Sqrt(float64(articleCount) / 2)))
	if k < 2 {
		k = 2
	}
	if k > articleCount {
		k = articleCount
	}
	return k
}

func evalNormalizeSum(sum []float64) []float32 {
	vector := make([]float32, len(sum))
	var norm float64
	for _, value := range sum {
		norm += value * value
	}
	if norm == 0 {
		return vector
	}
	norm = math.Sqrt(norm)
	for i, value := range sum {
		vector[i] = float32(value / norm)
	}
	return vector
}

func evalCosine(a, b []float32) float64 {
	var dot, normA, normB float64
	for i := range a {
		av := float64(a[i])
		bv := float64(b[i])
		dot += av * bv
		normA += av * av
		normB += bv * bv
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

func evalExcerpt(text string, limit int) string {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

func evalWriteReports(outDir string, summary *EvalSummary) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("cluster eval: create output directory: %w", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "report.md"), []byte(evalMarkdownReport(summary)), 0o644); err != nil {
		return fmt.Errorf("cluster eval: write report.md: %w", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "report.html"), []byte(evalHTMLReport(summary)), 0o644); err != nil {
		return fmt.Errorf("cluster eval: write report.html: %w", err)
	}
	return nil
}

func evalMarkdownReport(summary *EvalSummary) string {
	var report strings.Builder
	report.WriteString("# Edition cluster-eval report\n\n")
	fmt.Fprintf(&report, "- Article count: %d\n", summary.ArticleCount)
	fmt.Fprintf(&report, "- Runs: %d\n\n", len(summary.Runs))

	report.WriteString("## Story clusters by run\n\n")
	report.WriteString("| Embed model | Decider model | Clusters | Largest cluster | Multi-article clusters | Embed calls | Embedding ms | Decide calls | Decide latency ms | Clustering ms |\n")
	report.WriteString("|---|---|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, run := range summary.Runs {
		fmt.Fprintf(&report, "| %s | %s | %d | %d | %d | %d | %d | %d | %d | %d |\n",
			run.EmbedModel, run.DeciderModel, run.ClusterCount, run.LargestCluster,
			run.MultiArticleClusters, run.EmbedCalls, run.EmbeddingMs, run.DecideCalls,
			run.DecideLatencyMs, run.ClusteringMs)
	}

	report.WriteString("\n## Pairwise agreement\n\n")
	for _, key := range evalSortedKeys(summary.PairwiseAgreement) {
		fmt.Fprintf(&report, "- %s: %.1f%%\n", key, summary.PairwiseAgreement[key]*100)
	}

	report.WriteString("\n## Overview samples\n\n")
	if len(summary.OverviewSamples) == 0 {
		report.WriteString("No multi-feed clusters were available for overview generation.\n")
	}
	for _, sample := range summary.OverviewSamples {
		fmt.Fprintf(&report, "### %s (%s | %s)\n\n", sample.Headline, sample.EmbedModel, sample.DeciderModel)
		fmt.Fprintf(&report, "- Article IDs: %s\n", evalJoinIDs(sample.ArticleIDs))
		if sample.Err != "" {
			fmt.Fprintf(&report, "- Error: %s\n\n", sample.Err)
			continue
		}
		fmt.Fprintf(&report, "\n%s\n\n", sample.OverviewMD)
	}

	report.WriteString("## Topic discovery\n\n")
	report.WriteString(summary.TopicSummary)
	report.WriteString("\n")
	return report.String()
}

func evalHTMLReport(summary *EvalSummary) string {
	var page strings.Builder
	page.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	page.WriteString("<title>Edition cluster-eval report</title>\n")
	page.WriteString("<style>\n")
	page.WriteString("body{font-family:system-ui,-apple-system,sans-serif;margin:2rem auto;max-width:72rem;padding:0 1rem;color:#1b1b1b;background:#fff;}\n")
	page.WriteString("h1{font-size:1.6rem;}h2{font-size:1.2rem;margin-top:2rem;border-bottom:1px solid #ddd;padding-bottom:.25rem;}\n")
	page.WriteString("table{border-collapse:collapse;width:100%;font-size:.9rem;}th,td{border:1px solid #ddd;padding:.35rem .5rem;text-align:left;}\n")
	page.WriteString("th{background:#f5f5f5;}pre{background:#f7f7f7;padding:1rem;white-space:pre-wrap;}\n")
	page.WriteString(".error{color:#a11;}code{font-size:.85rem;}\n")
	page.WriteString("</style>\n</head>\n<body>\n")
	page.WriteString("<h1>Edition cluster-eval report</h1>\n")
	fmt.Fprintf(&page, "<p>Article count: %d. Runs: %d.</p>\n", summary.ArticleCount, len(summary.Runs))

	page.WriteString("<h2>Story clusters by run</h2>\n<table>\n<thead><tr>")
	for _, header := range []string{"Embed model", "Decider model", "Clusters", "Largest cluster", "Multi-article clusters", "Embed calls", "Embedding ms", "Decide calls", "Decide latency ms", "Clustering ms"} {
		fmt.Fprintf(&page, "<th>%s</th>", html.EscapeString(header))
	}
	page.WriteString("</tr></thead>\n<tbody>\n")
	for _, run := range summary.Runs {
		fmt.Fprintf(&page, "<tr><td>%s</td><td>%s</td><td>%d</td><td>%d</td><td>%d</td><td>%d</td><td>%d</td><td>%d</td><td>%d</td><td>%d</td></tr>\n",
			html.EscapeString(run.EmbedModel), html.EscapeString(run.DeciderModel),
			run.ClusterCount, run.LargestCluster, run.MultiArticleClusters,
			run.EmbedCalls, run.EmbeddingMs, run.DecideCalls, run.DecideLatencyMs, run.ClusteringMs)
	}
	page.WriteString("</tbody>\n</table>\n")

	page.WriteString("<h2>Pairwise agreement</h2>\n<ul>\n")
	for _, key := range evalSortedKeys(summary.PairwiseAgreement) {
		fmt.Fprintf(&page, "<li>%s: %.1f%%</li>\n", html.EscapeString(key), summary.PairwiseAgreement[key]*100)
	}
	page.WriteString("</ul>\n")

	page.WriteString("<h2>Overview samples</h2>\n")
	if len(summary.OverviewSamples) == 0 {
		page.WriteString("<p>No multi-feed clusters were available for overview generation.</p>\n")
	}
	for _, sample := range summary.OverviewSamples {
		fmt.Fprintf(&page, "<h3>%s</h3>\n", html.EscapeString(sample.Headline))
		fmt.Fprintf(&page, "<p>%s | %s. Article IDs: %s.</p>\n",
			html.EscapeString(sample.EmbedModel), html.EscapeString(sample.DeciderModel),
			html.EscapeString(evalJoinIDs(sample.ArticleIDs)))
		if sample.Err != "" {
			fmt.Fprintf(&page, "<p class=\"error\">Generation error: %s</p>\n", html.EscapeString(sample.Err))
			continue
		}
		fmt.Fprintf(&page, "<pre>%s</pre>\n", html.EscapeString(sample.OverviewMD))
	}

	page.WriteString("<h2>Topic discovery</h2>\n")
	fmt.Fprintf(&page, "<pre>%s</pre>\n", html.EscapeString(summary.TopicSummary))
	page.WriteString("</body>\n</html>\n")
	return page.String()
}

func evalSortedKeys(values map[string]float64) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func evalJoinIDs(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprintf("%d", id)
	}
	return strings.Join(parts, ", ")
}
