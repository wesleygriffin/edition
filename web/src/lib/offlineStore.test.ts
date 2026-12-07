import { describe, expect, it } from 'vitest'
import type {
  Article,
  Edition,
  PreviousCoverage,
  SidebarData,
  StreamPage,
  SyncSnapshot,
} from '../api/types'
import {
  createMemoryOfflineStore,
  OFFLINE_DB_VERSION,
  streamCacheKey,
} from './offlineStore'
import { queryLocalStream } from './localStream'

function makeArticle(id: number, overrides: Partial<Article> = {}): Article {
  return {
    id,
    feed_id: 1,
    feed_title: 'Feed',
    guid: `guid-${id}`,
    url: `https://example.com/${id}`,
    title: `Article ${id}`,
    content_html: `<p>Body ${id}</p>`,
    published_at: '2026-11-28T09:00:00Z',
    fetched_at: '2026-11-28T09:05:00Z',
    is_read: false,
    is_saved: false,
    is_dimmed: false,
    affinity_score: 0,
    feedback_value: 0,
    topics: [],
    ...overrides,
  }
}

function makeEdition(id: number): Edition {
  return {
    id,
    cadence: 'edition',
    title: `Edition ${id}`,
    period_start: '2026-11-28T00:00:00Z',
    period_end: '2026-11-29T00:00:00Z',
    source_article_count: 12,
    created_at: '2026-11-29T00:05:00Z',
    summary_md: 'Summary',
    summary_html: '<p>Summary</p>',
    topic_briefs: [],
  }
}

function makeCoverage(id: number): PreviousCoverage {
  return {
    items: [
      {
        kind: 'cluster',
        id,
        article_id: id * 10,
        headline: `Earlier coverage ${id}`,
        feed_title: 'History Feed',
        source_count: 1,
        url: `https://example.com/history/${id}`,
        snippet: 'Earlier snippet',
        published_at: '2026-11-01T09:00:00Z',
        is_read: false,
        confidence: 0.9,
      },
    ],
    cached: false,
    embedded_coverage_pct: 42,
  }
}

