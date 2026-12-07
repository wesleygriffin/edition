import type {
  APIToken,
  Article,
  AuthStatus,
  BulkReadResult,
  Category,
  CreateTokenResult,
  DeviceAuthDecision,
  DeviceAuthLookup,
  DiscoveredFeed,
  Edition,
  EditionSummary,
  FeedbackResponse,
  HealthStatus,
  LatestEditionResponse,
  MarkAllReadRequest,
  MarkAllReadResponse,
  PasskeyChallengeResponse,
  PasskeyRecord,
  PasskeyRegisterFinishResponse,
  PreviousCoverage,
  PromptSetting,
  PromptSettingsResponse,
  ReadStateResult,
  SaveUrlInput,
  SaveUrlResult,
  SaveResult,
  SidebarData,
  SidebarFeed,
  StreamFilter,
  StreamItem,
  StreamPage,
  StreamScope,
  StreamSort,
  SyncSnapshot,
  TopicPreview,
  TopicRecord,
  UpdateSavedInput,
} from './types'

export class ApiError extends Error {
  readonly status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
  }
}

async function errorMessage(response: Response): Promise<string> {
  try {
    const body: unknown = await response.json()
    if (body !== null && typeof body === 'object' && 'error' in body) {
      const value = (body as { error: unknown }).error
      if (typeof value === 'string' && value.length > 0) {
        return value
      }
    }
  } catch {
    // Body was not JSON; fall through to the status fallback.
  }
  return `HTTP ${response.status}`
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const response = await fetch(path, { credentials: 'same-origin', ...init })
  if (!response.ok) {
    throw new ApiError(response.status, await errorMessage(response))
  }
  if (response.status === 204) {
    return undefined as T
  }
  return (await response.json()) as T
}

