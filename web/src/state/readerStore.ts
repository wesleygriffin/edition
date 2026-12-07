import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { apiClient, ApiError } from '../api/client'
import type { StreamQuery } from '../api/client'
import type {
  Article,
  AuthStatus,
  CoverageKind,
  Edition,
  EditionSummary,
  LatestEditionResponse,
  PasskeyRecord,
  PreviousCoverage,
  ReadStateResult,
  SaveUrlInput,
  SaveUrlResult,
  SidebarData,
  StreamFilter,
  StreamItem,
  StreamScope,
  StreamSort,
  SyncMeta,
  UpdateSavedInput,
} from '../api/types'
import { articleToStreamItem, queryLocalStream } from '../lib/localStream'
import {
  defaultOfflineStore,
  streamCacheKey,
  type OfflineMutation,
  type OfflineMutationInput,
  type OfflineStore,
} from '../lib/offlineStore'
import { createSyncClient } from '../lib/syncClient'
import type { SyncPhase } from '../lib/syncEngine'
import {
  isPasskeySupported,
  startPasskeyLogin,
  startPasskeyRegistration,
} from '../lib/webauthn'

export interface ReaderToast {
  message: string
  undo?: () => void | Promise<void>
}

export interface ReaderStore {
  auth: AuthStatus | null
  authLoading: boolean
  authVerified: boolean
  offerPasskeyEnrollment: boolean
  refreshAuth: () => Promise<void>
  setup: (username: string, password: string) => Promise<void>
  login: (password: string, username?: string) => Promise<boolean>
  loginWithPasskey: (username?: string) => Promise<void>
  registerPasskey: (name: string) => Promise<PasskeyRecord>
  dismissPasskeyPrompt: () => void
  logout: () => Promise<void>
  logoutAll: () => Promise<void>

  scope: StreamScope
  scopeId: number | null
  sort: StreamSort
  filter: StreamFilter
  query: string
  selectScope: (scope: StreamScope, scopeId?: number | null) => void
  setSort: (sort: StreamSort) => void
  toggleSort: () => void
  setFilter: (filter: StreamFilter) => void
  toggleFilter: () => void
  setQuery: (query: string) => void

  sidebar: SidebarData | null
  items: StreamItem[]
  articles: Record<number, Article>
  loading: boolean
  loadingMore: boolean
  loadMoreError: string | null
  hasMore: boolean
  error: string | null
  clearError: () => void
  refresh: () => Promise<void>
  refreshSidebar: () => Promise<void>
  loadMore: () => Promise<void>
  prefetchArticles: (fromIndex: number, count?: number) => Promise<void>
  getCachedArticle: (articleId: number) => Article | undefined
  loadArticle: (articleId: number) => Promise<void>

  edition: Edition | null
  editionList: EditionSummary[]
  selectedEditionId: number | null
  editionLoading: boolean
  editionGenerating: boolean
  aiEnabled: boolean
  selectEdition: (id: number | null) => Promise<void>
  refreshEdition: () => Promise<void>
  previousCoverageByKey: Record<string, PreviousCoverage>
  loadingCoverageKeys: Record<string, boolean>
  coverageErrorsByKey: Record<string, string>
  loadPreviousCoverage: (
    kind: CoverageKind,
    id: number,
    refresh?: boolean,
  ) => Promise<void>

  toggleArticleRead: (articleId: number, isRead?: boolean) => Promise<void>
  toggleClusterRead: (
    clusterId: number,
    opts?: { item?: StreamItem; isRead?: boolean },
  ) => Promise<void>
  toggleSave: (articleId: number, isSaved?: boolean) => Promise<void>
  saveUrl: (input: SaveUrlInput) => Promise<SaveUrlResult>
  updateSavedMeta: (articleId: number, patch: UpdateSavedInput) => Promise<Article>
  refetchSaved: (articleId: number) => Promise<Article>
  deleteSaved: (articleId: number) => Promise<void>
  setFeedback: (
    targetType: 'article' | 'cluster' | 'topic',
    targetId: number,
    value: -1 | 0 | 1,
  ) => Promise<void>
  markAllRead: () => Promise<void>
  markLoadedRead: () => Promise<void>
  markTopicRead: (topicId: number) => Promise<void>
  undoMarkAllRead: () => Promise<void>
  canUndoMarkAll: boolean
  unreadBeforeMarkAll: number

  toast: ReaderToast | null
  showToast: (toast: ReaderToast) => void
  dismissToast: () => void

  isOffline: boolean
  pendingSyncCount: number
  syncing: boolean
  syncPhase: SyncPhase
  syncMeta: SyncMeta | null
  refreshIgnoreRules: () => Promise<void>
  syncNow: () => Promise<void>
}

interface StoreSnapshot {
  items: StreamItem[]
  articles: Record<number, Article>
  sidebar: SidebarData | null
}

interface MarkAllSnapshot {
  items: Array<{ kind: StreamItem['kind']; id: number; is_read: boolean }>
  articles: Array<{ id: number; is_read: boolean }>
  sidebar: SidebarData | null
}

function clampZero(value: number): number {
  return value < 0 ? 0 : value
}

function describeError(error: unknown, action: string): string {
  if (error instanceof ApiError && error.message.length > 0 && !/^HTTP \d+$/.test(error.message)) {
    return error.message
  }
  return `Couldn't ${action}. Please try again.`
}

const EDITION_POLL_INTERVAL_MS = 4000
const LOCAL_SIGNOUT_WARNING =
  'Signed out on this device. Could not reach server to end the remote session.'

function defaultFilterForScope(scope: StreamScope): StreamFilter {
  return scope === 'feed' || scope === 'frontpage' ? 'all' : 'unread'
}

export function coverageCacheKey(kind: CoverageKind, id: number): string {
  return `${kind}:${id}`
}

function withItemRead(item: StreamItem, isRead: boolean): StreamItem {
  return {
    ...item,
    is_read: isRead,
    articles: item.articles.map((article) =>
      article.is_read === isRead ? article : { ...article, is_read: isRead },
    ),
  }
}

function applyArticlesRead(
  cache: Record<number, Article>,
  articleIds: number[],
  isRead: boolean,
): Record<number, Article> {
  let next = cache
  for (const id of articleIds) {
    const article = next[id]
    if (!article || article.is_read === isRead) {
      continue
    }
    if (next === cache) {
      next = { ...cache }
    }
    next[id] = { ...article, is_read: isRead }
  }
  return next
}

function applyArticlesSaved(
  cache: Record<number, Article>,
  articleIds: number[],
  isSaved: boolean,
): Record<number, Article> {
  let next = cache
  for (const id of articleIds) {
    const article = next[id]
    if (!article || article.is_saved === isSaved) {
      continue
    }
    if (next === cache) {
      next = { ...cache }
    }
    next[id] = { ...article, is_saved: isSaved }
  }
  return next
}

function withArticleSaved(
  item: StreamItem,
  articleId: number,
  isSaved: boolean,
): StreamItem {
  if (item.kind === 'article' && item.id === articleId) {
    return { ...item, is_saved: isSaved }
  }
  if (!item.articles.some((article) => article.id === articleId)) {
    return item
  }
  const articles = item.articles.map((article) =>
    article.id === articleId ? { ...article, is_saved: isSaved } : article,
  )
  if (item.kind === 'cluster') {
    return {
      ...item,
      is_saved: articles.some((article) => article.is_saved),
      articles,
    }
  }
  return { ...item, articles }
}

function adjustSavedCounts(
  sidebar: SidebarData | null,
  countDelta: number,
  totalDelta: number,
): SidebarData | null {
  if (!sidebar) return sidebar
  return {
    ...sidebar,
    saved_count: clampZero(sidebar.saved_count + countDelta),
    ...(sidebar.saved_total === undefined ? {} : {
      saved_total: clampZero(sidebar.saved_total + totalDelta),
    }),
  }
}

function withFeedback<
  T extends { is_dimmed: boolean; feedback_value: -1 | 0 | 1 },
>(target: T, value: -1 | 0 | 1, isDimmed: boolean): T {
  return { ...target, is_dimmed: isDimmed, feedback_value: value }
}

function adjustSidebarReadCounts(
  sidebar: SidebarData | null,
  item: StreamItem,
  isRead: boolean,
  feedIdOverride?: number,
  savedFlipOverride?: number,
): SidebarData | null {
  if (!sidebar) {
    return sidebar
  }
  const delta = isRead ? -1 : 1
  const manual = item.feed_kind === 'manual'
  const savedCount = savedFlipOverride ?? (item.kind === 'cluster'
    ? item.articles.filter(
        (article) => article.is_saved && article.is_read !== isRead,
      ).length
    : item.is_saved && item.is_read !== isRead ? 1 : 0)
  const savedDelta = savedCount * delta
  const topicIds = new Set(item.topics.map((topic) => topic.id))
  const feedDeltas = new Map<number, number>()
  if (feedIdOverride !== undefined) {
    feedDeltas.set(feedIdOverride, delta)
  } else if (item.articles.length > 0) {
    for (const article of item.articles) {
      feedDeltas.set(article.feed_id, (feedDeltas.get(article.feed_id) ?? 0) + delta)
    }
  } else if (item.feed_id !== undefined) {
    feedDeltas.set(item.feed_id, delta)
  }
  return {
    ...sidebar,
    all_unread: manual ? sidebar.all_unread : clampZero(sidebar.all_unread + delta),
    saved_count: clampZero(sidebar.saved_count + savedDelta),
    topics: manual ? sidebar.topics : sidebar.topics.map((topic) =>
      topicIds.has(topic.id)
        ? { ...topic, unread_count: clampZero(topic.unread_count + delta) }
        : topic,
    ),
    feeds: manual ? sidebar.feeds : sidebar.feeds.map((feed) => {
      const feedDelta = feedDeltas.get(feed.id)
      return feedDelta === undefined
        ? feed
        : { ...feed, unread_count: clampZero(feed.unread_count + feedDelta) }
    }),
  }
}

