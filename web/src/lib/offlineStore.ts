import type { StreamQuery } from '../api/client'
import type {
  Article,
  AuthStatus,
  Edition,
  PreviousCoverage,
  SidebarData,
  StreamPage,
  StreamScope,
  SyncCluster,
  SyncMeta,
  SyncSnapshot,
} from '../api/types'

export type OfflineMutation =
  | {
      key: string
      kind: 'article_read'
      articleId: number
      isRead: boolean
      updatedAt: number
    }
  | {
      key: string
      kind: 'cluster_read'
      clusterId: number
      isRead: boolean
      updatedAt: number
    }
  | {
      key: string
      kind: 'article_save'
      articleId: number
      isSaved: boolean
      updatedAt: number
    }
  | {
      key: string
      kind: 'feedback'
      targetType: 'article' | 'cluster' | 'topic'
      targetId: number
      value: -1 | 0 | 1
      updatedAt: number
    }
  | {
      key: string
      kind: 'mark_all_read'
      scope: StreamScope
      scopeId: number | null
      beforeTimestamp: string
      articleIds: number[]
      updatedAt: number
    }

export type OfflineMutationInput =
  | { kind: 'article_read'; articleId: number; isRead: boolean }
  | { kind: 'cluster_read'; clusterId: number; isRead: boolean }
  | { kind: 'article_save'; articleId: number; isSaved: boolean }
  | {
      kind: 'feedback'
      targetType: 'article' | 'cluster' | 'topic'
      targetId: number
      value: -1 | 0 | 1
    }
  | {
      kind: 'mark_all_read'
      scope: StreamScope
      scopeId: number | null
      beforeTimestamp: string
      articleIds: number[]
    }

export interface LocalCorpus {
  sidebar: SidebarData | null
  clusters: SyncCluster[]
  articles: Article[]
  syncMeta: SyncMeta | null
  outbox: OfflineMutation[]
}

export interface OfflineStore {
  saveAuth(auth: AuthStatus): Promise<void>
  loadAuth(): Promise<AuthStatus | null>
  saveSidebar(sidebar: SidebarData): Promise<void>
  loadSidebar(): Promise<SidebarData | null>
  saveStream(key: string, page: StreamPage): Promise<void>
  loadStream(key: string): Promise<StreamPage | null>
  saveArticles(articles: Article[]): Promise<void>
  loadArticle(id: number): Promise<Article | null>
  removeArticle(id: number): Promise<void>
  saveLatestEdition(edition: Edition | null): Promise<void>
  loadLatestEdition(): Promise<Edition | null>
  savePreviousCoverage(key: string, coverage: PreviousCoverage): Promise<void>
  loadPreviousCoverage(key: string): Promise<PreviousCoverage | null>
  applySyncSnapshot(snapshot: SyncSnapshot): Promise<SyncMeta>
  loadSyncMeta(): Promise<SyncMeta | null>
  loadCorpus(): Promise<LocalCorpus>
  enqueueMutation(input: OfflineMutationInput): Promise<OfflineMutation>
  listMutations(): Promise<OfflineMutation[]>
  removeMutation(key: string, expectedUpdatedAt?: number): Promise<void>
  clearMutations(): Promise<void>
  clearAll(): Promise<void>
}

export function streamCacheKey(query: StreamQuery): string {
  return [
    query.scope,
    query.id ?? '',
    query.sort ?? 'ranked',
    query.filter ?? 'unread',
    (query.q ?? '').trim().toLowerCase(),
  ].join('|')
}

export function mutationKey(input: OfflineMutationInput): string {
  switch (input.kind) {
    case 'article_read':
      return `article_read:${input.articleId}`
    case 'cluster_read':
      return `cluster_read:${input.clusterId}`
    case 'article_save':
      return `article_save:${input.articleId}`
    case 'feedback':
      return `feedback:${input.targetType}:${input.targetId}`
    case 'mark_all_read':
      return `mark_all_read:${input.scope}:${input.scopeId ?? 'all'}`
  }
}

export const OFFLINE_DB_NAME = 'edition-offline-v2'
export const OFFLINE_DB_VERSION = 1
const MAX_CACHED_ARTICLES = 600
const MAX_CACHED_STREAMS = 24
export const MAX_CACHED_PREVIOUS_COVERAGE = 50