function jsonRequest<T>(path: string, method: string, body: unknown): Promise<T> {
  return request<T>(path, {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
}

function arrayOrEmpty<T>(value: T[] | null | undefined): T[] {
  return Array.isArray(value) ? value : []
}

function normalizeStreamItem(item: StreamItem): StreamItem {
  return {
    ...item,
    articles: arrayOrEmpty(item.articles),
    topics: arrayOrEmpty(item.topics),
  }
}

function normalizeEdition(edition: Edition): Edition {
  return {
    ...edition,
    topic_briefs: arrayOrEmpty(edition.topic_briefs).map((brief) => ({
      ...brief,
      cited_article_ids: arrayOrEmpty(brief.cited_article_ids),
    })),
  }
}

function normalizeCoverage(coverage: PreviousCoverage): PreviousCoverage {
  return {
    ...coverage,
    items: arrayOrEmpty(coverage.items),
  }
}

function unwrapFeed(
  data: SidebarFeed | SidebarFeed[] | { feed?: SidebarFeed | null },
): SidebarFeed {
  if (Array.isArray(data)) {
    const feed = data[0]
    if (!feed) {
      throw new ApiError(502, 'Feed response was empty')
    }
    return feed
  }
  if ('feed' in data) {
    if (data.feed) {
      return data.feed
    }
    throw new ApiError(502, 'Feed response was empty')
  }
  return data as SidebarFeed
}

export interface StreamQuery {
  scope: StreamScope
  id?: number | null
  sort?: StreamSort
  filter?: StreamFilter
  q?: string
  cursor?: string
  limit?: number
}

export interface FeedCreateInput {
  url: string
  title?: string
  category_id?: number | null
}

export interface FeedPatch {
  title?: string
  url?: string
  paused?: boolean
  category_id?: number | null
  category_name?: string
  clear_category?: boolean
}

export interface TopicCreateInput {
  name: string
  prompt: string
}

export interface TopicPatch {
  name?: string
  prompt?: string
}

export interface IgnoreRule {
  id: number
  phrase: string
  feed_id?: number
  article_id?: number
  title?: string
}

export const apiClient = {
  getIgnoreRules: () => request<IgnoreRule[]>('/api/settings/ignore'),
  addIgnoreRule: (rule: { phrase: string; feed_id: number } | { article_id: number }) =>
    jsonRequest<IgnoreRule[]>('/api/settings/ignore', 'POST', rule),
  removeIgnoreRule: (id: number) =>
    request<IgnoreRule[]>(`/api/settings/ignore/${id}`, { method: 'DELETE' }),

  getAuthStatus(): Promise<AuthStatus> {
    return request<AuthStatus>('/api/auth/status')
  },

  login(password: string, username?: string): Promise<AuthStatus> {
    return jsonRequest<AuthStatus>(
      '/api/auth/login',
      'POST',
      username ? { username, password } : { password },
    )
  },

  logout(): Promise<AuthStatus> {
    return request<AuthStatus>('/api/auth/logout', { method: 'POST' })
  },

  setupOwner(username: string, password: string): Promise<AuthStatus> {
    return jsonRequest<AuthStatus>('/api/auth/setup', 'POST', {
      username,
      password,
    })
  },

  logoutAll(): Promise<AuthStatus> {
    return request<AuthStatus>('/api/auth/logout-all', { method: 'POST' })
  },

  async changePassword(
    currentPassword: string,
    newPassword: string,
  ): Promise<void> {
    await jsonRequest<{ status: string }>('/api/auth/password', 'POST', {
      current_password: currentPassword,
      new_password: newPassword,
    })
  },

  beginPasskeyRegistration(): Promise<PasskeyChallengeResponse> {
    return request<PasskeyChallengeResponse>('/api/auth/passkey/register/begin', {
      method: 'POST',
    })
  },

  finishPasskeyRegistration(
    challengeId: string,
    name: string,
    credential: Record<string, unknown>,
  ): Promise<PasskeyRegisterFinishResponse> {
    return jsonRequest<PasskeyRegisterFinishResponse>(
      '/api/auth/passkey/register/finish',
      'POST',
      { challenge_id: challengeId, name, credential },
    )
  },

  beginPasskeyLogin(username?: string): Promise<PasskeyChallengeResponse> {
    return username
      ? jsonRequest<PasskeyChallengeResponse>(
          '/api/auth/passkey/login/begin',
          'POST',
          { username },
        )
      : request<PasskeyChallengeResponse>('/api/auth/passkey/login/begin', {
          method: 'POST',
        })
  },

  finishPasskeyLogin(
    challengeId: string,
    credential: Record<string, unknown>,
  ): Promise<AuthStatus> {
    return jsonRequest<AuthStatus>('/api/auth/passkey/login/finish', 'POST', {
      challenge_id: challengeId,
      credential,
    })
  },

  async listPasskeys(): Promise<PasskeyRecord[]> {
    const data = await request<{ passkeys?: PasskeyRecord[] | null }>(
      '/api/settings/passkeys',
    )
    return arrayOrEmpty(data.passkeys)
  },

  deletePasskey(id: number): Promise<void> {
    return request<void>(`/api/settings/passkeys/${id}`, { method: 'DELETE' })
  },

  lookupDeviceCode(code: string): Promise<DeviceAuthLookup> {
    return request<DeviceAuthLookup>(
      `/api/auth/device/lookup?code=${encodeURIComponent(code)}`,
    )
  },

  approveDeviceCode(
    userCode: string,
    approve: boolean,
  ): Promise<DeviceAuthDecision> {
    return jsonRequest<DeviceAuthDecision>(
      '/api/auth/device/approve',
      'POST',
      { user_code: userCode, approve },
    )
  },

  async getSync(opts?: { since?: string | null; limit?: number }): Promise<SyncSnapshot> {
    const params = new URLSearchParams()
    if (opts?.since) {
      params.set('since', opts.since)
    }
    if (opts?.limit !== undefined) {
      params.set('limit', String(opts.limit))
    }
    const suffix = params.toString()
    return request<SyncSnapshot>(suffix ? `/api/sync?${suffix}` : '/api/sync')
  },

  async getLatestEdition(): Promise<LatestEditionResponse> {
    const data = await request<LatestEditionResponse>('/api/editions/latest')
    return {
      edition: data.edition ? normalizeEdition(data.edition) : null,
      generating: Boolean(data.generating),
      ai_enabled: Boolean(data.ai_enabled),
    }
  },

  async listEditions(): Promise<EditionSummary[]> {
    return arrayOrEmpty(await request<EditionSummary[]>('/api/editions'))
  },

  async getEdition(id: number): Promise<Edition> {
    return normalizeEdition(await request<Edition>(`/api/editions/${id}`))
  },

  refreshEdition(): Promise<{ status: string }> {
    return request<{ status: string }>('/api/editions/refresh', {
      method: 'POST',
    })
  },

  async getSidebar(): Promise<SidebarData> {
    const data = await request<SidebarData>('/api/sidebar')
    return {
      ...data,
      topics: arrayOrEmpty(data.topics),
      feeds: arrayOrEmpty(data.feeds),
      categories: arrayOrEmpty(data.categories),
    }
  },

  async getStream(query: StreamQuery): Promise<StreamPage> {
    const params = new URLSearchParams()
    params.set('scope', query.scope)
    if (query.id !== undefined && query.id !== null) {
      params.set('id', String(query.id))
    }
    if (query.sort !== undefined) {
      params.set('sort', query.sort)
    }
    if (query.filter !== undefined) {
      params.set('filter', query.filter)
    }
    if (query.q !== undefined) {
      params.set('q', query.q)
    }
    if (query.cursor !== undefined) {
      params.set('cursor', query.cursor)
    }
    if (query.limit !== undefined) {
      params.set('limit', String(query.limit))
    }
    const page = await request<StreamPage>(`/api/stream?${params.toString()}`)
    return {
      items: arrayOrEmpty(page.items).map(normalizeStreamItem),
      next_cursor: page.next_cursor ?? undefined,
      has_more: Boolean(page.has_more),
    }
  },

  getArticle(id: number): Promise<Article> {
    return request<Article>(`/api/articles/${id}`)
  },

  async getClusterPreviousCoverage(
    id: number,
    refresh = false,
  ): Promise<PreviousCoverage> {
    return normalizeCoverage(
      await request<PreviousCoverage>(
        `/api/clusters/${id}/previous-coverage${refresh ? '?refresh=1' : ''}`,
      ),
    )
  },

  async getArticlePreviousCoverage(
    id: number,
    refresh = false,
  ): Promise<PreviousCoverage> {
    return normalizeCoverage(
      await request<PreviousCoverage>(
        `/api/articles/${id}/previous-coverage${refresh ? '?refresh=1' : ''}`,
      ),
    )
  },

  setArticleRead(id: number, isRead: boolean): Promise<ReadStateResult> {
    return jsonRequest<ReadStateResult>(`/api/articles/${id}/read`, 'POST', {
      is_read: isRead,
    })
  },

  setClusterRead(id: number, isRead: boolean): Promise<ReadStateResult> {
    return jsonRequest<ReadStateResult>(`/api/clusters/${id}/read`, 'POST', {
      is_read: isRead,
    })
  },

  markAllRead(payload: MarkAllReadRequest): Promise<MarkAllReadResponse> {
    return jsonRequest<MarkAllReadResponse>('/api/stream/mark-all-read', 'POST', payload)
  },

  setArticlesRead(articleIds: number[], isRead: boolean): Promise<BulkReadResult> {
    return jsonRequest<BulkReadResult>('/api/articles/read-bulk', 'POST', {
      article_ids: articleIds,
      is_read: isRead,
    })
  },

  setArticleSaved(id: number, isSaved: boolean): Promise<SaveResult> {
    return jsonRequest<SaveResult>(`/api/articles/${id}/save`, 'POST', {
      is_saved: isSaved,
    })
  },

  setFeedback(
    targetType: 'article' | 'cluster' | 'topic',
    targetId: number,
    value: -1 | 0 | 1,
  ): Promise<FeedbackResponse> {
    return jsonRequest<FeedbackResponse>('/api/feedback', 'POST', {
      target_type: targetType,
      target_id: targetId,
      value,
    })
  },

  async getFeeds(): Promise<{ feeds: SidebarFeed[]; categories: Category[] }> {
    const data = await request<
      { feeds?: SidebarFeed[] | null; categories?: Category[] | null } | SidebarFeed[]
    >('/api/feeds')
    if (Array.isArray(data)) {
      return { feeds: data, categories: [] }
    }
    return {
      feeds: arrayOrEmpty(data.feeds),
      categories: arrayOrEmpty(data.categories),
    }
  },

  async discoverFeeds(url: string): Promise<DiscoveredFeed[]> {
    const data = await jsonRequest<DiscoveredFeed[] | { feeds?: DiscoveredFeed[] | null }>(
      '/api/feeds/discover',
      'POST',
      { url },
    )
    if (Array.isArray(data)) {
      return data
    }
    return arrayOrEmpty(data.feeds)
  },

  async createFeed(input: FeedCreateInput): Promise<SidebarFeed> {
    const data = await jsonRequest<
      SidebarFeed | SidebarFeed[] | { feed?: SidebarFeed | null }
    >('/api/feeds', 'POST', input)
    return unwrapFeed(data)
  },

  async updateFeed(id: number, patch: FeedPatch): Promise<SidebarFeed> {
    const data = await jsonRequest<
      SidebarFeed | SidebarFeed[] | { feed?: SidebarFeed | null }
    >(`/api/feeds/${id}`, 'PATCH', patch)
    return unwrapFeed(data)
  },

  deleteFeed(id: number): Promise<void> {
    return request<void>(`/api/feeds/${id}`, { method: 'DELETE' })
  },

  importOPML(file: File): Promise<{ imported: number }> {
    const form = new FormData()
    form.append('file', file)
    return request<{ imported: number }>('/api/feeds/opml', {
      method: 'POST',
      body: form,
    })
  },

  exportOPMLUrl: '/api/feeds/opml',

  createTopic(input: TopicCreateInput): Promise<TopicRecord> {
    return jsonRequest<TopicRecord>('/api/topics', 'POST', input)
  },

  previewTopic(
    input: TopicCreateInput,
    opts?: { signal?: AbortSignal },
  ): Promise<TopicPreview> {
    return request<TopicPreview>('/api/topics/preview', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(input),
      signal: opts?.signal,
    })
  },

  updateTopic(id: number, patch: TopicPatch): Promise<TopicRecord> {
    return jsonRequest<TopicRecord>(`/api/topics/${id}`, 'PATCH', patch)
  },

  deleteTopic(id: number): Promise<void> {
    return request<void>(`/api/topics/${id}`, { method: 'DELETE' })
  },

  getHealth(): Promise<HealthStatus> {
    return request<HealthStatus>('/api/health')
  },

  async getPrompts(): Promise<PromptSetting[]> {
    const data = await request<PromptSettingsResponse>('/api/settings/prompts')
    return arrayOrEmpty(data.prompts)
  },

  updatePrompt(key: string, prompt: string): Promise<PromptSetting> {
    return jsonRequest<PromptSetting>(
      `/api/settings/prompts/${encodeURIComponent(key)}`,
      'PUT',
      { prompt },
    )
  },

  resetPrompt(key: string): Promise<PromptSetting> {
    return request<PromptSetting>(
      `/api/settings/prompts/${encodeURIComponent(key)}`,
      { method: 'DELETE' },
    )
  },

  saveUrl: (input: SaveUrlInput) =>
    jsonRequest<SaveUrlResult>('/api/saved', 'POST', input),
  updateSaved: async (id: number, patch: UpdateSavedInput) =>
    (await jsonRequest<{ article: Article }>(`/api/saved/${id}`, 'PATCH', patch))
      .article,
  refetchSaved: async (id: number) =>
    (await request<{ article: Article }>(`/api/saved/${id}/refetch`, {
      method: 'POST',
    })).article,
  deleteSaved: (id: number) =>
    request<void>(`/api/saved/${id}`, { method: 'DELETE' }),
  listTokens: async () =>
    arrayOrEmpty(
      (await request<{ tokens?: APIToken[] | null }>('/api/settings/tokens'))
        .tokens,
    ),
  createToken: (name: string) =>
    jsonRequest<CreateTokenResult>('/api/settings/tokens', 'POST', { name }),
  deleteToken: (id: number) =>
    request<void>(`/api/settings/tokens/${id}`, { method: 'DELETE' }),
}