function zeroScopeUnread(
  sidebar: SidebarData | null,
  scope: StreamScope,
  scopeId: number | null,
): SidebarData | null {
  if (!sidebar) {
    return sidebar
  }
  if (scope === 'all') {
    return {
      ...sidebar,
      all_unread: 0,
      topics: sidebar.topics.map((topic) => ({ ...topic, unread_count: 0 })),
      feeds: sidebar.feeds.map((feed) => ({ ...feed, unread_count: 0 })),
    }
  }
  if (scope === 'feed') {
    const unread =
      sidebar.feeds.find((feed) => feed.id === scopeId)?.unread_count ?? 0
    return {
      ...sidebar,
      all_unread: clampZero(sidebar.all_unread - unread),
      feeds: sidebar.feeds.map((feed) =>
        feed.id === scopeId ? { ...feed, unread_count: 0 } : feed,
      ),
    }
  }
  if (scope === 'topic') {
    const unread =
      sidebar.topics.find((topic) => topic.id === scopeId)?.unread_count ?? 0
    return {
      ...sidebar,
      all_unread: clampZero(sidebar.all_unread - unread),
      topics: sidebar.topics.map((topic) =>
        topic.id === scopeId ? { ...topic, unread_count: 0 } : topic,
      ),
    }
  }
  return sidebar
}

function isBrowserOffline(): boolean {
  return typeof navigator !== 'undefined' && navigator.onLine === false
}

function applyQueuedMutationsToItems(
  items: StreamItem[],
  mutations: OfflineMutation[],
): StreamItem[] {
  if (mutations.length === 0 || items.length === 0) {
    return items
  }
  let next = items
  for (const m of mutations) {
    if (m.kind === 'article_read') {
      next = next.map((item) => {
        if (item.kind === 'article' && item.id === m.articleId) {
          return withItemRead(item, m.isRead)
        }
        if (!item.articles.some((a) => a.id === m.articleId)) {
          return item
        }
        const members = item.articles.map((a) =>
          a.id === m.articleId ? { ...a, is_read: m.isRead } : a,
        )
        const allRead = members.length > 0 && members.every((a) => a.is_read)
        return { ...item, is_read: allRead, articles: members }
      })
    } else if (m.kind === 'cluster_read') {
      next = next.map((item) =>
        item.kind === 'cluster' && item.id === m.clusterId
          ? withItemRead(item, m.isRead)
          : item,
      )
    } else if (m.kind === 'article_save') {
      next = next.map((item) =>
        withArticleSaved(item, m.articleId, m.isSaved),
      )
    } else if (m.kind === 'feedback') {
      if (m.targetType === 'cluster') {
        next = next.map((item) =>
          item.kind === 'cluster' && item.id === m.targetId
            ? withFeedback(item, m.value, m.value === -1)
            : item,
        )
      } else if (m.targetType === 'article') {
        next = next.map((item) => {
          if (item.kind === 'article' && item.id === m.targetId) {
            return withFeedback(item, m.value, m.value === -1)
          }
          if (!item.articles.some((a) => a.id === m.targetId)) {
            return item
          }
          return {
            ...item,
            articles: item.articles.map((a) =>
              a.id === m.targetId
                ? withFeedback(a, m.value, m.value === -1)
                : a,
            ),
          }
        })
      }
    }
  }
  return next
}

function applyQueuedMutationsToArticle(
  article: Article,
  mutations: OfflineMutation[],
): Article {
  let next = article
  for (const m of mutations) {
    if (m.kind === 'article_read' && m.articleId === article.id) {
      next = { ...next, is_read: m.isRead }
    } else if (m.kind === 'article_save' && m.articleId === article.id) {
      next = { ...next, is_saved: m.isSaved }
    } else if (
      m.kind === 'feedback' &&
      m.targetType === 'article' &&
      m.targetId === article.id
    ) {
      next = withFeedback(next, m.value, m.value === -1)
    }
  }
  return next
}

function applyQueuedMutationsToSidebar(
  sidebar: SidebarData | null,
  mutations: OfflineMutation[],
): SidebarData | null {
  if (!sidebar || mutations.length === 0) {
    return sidebar
  }
  let next = sidebar
  for (const m of mutations) {
    if (m.kind === 'feedback' && m.targetType === 'topic') {
      next = {
        ...next,
        topics: next.topics.map((topic) =>
          topic.id === m.targetId
            ? withFeedback(topic, m.value, m.value === -1)
            : topic,
        ),
      }
    }
  }
  return next
}

function mergeArticlesCache(
  prev: Record<number, Article>,
  incoming: Record<number, Article>,
): Record<number, Article> {
  const keys = Object.keys(incoming)
  if (keys.length === 0) return prev
  let next = prev
  for (const key of keys) {
    const id = Number(key)
    const fresh = incoming[id]
    const existing = prev[id]
    if (
      existing &&
      existing.is_read === fresh.is_read &&
      existing.is_saved === fresh.is_saved &&
      existing.feedback_value === fresh.feedback_value &&
      existing.is_dimmed === fresh.is_dimmed &&
      existing.content_html === fresh.content_html &&
      existing.extracted_html === fresh.extracted_html
    ) {
      continue
    }
    if (next === prev) {
      next = { ...prev }
    }
    next[id] = fresh
  }
  return next
}