interface CachedArticleRecord {
  id: number
  article: Article
  cachedAt: number
}

interface CachedStreamRecord {
  key: string
  page: StreamPage
  cachedAt: number
}

interface CachedCoverageRecord {
  coverage: PreviousCoverage
  cachedAt: number
}

function normalizeArticle(article: Article): Article {
  return {
    ...article,
    topics: Array.isArray(article.topics) ? article.topics : [],
  }
}

function normalizeCluster(cluster: SyncCluster): SyncCluster {
  return {
    ...cluster,
    topics: Array.isArray(cluster.topics) ? cluster.topics : [],
    article_ids: Array.isArray(cluster.article_ids) ? cluster.article_ids : [],
  }
}

function articlesToEvict(
  all: CachedArticleRecord[],
  protectedIDs: Set<number>,
): number[] {
  if (all.length <= MAX_CACHED_ARTICLES) {
    return []
  }
  const evictable = all
    .filter((rec) => !rec.article.is_saved && !protectedIDs.has(rec.id))
    .sort((a, b) => {
      // Evict read items before unread items, then oldest cached first.
      if (a.article.is_read !== b.article.is_read) {
        return a.article.is_read ? -1 : 1
      }
      return a.cachedAt - b.cachedAt
    })
  const over = all.length - MAX_CACHED_ARTICLES
  return evictable.slice(0, over).map((rec) => rec.id)
}

function fullSyncArticleIDs(
  snapshot: SyncSnapshot,
  outbox: Iterable<OfflineMutation>,
): Set<number> {
  const ids = new Set(snapshot.articles.map((article) => article.id))
  for (const mutation of outbox) {
    if (mutation.kind === 'article_save' && mutation.isSaved) {
      ids.add(mutation.articleId)
    }
  }
  return ids
}

function pruneStreamRecord(
  record: CachedStreamRecord,
  removedIDs: Set<number>,
): CachedStreamRecord | null {
  const items = record.page.items.filter(
    (item) => !(item.kind === 'article' && removedIDs.has(item.id)),
  )
  if (items.length === record.page.items.length) {
    return null
  }
  return { ...record, page: { ...record.page, items } }
}

/**
 * In-memory OfflineStore implementation used in unit tests and as a fallback
 * when IndexedDB is unavailable.
 */