describe('offlineStore', () => {
  it('stores and retrieves sidebar, stream pages, and articles', async () => {
    const store = createMemoryOfflineStore()
    const sidebar: SidebarData = {
      all_unread: 4,
      saved_count: 1,
      topics: [],
      feeds: [],
      categories: [],
    }
    const page: StreamPage = {
      items: [],
      has_more: false,
    }
    const key = streamCacheKey({
      scope: 'topic',
      id: 7,
      sort: 'ranked',
      filter: 'unread',
    })

    await store.saveSidebar(sidebar)
    await store.saveStream(key, page)
    await store.saveArticles([makeArticle(10), makeArticle(11)])

    expect(await store.loadSidebar()).toEqual(sidebar)
    expect(await store.loadStream(key)).toEqual(page)
    expect((await store.loadArticle(10))?.title).toBe('Article 10')
    expect(await store.loadArticle(999)).toBeNull()
  })

  it('applies full and incremental sync snapshots and prunes inactive clusters', async () => {
    const store = createMemoryOfflineStore()
    const fullSnap: SyncSnapshot = {
      server_time: '2026-11-28T10:00:00Z',
      full: true,
      sidebar: {
        all_unread: 2,
        saved_count: 0,
        topics: [],
        feeds: [],
        categories: [],
      },
      active_cluster_ids: [100, 101],
      clusters: [
        {
          id: 100,
          headline: 'Cluster A',
          published_at: '2026-11-28T09:00:00Z',
          updated_at: '2026-11-28T09:30:00Z',
          is_read: false,
          is_saved: false,
          is_dimmed: false,
          affinity_score: 0,
          feedback_value: 0,
          distinct_feed_count: 2,
          article_count: 1,
          article_ids: [10],
        },
        {
          id: 101,
          headline: 'Cluster B',
          published_at: '2026-11-28T08:00:00Z',
          updated_at: '2026-11-28T08:30:00Z',
          is_read: false,
          is_saved: false,
          is_dimmed: false,
          affinity_score: 0,
          feedback_value: 0,
          distinct_feed_count: 1,
          article_count: 1,
          article_ids: [11],
        },
      ],
      articles: [makeArticle(10), makeArticle(11)],
    }

    const meta1 = await store.applySyncSnapshot(fullSnap)
    expect(meta1.cursor).toBe('2026-11-28T10:00:00Z')
    expect(meta1.clusterCount).toBe(2)
    expect(meta1.articleCount).toBe(2)

    // Delta sync drops cluster 101 from active_cluster_ids and updates article 10.
    const deltaSnap: SyncSnapshot = {
      server_time: '2026-11-28T10:05:00Z',
      full: false,
      sidebar: {
        all_unread: 1,
        saved_count: 0,
        topics: [],
        feeds: [],
        categories: [],
      },
      active_cluster_ids: [100],
      clusters: [],
      articles: [makeArticle(10, { is_read: true })],
    }

    const meta2 = await store.applySyncSnapshot(deltaSnap)
    expect(meta2.cursor).toBe('2026-11-28T10:05:00Z')
    expect(meta2.clusterCount).toBe(1)
    const corpus = await store.loadCorpus()
    expect(corpus.clusters.map((c) => c.id)).toEqual([100])
    expect(corpus.articles.find((a) => a.id === 10)?.is_read).toBe(true)
  })

  it('coalesces repeated mutations for the same target and clears all on clearAll', async () => {
    const store = createMemoryOfflineStore()

    await store.enqueueMutation({ kind: 'article_read', articleId: 42, isRead: true })
    await store.enqueueMutation({ kind: 'article_save', articleId: 42, isSaved: true })
    await store.enqueueMutation({ kind: 'article_read', articleId: 42, isRead: false })
    await store.enqueueMutation({
      kind: 'feedback',
      targetType: 'cluster',
      targetId: 9,
      value: -1,
    })

    const queued = await store.listMutations()
    expect(queued).toHaveLength(3)
    const readOp = queued.find((m) => m.key === 'article_read:42')
    expect(readOp).toMatchObject({ kind: 'article_read', articleId: 42, isRead: false })

    await store.removeMutation('article_read:42')
    expect((await store.listMutations()).map((m) => m.key)).not.toContain('article_read:42')

    await store.clearAll()
    expect(await store.listMutations()).toHaveLength(0)
    expect(await store.loadSyncMeta()).toBeNull()
  })

  it('keeps OFFLINE_DB_VERSION at 1 while storing edition and coverage in meta', () => {
    expect(OFFLINE_DB_VERSION).toBe(1)
  })

  it('round-trips the latest edition through saveLatestEdition and applySyncSnapshot', async () => {
    const store = createMemoryOfflineStore()
    const edition = makeEdition(5)

    expect(await store.loadLatestEdition()).toBeNull()
    await store.saveLatestEdition(edition)
    expect(await store.loadLatestEdition()).toEqual(edition)

    const snapshot: SyncSnapshot = {
      server_time: '2026-11-29T10:00:00Z',
      full: true,
      sidebar: {
        all_unread: 0,
        saved_count: 0,
        topics: [],
        feeds: [],
        categories: [],
      },
      latest_edition: makeEdition(6),
      active_cluster_ids: [],
      clusters: [],
      articles: [],
    }
    await store.applySyncSnapshot(snapshot)
    expect((await store.loadLatestEdition())?.id).toBe(6)

    // A delta without latest_edition must not erase the cached copy.
    await store.applySyncSnapshot({ ...snapshot, full: false, latest_edition: undefined })
    expect((await store.loadLatestEdition())?.id).toBe(6)
  })

  it('caches previous coverage and caps the cache at 50 entries', async () => {
    const store = createMemoryOfflineStore()

    await store.savePreviousCoverage('cluster:1', makeCoverage(1))
    expect(await store.loadPreviousCoverage('cluster:1')).toEqual(makeCoverage(1))
    expect(await store.loadPreviousCoverage('article:1')).toBeNull()

    for (let id = 2; id <= 51; id += 1) {
      await store.savePreviousCoverage(`cluster:${id}`, makeCoverage(id))
    }
    expect(await store.loadPreviousCoverage('cluster:1')).toBeNull()
    expect((await store.loadPreviousCoverage('cluster:2'))?.items[0]?.headline).toBe(
      'Earlier coverage 2',
    )
    expect((await store.loadPreviousCoverage('cluster:51'))?.items[0]?.headline).toBe(
      'Earlier coverage 51',
    )
  })

  it('clearAll wipes the latest edition and the previous coverage cache', async () => {
    const store = createMemoryOfflineStore()
    await store.saveLatestEdition(makeEdition(9))
    await store.savePreviousCoverage('article:20', makeCoverage(20))

    await store.clearAll()

    expect(await store.loadLatestEdition()).toBeNull()
    expect(await store.loadPreviousCoverage('article:20')).toBeNull()
  })

  it('removeArticle deletes the cached article and prunes it from cached streams', async () => {
    const store = createMemoryOfflineStore()
    const savedPage: StreamPage = {
      items: [
        {
          kind: 'article',
          id: 40,
          headline: 'Manual bookmark',
          published_at: '2026-11-28T09:00:00Z',
          feed_id: 9,
          feed_title: 'Saved URLs',
          feed_kind: 'manual',
          is_read: false,
          is_saved: true,
          is_dimmed: false,
          affinity_score: 0,
          rank_score: 0,
          feedback_value: 0,
          distinct_feed_count: 1,
          article_count: 1,
          topics: [],
          articles: [],
        },
        {
          kind: 'article',
          id: 41,
          headline: 'Kept bookmark',
          published_at: '2026-11-28T08:00:00Z',
          feed_id: 9,
          feed_title: 'Saved URLs',
          feed_kind: 'manual',
          is_read: false,
          is_saved: true,
          is_dimmed: false,
          affinity_score: 0,
          rank_score: 0,
          feedback_value: 0,
          distinct_feed_count: 1,
          article_count: 1,
          topics: [],
          articles: [],
        },
      ],
      has_more: false,
    }
    const key = streamCacheKey({ scope: 'saved', sort: 'chrono', filter: 'unread' })
    await store.saveArticles([
      makeArticle(40, { feed_kind: 'manual', is_saved: true }),
      makeArticle(41, { feed_kind: 'manual', is_saved: true }),
    ])
    await store.saveStream(key, savedPage)

    await store.removeArticle(40)

    expect(await store.loadArticle(40)).toBeNull()
    expect((await store.loadArticle(41))?.id).toBe(41)
    const cachedPage = await store.loadStream(key)
    expect(cachedPage?.items.map((item) => item.id)).toEqual([41])
    const corpus = await store.loadCorpus()
    const saved = queryLocalStream(corpus, {
      scope: 'saved',
      sort: 'chrono',
      filter: 'all',
    })
    expect(saved.page.items.map((item) => item.id)).toEqual([41])
  })

  it('a full sync snapshot prunes cached articles it omits but keeps pending offline saves', async () => {
    const store = createMemoryOfflineStore()
    await store.saveArticles([
      makeArticle(40, { feed_kind: 'manual', is_saved: true }),
      makeArticle(41, { is_saved: true }),
      makeArticle(42, { feed_kind: 'manual', is_saved: true }),
    ])
    await store.enqueueMutation({
      kind: 'article_save',
      articleId: 42,
      isSaved: true,
    })

    await store.applySyncSnapshot({
      server_time: '2026-11-30T10:00:00Z',
      full: true,
      sidebar: {
        all_unread: 0,
        saved_count: 1,
        saved_total: 1,
        topics: [],
        feeds: [],
        categories: [],
      },
      active_cluster_ids: [],
      clusters: [],
      articles: [makeArticle(41, { is_saved: true })],
    })

    expect(await store.loadArticle(40)).toBeNull()
    expect((await store.loadArticle(41))?.id).toBe(41)
    expect((await store.loadArticle(42))?.id).toBe(42)
    const corpus = await store.loadCorpus()
    const saved = queryLocalStream(corpus, {
      scope: 'saved',
      sort: 'chrono',
      filter: 'all',
    })
    expect(saved.page.items.map((item) => item.id).sort()).toEqual([41, 42])
  })

  it('a full sync snapshot only prunes omitted saved or manual rows', async () => {
    const store = createMemoryOfflineStore()
    await store.saveArticles([
      makeArticle(40, { feed_kind: 'manual', is_saved: true }),
      makeArticle(41, { is_saved: true }),
      makeArticle(99, { is_read: true }),
    ])

    await store.applySyncSnapshot({
      server_time: '2026-11-30T11:00:00Z',
      full: true,
      sidebar: {
        all_unread: 0,
        saved_count: 1,
        saved_total: 1,
        topics: [],
        feeds: [],
        categories: [],
      },
      active_cluster_ids: [],
      clusters: [],
      articles: [makeArticle(41, { is_saved: true })],
    })

    expect(await store.loadArticle(40)).toBeNull()
    expect((await store.loadArticle(41))?.id).toBe(41)
    expect((await store.loadArticle(99))?.id).toBe(99)
  })
})

it('evicts ignored articles and stale stream pages on a rule change', async () => {
  const store = createMemoryOfflineStore()
  await store.saveArticles([makeArticle(10), makeArticle(11)])
  await store.saveStream('old', { items: [], has_more: false })
  await store.applySyncSnapshot({
    server_time: new Date().toISOString(), full: true, sidebar: null,
    active_cluster_ids: [], clusters: [], articles: [], ignored_ids: [10],
  })
  expect(await store.loadArticle(10)).toBeNull()
  expect((await store.loadArticle(11))?.id).toBe(11)
  expect(await store.loadStream('old')).toBeNull()
})