export function useReaderStore(
  offlineStore: OfflineStore = defaultOfflineStore,
  options?: { initialScope?: StreamScope },
): ReaderStore {
  const [auth, setAuth] = useState<AuthStatus | null>(null)
  const [authLoading, setAuthLoading] = useState(true)
  const [authVerified, setAuthVerified] = useState(false)
  const [offerPasskeyEnrollment, setOfferPasskeyEnrollment] = useState(false)

  const initialScope = options?.initialScope ?? 'frontpage'
  const [scope, setScopeState] = useState<StreamScope>(initialScope)
  const [scopeId, setScopeIdState] = useState<number | null>(null)
  const [sort, setSortState] = useState<StreamSort>('ranked')
  const [filter, setFilterState] = useState<StreamFilter>(() =>
    defaultFilterForScope(initialScope),
  )
  // scopeRef/filterRef make scope switches visible to in-flight async work
  // immediately, before React commits the re-render that recreates callbacks
  // like saveUrl. App.tsx calls selectScope('saved') and then the pre-switch
  // store's saveUrl, so a closure over scope would still read the old value
  // when the POST resolves.
  const scopeRef = useRef<StreamScope>(initialScope)
  const filterRef = useRef<StreamFilter>(defaultFilterForScope(initialScope))
  const [query, setQueryState] = useState('')
  const queryRef = useRef('')

  const [sidebar, setSidebar] = useState<SidebarData | null>(null)
  const [items, setItems] = useState<StreamItem[]>([])
  const [articles, setArticles] = useState<Record<number, Article>>({})
  const [loading, setLoading] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  const [loadMoreError, setLoadMoreError] = useState<string | null>(null)
  const [hasMore, setHasMore] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const [toast, setToast] = useState<ReaderToast | null>(null)
  const [undoIds, setUndoIds] = useState<number[]>([])
  const [unreadBeforeMarkAll, setUnreadBeforeMarkAll] = useState(0)

  const [isOffline, setIsOffline] = useState<boolean>(() => isBrowserOffline())
  const [pendingSyncCount, setPendingSyncCount] = useState(0)
  const [syncing, setSyncing] = useState(false)
  const [syncPhase, setSyncPhase] = useState<SyncPhase>(() =>
    isBrowserOffline() ? 'offline' : 'idle',
  )
  const [syncMeta, setSyncMeta] = useState<SyncMeta | null>(null)

  const [edition, setEdition] = useState<Edition | null>(null)
  const [editionList, setEditionList] = useState<EditionSummary[]>([])
  const [selectedEditionId, setSelectedEditionId] = useState<number | null>(null)
  const [editionLoading, setEditionLoading] = useState(false)
  const [editionGenerating, setEditionGenerating] = useState(false)
  const [aiEnabled, setAiEnabled] = useState(false)
  const [previousCoverageByKey, setPreviousCoverageByKey] = useState<
    Record<string, PreviousCoverage>
  >({})
  const [loadingCoverageKeys, setLoadingCoverageKeys] = useState<
    Record<string, boolean>
  >({})
  const [coverageErrorsByKey, setCoverageErrorsByKey] = useState<
    Record<string, string>
  >({})

  const syncClient = useMemo(
    () => createSyncClient({ store: offlineStore }),
    [offlineStore],
  )

  const cursorRef = useRef<string | null>(null)
  const loadingMoreRef = useRef(false)
  const itemsRef = useRef(items)
  const articlesRef = useRef(articles)
  const sidebarRef = useRef(sidebar)
  const undoIdsRef = useRef<number[]>(undoIds)
  const markAllSnapshotRef = useRef<MarkAllSnapshot | null>(null)
  const offlineMarkAllKeyRef = useRef<string | null>(null)
  const prevPendingRef = useRef(0)
  const sessionGenRef = useRef(0)
  const refreshGenRef = useRef(0)
  const streamQueryRef = useRef<StreamQuery>({
    scope,
    id: scopeId ?? undefined,
    sort,
    filter,
    q: query || undefined,
  })
  const refreshRef = useRef<(() => Promise<void>) | null>(null)
  const editionRef = useRef<Edition | null>(edition)
  const latestEditionRef = useRef<Edition | null>(null)
  const selectedEditionIdRef = useRef<number | null>(selectedEditionId)
  const previousCoverageRef = useRef(previousCoverageByKey)
  const loadingCoverageRef = useRef(new Set<string>())

  itemsRef.current = items
  articlesRef.current = articles
  sidebarRef.current = sidebar
  undoIdsRef.current = undoIds
  editionRef.current = edition
  previousCoverageRef.current = previousCoverageByKey
  scopeRef.current = scope
  filterRef.current = filter
  queryRef.current = query
  streamQueryRef.current = {
    scope,
    id: scopeId ?? undefined,
    sort,
    filter,
    q: query || undefined,
  }

  const queueOfflineMutation = useCallback(
    async (input: OfflineMutationInput): Promise<OfflineMutation> => {
      const record = await offlineStore.enqueueMutation(input)
      const queued = await offlineStore.listMutations()
      setPendingSyncCount(queued.length)
      prevPendingRef.current = queued.length
      syncClient.notifyOutboxChanged()
      return record
    },
    [offlineStore, syncClient],
  )

  useEffect(() => {
    void offlineStore.listMutations().then((queued) => {
      setPendingSyncCount(queued.length)
      prevPendingRef.current = queued.length
    })
    void offlineStore.loadSyncMeta().then((meta) => {
      if (meta) {
        setSyncMeta(meta)
      }
    })
  }, [offlineStore])

  const hydrateFromLocalCorpus = useCallback(
    async (
      streamQuery: StreamQuery,
      opts?: { replaceItems?: boolean },
    ): Promise<boolean> => {
      const sessionGen = sessionGenRef.current
      const corpus = await offlineStore.loadCorpus()
      if (sessionGen !== sessionGenRef.current) return false
      setPendingSyncCount(corpus.outbox.length)
      prevPendingRef.current = corpus.outbox.length
      if (corpus.syncMeta) {
        setSyncMeta(corpus.syncMeta)
      }

      const hasCorpus = corpus.articles.length > 0 || corpus.clusters.length > 0
      if (hasCorpus) {
        const local = queryLocalStream(corpus, { ...streamQuery, limit: 250 })
        if (local.sidebar) {
          setSidebar(local.sidebar)
        }
        setArticles((prev) => mergeArticlesCache(prev, local.articles))
        if (opts?.replaceItems !== false) {
          itemsRef.current = local.page.items
          setItems(local.page.items)
        }
        return true
      }

      const cacheKey = streamCacheKey(streamQuery)
      const [cachedSidebar, cachedPage] = await Promise.all([
        offlineStore.loadSidebar(),
        offlineStore.loadStream(cacheKey),
      ])
      if (sessionGen !== sessionGenRef.current) return false
      let served = false
      if (cachedSidebar) {
        setSidebar(applyQueuedMutationsToSidebar(cachedSidebar, corpus.outbox))
        served = true
      }
      if (cachedPage && opts?.replaceItems !== false) {
        const reconciled = applyQueuedMutationsToItems(cachedPage.items, corpus.outbox)
        itemsRef.current = reconciled
        setItems(reconciled)
        served = true
      }
      return served
    },
    [offlineStore],
  )

  useEffect(() => {
    const unsubscribe = syncClient.subscribe((status) => {
      const sessionGen = sessionGenRef.current
      setSyncing(status.phase === 'syncing')
      setSyncPhase(status.phase)
      const previousPending = prevPendingRef.current
      prevPendingRef.current = status.pendingOutbox
      setPendingSyncCount(status.pendingOutbox)
      if (status.syncMeta !== null || (status.dataChanged && status.phase === 'idle')) {
        setSyncMeta(status.syncMeta)
      }

      if (status.authExpired) {
        setAuth((prev) =>
          prev && prev.auth_enabled ? { ...prev, authenticated: false } : prev,
        )
        setToast({ message: 'Sign in to sync your offline changes' })
        return
      }

      if (status.phase === 'offline') {
        setIsOffline(true)
        return
      }

      if (status.phase === 'idle' && !isBrowserOffline()) {
        setIsOffline(false)
      }

      if (status.dataChanged) {
        const flushedAll = previousPending > 0 && status.pendingOutbox === 0
        if (flushedAll) {
          setToast({
            message: `Synced ${previousPending} offline ${
              previousPending === 1 ? 'change' : 'changes'
            }`,
          })
        }
        void hydrateFromLocalCorpus(streamQueryRef.current, {
          replaceItems: itemsRef.current.length === 0 || isBrowserOffline(),
        }).then(() => {
          if (sessionGen !== sessionGenRef.current) {
            return
          }
          if (flushedAll && !isBrowserOffline()) {
            void refreshRef.current?.()
          }
        })
      }
    })
    return () => {
      unsubscribe()
      syncClient.stop()
    }
  }, [syncClient, hydrateFromLocalCorpus])

  const captureSnapshot = useCallback(
    (): StoreSnapshot => ({
      items: itemsRef.current,
      articles: articlesRef.current,
      sidebar: sidebarRef.current,
    }),
    [],
  )

  const restoreSnapshot = useCallback((snapshot: StoreSnapshot) => {
    setItems(snapshot.items)
    setArticles(snapshot.articles)
    setSidebar(snapshot.sidebar)
  }, [])

  const showToast = useCallback((nextToast: ReaderToast) => {
    setToast(nextToast)
  }, [])

  const dismissToast = useCallback(() => {
    setToast(null)
  }, [])

  const clearError = useCallback(() => {
    setError(null)
  }, [])

  const refreshAuth = useCallback(async () => {
    const cachedAuth = await offlineStore.loadAuth()
    const hydratedFromCache = Boolean(
      cachedAuth &&
        !cachedAuth.setup_required &&
        (!cachedAuth.auth_enabled || cachedAuth.authenticated),
    )
    if (hydratedFromCache && cachedAuth) {
      setAuth(cachedAuth)
      setAuthLoading(false)
    } else {
      setAuthLoading(true)
    }

    if (isBrowserOffline() && cachedAuth) {
      setAuth(cachedAuth)
      setIsOffline(true)
      setAuthLoading(false)
      setAuthVerified(true)
      return
    }

    try {
      const status = await apiClient.getAuthStatus()
      setAuth(status)
      setIsOffline(false)
      void offlineStore.saveAuth(status)
    } catch (err) {
      if (cachedAuth && !(err instanceof ApiError)) {
        setAuth(cachedAuth)
        setIsOffline(true)
      } else {
        setError(describeError(err, 'check sign-in status'))
      }
    } finally {
      setAuthLoading(false)
      setAuthVerified(true)
    }
  }, [offlineStore])

  useEffect(() => {
    void refreshAuth()
  }, [refreshAuth])

  const isAuthenticated = Boolean(
    auth && !auth.setup_required && (!auth.auth_enabled || auth.authenticated),
  )

  useEffect(() => {
    if (isAuthenticated) {
      syncClient.start()
      return
    }
    syncClient.stop()
  }, [isAuthenticated, syncClient])

  const applyLatestEdition = useCallback(
    (latest: LatestEditionResponse) => {
      setAiEnabled(latest.ai_enabled)
      if (latest.edition) {
        latestEditionRef.current = latest.edition
        if (selectedEditionIdRef.current === null) {
          setEdition(latest.edition)
        }
        void offlineStore.saveLatestEdition(latest.edition)
      }
      setEditionGenerating(latest.generating)
    },
    [offlineStore],
  )

  const loadEditionDirectory = useCallback(async () => {
    if (isBrowserOffline()) {
      return
    }
    setEditionLoading(true)
    try {
      const [latestResult, listResult] = await Promise.allSettled([
        apiClient.getLatestEdition(),
        apiClient.listEditions(),
      ])
      if (latestResult.status === 'fulfilled') {
        applyLatestEdition(latestResult.value)
      }
      if (listResult.status === 'fulfilled') {
        setEditionList(listResult.value)
      }
    } finally {
      setEditionLoading(false)
    }
  }, [applyLatestEdition])

  // Render the cached edition immediately so an offline cold boot never
  // flashes the building state while IndexedDB is still opening.
  useEffect(() => {
    let cancelled = false
    void offlineStore.loadLatestEdition().then((cached) => {
      if (cancelled || !cached) {
        return
      }
      latestEditionRef.current = cached
      setEdition((current) => current ?? cached)
    })
    return () => {
      cancelled = true
    }
  }, [offlineStore])

  useEffect(() => {
    if (!isAuthenticated) {
      return
    }
    void loadEditionDirectory()
  }, [isAuthenticated, loadEditionDirectory])

  useEffect(() => {
    if (!editionGenerating) {
      return
    }
    const baselineId = latestEditionRef.current?.id ?? null
    let cancelled = false
    let timer: ReturnType<typeof setTimeout> | null = null

    const poll = async () => {
      try {
        const latest = await apiClient.getLatestEdition()
        if (cancelled) {
          return
        }
        applyLatestEdition(latest)
        const advanced =
          latest.edition !== null && latest.edition.id !== baselineId
        if (advanced || !latest.generating) {
          setEditionGenerating(false)
          return
        }
        timer = setTimeout(() => {
          void poll()
        }, EDITION_POLL_INTERVAL_MS)
      } catch {
        if (!cancelled) {
          timer = setTimeout(() => {
            void poll()
          }, EDITION_POLL_INTERVAL_MS)
        }
      }
    }

    timer = setTimeout(() => {
      void poll()
    }, EDITION_POLL_INTERVAL_MS)
    return () => {
      cancelled = true
      if (timer !== null) {
        clearTimeout(timer)
      }
    }
  }, [applyLatestEdition, editionGenerating])

  const selectEdition = useCallback(async (id: number | null) => {
    selectedEditionIdRef.current = id
    setSelectedEditionId(id)
    if (id === null) {
      const latest = latestEditionRef.current
      if (latest) {
        setEdition(latest)
      }
      return
    }
    if (editionRef.current?.id === id) {
      return
    }
    setEditionLoading(true)
    try {
      const chosen = await apiClient.getEdition(id)
      if (selectedEditionIdRef.current === id) {
        setEdition(chosen)
        editionRef.current = chosen
      }
    } catch (err) {
      setError(describeError(err, 'load the edition'))
    } finally {
      setEditionLoading(false)
    }
  }, [])

  const refreshEdition = useCallback(async () => {
    if (isBrowserOffline()) {
      return
    }
    try {
      await apiClient.refreshEdition()
      setEditionGenerating(true)
    } catch (err) {
      setError(describeError(err, 'refresh the edition'))
    }
  }, [])

  const loadPreviousCoverage = useCallback(
    async (kind: CoverageKind, id: number, refresh = false) => {
      const key = coverageCacheKey(kind, id)
      if (loadingCoverageRef.current.has(key)) {
        return
      }
      if (!refresh && previousCoverageRef.current[key]) {
        return
      }

      loadingCoverageRef.current.add(key)
      setLoadingCoverageKeys((prev) => ({ ...prev, [key]: true }))
      setCoverageErrorsByKey((prev) => {
        if (!(key in prev)) {
          return prev
        }
        const next = { ...prev }
        delete next[key]
        return next
      })

      try {
        if (!refresh) {
          const cached = await offlineStore.loadPreviousCoverage(key)
          if (cached) {
            previousCoverageRef.current = {
              ...previousCoverageRef.current,
              [key]: cached,
            }
            setPreviousCoverageByKey((prev) => ({ ...prev, [key]: cached }))
            return
          }
        }
        const coverage =
          kind === 'cluster'
            ? await apiClient.getClusterPreviousCoverage(id, refresh)
            : await apiClient.getArticlePreviousCoverage(id, refresh)
        previousCoverageRef.current = {
          ...previousCoverageRef.current,
          [key]: coverage,
        }
        setPreviousCoverageByKey((prev) => ({ ...prev, [key]: coverage }))
        void offlineStore.savePreviousCoverage(key, coverage)
      } catch (err) {
        const cached = refresh
          ? null
          : await offlineStore.loadPreviousCoverage(key)
        if (cached) {
          previousCoverageRef.current = {
            ...previousCoverageRef.current,
            [key]: cached,
          }
          setPreviousCoverageByKey((prev) => ({ ...prev, [key]: cached }))
          return
        }
        setCoverageErrorsByKey((prev) => ({
          ...prev,
          [key]: describeError(err, 'load previous coverage'),
        }))
      } finally {
        loadingCoverageRef.current.delete(key)
        setLoadingCoverageKeys((prev) => {
          if (!(key in prev)) {
            return prev
          }
          const next = { ...prev }
          delete next[key]
          return next
        })
      }
    },
    [offlineStore],
  )

  const clearLocalSession = useCallback(async () => {
    sessionGenRef.current += 1
    refreshGenRef.current += 1
    prevPendingRef.current = 0
    try {
      await syncClient.clearLocalData()
    } catch {
      // Best-effort local storage wipe; always continue clearing in-memory state.
    } finally {
      setPendingSyncCount(0)
      setSyncMeta(null)
      setToast(null)
      setItems([])
      setArticles({})
      setSidebar(null)
      latestEditionRef.current = null
      selectedEditionIdRef.current = null
      previousCoverageRef.current = {}
      loadingCoverageRef.current.clear()
      setEdition(null)
      setEditionList([])
      setSelectedEditionId(null)
      setEditionGenerating(false)
      setEditionLoading(false)
      setAiEnabled(false)
      setPreviousCoverageByKey({})
      setLoadingCoverageKeys({})
      setCoverageErrorsByKey({})
    }
  }, [syncClient])

  const applyAuth = useCallback(
    (status: AuthStatus, offerPasskey: boolean) => {
      setAuth(status)
      setError(null)
      setAuthVerified(true)
      void offlineStore.saveAuth(status)
      setOfferPasskeyEnrollment(offerPasskey)
    },
    [offlineStore],
  )

  const setup = useCallback(async (username: string, password: string) => {
    const status = await apiClient.setupOwner(username, password)
    applyAuth(
      status,
      isPasskeySupported() && Boolean(status.passkeys_enabled),
    )
  }, [applyAuth])

  const login = useCallback(
    async (password: string, username?: string): Promise<boolean> => {
      setError(null)
      try {
        const status = await apiClient.login(password, username)
        applyAuth(
          status,
          Boolean(status.authenticated) &&
            status.auth_method !== 'passkey' &&
            isPasskeySupported() &&
            Boolean(status.passkeys_enabled),
        )
        return true
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          return false
        }
        setError(
          err instanceof Error && err.message.length > 0
            ? err.message
            : 'Could not sign in.',
        )
        return false
      }
    },
    [applyAuth],
  )

  const loginWithPasskey = useCallback(async (username?: string) => {
    const challenge = await apiClient.beginPasskeyLogin(username)
    const credential = await startPasskeyLogin(challenge.options)
    const status = await apiClient.finishPasskeyLogin(
      challenge.challenge_id,
      credential,
    )
    applyAuth(status, false)
  }, [applyAuth])

  const registerPasskey = useCallback(
    async (name: string): Promise<PasskeyRecord> => {
      const challenge = await apiClient.beginPasskeyRegistration()
      const credential = await startPasskeyRegistration(challenge.options)
      const result = await apiClient.finishPasskeyRegistration(
        challenge.challenge_id,
        name,
        credential,
      )
      applyAuth(result.auth, false)
      return result.passkey
    },
    [applyAuth],
  )

  const dismissPasskeyPrompt = useCallback(() => {
    setOfferPasskeyEnrollment(false)
  }, [])

  const finishLocalSignOut = useCallback(async (failure: unknown) => {
    try {
      await clearLocalSession()
    } finally {
      setAuth((prev) => {
        const next = prev ? { ...prev, authenticated: false, auth_method: undefined } : { auth_enabled: true, authenticated: false }
        void offlineStore.saveAuth(next).catch(() => {})
        return next
      })
      setOfferPasskeyEnrollment(false)
      setError(failure ? LOCAL_SIGNOUT_WARNING : null)
    }
  }, [clearLocalSession, offlineStore])

  const logout = useCallback(async () => {
    let failure: unknown = null
    try {
      await apiClient.logout()
    } catch (err) {
      failure = err
    } finally {
      await finishLocalSignOut(failure)
    }
  }, [finishLocalSignOut])

  const logoutAll = useCallback(async () => {
    let failure: unknown = null
    try {
      await apiClient.logoutAll()
    } catch (err) {
      failure = err
    } finally {
      await finishLocalSignOut(failure)
    }
  }, [finishLocalSignOut])

  const selectScope = useCallback(
    (nextScope: StreamScope, nextScopeId: number | null = null) => {
      scopeRef.current = nextScope
      filterRef.current = defaultFilterForScope(nextScope)
      setScopeState(nextScope)
      setScopeIdState(nextScopeId)
      setFilterState(defaultFilterForScope(nextScope))
      const leavingSaved = streamQueryRef.current.scope === 'saved' &&
        (nextScope === 'all' || nextScope === 'topic')
      setSortState((prev) =>
        nextScope === 'saved' ? 'chrono' : leavingSaved ? 'ranked' : prev,
      )
    },
    [],
  )

  const setSort = useCallback((nextSort: StreamSort) => {
    setSortState(nextSort)
  }, [])

  const toggleSort = useCallback(() => {
    setSortState((prev) => (prev === 'ranked' ? 'chrono' : 'ranked'))
  }, [])

  const setFilter = useCallback((nextFilter: StreamFilter) => {
    filterRef.current = nextFilter
    setFilterState(nextFilter)
  }, [])

  const toggleFilter = useCallback(() => {
    const nextFilter = filterRef.current === 'unread' ? 'all' : 'unread'
    filterRef.current = nextFilter
    setFilterState(nextFilter)
  }, [])

  const setQuery = useCallback((nextQuery: string) => {
    queryRef.current = nextQuery
    setQueryState(nextQuery)
  }, [])

  const refreshSidebar = useCallback(async () => {
    try {
      const fresh = await apiClient.getSidebar()
      setSidebar(fresh)
      setIsOffline(false)
      void offlineStore.saveSidebar(fresh)
    } catch (err) {
      const cached = await offlineStore.loadSidebar()
      if (cached && !(err instanceof ApiError)) {
        setSidebar(cached)
        setIsOffline(true)
        return
      }
      setError(describeError(err, 'refresh the sidebar'))
    }
  }, [offlineStore])

  const refresh = useCallback(async () => {
    const refreshGen = ++refreshGenRef.current
    const gen = sessionGenRef.current
    // A new stream refresh abandons any in-flight loadMore and drops any
    // previous-scope cursor so infinite scroll cannot fetch with a stale token.
    cursorRef.current = null
    setHasMore(false)
    loadingMoreRef.current = false
    setLoadingMore(false)
    setError(null)
    setLoadMoreError(null)
    const streamQuery: StreamQuery = {
      scope,
      id: scopeId ?? undefined,
      sort,
      filter,
      q: query || undefined,
    }
    const cacheKey = streamCacheKey(streamQuery)
    const isFrontpage = scope === 'frontpage'

    if (isBrowserOffline()) {
      await hydrateFromLocalCorpus(streamQuery, { replaceItems: true })
      if (refreshGen !== refreshGenRef.current || gen !== sessionGenRef.current) {
        return
      }
      setIsOffline(true)
      cursorRef.current = null
      setHasMore(false)
      setLoading(false)
      return
    }

    // Hydrate instantly from the local IndexedDB corpus before hitting the network
    // so switching scopes, sorts, or cold-booting renders without a spinner.
    const hydratedLocally = await hydrateFromLocalCorpus(streamQuery, {
      replaceItems: true,
    })
    if (refreshGen !== refreshGenRef.current || gen !== sessionGenRef.current) {
      return
    }
    if (!hydratedLocally) {
      setLoading(true)
    }

    const [sidebarResult, streamResult, editionResult] = await Promise.allSettled([
      apiClient.getSidebar(),
      isFrontpage ? Promise.resolve(null) : apiClient.getStream(streamQuery),
      isFrontpage ? apiClient.getLatestEdition() : Promise.resolve(null),
    ])
    if (refreshGen !== refreshGenRef.current || gen !== sessionGenRef.current) {
      return
    }
    const queued = await offlineStore.listMutations()
    if (refreshGen !== refreshGenRef.current || gen !== sessionGenRef.current) {
      return
    }
    if (sidebarResult.status === 'fulfilled') {
      setSidebar(applyQueuedMutationsToSidebar(sidebarResult.value, queued))
      void offlineStore.saveSidebar(sidebarResult.value)
    }
    if (editionResult.status === 'fulfilled' && editionResult.value !== null) {
      applyLatestEdition(editionResult.value)
    }
    if (streamResult.status === 'fulfilled' && streamResult.value !== null) {
      const reconciled = applyQueuedMutationsToItems(streamResult.value.items, queued)
      itemsRef.current = reconciled
      setItems(reconciled)
      cursorRef.current = streamResult.value.next_cursor ?? null
      setHasMore(streamResult.value.has_more)
      setIsOffline(false)
      void offlineStore.saveStream(cacheKey, streamResult.value)
    }
    const failure =
      streamResult.status === 'rejected'
        ? streamResult.reason
        : sidebarResult.status === 'rejected'
          ? sidebarResult.reason
          : null
    if (failure !== null) {
      if (!(failure instanceof ApiError)) {
        const servedFromCache =
          hydratedLocally ||
          (await hydrateFromLocalCorpus(streamQuery, { replaceItems: true }))
        if (refreshGen !== refreshGenRef.current || gen !== sessionGenRef.current) {
          return
        }
        if (servedFromCache) {
          cursorRef.current = null
          setHasMore(false)
          setIsOffline(true)
          setLoading(false)
          return
        }
      }
      setError(describeError(failure, 'load the stream'))
    }
    setLoading(false)
  }, [
    scope,
    scopeId,
    sort,
    filter,
    query,
    offlineStore,
    hydrateFromLocalCorpus,
    applyLatestEdition,
  ])

  refreshRef.current = refresh

  const syncNow = useCallback(async () => {
    const sessionGen = sessionGenRef.current
    await syncClient.syncNow()
    if (
      sessionGen !== sessionGenRef.current ||
      syncClient.getStatus().authExpired
    ) {
      return
    }
    if (!isBrowserOffline()) {
      setIsOffline(false)
      await refresh()
    }
  }, [syncClient, refresh])

  useEffect(() => {
    if (typeof window === 'undefined') return
    const handleOffline = () => {
      setIsOffline(true)
    }
    const handleOnline = () => {
      setIsOffline(false)
    }
    window.addEventListener('offline', handleOffline)
    window.addEventListener('online', handleOnline)
    return () => {
      window.removeEventListener('offline', handleOffline)
      window.removeEventListener('online', handleOnline)
    }
  }, [])

  useEffect(() => {
    setLoadMoreError(null)
  }, [scope, scopeId, sort, filter, query])

  const loadMore = useCallback(async () => {
    const cursor = cursorRef.current
    if (scope === 'frontpage' || !cursor || !hasMore || loadingMoreRef.current) {
      return
    }
    if (isBrowserOffline()) {
      setIsOffline(true)
      return
    }
    const sessionGen = sessionGenRef.current
    const refreshGen = refreshGenRef.current
    const isStale = () =>
      sessionGen !== sessionGenRef.current || refreshGen !== refreshGenRef.current
    loadingMoreRef.current = true
    setLoadingMore(true)
    setLoadMoreError(null)
    setError(null)
    try {
      const page = await apiClient.getStream({
        scope,
        id: scopeId ?? undefined,
        sort,
        filter,
        q: query || undefined,
        cursor,
      })
      if (isStale()) {
        return
      }
      const queued = await offlineStore.listMutations()
      if (isStale()) {
        return
      }
      const incoming = applyQueuedMutationsToItems(page.items, queued)
      setItems((prev) => {
        const seen = new Set(prev.map((item) => `${item.kind}:${item.id}`))
        const unique = incoming.filter(
          (item) => !seen.has(`${item.kind}:${item.id}`),
        )
        return unique.length === 0 ? prev : [...prev, ...unique]
      })
      cursorRef.current = page.next_cursor ?? null
      setHasMore(page.has_more)
    } catch (err) {
      if (isStale()) {
        return
      }
      const message = describeError(err, 'load more items')
      setLoadMoreError(message)
      setError(message)
    } finally {
      if (!isStale()) {
        loadingMoreRef.current = false
        setLoadingMore(false)
      }
    }
  }, [scope, scopeId, sort, filter, query, hasMore, offlineStore])

  const prefetchArticles = useCallback(async (fromIndex: number, count = 3) => {
    if (isBrowserOffline()) {
      return
    }
    const targets = itemsRef.current.slice(fromIndex, fromIndex + count)
    const cachedIds = new Set(Object.keys(articlesRef.current).map(Number))
    const ids: number[] = []
    for (const item of targets) {
      const candidates =
        item.kind === 'cluster' ? item.articles.map((article) => article.id) : [item.id]
      for (const id of candidates) {
        if (cachedIds.has(id) || ids.includes(id)) {
          continue
        }
        ids.push(id)
      }
    }
    if (ids.length === 0) {
      return
    }
    const results = await Promise.allSettled(ids.map((id) => apiClient.getArticle(id)))
    const loaded: Article[] = []
    setArticles((prev) => {
      let next = prev
      for (const result of results) {
        if (result.status !== 'fulfilled') {
          continue
        }
        loaded.push(result.value)
        if (next === prev) {
          next = { ...prev }
        }
        next[result.value.id] = result.value
      }
      return next
    })
    if (loaded.length > 0) {
      void offlineStore.saveArticles(loaded)
    }
  }, [offlineStore])

  const getCachedArticle = useCallback(
    (articleId: number): Article | undefined => articles[articleId],
    [articles],
  )

  const loadArticle = useCallback(
    async (articleId: number): Promise<void> => {
      if (articlesRef.current[articleId]) {
        return
      }
      setError(null)
      if (isBrowserOffline()) {
        const [cached, queued] = await Promise.all([
          offlineStore.loadArticle(articleId),
          offlineStore.listMutations(),
        ])
        if (cached) {
          const reconciled = applyQueuedMutationsToArticle(cached, queued)
          setArticles((prev) =>
            prev[reconciled.id] ? prev : { ...prev, [reconciled.id]: reconciled },
          )
          return
        }
      }
      try {
        const article = await apiClient.getArticle(articleId)
        setArticles((prev) =>
          prev[article.id] ? prev : { ...prev, [article.id]: article },
        )
        void offlineStore.saveArticles([article])
      } catch (err) {
        const [cached, queued] = await Promise.all([
          offlineStore.loadArticle(articleId),
          offlineStore.listMutations(),
        ])
        if (cached && !(err instanceof ApiError)) {
          const reconciled = applyQueuedMutationsToArticle(cached, queued)
          setArticles((prev) =>
            prev[reconciled.id] ? prev : { ...prev, [reconciled.id]: reconciled },
          )
          setIsOffline(true)
          return
        }
        setError(describeError(err, 'load the article'))
      }
    },
    [offlineStore],
  )

  const applyFeedbackState = useCallback(
    (
      targetType: 'article' | 'cluster' | 'topic',
      targetId: number,
      value: -1 | 0 | 1,
      isDimmed: boolean,
    ) => {
      if (targetType === 'cluster') {
        setItems((prev) =>
          prev.map((item) =>
            item.kind === 'cluster' && item.id === targetId
              ? withFeedback(item, value, isDimmed)
              : item,
          ),
        )
        return
      }
      if (targetType === 'article') {
        setArticles((prev) => {
          const article = prev[targetId]
          if (!article) {
            return prev
          }
          return { ...prev, [targetId]: withFeedback(article, value, isDimmed) }
        })
        setItems((prev) =>
          prev.map((item) => {
            if (item.kind === 'article' && item.id === targetId) {
              return withFeedback(item, value, isDimmed)
            }
            if (!item.articles.some((article) => article.id === targetId)) {
              return item
            }
            return {
              ...item,
              articles: item.articles.map((article) =>
                article.id === targetId
                  ? withFeedback(article, value, isDimmed)
                  : article,
              ),
            }
          }),
        )
        return
      }
      setSidebar((prev) =>
        prev
          ? {
              ...prev,
              topics: prev.topics.map((topic) =>
                topic.id === targetId
                  ? withFeedback(topic, value, isDimmed)
                  : topic,
              ),
            }
          : prev,
      )
    },
    [],
  )

  const setFeedback = useCallback(
    async (
      targetType: 'article' | 'cluster' | 'topic',
      targetId: number,
      value: -1 | 0 | 1,
    ) => {
      const snapshot = captureSnapshot()
      setError(null)
      applyFeedbackState(targetType, targetId, value, value === -1)
      if (isBrowserOffline()) {
        setIsOffline(true)
        await queueOfflineMutation({
          kind: 'feedback',
          targetType,
          targetId,
          value,
        })
        return
      }
      try {
        const response = await apiClient.setFeedback(targetType, targetId, value)
        applyFeedbackState(
          response.target_type,
          response.target_id,
          response.value,
          response.is_dimmed,
        )
      } catch (err) {
        restoreSnapshot(snapshot)
        setError(describeError(err, 'update feedback'))
      }
    },
    [applyFeedbackState, captureSnapshot, queueOfflineMutation, restoreSnapshot],
  )

  const reconcileArticleRead = useCallback(
    (articleId: number, result: ReadStateResult) => {
      const isRead = result.is_read
      const affected = result.affected_article_ids
      setArticles((prev) => {
        let next = applyArticlesRead(prev, [articleId], isRead)
        if (affected && affected.length > 0) {
          next = applyArticlesRead(next, affected, isRead)
        }
        return next
      })
      setItems((prev) =>
        prev.map((item) => {
          const direct = item.kind === 'article' && item.id === articleId
          const member = item.articles.some((article) => article.id === articleId)
          if (!direct && !member) {
            return item
          }
          const articlesNext = item.articles.map((article) =>
            article.id === articleId || affected?.includes(article.id)
              ? { ...article, is_read: isRead }
              : article,
          )
          const itemRead = direct
            ? isRead
            : articlesNext.length > 0 && articlesNext.every((article) => article.is_read)
          return { ...item, is_read: itemRead, articles: articlesNext }
        }),
      )
    },
    [],
  )

  const toggleArticleRead = useCallback(
    async (articleId: number, isRead?: boolean) => {
      const snapshot = captureSnapshot()
      const directItem = itemsRef.current.find(
        (item) => item.kind === 'article' && item.id === articleId,
      )
      const clusterItem = directItem
        ? undefined
        : itemsRef.current.find(
            (item) =>
              item.kind === 'cluster' &&
              item.articles.some((article) => article.id === articleId),
          )
      const cached = articlesRef.current[articleId]
      if (!directItem && !clusterItem && !cached) {
        return
      }
      const memberArticle = clusterItem?.articles.find(
        (article) => article.id === articleId,
      )
      const currentRead =
        directItem?.is_read ?? memberArticle?.is_read ?? cached?.is_read ?? false
      const nextRead = isRead ?? !currentRead
      if (currentRead === nextRead) {
        return
      }
      setError(null)
      setArticles((prev) => applyArticlesRead(prev, [articleId], nextRead))
      if (directItem) {
        setItems((prev) =>
          prev.map((item) =>
            item.kind === 'article' && item.id === articleId
              ? withItemRead(item, nextRead)
              : item,
          ),
        )
        setSidebar((prev) =>
          directItem.is_read === nextRead
            ? prev
            : adjustSidebarReadCounts(prev, directItem, nextRead),
        )
      } else if (clusterItem) {
        setItems((prev) =>
          prev.map((item) => {
            if (item.kind !== 'cluster' || item.id !== clusterItem.id) {
              return item
            }
            const members = item.articles.map((article) =>
              article.id === articleId
                ? { ...article, is_read: nextRead }
                : article,
            )
            const clusterRead =
              members.length > 0 && members.every((article) => article.is_read)
            return { ...item, is_read: clusterRead, articles: members }
          }),
        )
        setSidebar((prev) => {
          if (clusterItem.is_read === nextRead) {
            return prev
          }
          const updatedMembers = clusterItem.articles.map((article) =>
            article.id === articleId
              ? { ...article, is_read: nextRead }
              : article,
          )
          const clusterRead =
            updatedMembers.length > 0 &&
            updatedMembers.every((article) => article.is_read)
          if (clusterRead !== clusterItem.is_read) {
            return adjustSidebarReadCounts(
              prev,
              clusterItem,
              clusterRead,
              memberArticle?.feed_id,
              clusterRead ? undefined : (memberArticle?.is_saved ? 1 : 0),
            )
          }
          return memberArticle?.is_saved
            ? adjustSavedCounts(prev, nextRead ? -1 : 1, 0)
            : prev
        })
      }
      if (isBrowserOffline()) {
        setIsOffline(true)
        await queueOfflineMutation({
          kind: 'article_read',
          articleId,
          isRead: nextRead,
        })
        return
      }
      try {
        reconcileArticleRead(articleId, await apiClient.setArticleRead(articleId, nextRead))
      } catch (err) {
        restoreSnapshot(snapshot)
        setError(describeError(err, 'update read state'))
      }
    },
    [captureSnapshot, queueOfflineMutation, reconcileArticleRead, restoreSnapshot],
  )

  const toggleClusterRead = useCallback(
    async (clusterId: number, opts?: { item?: StreamItem; isRead?: boolean }) => {
      const snapshot = captureSnapshot()
      const target =
        opts?.item && opts.item.kind === 'cluster' && opts.item.id === clusterId
          ? opts.item
          : itemsRef.current.find(
              (item) => item.kind === 'cluster' && item.id === clusterId,
            )
      if (!target) {
        return
      }
      const nextRead = opts?.isRead ?? !target.is_read
      if (nextRead === target.is_read) {
        return
      }
      setError(null)
      const memberIds = target.articles.map((article) => article.id)
      setItems((prev) =>
        prev.map((item) =>
          item.kind === 'cluster' && item.id === clusterId
            ? withItemRead(item, nextRead)
            : item,
        ),
      )
      setArticles((prev) => applyArticlesRead(prev, memberIds, nextRead))
      setSidebar((prev) => adjustSidebarReadCounts(prev, target, nextRead))
      if (isBrowserOffline()) {
        setIsOffline(true)
        await queueOfflineMutation({
          kind: 'cluster_read',
          clusterId,
          isRead: nextRead,
        })
        return
      }
      try {
        const result = await apiClient.setClusterRead(clusterId, nextRead)
        if (result.is_read !== nextRead) {
          setItems((prev) =>
            prev.map((item) =>
              item.kind === 'cluster' && item.id === clusterId
                ? withItemRead(item, result.is_read)
                : item,
            ),
          )
          setArticles((prev) =>
            applyArticlesRead(
              prev,
              result.affected_article_ids ?? memberIds,
              result.is_read,
            ),
          )
        }
      } catch (err) {
        restoreSnapshot(snapshot)
        setError(describeError(err, 'update read state'))
      }
    },
    [captureSnapshot, queueOfflineMutation, restoreSnapshot],
  )

  const toggleSave = useCallback(
    async (articleId: number, isSaved?: boolean) => {
      const snapshot = captureSnapshot()
      const cached = articlesRef.current[articleId]
      const directItem = itemsRef.current.find(
        (item) => item.kind === 'article' && item.id === articleId,
      )
      const clusterMember = itemsRef.current
        .find(
          (item) =>
            item.kind === 'cluster' &&
            item.articles.some((article) => article.id === articleId),
        )
        ?.articles.find((article) => article.id === articleId)
      const current =
        cached?.is_saved ?? directItem?.is_saved ?? clusterMember?.is_saved
      const nextSaved = isSaved ?? !(current ?? false)
      const articleIsRead =
        cached?.is_read ?? directItem?.is_read ?? clusterMember?.is_read ?? false
      const feedKind = cached?.feed_kind ?? directItem?.feed_kind
      const removingManual = feedKind === 'manual' && !nextSaved
      setError(null)
      setArticles((prev) => applyArticlesSaved(prev, [articleId], nextSaved))
      setItems((prev) => prev
        .map((item) => withArticleSaved(item, articleId, nextSaved))
        .filter((item) =>
          !(removingManual && item.kind === 'article' && item.id === articleId)))
      if (removingManual) {
        setArticles((prev) => {
          const next = { ...prev }
          delete next[articleId]
          return next
        })
      }
      const totalDelta = nextSaved ? 1 : -1
      const nextSidebar =
        current !== undefined && current !== nextSaved
          ? adjustSavedCounts(
              sidebarRef.current,
              articleIsRead ? 0 : totalDelta,
              totalDelta,
            )
          : null
      if (nextSidebar) {
        setSidebar(nextSidebar)
      }
      if (isBrowserOffline()) {
        setIsOffline(true)
        await queueOfflineMutation({
          kind: 'article_save',
          articleId,
          isSaved: nextSaved,
        })
        return
      }
      try {
        const result = await apiClient.setArticleSaved(articleId, nextSaved)
        const resultId = result.article_id ?? articleId
        setArticles((prev) =>
          applyArticlesSaved(prev, [resultId], result.is_saved),
        )
        setItems((prev) =>
          prev.map((item) =>
            withArticleSaved(item, resultId, result.is_saved),
          ),
        )
        if (!result.is_saved && current === true) {
          if (removingManual) {
            await offlineStore.removeArticle(resultId)
          } else if (cached) {
            await offlineStore.saveArticles([
              { ...cached, is_saved: false, saved_at: null },
            ])
          }
          if (nextSidebar) {
            await offlineStore.saveSidebar(nextSidebar)
          }
        }
        await offlineStore.removeMutation(`article_save:${resultId}`)
      } catch (err) {
        restoreSnapshot(snapshot)
        setError(describeError(err, 'save article'))
      }
    },
    [captureSnapshot, offlineStore, queueOfflineMutation, restoreSnapshot],
  )

  const saveUrl = useCallback(
    async (input: SaveUrlInput): Promise<SaveUrlResult> => {
      const result = await apiClient.saveUrl(input)
      const article = result.article
      const prior = articlesRef.current[article.id]
      const wasUnread = Boolean(prior?.is_saved && !prior.is_read)
      const isUnread = Boolean(article.is_saved && !article.is_read)
      const countDelta = Number(isUnread) - Number(wasUnread)
      const totalDelta =
        Number(article.is_saved) - Number(prior?.is_saved ?? false)
      const item = articleToStreamItem(article, Date.now())
      setArticles((prev) => ({ ...prev, [article.id]: article }))
      const savedScope = scopeRef.current === 'saved'
      const blankQuery = queryRef.current.trim() === ''
      const visibleInFilter = filterRef.current === 'all' ||
        (article.is_saved && !article.is_read)
      setItems((prev) => savedScope
        ? visibleInFilter && blankQuery
          ? [item, ...prev.filter((e) => !(e.kind === 'article' && e.id === article.id))]
          : prev
        : prev.map((e) => (e.kind === 'article' && e.id === article.id ? item : e)))
      setSidebar((prev) => adjustSavedCounts(prev, countDelta, totalDelta))
      void offlineStore.saveArticles([article])
      if (!isBrowserOffline()) {
        void refreshSidebar()
      }
      void syncClient.syncNow()
      return result
    },
    [offlineStore, refreshSidebar, syncClient],
  )
  const updateSavedMeta = useCallback(
    async (articleId: number, patch: UpdateSavedInput): Promise<Article> => {
      const article = await apiClient.updateSaved(articleId, patch)
      setArticles((prev) => ({ ...prev, [article.id]: article }))
      setItems((prev) => prev.map((item) => item.kind === 'article' && item.id === article.id
        ? { ...item, headline: article.title, note: article.note }
        : item))
      void offlineStore.saveArticles([article])
      return article
    },
    [offlineStore],
  )
  const refetchSaved = useCallback(
    async (articleId: number): Promise<Article> => {
      const article = await apiClient.refetchSaved(articleId)
      setArticles((prev) => ({ ...prev, [article.id]: article }))
      setItems((prev) =>
        prev.map((item) =>
          item.kind === 'article' && item.id === article.id
            ? {
                ...item,
                headline: article.title,
                snippet: article.snippet,
                image_url: article.image_url,
                extraction_status: article.extraction_status,
                feed_title: article.feed_title,
              }
            : item,
        ),
      )
      void offlineStore.saveArticles([article])
      return article
    },
    [offlineStore],
  )
  const deleteSaved = useCallback(
    async (articleId: number): Promise<void> => {
      const cached = articlesRef.current[articleId]
      const direct = itemsRef.current.find((i) => i.kind === 'article' && i.id === articleId)
      const wasUnread = cached ? cached.is_saved && !cached.is_read
        : Boolean(direct?.is_saved && !direct.is_read)
      const feedKind = cached?.feed_kind ?? direct?.feed_kind
      const applyLocalState = (): SidebarData | null => {
        setArticles((prev) => {
          const article = prev[articleId]
          if (!article) return prev
          const next = { ...prev }
          if (article.feed_kind === 'manual') delete next[articleId]
          else next[articleId] = { ...article, is_saved: false, saved_at: null }
          return next
        })
        setItems((prev) => prev
          .filter((item) => !(scope === 'saved' && item.kind === 'article' && item.id === articleId))
          .map((item) => withArticleSaved(item, articleId, false)))
        const nextSidebar = adjustSavedCounts(
          sidebarRef.current,
          wasUnread ? -1 : 0,
          -1,
        )
        setSidebar(nextSidebar)
        return nextSidebar
      }
      const persistLocalState = async (): Promise<void> => {
        if (feedKind === 'manual') {
          await offlineStore.removeArticle(articleId)
        } else if (cached) {
          await offlineStore.saveArticles([
            { ...cached, is_saved: false, saved_at: null },
          ])
        }
      }
      if (isBrowserOffline()) {
        setIsOffline(true)
        applyLocalState()
        await queueOfflineMutation({
          kind: 'article_save',
          articleId,
          isSaved: false,
        })
        return
      }
      await apiClient.deleteSaved(articleId)
      const nextSidebar = applyLocalState()
      await persistLocalState()
      if (nextSidebar) {
        await offlineStore.saveSidebar(nextSidebar)
      }
      await offlineStore.removeMutation(`article_save:${articleId}`)
    },
    [offlineStore, queueOfflineMutation, scope],
  )

  const restoreMarkSnapshotState = useCallback((snapshot: MarkAllSnapshot) => {
    const itemFlags = new Map(
      snapshot.items.map((entry) => [`${entry.kind}:${entry.id}`, entry.is_read]),
    )
    const articleFlags = new Map(
      snapshot.articles.map((entry) => [entry.id, entry.is_read]),
    )
    setItems((prev) =>
      prev.map((item) => {
        const flag = itemFlags.get(`${item.kind}:${item.id}`)
        return flag === undefined ? item : withItemRead(item, flag)
      }),
    )
    setArticles((prev) => {
      let next = prev
      for (const [id, flag] of articleFlags) {
        const article = next[id]
        if (!article || article.is_read === flag) {
          continue
        }
        if (next === prev) {
          next = { ...prev }
        }
        next[id] = { ...article, is_read: flag }
      }
      return next
    })
    if (snapshot.sidebar) {
      setSidebar(snapshot.sidebar)
    }
  }, [])

  const captureMarkSnapshot = useCallback(
    (): MarkAllSnapshot => ({
      items: itemsRef.current.map((item) => ({
        kind: item.kind,
        id: item.id,
        is_read: item.is_read,
      })),
      articles: Object.values(articlesRef.current).map((article) => ({
        id: article.id,
        is_read: article.is_read,
      })),
      sidebar: sidebarRef.current,
    }),
    [],
  )

  const finishUndoMarkAll = useCallback((): void => {
    markAllSnapshotRef.current = null
    undoIdsRef.current = []
    setUndoIds([])
    setToast(null)
  }, [])

  const undoMarkAllRead = useCallback(async () => {
    const ids = undoIdsRef.current
    const offlineKey = offlineMarkAllKeyRef.current
    const snapshot = markAllSnapshotRef.current
    if (ids.length === 0 && !offlineKey) {
      return
    }
    setError(null)

    if (offlineKey) {
      const pending = await offlineStore.listMutations()
      if (pending.some((m) => m.key === offlineKey)) {
        await offlineStore.removeMutation(offlineKey)
        const remaining = await offlineStore.listMutations()
        setPendingSyncCount(remaining.length)
        prevPendingRef.current = remaining.length
        if (snapshot) {
          restoreMarkSnapshotState(snapshot)
        }
        offlineMarkAllKeyRef.current = null
        finishUndoMarkAll()
        return
      }
      offlineMarkAllKeyRef.current = null
    }

    if (isBrowserOffline()) {
      const pending = await offlineStore.listMutations()
      const idSet = new Set(ids)
      const queued = pending.filter(
        (mutation) =>
          mutation.kind === 'article_read' &&
          mutation.isRead &&
          idSet.has(mutation.articleId),
      )
      if (queued.length > 0) {
        await Promise.all(
          queued.map((mutation) => offlineStore.removeMutation(mutation.key)),
        )
        const remaining = await offlineStore.listMutations()
        setPendingSyncCount(remaining.length)
        prevPendingRef.current = remaining.length
        if (snapshot) {
          restoreMarkSnapshotState(snapshot)
        }
        finishUndoMarkAll()
        return
      }
    }

    try {
      await apiClient.setArticlesRead(ids, false)
      if (snapshot) {
        restoreMarkSnapshotState(snapshot)
      }
      finishUndoMarkAll()
      await refreshSidebar()
    } catch (err) {
      setError(describeError(err, 'undo mark all as read'))
    }
  }, [finishUndoMarkAll, offlineStore, refreshSidebar, restoreMarkSnapshotState])

  const markLoadedRead = useCallback(async () => {
    const snapshotSidebar = sidebarRef.current
    const snapshotItems = itemsRef.current
    const snapshotArticles = articlesRef.current
    const wasUnread = snapshotItems.filter((item) => !item.is_read)
    const loadedArticleIds = [
      ...new Set(
        snapshotItems.flatMap((item) =>
          (item.kind === 'cluster' ? item.articles : [item])
            .filter((article) => !article.is_read)
            .map((article) => article.id),
        ),
      ),
    ]
    if (loadedArticleIds.length === 0) {
      setToast({ message: 'No loaded unread items' })
      return
    }

    const markSnapshot = captureMarkSnapshot()
    setError(null)
    let nextSidebar = snapshotSidebar
    for (const item of wasUnread) {
      nextSidebar = adjustSidebarReadCounts(nextSidebar, item, true)
    }
    setItems(snapshotItems.map((item) => withItemRead(item, true)))
    setArticles((prev) => applyArticlesRead(prev, loadedArticleIds, true))
    setSidebar(nextSidebar)
    offlineMarkAllKeyRef.current = null
    markAllSnapshotRef.current = markSnapshot
    undoIdsRef.current = loadedArticleIds
    setUndoIds(loadedArticleIds)
    const markedLabel = `Marked ${wasUnread.length} loaded ${wasUnread.length === 1 ? 'item' : 'items'} read`

    if (isBrowserOffline()) {
      setIsOffline(true)
      for (const articleId of loadedArticleIds) {
        await queueOfflineMutation({
          kind: 'article_read',
          articleId,
          isRead: true,
        })
      }
      setToast({ message: `${markedLabel} (will sync when online)`, undo: undoMarkAllRead })
      return
    }

    try {
      await apiClient.setArticlesRead(loadedArticleIds, true)
      setToast({ message: markedLabel, undo: undoMarkAllRead })
      await refreshSidebar()
    } catch (err) {
      restoreSnapshot({
        items: snapshotItems,
        articles: snapshotArticles,
        sidebar: snapshotSidebar,
      })
      markAllSnapshotRef.current = null
      undoIdsRef.current = []
      setUndoIds([])
      setError(describeError(err, 'mark loaded items read'))
    }
  }, [
    captureMarkSnapshot,
    queueOfflineMutation,
    refreshSidebar,
    restoreSnapshot,
    undoMarkAllRead,
  ])

  const markAllRead = useCallback(async () => {
    if (scope === 'saved') {
      return
    }
    const snapshotSidebar = sidebarRef.current
    const snapshotItems = itemsRef.current
    const snapshotArticles = articlesRef.current
    const wasUnread = snapshotItems.filter((item) => !item.is_read)
    const markSnapshot = captureMarkSnapshot()
    setError(null)
    setItems(snapshotItems.map((item) => withItemRead(item, true)))
    setArticles((prev) =>
      applyArticlesRead(
        prev,
        Object.values(prev).map((article) => article.id),
        true,
      ),
    )
    setSidebar(zeroScopeUnread(snapshotSidebar, scope, scopeId))
    setUnreadBeforeMarkAll(snapshotSidebar?.all_unread ?? wasUnread.length)
    const beforeTimestamp = new Date().toISOString()

    if (isBrowserOffline()) {
      const affectedIds: number[] = []
      const seen = new Set<number>()
      for (const item of wasUnread) {
        if (item.kind === 'cluster') {
          for (const member of item.articles) {
            if (!member.is_read && !seen.has(member.id)) {
              seen.add(member.id)
              affectedIds.push(member.id)
            }
          }
        } else if (!seen.has(item.id)) {
          seen.add(item.id)
          affectedIds.push(item.id)
        }
      }
      setIsOffline(true)
      // Offline replay intentionally keeps beforeTimestamp so articles
      // published while offline are not wiped out on reconnect.
      const record = await queueOfflineMutation({
        kind: 'mark_all_read',
        scope,
        scopeId,
        beforeTimestamp,
        articleIds: affectedIds,
      })
      offlineMarkAllKeyRef.current = record.key
      markAllSnapshotRef.current = markSnapshot
      undoIdsRef.current = affectedIds
      setUndoIds(affectedIds)
      const markedCount = wasUnread.length
      setToast({
        message: `Marked ${markedCount} ${markedCount === 1 ? 'article' : 'articles'} read (will sync when online)`,
        undo: undoMarkAllRead,
      })
      return
    }

    try {
      const result = await apiClient.markAllRead({
        scope,
        id: scopeId,
        before_timestamp: beforeTimestamp,
        all: true,
      })
      const affected = Array.isArray(result.affected_article_ids)
        ? result.affected_article_ids
        : []
      offlineMarkAllKeyRef.current = null
      if (affected.length === 0) {
        markAllSnapshotRef.current = null
        undoIdsRef.current = []
        setUndoIds([])
        setToast({ message: 'No unread articles to mark read' })
      } else {
        markAllSnapshotRef.current = markSnapshot
        undoIdsRef.current = affected
        setUndoIds(affected)
        setToast({
          message: `Marked ${affected.length} ${
            affected.length === 1 ? 'article' : 'articles'
          } read`,
          undo: undoMarkAllRead,
        })
      }
      await refreshSidebar()
    } catch (err) {
      restoreSnapshot({
        items: snapshotItems,
        articles: snapshotArticles,
        sidebar: snapshotSidebar,
      })
      setError(describeError(err, 'mark all as read'))
    }
  }, [
    scope,
    scopeId,
    captureMarkSnapshot,
    queueOfflineMutation,
    refreshSidebar,
    restoreSnapshot,
    undoMarkAllRead,
  ])

  const markTopicRead = useCallback(
    async (topicId: number) => {
      const topic = sidebarRef.current?.topics.find(
        (entry) => entry.id === topicId,
      )
      const topicName = topic?.name ?? 'topic'
      const snapshotSidebar = sidebarRef.current
      const snapshotEdition = editionRef.current
      const beforeTimestamp = new Date().toISOString()
      setError(null)
      setSidebar((prev) =>
        prev
          ? {
              ...prev,
              topics: prev.topics.map((entry) =>
                entry.id === topicId
                  ? { ...entry, unread_count: 0 }
                  : entry,
              ),
            }
          : prev,
      )
      setEdition((prev) =>
        prev
          ? {
              ...prev,
              topic_briefs: prev.topic_briefs.map((brief) =>
                brief.topic_id === topicId
                  ? { ...brief, unread_count: 0 }
                  : brief,
              ),
            }
          : prev,
      )

      if (isBrowserOffline()) {
        setIsOffline(true)
        await queueOfflineMutation({
          kind: 'mark_all_read',
          scope: 'topic',
          scopeId: topicId,
          beforeTimestamp,
          articleIds: [],
        })
        setToast({
          message: `Marked ${topicName} read (will sync when online)`,
        })
        return
      }

      try {
        await apiClient.markAllRead({
          scope: 'topic',
          id: topicId,
          before_timestamp: beforeTimestamp,
        })
        setToast({ message: `Marked ${topicName} read` })
        await refreshSidebar()
      } catch (err) {
        if (snapshotSidebar) {
          setSidebar(snapshotSidebar)
        }
        if (snapshotEdition) {
          setEdition(snapshotEdition)
        }
        setError(describeError(err, 'mark topic read'))
      }
    },
    [queueOfflineMutation, refreshSidebar],
  )

  return {
    auth,
    authLoading,
    authVerified,
    offerPasskeyEnrollment,
    refreshAuth,
    setup,
    login,
    loginWithPasskey,
    registerPasskey,
    dismissPasskeyPrompt,
    logout,
    logoutAll,

    scope,
    scopeId,
    sort,
    filter,
    query,
    selectScope,
    setSort,
    toggleSort,
    setFilter,
    toggleFilter,
    setQuery,

    sidebar,
    items,
    articles,
    loading,
    loadingMore,
    loadMoreError,
    hasMore,
    error,
    clearError,
    refresh,
    refreshSidebar,
    loadMore,
    prefetchArticles,
    getCachedArticle,
    loadArticle,

    edition,
    editionList,
    selectedEditionId,
    editionLoading,
    editionGenerating,
    aiEnabled,
    selectEdition,
    refreshEdition,
    previousCoverageByKey,
    loadingCoverageKeys,
    coverageErrorsByKey,
    loadPreviousCoverage,

    toggleArticleRead,
    toggleClusterRead,
    toggleSave,
    saveUrl,
    updateSavedMeta,
    refetchSaved,
    deleteSaved,
    setFeedback,
    markAllRead,
    markLoadedRead,
    markTopicRead,
    undoMarkAllRead,
    canUndoMarkAll: undoIds.length > 0,
    unreadBeforeMarkAll,

    toast,
    showToast,
    dismissToast,

    isOffline,
    pendingSyncCount,
    syncing,
    syncPhase,
    syncMeta,
    refreshIgnoreRules: async () => {
      previousCoverageRef.current = {}
      setPreviousCoverageByKey({})
      await syncNow()
    },
    syncNow,
  }
}