export function createMemoryOfflineStore(): OfflineStore {
  let auth: AuthStatus | null = null
  let sidebar: SidebarData | null = null
  let syncMeta: SyncMeta | null = null
  let latestEdition: Edition | null = null
  const streams = new Map<string, CachedStreamRecord>()
  const clusters = new Map<number, SyncCluster>()
  const articles = new Map<number, CachedArticleRecord>()
  const previousCoverage = new Map<string, CachedCoverageRecord>()
  const outbox = new Map<string, OfflineMutation>()

  return {
    async saveAuth(next) {
      auth = next
    },
    async loadAuth() {
      return auth
    },
    async saveSidebar(next) {
      sidebar = next
    },
    async loadSidebar() {
      return sidebar
    },
    async saveStream(key, page) {
      streams.set(key, { key, page, cachedAt: Date.now() })
      if (streams.size > MAX_CACHED_STREAMS) {
        const oldest = [...streams.values()].sort(
          (a, b) => a.cachedAt - b.cachedAt,
        )
        for (const rec of oldest.slice(0, streams.size - MAX_CACHED_STREAMS)) {
          streams.delete(rec.key)
        }
      }
    },
    async loadStream(key) {
      return streams.get(key)?.page ?? null
    },
    async saveArticles(list) {
      const now = Date.now()
      for (const article of list) {
        articles.set(article.id, {
          id: article.id,
          article: normalizeArticle(article),
          cachedAt: now,
        })
      }
      const activeMemberIDs = new Set<number>()
      for (const c of clusters.values()) {
        for (const id of c.article_ids) activeMemberIDs.add(id)
      }
      for (const id of articlesToEvict([...articles.values()], activeMemberIDs)) {
        articles.delete(id)
      }
    },
    async loadArticle(id) {
      return articles.get(id)?.article ?? null
    },
    async removeArticle(id) {
      articles.delete(id)
      const removed = new Set([id])
      for (const [key, record] of streams) {
        const pruned = pruneStreamRecord(record, removed)
        if (pruned !== null) {
          streams.set(key, pruned)
        }
      }
    },
    async saveLatestEdition(edition) {
      latestEdition = edition
    },
    async loadLatestEdition() {
      return latestEdition
    },
    async savePreviousCoverage(key, coverage) {
      previousCoverage.set(key, { coverage, cachedAt: Date.now() })
      if (previousCoverage.size > MAX_CACHED_PREVIOUS_COVERAGE) {
        const oldest = [...previousCoverage.entries()].sort(
          (a, b) => a[1].cachedAt - b[1].cachedAt,
        )
        for (const [staleKey] of oldest.slice(
          0,
          previousCoverage.size - MAX_CACHED_PREVIOUS_COVERAGE,
        )) {
          previousCoverage.delete(staleKey)
        }
      }
    },
    async loadPreviousCoverage(key) {
      return previousCoverage.get(key)?.coverage ?? null
    },
    async applySyncSnapshot(snapshot) {
      if (snapshot.sidebar) {
        sidebar = snapshot.sidebar
      }
      if (snapshot.latest_edition) {
        latestEdition = snapshot.latest_edition
      }
      if (snapshot.ignored_ids) {
        streams.clear()
        previousCoverage.clear()
        for (const id of snapshot.ignored_ids) articles.delete(id)
      }
      if (snapshot.full) {
        clusters.clear()
      }
      const activeSet = new Set(snapshot.active_cluster_ids ?? [])
      if (!snapshot.full && activeSet.size > 0) {
        for (const id of clusters.keys()) {
          if (!activeSet.has(id)) {
            clusters.delete(id)
          }
        }
      } else if (!snapshot.full && (snapshot.active_cluster_ids?.length ?? 0) === 0) {
        clusters.clear()
      }
      for (const c of snapshot.clusters ?? []) {
        clusters.set(c.id, normalizeCluster(c))
      }
      const now = Date.now()
      for (const a of snapshot.articles ?? []) {
        articles.set(a.id, {
          id: a.id,
          article: normalizeArticle(a),
          cachedAt: now,
        })
      }
      if (snapshot.full) {
        const authoritative = fullSyncArticleIDs(snapshot, outbox.values())
        const removed = new Set<number>()
        for (const [id, record] of articles) {
          const prunable =
            record.article.is_saved || record.article.feed_kind === 'manual'
          if (prunable && !authoritative.has(id)) {
            articles.delete(id)
            removed.add(id)
          }
        }
        if (removed.size > 0) {
          for (const [key, record] of streams) {
            const pruned = pruneStreamRecord(record, removed)
            if (pruned !== null) {
              streams.set(key, pruned)
            }
          }
        }
      }
      const protectedIDs = new Set<number>()
      for (const c of clusters.values()) {
        for (const id of c.article_ids) protectedIDs.add(id)
      }
      for (const id of articlesToEvict([...articles.values()], protectedIDs)) {
        articles.delete(id)
      }
      syncMeta = {
        cursor: snapshot.server_time,
        lastSyncedAt: new Date(now).toISOString(),
        articleCount: articles.size,
        clusterCount: clusters.size,
      }
      return syncMeta
    },
    async loadSyncMeta() {
      return syncMeta
    },
    async loadCorpus() {
      return {
        sidebar,
        clusters: [...clusters.values()],
        articles: [...articles.values()].map((r) => r.article),
        syncMeta,
        outbox: [...outbox.values()].sort((a, b) => a.updatedAt - b.updatedAt),
      }
    },
    async enqueueMutation(input) {
      const key = mutationKey(input)
      const record: OfflineMutation = {
        ...input,
        key,
        updatedAt: Date.now(),
      }
      outbox.set(key, record)
      return record
    },
    async listMutations() {
      return [...outbox.values()].sort((a, b) => a.updatedAt - b.updatedAt)
    },
    async removeMutation(key, expectedUpdatedAt) {
      if (expectedUpdatedAt !== undefined) {
        const current = outbox.get(key)
        if (!current || current.updatedAt !== expectedUpdatedAt) {
          return
        }
      }
      outbox.delete(key)
    },
    async clearMutations() {
      outbox.clear()
    },
    async clearAll() {
      auth = null
      sidebar = null
      syncMeta = null
      latestEdition = null
      streams.clear()
      clusters.clear()
      articles.clear()
      previousCoverage.clear()
      outbox.clear()
    },
  }
}

