// Package model holds Edition's canonical domain structs and the interfaces
// that connect its independently developed subsystems. Nullable database
// columns are represented by pointer fields; timestamps use UTC.
package model

import (
	"context"
	"encoding/json"
	"io"
	"time"
)

// Category is a user-managed feed folder, usually imported from FreshRSS.
type Category struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	FreshRSSID *int64    `json:"freshrss_id,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// Feed is a raw subscription: RSS, Atom, JSON Feed, or a future social source.
type Feed struct {
	ID              int64      `json:"id"`
	Kind            string     `json:"kind"`
	URL             string     `json:"url"`
	Title           string     `json:"title"`
	SiteURL         string     `json:"site_url,omitempty"`
	Description     string     `json:"description,omitempty"`
	CategoryID      *int64     `json:"category_id,omitempty"`
	CategoryName    string     `json:"category_name,omitempty"`
	ETag            string     `json:"etag,omitempty"`
	LastModified    string     `json:"last_modified,omitempty"`
	PollIntervalSec int        `json:"poll_interval_sec"`
	NextPollAt      *time.Time `json:"next_poll_at,omitempty"`
	LastPolledAt    *time.Time `json:"last_polled_at,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	ErrorCount      int        `json:"error_count"`
	Paused          bool       `json:"paused"`
	FreshRSSID      *int64     `json:"freshrss_id,omitempty"`
	UnreadCount     int        `json:"unread_count"`
}

// Article is a single post from a feed, plus user state and derived fields.
type Article struct {
	ID               int64           `json:"id"`
	FeedID           int64           `json:"feed_id"`
	FeedTitle        string          `json:"feed_title,omitempty"`
	FeedKind         string          `json:"feed_kind,omitempty"`
	GUID             string          `json:"guid"`
	URL              string          `json:"url"`
	CanonicalURL     string          `json:"canonical_url,omitempty"`
	LinkedURLs       []string        `json:"linked_urls,omitempty"`
	Title            string          `json:"title"`
	Author           string          `json:"author,omitempty"`
	ContentHTML      string          `json:"content_html,omitempty"`
	ContentText      string          `json:"content_text,omitempty"`
	ExtractedHTML    string          `json:"extracted_html,omitempty"`
	ExtractedText    string          `json:"extracted_text,omitempty"`
	ExtractionStatus string          `json:"extraction_status"`
	SourceMeta       json.RawMessage `json:"source_meta,omitempty"`
	PublishedAt      time.Time       `json:"published_at"`
	FetchedAt        time.Time       `json:"fetched_at"`
	IsRead           bool            `json:"is_read"`
	ReadAt           *time.Time      `json:"read_at,omitempty"`
	IsSaved          bool            `json:"is_saved"`
	SavedAt          *time.Time      `json:"saved_at,omitempty"`
	Note             string          `json:"note,omitempty"`
	ExtractionError  string          `json:"extraction_error,omitempty"`
	StateUpdatedAt   time.Time       `json:"state_updated_at"`
	FreshRSSID       *int64          `json:"freshrss_id,omitempty"`
	Snippet          string          `json:"snippet,omitempty"`
	PreviewHTML      string          `json:"preview_html,omitempty"`
	ImageURL         string          `json:"image_url,omitempty"`
	Topics           []TopicBadge    `json:"topics,omitempty"`
	AffinityScore    float32         `json:"affinity_score"`
	IsDimmed         bool            `json:"is_dimmed"`
	FeedbackValue    int16           `json:"feedback_value"`
}

// SavedMeta holds optional read-it-later metadata inside articles.source_meta.
type SavedMeta struct {
	SiteName        string `json:"site_name,omitempty"`
	Domain          string `json:"domain,omitempty"`
	ImageURL        string `json:"image_url,omitempty"`
	Note            string `json:"note,omitempty"`
	SavedVia        string `json:"saved_via,omitempty"`        // "web", "shortcut", "share", "bookmarklet", "api"
	TitleSource     string `json:"title_source,omitempty"`     // "user", "extracted", "fallback"
	ExtractionError string `json:"extraction_error,omitempty"` // omitted/deleted when extraction succeeds
}

// TopicBadge is a compact topic label attached to an article or stream item.
type TopicBadge struct {
	ID         int64   `json:"id"`
	Slug       string  `json:"slug"`
	Name       string  `json:"name"`
	Confidence float32 `json:"confidence"`
}

