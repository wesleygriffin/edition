export interface Category {
  id: number
  name: string
}

export interface TopicBadge {
  id: number
  slug: string
  name: string
  confidence: number
}

export interface Article {
  id: number
  feed_id: number
  feed_title: string
  feed_kind?: string
  guid: string
  url: string
  canonical_url?: string
  linked_urls?: string[]
  preview_html?: string
  image_url?: string
  title: string
  author?: string
  content_html?: string
  content_text?: string
  extracted_html?: string
  extracted_text?: string
  extraction_status?: string
  snippet?: string
  published_at: string
  fetched_at: string
  is_read: boolean
  is_saved: boolean
  saved_at?: string | null
  note?: string
  extraction_error?: string
  is_dimmed: boolean
  affinity_score: number
  feedback_value: -1 | 0 | 1
  topics: TopicBadge[]
}

export interface StreamItem {
  kind: 'cluster' | 'article'
  id: number
  headline: string
  overview_html?: string
  preview_html?: string
  image_url?: string
  snippet?: string
  published_at: string
  feed_id?: number
  feed_title?: string
  feed_kind?: string
  url?: string
  author?: string
  is_read: boolean
  is_saved: boolean
  saved_at?: string | null
  note?: string
  extraction_status?: string
  is_dimmed: boolean
  affinity_score: number
  rank_score: number
  feedback_value: -1 | 0 | 1
  distinct_feed_count: number
  article_count: number
  topics: TopicBadge[]
  articles: Article[]
}

export type StreamScope = 'frontpage' | 'all' | 'topic' | 'feed' | 'saved'

export type StreamSort = 'ranked' | 'chrono'

export type StreamFilter = 'unread' | 'all'

export interface StreamPage {
  items: StreamItem[]
  next_cursor?: string
  has_more: boolean
}

export interface SidebarTopic {
  id: number
  slug: string
  name: string
  description: string
  source?: 'auto' | 'manual'
  prompt?: string
  unread_count: number
  feedback_value: -1 | 0 | 1
  is_dimmed: boolean
  sort_score: number
}

export interface TopicRecord {
  id: number
  slug: string
  name: string
  description: string
  source: 'auto' | 'manual'
  prompt?: string
  status: string
}

export interface TopicPreviewArticle {
  id: number
  title: string
  feed_title: string
  url: string
  snippet?: string
  published_at: string
  confidence: number
}

export interface TopicPreview {
  matches: TopicPreviewArticle[]
  scanned_count: number
  total_recent: number
  lookback_days: number
}

export interface SidebarFeed {
  id: number
  kind: string
  title: string
  url: string
  category_id?: number
  category_name?: string
  unread_count: number
  last_error?: string
  error_count: number
  paused: boolean
}

export interface SidebarData {
  all_unread: number
  saved_count: number
  saved_total?: number
  topics: SidebarTopic[]
  feeds: SidebarFeed[]
  categories: Category[]
}

export interface EditionTopicBrief {
  id: number
  edition_id: number
  topic_id?: number | null
  topic_name: string
  topic_slug: string
  topic_source: string
  sort_order: number
  summary_md: string
  summary_html: string
  cited_article_ids: number[]
  story_count: number
  unread_count: number
  is_dimmed: boolean
  feedback_value: -1 | 0 | 1
  created_at: string
}

export interface EditionSummary {
  id: number
  cadence: string
  title: string
  period_start: string
  period_end: string
  source_article_count: number
  created_at: string
}

export interface Edition extends EditionSummary {
  summary_md: string
  summary_html: string
  topic_briefs: EditionTopicBrief[]
}

export interface LatestEditionResponse {
  edition: Edition | null
  generating: boolean
  ai_enabled: boolean
}

export type CoverageKind = 'cluster' | 'article'

export interface PreviousCoverageItem {
  kind: CoverageKind
  id: number
  article_id: number
  headline: string
  feed_title: string
  source_count: number
  url: string
  snippet: string
  published_at: string
  is_read: boolean
  confidence: number
}

export interface PreviousCoverage {
  items: PreviousCoverageItem[]
  cached: boolean
  embedded_coverage_pct: number
}

export interface DiscoveredFeed {
  url: string
  title: string
  type: string
}

export interface AuthStatus {
  auth_enabled: boolean
  authenticated: boolean
  setup_required?: boolean
  auth_method?: 'password' | 'passkey' | ''
  username?: string
  passkey_count?: number
  passkeys_enabled?: boolean
}

export interface PasskeyRecord {
  id: number
  user_id: number
  name: string
  backup_eligible: boolean
  backup_state: boolean
  created_at: string
  last_used_at?: string | null
}

export interface PasskeyChallengeResponse {
  challenge_id: string
  options: unknown
}

export interface PasskeyRegisterFinishResponse {
  passkey: PasskeyRecord
  auth: AuthStatus
}

export interface DeviceAuthLookup {
  user_code: string
  client_name: string
  status: string
  expires_at: string
}

export interface DeviceAuthDecision {
  status: 'approved' | 'denied'
  client_name: string
}

export interface HealthStatus {
  status: string
  db_ok: boolean
  pending_jobs: number
  feed_count: number
  article_count: number
  last_cluster_run?: string
}

export interface MarkAllReadResponse {
  affected_article_ids: number[]
}

export interface MarkAllReadRequest {
  scope: StreamScope
  id?: number | null
  before_timestamp: string
  all?: boolean
}

export interface FeedbackResponse {
  target_type: 'article' | 'cluster' | 'topic'
  target_id: number
  value: -1 | 0 | 1
  is_dimmed: boolean
}

export interface ReadStateResult {
  is_read: boolean
  article_id?: number
  cluster_id?: number
  affected_article_ids?: number[]
}

export interface BulkReadResult {
  updated?: number
  affected_article_ids?: number[]
}

export interface SaveResult {
  article_id?: number
  is_saved: boolean
}

export interface APIToken {
  id: number
  name: string
  token_prefix: string
  created_at: string
  last_used_at?: string | null
}

export interface SaveUrlInput {
  url: string
  title?: string
  note?: string
  content_html?: string
  saved_via?: 'web' | 'shortcut' | 'share' | 'bookmarklet' | 'api'
  wait?: boolean
}

export interface SaveUrlResult {
  article: Article
  created: boolean
  deduplicated: boolean
}

export interface UpdateSavedInput {
  title?: string
  note?: string
}

export interface CreateTokenResult {
  token: APIToken
  plaintext: string
}

export interface SyncCluster {
  id: number
  headline: string
  overview_html?: string
  image_url?: string
  published_at: string
  updated_at: string
  is_read: boolean
  is_saved: boolean
  is_dimmed: boolean
  affinity_score: number
  feedback_value: -1 | 0 | 1
  distinct_feed_count: number
  article_count: number
  topics?: TopicBadge[]
  article_ids: number[]
}

export interface SyncSnapshot {
  ignored_ids?: number[]
  server_time: string
  full: boolean
  sidebar: SidebarData | null
  latest_edition?: Edition | null
  clusters: SyncCluster[]
  active_cluster_ids: number[]
  articles: Article[]
}

export interface SyncMeta {
  cursor: string | null
  lastSyncedAt: string | null
  articleCount: number
  clusterCount: number
}

export interface PromptSetting {
  key: string
  title: string
  description: string
  output_contract: string
  default_prompt: string
  prompt: string
  is_custom: boolean
  updated_at?: string
}

export interface PromptSettingsResponse {
  prompts: PromptSetting[]
}