function createNoopOfflineStore(): OfflineStore {
  return {
    async saveAuth() {},
    async loadAuth() {
      return null
    },
    async saveSidebar() {},
    async loadSidebar() {
      return null
    },
    async saveStream() {},
    async loadStream() {
      return null
    },
    async saveArticles() {},
    async loadArticle() {
      return null
    },
    async removeArticle() {},
    async saveLatestEdition() {},
    async loadLatestEdition() {
      return null
    },
    async savePreviousCoverage() {},
    async loadPreviousCoverage() {
      return null
    },
    async applySyncSnapshot(snapshot) {
      return {
        cursor: snapshot.server_time,
        lastSyncedAt: new Date().toISOString(),
        articleCount: snapshot.articles?.length ?? 0,
        clusterCount: snapshot.clusters?.length ?? 0,
      }
    },
    async loadSyncMeta() {
      return null
    },
    async loadCorpus() {
      return {
        sidebar: null,
        clusters: [],
        articles: [],
        syncMeta: null,
        outbox: [],
      }
    },
    async enqueueMutation(input) {
      return { ...input, key: mutationKey(input), updatedAt: Date.now() }
    },
    async listMutations() {
      return []
    },
    async removeMutation() {},
    async clearMutations() {},
    async clearAll() {},
  }
}

function requestPromise<T>(request: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    request.onsuccess = () => resolve(request.result)
    request.onerror = () =>
      reject(request.error ?? new Error('IndexedDB request failed'))
  })
}

function txDone(tx: IDBTransaction): Promise<void> {
  return new Promise((resolve, reject) => {
    tx.oncomplete = () => resolve()
    tx.onerror = () =>
      reject(tx.error ?? new Error('IndexedDB transaction failed'))
    tx.onabort = () =>
      reject(tx.error ?? new Error('IndexedDB transaction aborted'))
  })
}