// StoryCluster is a group of articles covering the same specific news event.
type StoryCluster struct {
	ID                   int64      `json:"id"`
	Headline             string     `json:"headline"`
	OverviewMD           string     `json:"overview_md,omitempty"`
	OverviewHTML         string     `json:"overview_html,omitempty"`
	FirstPublishedAt     time.Time  `json:"first_published_at"`
	LastPublishedAt      time.Time  `json:"last_published_at"`
	ArticleCount         int        `json:"article_count"`
	DistinctFeedCount    int        `json:"distinct_feed_count"`
	OverviewArticleCount int        `json:"overview_article_count"`
	OverviewUpdatedAt    *time.Time `json:"overview_updated_at,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

// Topic is an auto-discovered or user-defined high-level feed shown in the sidebar.
type Topic struct {
	ID          int64     `json:"id"`
	Slug        string    `json:"slug"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Source      string    `json:"source"`
	Prompt      string    `json:"prompt,omitempty"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Feedback is an explicit "into this" (1) or "not into this" (-1) vote.
type Feedback struct {
	ID         int64     `json:"id"`
	TargetType string    `json:"target_type"`
	TargetID   int64     `json:"target_id"`
	Value      int16     `json:"value"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// StreamItem is one row in a reading stream: a story cluster or a standalone
// article. Kind is "cluster" or "article".
type StreamItem struct {
	Kind              string       `json:"kind"`
	ID                int64        `json:"id"`
	Headline          string       `json:"headline"`
	OverviewHTML      string       `json:"overview_html,omitempty"`
	Snippet           string       `json:"snippet,omitempty"`
	PreviewHTML       string       `json:"preview_html,omitempty"`
	ImageURL          string       `json:"image_url,omitempty"`
	PublishedAt       time.Time    `json:"published_at"`
	FeedID            int64        `json:"feed_id,omitempty"`
	FeedTitle         string       `json:"feed_title,omitempty"`
	FeedKind          string       `json:"feed_kind,omitempty"`
	URL               string       `json:"url,omitempty"`
	Author            string       `json:"author,omitempty"`
	IsRead            bool         `json:"is_read"`
	IsSaved           bool         `json:"is_saved"`
	SavedAt           *time.Time   `json:"saved_at,omitempty"`
	Note              string       `json:"note,omitempty"`
	ExtractionStatus  string       `json:"extraction_status,omitempty"`
	IsDimmed          bool         `json:"is_dimmed"`
	AffinityScore     float32      `json:"affinity_score"`
	RankScore         float64      `json:"rank_score"`
	FeedbackValue     int16        `json:"feedback_value"`
	DistinctFeedCount int          `json:"distinct_feed_count"`
	ArticleCount      int          `json:"article_count"`
	Topics            []TopicBadge `json:"topics,omitempty"`
	Articles          []Article    `json:"articles,omitempty"`
}

// StreamQuery parameterizes a reading-stream request. Scope is "all", "topic",
// "feed", or "saved"; Sort is "ranked" or "chrono"; Filter is "unread" or
// "all".
type StreamQuery struct {
	Scope   string `json:"scope"`
	ScopeID int64  `json:"scope_id,omitempty"`
	Sort    string `json:"sort"`
	Filter  string `json:"filter"`
	Query   string `json:"query,omitempty"`
	Cursor  string `json:"cursor,omitempty"`
	Limit   int    `json:"limit"`
}

// StreamPage is one cursor-paginated page of a reading stream.
type StreamPage struct {
	Items      []StreamItem `json:"items"`
	NextCursor string       `json:"next_cursor,omitempty"`
	HasMore    bool         `json:"has_more"`
}

// EditionTopicBrief is one immutable per-topic briefing inside a dated
// Edition. TopicID is nullable so a deleted topic leaves the historical
// snapshot intact. UnreadCount, IsDimmed, and FeedbackValue are live topic
// state enriched when the edition is served.
type EditionTopicBrief struct {
	ID              int64     `json:"id"`
	EditionID       int64     `json:"edition_id"`
	TopicID         *int64    `json:"topic_id,omitempty"`
	TopicName       string    `json:"topic_name"`
	TopicSlug       string    `json:"topic_slug"`
	TopicSource     string    `json:"topic_source"`
	SortOrder       int       `json:"sort_order"`
	SummaryMD       string    `json:"summary_md"`
	SummaryHTML     string    `json:"summary_html"`
	CitedArticleIDs []int64   `json:"cited_article_ids"`
	StoryCount      int       `json:"story_count"`
	UnreadCount     int       `json:"unread_count"`
	IsDimmed        bool      `json:"is_dimmed"`
	FeedbackValue   int16     `json:"feedback_value"`
	CreatedAt       time.Time `json:"created_at"`
}

// EditionSummary is a dated Edition header without its topic briefs.
type EditionSummary struct {
	ID                 int64     `json:"id"`
	Cadence            string    `json:"cadence"`
	Title              string    `json:"title"`
	PeriodStart        time.Time `json:"period_start"`
	PeriodEnd          time.Time `json:"period_end"`
	SourceArticleCount int       `json:"source_article_count"`
	CreatedAt          time.Time `json:"created_at"`
}

// Edition is a dated Front Page briefing with its immutable topic snapshots.
type Edition struct {
	EditionSummary
	SummaryMD   string              `json:"summary_md"`
	SummaryHTML string              `json:"summary_html"`
	TopicBriefs []EditionTopicBrief `json:"topic_briefs"`
}

// LatestEditionResponse is the uniform envelope served by GET
// /api/editions/latest, including when no edition exists yet.
type LatestEditionResponse struct {
	Edition    *Edition `json:"edition"`
	Generating bool     `json:"generating"`
	AIEnabled  bool     `json:"ai_enabled"`
}

// PreviousCoverageItem is one earlier article or collapsed story cluster
// surfaced as background for a current story.
type PreviousCoverageItem struct {
	Kind        string    `json:"kind"`
	ID          int64     `json:"id"`
	ArticleID   int64     `json:"article_id"`
	Headline    string    `json:"headline"`
	FeedTitle   string    `json:"feed_title"`
	SourceCount int       `json:"source_count"`
	URL         string    `json:"url"`
	Snippet     string    `json:"snippet"`
	PublishedAt time.Time `json:"published_at"`
	IsRead      bool      `json:"is_read"`
	Confidence  float64   `json:"confidence"`
}

// PreviousCoverage is the expandable prior-coverage result for a cluster or
// article. EmbeddedCoveragePct reports archive embedding progress so the UI
// can explain partial results during backfill.
type PreviousCoverage struct {
	Items               []PreviousCoverageItem `json:"items"`
	Cached              bool                   `json:"cached"`
	EmbeddedCoveragePct int                    `json:"embedded_coverage_pct"`
}

// SidebarTopic is a topic row with its unread and feedback state.
type SidebarTopic struct {
	ID            int64   `json:"id"`
	Slug          string  `json:"slug"`
	Name          string  `json:"name"`
	Description   string  `json:"description"`
	Source        string  `json:"source"`
	Prompt        string  `json:"prompt,omitempty"`
	UnreadCount   int     `json:"unread_count"`
	FeedbackValue int16   `json:"feedback_value"`
	IsDimmed      bool    `json:"is_dimmed"`
	SortScore     float64 `json:"sort_score"`
}

// SidebarFeed is a raw feed row with its unread and error state.
type SidebarFeed struct {
	ID           int64  `json:"id"`
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	URL          string `json:"url"`
	CategoryID   *int64 `json:"category_id,omitempty"`
	CategoryName string `json:"category_name,omitempty"`
	UnreadCount  int    `json:"unread_count"`
	LastError    string `json:"last_error,omitempty"`
	ErrorCount   int    `json:"error_count"`
	Paused       bool   `json:"paused"`
}

// SidebarData is the full sidebar payload.
type SidebarData struct {
	AllUnread  int            `json:"all_unread"`
	SavedCount int            `json:"saved_count"`
	SavedTotal int            `json:"saved_total,omitempty"`
	Topics     []SidebarTopic `json:"topics"`
	Feeds      []SidebarFeed  `json:"feeds"`
	Categories []Category     `json:"categories"`
}

// APIToken is hashed Bearer token metadata. The plaintext value is shown only
// once, when the token is created.
type APIToken struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	TokenPrefix string     `json:"token_prefix"`
	CreatedAt   time.Time  `json:"created_at"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
}

// User is a local Edition account. PasskeyCount is derived at read time.
type User struct {
	ID             int64     `json:"id"`
	Username       string    `json:"username"`
	DisplayName    string    `json:"display_name"`
	Role           string    `json:"role"`
	SessionVersion int       `json:"session_version"`
	PasskeyCount   int       `json:"passkey_count"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Passkey is a registered WebAuthn credential, exposed without its raw public
// key material.
type Passkey struct {
	ID             int64      `json:"id"`
	UserID         int64      `json:"user_id"`
	Name           string     `json:"name"`
	BackupEligible bool       `json:"backup_eligible"`
	BackupState    bool       `json:"backup_state"`
	CreatedAt      time.Time  `json:"created_at"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
}

// DeviceAuthStart is the RFC 8628 device authorization response.
type DeviceAuthStart struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// DeviceAuthLookup describes a pending device code for the approval screen.
type DeviceAuthLookup struct {
	UserCode   string    `json:"user_code"`
	ClientName string    `json:"client_name"`
	Status     string    `json:"status"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// DeviceAuthToken is the API token issued once a device code is approved.
type DeviceAuthToken struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	TokenID     int64  `json:"token_id"`
	Name        string `json:"name"`
}

// SyncCluster is the compact cluster record synced into the browser's local
// IndexedDB store. Member articles live once in SyncSnapshot.Articles.
type SyncCluster struct {
	ID                int64        `json:"id"`
	Headline          string       `json:"headline"`
	OverviewHTML      string       `json:"overview_html,omitempty"`
	ImageURL          string       `json:"image_url,omitempty"`
	PublishedAt       time.Time    `json:"published_at"`
	UpdatedAt         time.Time    `json:"updated_at"`
	IsRead            bool         `json:"is_read"`
	IsSaved           bool         `json:"is_saved"`
	IsDimmed          bool         `json:"is_dimmed"`
	AffinityScore     float32      `json:"affinity_score"`
	FeedbackValue     int16        `json:"feedback_value"`
	DistinctFeedCount int          `json:"distinct_feed_count"`
	ArticleCount      int          `json:"article_count"`
	Topics            []TopicBadge `json:"topics,omitempty"`
	ArticleIDs        []int64      `json:"article_ids"`
}

// SyncSnapshot is the full or incremental delta payload returned by GET /api/sync
// to keep a PWA's local IndexedDB reading library up to date.
type SyncSnapshot struct {
	IgnoredIDs       *[]int64      `json:"ignored_ids,omitempty"`
	ServerTime       time.Time     `json:"server_time"`
	Full             bool          `json:"full"`
	Sidebar          *SidebarData  `json:"sidebar"`
	LatestEdition    *Edition      `json:"latest_edition,omitempty"`
	Clusters         []SyncCluster `json:"clusters"`
	ActiveClusterIDs []int64       `json:"active_cluster_ids"`
	Articles         []Article     `json:"articles"`
}

// TopicPreviewArticle is a recent article matching a draft custom topic.
type TopicPreviewArticle struct {
	ID          int64     `json:"id"`
	Title       string    `json:"title"`
	FeedTitle   string    `json:"feed_title"`
	URL         string    `json:"url"`
	Snippet     string    `json:"snippet,omitempty"`
	PublishedAt time.Time `json:"published_at"`
	Confidence  float64   `json:"confidence"`
}

// TopicPreview reports which recent articles match a draft topic name and prompt.
type TopicPreview struct {
	Matches      []TopicPreviewArticle `json:"matches"`
	ScannedCount int                   `json:"scanned_count"`
	TotalRecent  int                   `json:"total_recent"`
	LookbackDays int                   `json:"lookback_days"`
}

// DiscoveredFeed is a feed URL found by site auto-discovery.
type DiscoveredFeed struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

// HealthStatus reports server, database, and pipeline health.
type HealthStatus struct {
	Status               string     `json:"status"`
	DBOK                 bool       `json:"db_ok"`
	PendingJobs          int64      `json:"pending_jobs"`
	FeedCount            int64      `json:"feed_count"`
	ArticleCount         int64      `json:"article_count"`
	EmbeddedArticleCount int64      `json:"embedded_article_count"`
	LastClusterRun       *time.Time `json:"last_cluster_run,omitempty"`
}

// Job is one durable background job from the Postgres queue.
type Job struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	DedupeKey string    `json:"dedupe_key,omitempty"`
	Payload   []byte    `json:"payload"`
	Status    string    `json:"status"`
	Attempts  int       `json:"attempts"`
	RunAfter  time.Time `json:"run_after"`
	LastError string    `json:"last_error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Embedder turns texts into embedding vectors using the named model.
type Embedder interface {
	Embed(ctx context.Context, model string, texts []string) ([][]float32, error)
}

// Decider scores prompts against a shared state using a classifier.
// The returned map is keyed by prompt name and holds probabilities.
type Decider interface {
	Decide(ctx context.Context, model string, state string, prompts map[string]string) (map[string]float64, error)
}

// TextGenerator asks a full LLM for structured JSON written into out.
type TextGenerator interface {
	GenerateJSON(ctx context.Context, model string, instructions string, input string, out any) error
}

// JobEnqueuer adds durable jobs to the Postgres queue.
type JobEnqueuer interface {
	Enqueue(ctx context.Context, kind string, dedupeKey string, payload any) error
}

// ScoreRecomputer recomputes ranking scores for recent articles.
type ScoreRecomputer interface {
	RecomputeRecent(ctx context.Context) error
}

// FeedPollerTrigger requests an immediate poll of one feed.
type FeedPollerTrigger interface {
	PollFeedNow(ctx context.Context, feedID int64) error
}

// FeedDiscoverer finds feed URLs for a site or feed URL.
type FeedDiscoverer interface {
	Discover(ctx context.Context, rawURL string) ([]DiscoveredFeed, error)
}

// OPMLCodec imports and exports feed subscriptions as OPML.
type OPMLCodec interface {
	ImportOPML(ctx context.Context, r io.Reader) (int, error)
	ExportOPML(ctx context.Context, w io.Writer) error
}