export function createIndexedDBOfflineStore(): OfflineStore {
  let dbPromise: Promise<IDBDatabase> | null = null

  function openDB(): Promise<IDBDatabase> {
    if (dbPromise) return dbPromise
    dbPromise = new Promise<IDBDatabase>((resolve, reject) => {
      const req = indexedDB.open(OFFLINE_DB_NAME, OFFLINE_DB_VERSION)
      req.onupgradeneeded = () => {
        const db = req.result
        for (const [name, keyPath] of [
          ['meta', 'key'],
          ['streams', 'key'],
          ['clusters', 'id'],
          ['articles', 'id'],
          ['outbox', 'key'],
        ] as const) {
          if (!db.objectStoreNames.contains(name)) {
            db.createObjectStore(name, { keyPath })
          }
        }
      }
      req.onsuccess = () => resolve(req.result)
      req.onerror = () => {
        dbPromise = null
        reject(req.error ?? new Error('Failed to open IndexedDB'))
      }
    })
    return dbPromise
  }

  async function safe<T>(
    fn: (db: IDBDatabase) => Promise<T>,
    fallback: T,
  ): Promise<T> {
    try {
      const db = await openDB()
      return await fn(db)
    } catch {
      return fallback
    }
  }

  return {
    saveAuth(auth) {
      return safe(async (db) => {
        const tx = db.transaction('meta', 'readwrite')
        tx.objectStore('meta').put({
          key: 'auth',
          value: auth,
          updatedAt: Date.now(),
        })
        await txDone(tx)
      }, undefined)
    },
    loadAuth() {
      return safe(async (db) => {
        const tx = db.transaction('meta', 'readonly')
        const row = (await requestPromise(
          tx.objectStore('meta').get('auth'),
        )) as { value?: AuthStatus } | undefined
        return row?.value ?? null
      }, null)
    },
    saveSidebar(sidebar) {
      return safe(async (db) => {
        const tx = db.transaction('meta', 'readwrite')
        tx.objectStore('meta').put({
          key: 'sidebar',
          value: sidebar,
          updatedAt: Date.now(),
        })
        await txDone(tx)
      }, undefined)
    },
    loadSidebar() {
      return safe(async (db) => {
        const tx = db.transaction('meta', 'readonly')
        const row = (await requestPromise(
          tx.objectStore('meta').get('sidebar'),
        )) as { value?: SidebarData } | undefined
        return row?.value ?? null
      }, null)
    },
    saveStream(key, page) {
      return safe(async (db) => {
        const tx = db.transaction('streams', 'readwrite')
        const store = tx.objectStore('streams')
        store.put({
          key,
          page,
          cachedAt: Date.now(),
        } satisfies CachedStreamRecord)
        const all = (await requestPromise(store.getAll())) as CachedStreamRecord[]
        if (all.length > MAX_CACHED_STREAMS) {
          all.sort((a, b) => a.cachedAt - b.cachedAt)
          for (const rec of all.slice(0, all.length - MAX_CACHED_STREAMS)) {
            store.delete(rec.key)
          }
        }
        await txDone(tx)
      }, undefined)
    },
    loadStream(key) {
      return safe(async (db) => {
        const tx = db.transaction('streams', 'readonly')
        const row = (await requestPromise(
          tx.objectStore('streams').get(key),
        )) as CachedStreamRecord | undefined
        return row?.page ?? null
      }, null)
    },
    saveArticles(list) {
      if (list.length === 0) return Promise.resolve()
      return safe(async (db) => {
        const tx = db.transaction(['articles', 'clusters'], 'readwrite')
        const articleStore = tx.objectStore('articles')
        const clusterStore = tx.objectStore('clusters')
        const now = Date.now()
        for (const article of list) {
          articleStore.put({
            id: article.id,
            article: normalizeArticle(article),
            cachedAt: now,
          } satisfies CachedArticleRecord)
        }
        const [allArticles, allClusters] = (await Promise.all([
          requestPromise(articleStore.getAll()),
          requestPromise(clusterStore.getAll()),
        ])) as [CachedArticleRecord[], SyncCluster[]]
        const protectedIDs = new Set<number>()
        for (const c of allClusters) {
          for (const id of c.article_ids ?? []) protectedIDs.add(id)
        }
        for (const id of articlesToEvict(allArticles, protectedIDs)) {
          articleStore.delete(id)
        }
        await txDone(tx)
      }, undefined)
    },
    loadArticle(id) {
      return safe(async (db) => {
        const tx = db.transaction('articles', 'readonly')
        const row = (await requestPromise(
          tx.objectStore('articles').get(id),
        )) as CachedArticleRecord | undefined
        return row?.article ?? null
      }, null)
    },
    removeArticle(id) {
      return safe(async (db) => {
        const tx = db.transaction(['articles', 'streams'], 'readwrite')
        tx.objectStore('articles').delete(id)
        const streamStore = tx.objectStore('streams')
        const streams = (await requestPromise(
          streamStore.getAll(),
        )) as CachedStreamRecord[]
        const removed = new Set([id])
        for (const record of streams) {
          const pruned = pruneStreamRecord(record, removed)
          if (pruned !== null) {
            streamStore.put(pruned)
          }
        }
        await txDone(tx)
      }, undefined)
    },
    saveLatestEdition(edition) {
      return safe(async (db) => {
        const tx = db.transaction('meta', 'readwrite')
        tx.objectStore('meta').put({
          key: 'latest_edition',
          value: edition,
          updatedAt: Date.now(),
        })
        await txDone(tx)
      }, undefined)
    },
    loadLatestEdition() {
      return safe(async (db) => {
        const tx = db.transaction('meta', 'readonly')
        const row = (await requestPromise(
          tx.objectStore('meta').get('latest_edition'),
        )) as { value?: Edition | null } | undefined
        return row?.value ?? null
      }, null)
    },
    savePreviousCoverage(key, coverage) {
      return safe(async (db) => {
        const tx = db.transaction('meta', 'readwrite')
        const store = tx.objectStore('meta')
        const row = (await requestPromise(store.get('previous_coverage'))) as
          | { value?: Record<string, CachedCoverageRecord> }
          | undefined
        const entries: Record<string, CachedCoverageRecord> = {
          ...(row?.value ?? {}),
          [key]: { coverage, cachedAt: Date.now() },
        }
        const keys = Object.keys(entries)
        if (keys.length > MAX_CACHED_PREVIOUS_COVERAGE) {
          keys.sort((a, b) => entries[a].cachedAt - entries[b].cachedAt)
          for (const staleKey of keys.slice(
            0,
            keys.length - MAX_CACHED_PREVIOUS_COVERAGE,
          )) {
            delete entries[staleKey]
          }
        }
        store.put({ key: 'previous_coverage', value: entries, updatedAt: Date.now() })
        await txDone(tx)
      }, undefined)
    },
    loadPreviousCoverage(key) {
      return safe(async (db) => {
        const tx = db.transaction('meta', 'readonly')
        const row = (await requestPromise(
          tx.objectStore('meta').get('previous_coverage'),
        )) as { value?: Record<string, CachedCoverageRecord> } | undefined
        return row?.value?.[key]?.coverage ?? null
      }, null)
    },
    applySyncSnapshot(snapshot) {
      const fallback: SyncMeta = {
        cursor: snapshot.server_time,
        lastSyncedAt: new Date().toISOString(),
        articleCount: snapshot.articles?.length ?? 0,
        clusterCount: snapshot.clusters?.length ?? 0,
      }
      return safe(async (db) => {
        const tx = db.transaction(
          ['meta', 'clusters', 'articles', 'streams', 'outbox'],
          'readwrite',
        )
        const metaStore = tx.objectStore('meta')
        const clusterStore = tx.objectStore('clusters')
        const articleStore = tx.objectStore('articles')
        const now = Date.now()

        if (snapshot.sidebar) {
          metaStore.put({
            key: 'sidebar',
            value: snapshot.sidebar,
            updatedAt: now,
          })
        }
        if (snapshot.latest_edition) {
          metaStore.put({
            key: 'latest_edition',
            value: snapshot.latest_edition,
            updatedAt: now,
          })
        }

        if (snapshot.ignored_ids) {
          tx.objectStore('streams').clear()
          metaStore.delete('previous_coverage')
          for (const id of snapshot.ignored_ids) articleStore.delete(id)
        }
        if (snapshot.full) {
          clusterStore.clear()
        } else {
          const existingClusters = (await requestPromise(
            clusterStore.getAll(),
          )) as SyncCluster[]
          const activeSet = new Set(snapshot.active_cluster_ids ?? [])
          for (const existing of existingClusters) {
            if (!activeSet.has(existing.id)) {
              clusterStore.delete(existing.id)
            }
          }
        }

        for (const cluster of snapshot.clusters ?? []) {
          clusterStore.put(normalizeCluster(cluster))
        }

        for (const article of snapshot.articles ?? []) {
          articleStore.put({
            id: article.id,
            article: normalizeArticle(article),
            cachedAt: now,
          } satisfies CachedArticleRecord)
        }

        const [allClusters, allArticles, pendingMutations] = (await Promise.all([
          requestPromise(clusterStore.getAll()),
          requestPromise(articleStore.getAll()),
          requestPromise(tx.objectStore('outbox').getAll()),
        ])) as [SyncCluster[], CachedArticleRecord[], OfflineMutation[]]

        const removed = new Set<number>()
        if (snapshot.full) {
          const authoritative = fullSyncArticleIDs(snapshot, pendingMutations)
          for (const record of allArticles) {
            const prunable =
              record.article.is_saved || record.article.feed_kind === 'manual'
            if (prunable && !authoritative.has(record.id)) {
              removed.add(record.id)
              articleStore.delete(record.id)
            }
          }
          if (removed.size > 0) {
            const streamStore = tx.objectStore('streams')
            const streams = (await requestPromise(
              streamStore.getAll(),
            )) as CachedStreamRecord[]
            for (const record of streams) {
              const pruned = pruneStreamRecord(record, removed)
              if (pruned !== null) {
                streamStore.put(pruned)
              }
            }
          }
        }

        const protectedIDs = new Set<number>()
        for (const c of allClusters) {
          for (const id of c.article_ids ?? []) protectedIDs.add(id)
        }
        const retainedArticles = allArticles.filter(
          (record) => !removed.has(record.id),
        )
        const evictIDs = articlesToEvict(retainedArticles, protectedIDs)
        for (const id of evictIDs) {
          articleStore.delete(id)
        }

        const nextMeta: SyncMeta = {
          cursor: snapshot.server_time,
          lastSyncedAt: new Date(now).toISOString(),
          articleCount: retainedArticles.length - evictIDs.length,
          clusterCount: allClusters.length,
        }
        metaStore.put({ key: 'sync_meta', value: nextMeta, updatedAt: now, handlesIgnoreRules: true })
        await txDone(tx)
        return nextMeta
      }, fallback)
    },
    loadSyncMeta() {
      return safe(async (db) => {
        const tx = db.transaction('meta', 'readonly')
        const row = (await requestPromise(
          tx.objectStore('meta').get('sync_meta'),
        )) as { value?: SyncMeta; handlesIgnoreRules?: boolean } | undefined
        // Older clients could advance the cursor without evicting hidden posts.
        // Request one full snapshot after upgrading, preserving the outbox.
        return row?.handlesIgnoreRules ? row.value ?? null : null
      }, null)
    },
    loadCorpus() {
      const empty: LocalCorpus = {
        sidebar: null,
        clusters: [],
        articles: [],
        syncMeta: null,
        outbox: [],
      }
      return safe(async (db) => {
        const tx = db.transaction(
          ['meta', 'clusters', 'articles', 'outbox'],
          'readonly',
        )
        const metaStore = tx.objectStore('meta')
        const [sidebarRow, syncMetaRow, clusters, articleRows, outbox] =
          (await Promise.all([
            requestPromise(metaStore.get('sidebar')),
            requestPromise(metaStore.get('sync_meta')),
            requestPromise(tx.objectStore('clusters').getAll()),
            requestPromise(tx.objectStore('articles').getAll()),
            requestPromise(tx.objectStore('outbox').getAll()),
          ])) as [
            { value?: SidebarData } | undefined,
            { value?: SyncMeta } | undefined,
            SyncCluster[],
            CachedArticleRecord[],
            OfflineMutation[],
          ]
        return {
          sidebar: sidebarRow?.value ?? null,
          clusters,
          articles: articleRows.map((r) => r.article),
          syncMeta: syncMetaRow?.value ?? null,
          outbox: outbox.sort((a, b) => a.updatedAt - b.updatedAt),
        }
      }, empty)
    },
    enqueueMutation(input) {
      const record: OfflineMutation = {
        ...input,
        key: mutationKey(input),
        updatedAt: Date.now(),
      }
      return safe(async (db) => {
        const tx = db.transaction('outbox', 'readwrite')
        tx.objectStore('outbox').put(record)
        await txDone(tx)
        return record
      }, record)
    },
    listMutations() {
      return safe(async (db) => {
        const tx = db.transaction('outbox', 'readonly')
        const all = (await requestPromise(
          tx.objectStore('outbox').getAll(),
        )) as OfflineMutation[]
        return all.sort((a, b) => a.updatedAt - b.updatedAt)
      }, [])
    },
    removeMutation(key, expectedUpdatedAt) {
      return safe(async (db) => {
        const tx = db.transaction('outbox', 'readwrite')
        const store = tx.objectStore('outbox')
        if (expectedUpdatedAt !== undefined) {
          const current = (await requestPromise(store.get(key))) as
            | OfflineMutation
            | undefined
          if (!current || current.updatedAt !== expectedUpdatedAt) {
            await txDone(tx)
            return
          }
        }
        store.delete(key)
        await txDone(tx)
      }, undefined)
    },
    clearMutations() {
      return safe(async (db) => {
        const tx = db.transaction('outbox', 'readwrite')
        tx.objectStore('outbox').clear()
        await txDone(tx)
      }, undefined)
    },
    async clearAll() {
      const db = await openDB()
      const tx = db.transaction(
        ['meta', 'streams', 'clusters', 'articles', 'outbox'],
        'readwrite',
      )
      tx.objectStore('meta').clear()
      tx.objectStore('streams').clear()
      tx.objectStore('clusters').clear()
      tx.objectStore('articles').clear()
      tx.objectStore('outbox').clear()
      await txDone(tx)
    },
  }
}

export const defaultOfflineStore: OfflineStore =
  typeof indexedDB !== 'undefined'
    ? createIndexedDBOfflineStore()
    : createNoopOfflineStore()
