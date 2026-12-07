import { useEffect, useRef, useState } from 'react'
import type { JSX } from 'react'
import { apiClient } from './api/client'
import type { Article, StreamItem, StreamScope } from './api/types'
import { DeviceApproveScreen } from './components/DeviceApproveScreen'
import { FeedManagerModal } from './components/FeedManagerModal'
import { FrontPage } from './components/FrontPage'
import {
  IconArrowLeft,
  IconCheck,
  IconCloudOff,
  IconRefresh,
  IconSearch,
  IconSettings,
  IconSliders,
} from './components/Icons'
import { LoginScreen } from './components/LoginScreen'
import { MobileTabBar } from './components/MobileTabBar'
import { PasskeyPromptModal } from './components/PasskeyPromptModal'
import { QuickSwitcher } from './components/QuickSwitcher'
import { SaveUrlBar } from './components/SaveUrlBar'
import { IgnoreContext, IgnoreDialog, type IgnoreTarget } from './components/IgnoreRules'
import { SettingsModal } from './components/SettingsModal'
import { SetupScreen } from './components/SetupScreen'
import { ShortcutsModal } from './components/ShortcutsModal'
import { Sidebar } from './components/Sidebar'
import { StreamList } from './components/StreamList'
import { TopicManagerModal } from './components/TopicManagerModal'
import { useDuoCoverGutter, type DuoGutterSide } from './hooks/useDuoCoverGutter'
import { useInfiniteScroll } from './hooks/useInfiniteScroll'
import { focusKey, useKeyboardNav } from './hooks/useKeyboardNav'
import type { FocusTarget } from './hooks/useKeyboardNav'
import { usePullToRefresh } from './hooks/usePullToRefresh'
import { useScrollAutoRead } from './hooks/useScrollAutoRead'
import { useSwipeTriage } from './hooks/useSwipeTriage'
import { RELEASE_NOTES } from './lib/changelog'
import {
  areSourcesCollapsedByDefault,
  isCompactCardView,
  useUxSettings,
  type SwipeAction,
  type UxSettings,
} from './lib/uxSettings'
import { useThemeSync } from './lib/theme'
import { safeExternalUrl } from './lib/url'
import { useReaderStore } from './state/readerStore'
import type { ReaderStore } from './state/readerStore'

function streamTitle(store: ReaderStore): string {
  if (store.scope === 'frontpage') {
    return 'Front Page'
  }
  if (store.scope === 'saved') {
    return 'Saved'
  }
  if (store.scope === 'topic') {
    return (
      store.sidebar?.topics.find((topic) => topic.id === store.scopeId)?.name ??
      'Edition'
    )
  }
  if (store.scope === 'feed') {
    return (
      store.sidebar?.feeds.find((feed) => feed.id === store.scopeId)?.title ??
      'Edition'
    )
  }
  return store.filter === 'all' ? 'All Stories' : 'All Unread'
}

function extractSharedUrl(params: URLSearchParams): string | null {
  const direct = safeExternalUrl(params.get('url') ?? '')
  if (direct) {
    return direct
  }
  const text = params.get('text') ?? ''
  const match = /https?:\/\/[^\s<>"]+/i.exec(text)
  if (!match) {
    return null
  }
  return safeExternalUrl(match[0].replace(/[.,)!?\]]+$/, ''))
}

function StreamOptionButton({
  label,
  selected,
  onClick,
}: {
  label: string
  selected?: boolean
  onClick: () => void
}): JSX.Element {
  return (
    <button
      type="button"
      aria-pressed={selected}
      onClick={onClick}
      className="flex min-h-11 w-full items-center justify-between rounded-xl px-3 text-[13px] font-medium text-prose transition-colors duration-150 hover:bg-surface-hover/80"
    >
      <span>{label}</span>
      {selected ? <IconCheck className="h-3.5 w-3.5 text-cobalt" /> : null}
    </button>
  )
}

function segmentClass(active: boolean): string {
  return `rounded-[6px] px-2.5 py-1 text-[13px] transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-cobalt ${
    active
      ? 'bg-canvas font-medium text-ink shadow-[0_1px_2px_rgba(17,19,24,0.08)] dark:shadow-[0_1px_2px_rgba(0,0,0,0.45)]'
      : 'text-muted hover:text-ink'
  }`
}

function addToSet(current: ReadonlySet<number>, id: number): ReadonlySet<number> {
  const next = new Set(current)
  next.add(id)
  return next
}

function removeFromSet(current: ReadonlySet<number>, id: number): ReadonlySet<number> {
  const next = new Set(current)
  next.delete(id)
  return next
}

function toggleInSet(current: ReadonlySet<number>, id: number): ReadonlySet<number> {
  return current.has(id) ? removeFromSet(current, id) : addToSet(current, id)
}

function useMediaQuery(query: string): boolean {
  const [matches, setMatches] = useState(
    () =>
      typeof window !== 'undefined' &&
      window.matchMedia?.(query).matches === true,
  )

  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
    const media = window.matchMedia(query)
    const handleChange = (): void => setMatches(media.matches)
    handleChange()
    media.addEventListener?.('change', handleChange)
    return () => media.removeEventListener?.('change', handleChange)
  }, [query])

  return matches
}

function isDeviceRoute(pathname: string): boolean {
  return pathname.replace(/\/+$/, '') === '/device'
}

export default function App(): JSX.Element {
  const store = useReaderStore()
  const { settings, updateSettings, resetSettings } = useUxSettings()
  useThemeSync(settings.theme)
  const [location, setLocation] = useState(() => ({
    pathname: window.location.pathname,
    search: window.location.search,
  }))

  useEffect(() => {
    function syncLocation(): void {
      setLocation({
        pathname: window.location.pathname,
        search: window.location.search,
      })
    }
    window.addEventListener('popstate', syncLocation)
    return () => window.removeEventListener('popstate', syncLocation)
  }, [])

  function navigate(to: string): void {
    window.history.pushState({}, '', to)
    setLocation({
      pathname: window.location.pathname,
      search: window.location.search,
    })
  }

  if (!store.auth) {
    return (
      <div className="edition-app-shell flex items-center justify-center bg-canvas safe-px-4 text-sm text-muted">
        Loading...
      </div>
    )
  }

  if (store.auth.auth_enabled && store.auth.setup_required) {
    return <SetupScreen onSetup={store.setup} />
  }

  if (store.auth.auth_enabled && !store.auth.authenticated) {
    return (
      <LoginScreen
        auth={store.auth}
        onLogin={store.login}
        onPasskeyLogin={store.loginWithPasskey}
        error={store.error}
      />
    )
  }

  if (isDeviceRoute(location.pathname)) {
    return (
      <DeviceApproveScreen
        initialCode={new URLSearchParams(location.search).get('code') ?? ''}
        onLookup={apiClient.lookupDeviceCode}
        onApprove={apiClient.approveDeviceCode}
        onBack={() => navigate('/')}
      />
    )
  }

  return (
    <Reader
      store={store}
      settings={settings}
      updateSettings={updateSettings}
      resetSettings={resetSettings}
    />
  )
}

function Reader({
  store,
  settings,
  updateSettings,
  resetSettings,
}: {
  store: ReaderStore
  settings: UxSettings
  updateSettings: (patch: Partial<UxSettings>) => void
  resetSettings: () => void
}): JSX.Element {
  const detectedDuoGutter = useDuoCoverGutter()
  const isMobileViewport = useMediaQuery('(max-width: 767px)')
  const isShortLandscape = useMediaQuery('(max-height: 460px)')
  const [focus, setFocus] = useState<FocusTarget>({
    itemIndex: 0,
    subIndex: null,
  })
  const [openSubArticles, setOpenSubArticles] = useState<ReadonlySet<number>>(
    new Set<number>(),
  )
  const [openArticles, setOpenArticles] = useState<ReadonlySet<number>>(
    new Set<number>(),
  )
  const [foldedClusters, setFoldedClusters] = useState<ReadonlySet<number>>(
    new Set<number>(),
  )
  const [expandedClusters, setExpandedClusters] = useState<ReadonlySet<number>>(
    new Set<number>(),
  )
  const [manuallyUnreadKeys, setManuallyUnreadKeys] = useState<ReadonlySet<string>>(
    new Set<string>(),
  )
  const [peekUnfolded, setPeekUnfolded] = useState<ReadonlySet<number>>(
    new Set<number>(),
  )
  const [loadingArticleIds, setLoadingArticleIds] = useState<
    ReadonlySet<number>
  >(new Set<number>())
  const [shortcutsOpen, setShortcutsOpen] = useState(false)
  const [ignoreTarget, setIgnoreTarget] = useState<IgnoreTarget | null>(null)
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [quickSwitcherOpen, setQuickSwitcherOpen] = useState(false)
  const [feedManagerOpen, setFeedManagerOpen] = useState(false)
  const [editFeedId, setEditFeedId] = useState<number | null>(null)
  const [confirmingHeaderDelete, setConfirmingHeaderDelete] = useState(false)
  const [deletingHeaderFeed, setDeletingHeaderFeed] = useState(false)
  const [topicManagerOpen, setTopicManagerOpen] = useState(false)
  const [editTopicId, setEditTopicId] = useState<number | null>(null)
  const [confirmingHeaderTopicDelete, setConfirmingHeaderTopicDelete] = useState(false)
  const [deletingHeaderTopic, setDeletingHeaderTopic] = useState(false)
  const [mobileOpen, setMobileOpen] = useState(false)
  const [mobileSearchOpen, setMobileSearchOpen] = useState(false)
  const [mobileStreamMenuOpen, setMobileStreamMenuOpen] = useState(false)
  const [desktopMarkAllOpen, setDesktopMarkAllOpen] = useState(false)
  const [saveToast, setSaveToast] = useState<string | null>(null)
  const searchRef = useRef<HTMLInputElement>(null)
  const mobileSearchRef = useRef<HTMLInputElement>(null)
  const mobileStreamMenuRef = useRef<HTMLDivElement>(null)
  const desktopMarkAllRef = useRef<HTMLDivElement>(null)
  const navLockRef = useRef(false)
  const shareHandledRef = useRef(false)
  const shareInFlightRef = useRef(false)

  const { auth, scope, scopeId, sort, filter, query, refresh } = store
  const accountEnabled = Boolean(store.auth?.auth_enabled)
  const { items, prefetchArticles, articles } = store
  const gutterSide: DuoGutterSide =
    settings.duoGutterMode === 'auto'
      ? detectedDuoGutter
      : settings.duoGutterMode !== 'bottom' &&
          isMobileViewport &&
          !isShortLandscape
        ? settings.duoGutterMode
        : null
  const mobileTabPlacement =
    gutterSide === 'right' ? 'gutter-right' : gutterSide === 'left' ? 'gutter-left' : 'bottom'
  const compactCards = isCompactCardView(settings.cardView, isMobileViewport)
  const defaultSourcesCollapsed = areSourcesCollapsedByDefault(settings.collapseSources, isMobileViewport)
  const autoReadEnabled =
    settings.autoMarkReadOnScroll &&
    (scope === 'all' || scope === 'topic' || scope === 'feed') &&
    !feedManagerOpen &&
    !topicManagerOpen &&
    !settingsOpen &&
    !shortcutsOpen &&
    !quickSwitcherOpen &&
    !store.offerPasskeyEnrollment &&
    !mobileOpen

  useEffect(() => {
    if (!auth) return
    if (auth.auth_enabled && !auth.authenticated) return
    void refresh()
  }, [auth, scope, scopeId, sort, filter, query, refresh])

  useEffect(() => {
    setMobileStreamMenuOpen(false)
  }, [scope, scopeId])

  useEffect(() => {
    if (!mobileStreamMenuOpen && !desktopMarkAllOpen) return
    const onPointerDown = (event: PointerEvent): void => {
      if (
        mobileStreamMenuRef.current &&
        event.target instanceof Node &&
        mobileStreamMenuRef.current.contains(event.target)
      ) {
        return
      }
      if (
        desktopMarkAllRef.current &&
        event.target instanceof Node &&
        desktopMarkAllRef.current.contains(event.target)
      ) {
        return
      }
      setMobileStreamMenuOpen(false)
      setDesktopMarkAllOpen(false)
    }
    const onKeyDown = (event: KeyboardEvent): void => {
      if (event.key === 'Escape') {
        setMobileStreamMenuOpen(false)
        setDesktopMarkAllOpen(false)
      }
    }
    document.addEventListener('pointerdown', onPointerDown)
    document.addEventListener('keydown', onKeyDown)
    return () => {
      document.removeEventListener('pointerdown', onPointerDown)
      document.removeEventListener('keydown', onKeyDown)
    }
  }, [mobileStreamMenuOpen, desktopMarkAllOpen])

  useEffect(() => {
    void prefetchArticles(focus.itemIndex, 6)
  }, [focus.itemIndex, items, prefetchArticles])

  useEffect(() => {
    setFocus({ itemIndex: 0, subIndex: null })
    setOpenSubArticles(new Set())
    setOpenArticles(new Set())
    setFoldedClusters(new Set())
    setExpandedClusters(new Set())
    setPeekUnfolded(new Set())
    setManuallyUnreadKeys(new Set())
  }, [scope, scopeId, sort, filter, query])

  useEffect(() => {
    setFoldedClusters(new Set())
    setExpandedClusters(new Set())
    if (defaultSourcesCollapsed) {
      setFocus((current) =>
        current.subIndex === null
          ? current
          : { itemIndex: current.itemIndex, subIndex: null },
      )
    }
  }, [defaultSourcesCollapsed])

  useEffect(() => {
    setFocus((current) => {
      if (items.length === 0) {
        return current.itemIndex === 0 && current.subIndex === null
          ? current
          : { itemIndex: 0, subIndex: null }
      }
      const itemIndex = Math.min(current.itemIndex, items.length - 1)
      if (itemIndex !== current.itemIndex) {
        return { itemIndex, subIndex: null }
      }
      if (current.subIndex === null) {
        return current
      }
      const item = items[itemIndex]
      const subCount = item?.kind === 'cluster' ? item.articles.length : 0
      return current.subIndex < subCount
        ? current
        : { itemIndex, subIndex: null }
    })
  }, [items])

  useEffect(() => {
    if (typeof IntersectionObserver === 'undefined') return
    const nodes = Array.from(
      document.querySelectorAll<HTMLElement>('[data-focus-key^="item-"]'),
    )
    if (nodes.length === 0) return
    const observer = new IntersectionObserver(
      (entries) => {
        if (navLockRef.current) return
        const visible = entries.filter((entry) => entry.isIntersecting)
        if (visible.length === 0) return
        const best = visible.reduce((left, right) =>
          right.intersectionRatio > left.intersectionRatio ? right : left,
        )
        const index = Number((best.target as HTMLElement).dataset.focusIndex)
        if (Number.isNaN(index)) return
        setFocus((current) =>
          current.itemIndex === index
            ? current
            : { itemIndex: index, subIndex: null },
        )
      },
      { rootMargin: '-64px 0px -65% 0px' },
    )
    for (const node of nodes) {
      observer.observe(node)
    }
    return () => observer.disconnect()
  }, [items])

  function selectScope(nextScope: StreamScope, nextScopeId?: number | null): void {
    store.selectScope(nextScope, nextScopeId ?? null)
    setMobileOpen(false)
  }

  useEffect(() => {
    if (shareHandledRef.current || shareInFlightRef.current) return
    if (!store.authVerified) return
    const params = new URLSearchParams(window.location.search)
    if (params.get('share') !== '1') return
    const sharedUrl = extractSharedUrl(params)
    const sharedTitle = (params.get('title') ?? '').trim()
    if (!sharedUrl) {
      shareHandledRef.current = true
      window.history.replaceState({}, '', window.location.pathname)
      setSaveToast('Could not find a URL in that share')
      return
    }
    shareInFlightRef.current = true
    selectScope('saved', null)
    void store
      .saveUrl({
        url: sharedUrl,
        title: sharedTitle || undefined,
        saved_via: 'share',
      })
      .then(
        (result) => {
          shareHandledRef.current = true
          shareInFlightRef.current = false
          window.history.replaceState({}, '', window.location.pathname)
          setSaveToast(
            result.deduplicated
              ? 'Already saved — moved to top'
              : 'Saved to Read Later',
          )
        },
        () => {
          shareInFlightRef.current = false
          setSaveToast('Could not save URL')
        },
      )
  }, [store.authVerified, store.saveUrl])

  useEffect(() => {
    if (saveToast === null) return
    const timer = window.setTimeout(() => setSaveToast(null), 4000)
    return () => window.clearTimeout(timer)
  }, [saveToast])

  function subCount(index: number): number {
    const item = items[index]
    if (!item || item.kind !== 'cluster') return 0
    if (item.is_dimmed && !peekUnfolded.has(item.id)) return 0
    const sourcesOpen = defaultSourcesCollapsed
      ? expandedClusters.has(item.id)
      : !foldedClusters.has(item.id)
    if (!sourcesOpen) return 0
    return item.articles.length
  }

  function revealFocus(target: FocusTarget): void {
    navLockRef.current = true
    window.setTimeout(() => {
      navLockRef.current = false
    }, 350)
    const node = document.querySelector<HTMLElement>(
      `[data-focus-key="${focusKey(target)}"]`,
    )
    if (node && typeof node.scrollIntoView === 'function') {
      node.scrollIntoView({ block: 'start' })
    }
  }

  function ensureArticle(articleId: number): void {
    if (articles[articleId]) return
    setLoadingArticleIds((current) => addToSet(current, articleId))
    void store.loadArticle(articleId).finally(() => {
      setLoadingArticleIds((current) => removeFromSet(current, articleId))
    })
  }

  function openSubArticle(articleId: number): void {
    setOpenSubArticles((current) => addToSet(current, articleId))
    ensureArticle(articleId)
  }

  function closeSubArticle(articleId: number): void {
    setOpenSubArticles((current) => removeFromSet(current, articleId))
  }

  function toggleSubArticle(articleId: number): void {
    if (openSubArticles.has(articleId)) {
      closeSubArticle(articleId)
    } else {
      openSubArticle(articleId)
    }
  }

  function toggleStandalone(itemId: number): void {
    if (openArticles.has(itemId)) {
      setOpenArticles((current) => removeFromSet(current, itemId))
    } else {
      setOpenArticles((current) => addToSet(current, itemId))
      ensureArticle(itemId)
    }
  }

  function toggleClusterSources(clusterId: number): void {
    const updateClusters = defaultSourcesCollapsed
      ? setExpandedClusters
      : setFoldedClusters
    updateClusters((current) => toggleInSet(current, clusterId))
  }

  function peekItem(itemId: number): void {
    setPeekUnfolded((current) => addToSet(current, itemId))
  }

  function articleForFocus(): Article | undefined {
    const item = items[focus.itemIndex]
    if (!item) return undefined
    if (item.kind === 'article') {
      return articles[item.id] ?? item.articles[0]
    }
    if (focus.subIndex !== null) {
      return item.articles[focus.subIndex]
    }
    return item.articles[0]
  }

  function markAdvancedPast(index: number): void {
    const item = items[index]
    if (!item || item.is_read) return
    if (item.kind === 'cluster') {
      void store.toggleClusterRead(item.id, { item, isRead: true })
    } else {
      void store.toggleArticleRead(item.id, true)
    }
  }

  function setManualUnread(kind: 'article' | 'cluster', id: number, isRead: boolean): void {
    const key = `${kind}:${id}`
    setManuallyUnreadKeys((current) => {
      const next = new Set(current)
      if (isRead) next.delete(key)
      else next.add(key)
      return next
    })
  }

  function handleArticleRead(articleId: number, isRead: boolean): void {
    setManualUnread('article', articleId, isRead)
    void store.toggleArticleRead(articleId, isRead)
  }

  function handleClusterRead(item: StreamItem, isRead: boolean): void {
    setManualUnread('cluster', item.id, isRead)
    void store.toggleClusterRead(item.id, { item, isRead })
  }

  function expandFocused(): void {
    const item = items[focus.itemIndex]
    if (!item) return

    if (item.is_dimmed && !peekUnfolded.has(item.id)) {
      peekItem(item.id)
      return
    }

    if (focus.subIndex !== null) {
      if (item.kind !== 'cluster') return
      const article = item.articles[focus.subIndex]
      if (!article || openSubArticles.has(article.id)) return
      openSubArticle(article.id)
      return
    }

    if (item.kind === 'cluster') {
      const sourcesOpen = defaultSourcesCollapsed
        ? expandedClusters.has(item.id)
        : !foldedClusters.has(item.id)
      if (!sourcesOpen) {
        if (defaultSourcesCollapsed) {
          setExpandedClusters((current) => addToSet(current, item.id))
        } else {
          setFoldedClusters((current) => removeFromSet(current, item.id))
        }
        return
      }
      if (item.articles.length > 0) {
        const target: FocusTarget = { itemIndex: focus.itemIndex, subIndex: 0 }
        setFocus(target)
        openSubArticle(item.articles[0].id)
        window.setTimeout(() => revealFocus(target), 0)
      }
      return
    }

    if (!openArticles.has(item.id)) {
      setOpenArticles((current) => addToSet(current, item.id))
      ensureArticle(item.id)
    }
  }

  function collapseFocused(): void {
    const item = items[focus.itemIndex]
    if (!item) return

    if (item.is_dimmed && peekUnfolded.has(item.id)) {
      setPeekUnfolded((current) => removeFromSet(current, item.id))
      const anchor = focus
      window.setTimeout(() => revealFocus(anchor), 0)
      return
    }

    if (focus.subIndex !== null) {
      const article =
        item.kind === 'cluster' ? item.articles[focus.subIndex] : undefined
      if (!article) return
      if (openSubArticles.has(article.id)) {
        closeSubArticle(article.id)
        const anchor = focus
        window.setTimeout(() => revealFocus(anchor), 0)
        return
      }
      const target: FocusTarget = { itemIndex: focus.itemIndex, subIndex: null }
      setFocus(target)
      revealFocus(target)
      return
    }

    if (item.kind === 'cluster') {
      const sourcesOpen = defaultSourcesCollapsed
        ? expandedClusters.has(item.id)
        : !foldedClusters.has(item.id)
      if (sourcesOpen) {
        if (defaultSourcesCollapsed) {
          setExpandedClusters((current) => removeFromSet(current, item.id))
        } else {
          setFoldedClusters((current) => addToSet(current, item.id))
        }
      }
      return
    }

    if (openArticles.has(item.id)) {
      setOpenArticles((current) => removeFromSet(current, item.id))
      const anchor = focus
      window.setTimeout(() => revealFocus(anchor), 0)
    }
  }

  function toggleOpenFocused(): void {
    const item = items[focus.itemIndex]
    if (!item) return

    if (item.is_dimmed && !peekUnfolded.has(item.id)) {
      peekItem(item.id)
      return
    }

    if (focus.subIndex !== null) {
      const article =
        item.kind === 'cluster' ? item.articles[focus.subIndex] : undefined
      if (article) toggleSubArticle(article.id)
      return
    }

    if (item.kind === 'cluster') {
      toggleClusterSources(item.id)
      return
    }

    toggleStandalone(item.id)
  }

  function toggleReadFocused(): void {
    const item = items[focus.itemIndex]
    if (!item) return
    if (focus.subIndex !== null) {
      const article =
        item.kind === 'cluster' ? item.articles[focus.subIndex] : undefined
      if (article) handleArticleRead(article.id, !article.is_read)
      return
    }
    if (item.kind === 'cluster') {
      handleClusterRead(item, !item.is_read)
    } else {
      handleArticleRead(item.id, !item.is_read)
    }
  }

  function toggleSaveFocused(): void {
    const item = items[focus.itemIndex]
    if (!item) return
    const article = articleForFocus()
    const articleId = article?.id ?? item.id
    const isSaved = article?.is_saved ?? item.is_saved
    void store.toggleSave(articleId, !isSaved)
  }

  function toggleFeedbackFocused(value: 1 | -1): void {
    const item = items[focus.itemIndex]
    if (!item) return
    const next = item.feedback_value === value ? 0 : value
    if (item.kind === 'cluster') {
      void store.setFeedback('cluster', item.id, next)
    } else {
      void store.setFeedback('article', item.id, next)
    }
    if (value === -1 && next === -1) {
      setPeekUnfolded((current) => removeFromSet(current, item.id))
      if (focus.subIndex !== null) {
        setFocus({ itemIndex: focus.itemIndex, subIndex: null })
      }
    }
  }

  function runSwipeAction(action: SwipeAction, index: number): void {
    const item = items[index]
    if (!item || action === 'off') return

    if (action === 'read') {
      const nextRead = !item.is_read
      const applyRead = (isRead: boolean): void => {
        if (item.kind === 'cluster') handleClusterRead(item, isRead)
        else handleArticleRead(item.id, isRead)
      }
      applyRead(nextRead)
      store.showToast({
        message: nextRead ? 'Marked read' : 'Marked unread',
        undo: () => applyRead(!nextRead),
      })
      return
    }

    if (action === 'save') {
      if (item.kind === 'cluster') {
        const savedIds = item.articles
          .filter((article) => articles[article.id]?.is_saved ?? article.is_saved)
          .map((article) => article.id)
        if (savedIds.length > 0) {
          void Promise.all(savedIds.map((id) => store.toggleSave(id, false)))
          store.showToast({
            message: 'Removed from saved',
            undo: () => {
              void Promise.all(savedIds.map((id) => store.toggleSave(id, true)))
            },
          })
          return
        }
        const lead = item.articles[0]
        if (!lead) return
        void store.toggleSave(lead.id, true)
        store.showToast({
          message: 'Saved',
          undo: () => {
            void store.toggleSave(lead.id, false)
          },
        })
        return
      }
      const isSaved = articles[item.id]?.is_saved ?? item.is_saved
      void store.toggleSave(item.id, !isSaved)
      store.showToast({
        message: isSaved ? 'Removed from saved' : 'Saved',
        undo: () => {
          void store.toggleSave(item.id, isSaved)
        },
      })
      return
    }

    const nextValue: -1 | 0 = item.is_dimmed ? 0 : -1
    const previousValue = item.feedback_value
    void store.setFeedback(item.kind, item.id, nextValue)
    store.showToast({
      message:
        nextValue === -1 ? 'Showing less like this' : 'Restored to stream',
      undo: () => store.setFeedback(item.kind, item.id, previousValue),
    })
  }

  function openOriginalFocused(): void {
    const item = items[focus.itemIndex]
    if (!item) return
    const article = articleForFocus()
    const url =
      article?.url ??
      (item.kind === 'article' ? item.url : undefined) ??
      item.articles[0]?.url
    const safe = safeExternalUrl(url)
    if (safe) {
      window.open(safe, '_blank', 'noopener,noreferrer')
    }
  }

  function markWholeStreamRead(): void {
    if (store.scope === 'frontpage' || store.scope === 'saved') {
      return
    }
    if (wholeScopeUnreadCount > 50) {
      const subject =
        store.scope === 'feed'
          ? 'articles in this feed'
          : store.scope === 'topic'
            ? 'articles in this topic'
            : 'stories'
      const confirmed = window.confirm(
        `Mark all ${wholeScopeUnreadCount} unread ${subject} read?`,
      )
      if (!confirmed) return
    }
    void store.markAllRead()
  }

  function handleEscape(): void {
    if (quickSwitcherOpen) {
      setQuickSwitcherOpen(false)
      return
    }
    if (shortcutsOpen) {
      setShortcutsOpen(false)
      return
    }
    if (feedManagerOpen) {
      setFeedManagerOpen(false)
      setEditFeedId(null)
      return
    }
    const item = items[focus.itemIndex]
    if (item && focus.subIndex !== null) {
      const article =
        item.kind === 'cluster' ? item.articles[focus.subIndex] : undefined
      if (article && openSubArticles.has(article.id)) {
        closeSubArticle(article.id)
        return
      }
      if (article) {
        setFocus({ itemIndex: focus.itemIndex, subIndex: null })
        return
      }
    }
    if (item?.kind === 'article' && openArticles.has(item.id)) {
      setOpenArticles((current) => removeFromSet(current, item.id))
      return
    }
    if (item?.is_dimmed && peekUnfolded.has(item.id)) {
      setPeekUnfolded((current) => removeFromSet(current, item.id))
      return
    }
    if (document.activeElement instanceof HTMLElement) {
      document.activeElement.blur()
    }
  }

  useEffect(() => {
    if (!shortcutsOpen) return
    const onKeyDown = (event: KeyboardEvent): void => {
      if (event.key === 'Escape') {
        event.preventDefault()
        setShortcutsOpen(false)
      }
    }
    document.addEventListener('keydown', onKeyDown)
    return () => document.removeEventListener('keydown', onKeyDown)
  }, [shortcutsOpen])

  useKeyboardNav({
    enabled:
      !ignoreTarget &&
      !feedManagerOpen &&
      !topicManagerOpen &&
      !shortcutsOpen &&
      !quickSwitcherOpen &&
      !settingsOpen &&
      !store.offerPasskeyEnrollment,
    focus,
    itemCount: items.length,
    getSubCount: subCount,
    onFocusChange: setFocus,
    onAdvancePast: markAdvancedPast,
    onExpand: expandFocused,
    onCollapse: collapseFocused,
    onToggleOpen: toggleOpenFocused,
    onToggleRead: toggleReadFocused,
    onToggleSave: toggleSaveFocused,
    onToggleInto: () => toggleFeedbackFocused(1),
    onToggleNotInto: () => toggleFeedbackFocused(-1),
    onOpenOriginal: openOriginalFocused,
    onToggleSort: store.toggleSort,
    onMarkAllRead: markWholeStreamRead,
    onJumpAllUnread: () => store.selectScope('all'),
    onJumpSaved: () => store.selectScope('saved'),
    onJumpFrontPage: () => store.selectScope('frontpage'),
    onOpenQuickSwitcher: () => setQuickSwitcherOpen(true),
    onFocusSearch: () => searchRef.current?.focus(),
    onToggleShortcuts: () => setShortcutsOpen((open) => !open),
    onEscape: handleEscape,
    navLock: navLockRef,
  })

  const swipe = useSwipeTriage({
    rightEnabled: settings.swipeRightAction !== 'off',
    leftEnabled: settings.swipeLeftAction !== 'off',
    onSwipeRight: (index) => runSwipeAction(settings.swipeRightAction, index),
    onSwipeLeft: (index) => runSwipeAction(settings.swipeLeftAction, index),
  })

  useScrollAutoRead({
    enabled: autoReadEnabled,
    items,
    peekUnfolded,
    resetKey: `${scope}:${scopeId ?? ''}:${sort}:${filter}:${query}`,
    navLock: navLockRef,
    manuallyUnreadKeys,
    onMarkRead: markAdvancedPast,
  })

  const loadMoreSentinelRef = useInfiniteScroll({
    enabled: store.scope !== 'frontpage',
    hasMore: store.hasMore,
    loading: store.loading,
    loadingMore: store.loadingMore,
    blocked: store.isOffline || Boolean(store.loadMoreError),
    onLoadMore: () => void store.loadMore(),
  })

  const title = streamTitle(store)
  const activeFeed =
    store.scope === 'feed' && store.scopeId != null
      ? (store.sidebar?.feeds.find((feed) => feed.id === store.scopeId) ?? null)
      : null
  const activeTopic =
    store.scope === 'topic' && store.scopeId != null
      ? (store.sidebar?.topics.find((topic) => topic.id === store.scopeId) ?? null)
      : null
  const wholeScopeLabel =
    store.scope === 'feed'
      ? 'Mark whole feed as read'
      : store.scope === 'topic'
        ? 'Mark whole topic as read'
        : 'Mark all stories as read'
  const wholeScopeUnreadCount =
    store.scope === 'feed'
      ? (activeFeed?.unread_count ?? 0)
      : store.scope === 'topic'
        ? (activeTopic?.unread_count ?? 0)
        : (store.sidebar?.all_unread ?? 0)
  const loadedUnreadCount = items.filter((item) => !item.is_read).length
  const activeCustomTopic =
    store.scope === 'topic' && store.scopeId != null
      ? (store.sidebar?.topics.find(
          (topic) => topic.id === store.scopeId && topic.source === 'manual',
        ) ?? null)
      : null

  useEffect(() => {
    setConfirmingHeaderDelete(false)
    setConfirmingHeaderTopicDelete(false)
  }, [store.scope, store.scopeId])

  function openFeedManager(feedId: number | null = null): void {
    setMobileOpen(false)
    setEditFeedId(feedId)
    setFeedManagerOpen(true)
  }

  function openTopicManager(topicId: number | null = null): void {
    setMobileOpen(false)
    setEditTopicId(topicId)
    setTopicManagerOpen(true)
  }

  const pullToRefresh = usePullToRefresh({
    onRefresh: () => store.syncNow(),
    disabled:
      feedManagerOpen ||
      topicManagerOpen ||
      settingsOpen ||
      shortcutsOpen ||
      quickSwitcherOpen ||
      mobileOpen || store.offerPasskeyEnrollment,
  })

  function handleMobileStreamTab(): void {
    setMobileOpen(false)
    setMobileSearchOpen(false)
    if (store.scope === 'all' && store.scopeId === null) {
      window.scrollTo({ top: 0, behavior: 'smooth' })
      return
    }
    selectScope('all', null)
  }

  function handleMobileFrontPageTab(): void {
    setMobileOpen(false)
    setMobileSearchOpen(false)
    if (store.scope === 'frontpage') {
      window.scrollTo({ top: 0, behavior: 'smooth' })
      return
    }
    selectScope('frontpage', null)
  }

  function handleMobileSavedTab(): void {
    setMobileOpen(false)
    setMobileSearchOpen(false)
    if (store.scope === 'saved') {
      window.scrollTo({ top: 0, behavior: 'smooth' })
      return
    }
    selectScope('saved', null)
  }

  function handleToggleMobileSearch(): void {
    setMobileOpen(false)
    setMobileStreamMenuOpen(false)
    if (store.scope === 'frontpage') {
      selectScope('all', null)
    }
    setMobileSearchOpen((wasOpen) => {
      const next = !wasOpen
      if (next) {
        window.setTimeout(() => mobileSearchRef.current?.focus(), 0)
      }
      return next
    })
  }

  function openTopicFromFrontPage(topicId: number): void {
    selectScope('topic', topicId)
  }

  async function deleteTopicById(id: number): Promise<void> {
    const topicName =
      store.sidebar?.topics.find((topic) => topic.id === id)?.name ?? 'topic'
    await apiClient.deleteTopic(id)
    setConfirmingHeaderTopicDelete(false)
    await store.refreshSidebar()
    if (store.scope === 'topic' && store.scopeId === id) {
      selectScope('all', null)
    }
    store.showToast({ message: `Deleted topic ${topicName}` })
  }

  async function handleHeaderTopicDelete(id: number): Promise<void> {
    if (deletingHeaderTopic) return
    setDeletingHeaderTopic(true)
    try {
      await deleteTopicById(id)
    } catch (error) {
      setConfirmingHeaderTopicDelete(false)
      const message =
        error instanceof Error && error.message
          ? error.message
          : 'Could not delete topic'
      store.showToast({ message })
    } finally {
      setDeletingHeaderTopic(false)
    }
  }

  async function deleteFeedById(id: number): Promise<void> {
    const feedTitle =
      store.sidebar?.feeds.find((feed) => feed.id === id)?.title ?? 'feed'
    await apiClient.deleteFeed(id)
    setConfirmingHeaderDelete(false)
    await store.refreshSidebar()
    if (store.scope === 'feed' && store.scopeId === id) {
      selectScope('all', null)
    } else {
      await store.refresh()
    }
    store.showToast({ message: `Unsubscribed from ${feedTitle}` })
  }

  async function handleHeaderDelete(id: number): Promise<void> {
    if (deletingHeaderFeed) return
    setDeletingHeaderFeed(true)
    try {
      await deleteFeedById(id)
    } catch (error) {
      setConfirmingHeaderDelete(false)
      const message =
        error instanceof Error && error.message
          ? error.message
          : 'Could not unsubscribe from feed'
      store.showToast({ message })
    } finally {
      setDeletingHeaderFeed(false)
    }
  }

  return (
    <IgnoreContext.Provider value={{
      feeds: store.sidebar?.feeds ?? [],
      open: setIgnoreTarget,
      refresh: store.refreshIgnoreRules,
      offline: store.isOffline,
    }}>
    {ignoreTarget && <IgnoreDialog article={ignoreTarget} close={() => setIgnoreTarget(null)} />}
    <div
      className="edition-app-shell edition-reader-shell flex bg-canvas text-ink"
      data-duo-gutter={gutterSide ?? undefined}
      data-text-size={settings.textSize === 'large' ? 'large' : undefined}
    >
      <Sidebar
        sidebar={store.sidebar}
        activeScope={store.scope}
        scopeId={store.scopeId}
        mobileOpen={mobileOpen}
        onCloseMobile={() => setMobileOpen(false)}
        onSelectScope={selectScope}
        onTopicFeedback={(topicId, value) =>
          void store.setFeedback('topic', topicId, value)
        }
        onAddFeed={() => openFeedManager(null)}
        onOpenSettings={() => { setMobileOpen(false); setSettingsOpen(true) }}
        onManageTopics={() => openTopicManager(null)}
        syncMeta={store.syncMeta}
        syncing={store.syncing}
        isOffline={store.isOffline}
        pendingSyncCount={store.pendingSyncCount}
        onSyncNow={() => void store.syncNow()}
      />

      <div className="flex min-w-0 flex-1 flex-col">
        <header className="edition-desktop-header sticky top-0 z-20 hidden min-h-[56px] items-center gap-2 border-b border-border bg-canvas/92 pt-[var(--safe-top)] pl-[calc(1rem+var(--safe-left))] pr-[calc(1rem+var(--safe-right))] backdrop-blur-xl md:flex lg:gap-3 lg:pl-[calc(1.5rem+var(--safe-left))] lg:pr-[calc(1.5rem+var(--safe-right))]">
          <h1 className="min-w-0 truncate text-base font-semibold tracking-[-0.015em] text-ink">
            {title}
          </h1>
          {store.scope !== 'frontpage' ? (
            <>
              <div
                role="group"
                aria-label="Sort order"
                className="flex shrink-0 items-center rounded-lg bg-surface p-0.5 ring-1 ring-inset ring-border/80"
              >
                <button
                  type="button"
                  aria-pressed={sort === 'ranked'}
                  onClick={() => store.setSort('ranked')}
                  className={segmentClass(sort === 'ranked')}
                >
                  Ranked
                </button>
                <button
                  type="button"
                  aria-pressed={sort === 'chrono'}
                  onClick={() => store.setSort('chrono')}
                  className={segmentClass(sort === 'chrono')}
                >
                  Chrono<span className="hidden xl:inline">logical</span>
                </button>
              </div>
              <div
                role="group"
                aria-label="Read filter"
                className="flex shrink-0 items-center rounded-lg bg-surface p-0.5 ring-1 ring-inset ring-border/80"
              >
                <button
                  type="button"
                  aria-pressed={filter === 'unread'}
                  onClick={() => store.setFilter('unread')}
                  className={segmentClass(filter === 'unread')}
                >
                  Unread
                </button>
                <button
                  type="button"
                  aria-pressed={filter === 'all'}
                  onClick={() => store.setFilter('all')}
                  className={segmentClass(filter === 'all')}
                >
                  All
                </button>
              </div>
            </>
          ) : null}
          <div className="ml-auto flex min-w-0 items-center gap-1.5 lg:gap-2">
            {activeFeed ? (
              <div className="flex shrink-0 items-center gap-1">
                <button
                  type="button"
                  aria-label="Edit feed"
                  onClick={() => openFeedManager(activeFeed.id)}
                  className="h-8 shrink-0 rounded-lg border border-border bg-canvas px-2.5 text-[13px] font-medium text-prose transition-colors duration-150 hover:bg-surface-hover hover:text-ink"
                >
                  Edit
                </button>
                {confirmingHeaderDelete ? (
                  <>
                    <button
                      type="button"
                      disabled={deletingHeaderFeed}
                      aria-label={`Confirm unsubscribe from ${activeFeed.title}`}
                      onClick={() => void handleHeaderDelete(activeFeed.id)}
                      className="h-8 shrink-0 rounded-lg bg-crimson-fill px-2.5 text-[13px] font-medium text-white transition-colors duration-150 hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-60"
                    >
                      {deletingHeaderFeed ? 'Removing...' : 'Confirm'}
                    </button>
                    <button
                      type="button"
                      disabled={deletingHeaderFeed}
                      onClick={() => setConfirmingHeaderDelete(false)}
                      className="h-8 shrink-0 rounded-lg px-2 text-[13px] font-medium text-muted transition-colors duration-150 hover:bg-surface-hover hover:text-ink disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      Cancel
                    </button>
                  </>
                ) : (
                  <button
                    type="button"
                    aria-label={`Unsubscribe from ${activeFeed.title}`}
                    onClick={() => setConfirmingHeaderDelete(true)}
                    className="h-8 shrink-0 rounded-lg px-2 text-[13px] font-medium text-muted transition-colors duration-150 hover:bg-crimson-soft hover:text-crimson"
                  >
                    Unsubscribe
                  </button>
                )}
              </div>
            ) : null}
            {activeCustomTopic ? (
              <div className="flex shrink-0 items-center gap-1">
                <button
                  type="button"
                  aria-label="Edit topic"
                  onClick={() => openTopicManager(activeCustomTopic.id)}
                  className="h-8 shrink-0 rounded-lg border border-border bg-canvas px-2.5 text-[13px] font-medium text-prose transition-colors duration-150 hover:bg-surface-hover hover:text-ink"
                >
                  Edit
                </button>
                {confirmingHeaderTopicDelete ? (
                  <>
                    <button
                      type="button"
                      disabled={deletingHeaderTopic}
                      aria-label={`Confirm delete topic ${activeCustomTopic.name}`}
                      onClick={() => void handleHeaderTopicDelete(activeCustomTopic.id)}
                      className="h-8 shrink-0 rounded-lg bg-crimson-fill px-2.5 text-[13px] font-medium text-white transition-colors duration-150 hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-60"
                    >
                      {deletingHeaderTopic ? 'Deleting...' : 'Confirm'}
                    </button>
                    <button
                      type="button"
                      disabled={deletingHeaderTopic}
                      onClick={() => setConfirmingHeaderTopicDelete(false)}
                      className="h-8 shrink-0 rounded-lg px-2 text-[13px] font-medium text-muted transition-colors duration-150 hover:bg-surface-hover hover:text-ink disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      Cancel
                    </button>
                  </>
                ) : (
                  <button
                    type="button"
                    aria-label={`Delete topic ${activeCustomTopic.name}`}
                    onClick={() => setConfirmingHeaderTopicDelete(true)}
                    className="h-8 shrink-0 rounded-lg px-2 text-[13px] font-medium text-muted transition-colors duration-150 hover:bg-crimson-soft hover:text-crimson"
                  >
                    Delete
                  </button>
                )}
              </div>
            ) : null}
            <div className="relative">
              <IconSearch className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-subtle" />
              <input
                ref={searchRef}
                type="search"
                aria-label="Search"
                placeholder="Search..."
                value={query}
                onFocus={() => {
                  if (store.scope === 'frontpage') {
                    selectScope('all', null)
                  }
                }}
                onChange={(event) => store.setQuery(event.target.value)}
                className="h-8 w-28 rounded-lg border border-transparent bg-surface pl-8 pr-2.5 text-[13px] text-ink placeholder:text-subtle transition-colors duration-150 focus:border-cobalt focus:bg-canvas focus:outline-none lg:w-40 xl:w-48"
              />
            </div>
            {store.scope !== 'frontpage' && store.scope !== 'saved' ? (
              <div ref={desktopMarkAllRef} className="relative">
                <button
                  type="button"
                  data-testid="desktop-mark-all-read"
                  aria-haspopup="menu"
                  aria-expanded={desktopMarkAllOpen}
                  onClick={() => setDesktopMarkAllOpen((open) => !open)}
                  className="h-8 shrink-0 whitespace-nowrap rounded-lg px-2 text-[13px] font-medium text-muted transition-colors duration-150 hover:bg-surface-hover hover:text-ink lg:px-2.5"
                >
                  Mark all as read
                </button>
                {desktopMarkAllOpen ? (
                  <div
                    role="menu"
                    aria-label="Mark all as read"
                    className="absolute right-0 top-full z-30 mt-1 w-64 rounded-xl border border-border bg-canvas p-1 shadow-lg"
                  >
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setDesktopMarkAllOpen(false)
                        void store.markLoadedRead()
                      }}
                      className="flex min-h-8 w-full items-center rounded-lg px-2.5 text-left text-[13px] text-prose transition-colors duration-150 hover:bg-surface-hover"
                    >
                      Mark loaded as read
                      {loadedUnreadCount > 0 ? ` (${loadedUnreadCount})` : ''}
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setDesktopMarkAllOpen(false)
                        markWholeStreamRead()
                      }}
                      className="flex min-h-8 w-full items-center rounded-lg px-2.5 text-left text-[13px] text-prose transition-colors duration-150 hover:bg-surface-hover"
                    >
                      {wholeScopeLabel}
                      {wholeScopeUnreadCount > 0
                        ? ` (${wholeScopeUnreadCount})`
                        : ''}
                    </button>
                  </div>
                ) : null}
              </div>
            ) : null}
            <button
              type="button"
              aria-label="Settings"
              onClick={() => setSettingsOpen(true)}
              className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-border text-muted transition-colors duration-150 hover:bg-surface-hover hover:text-ink"
            >
              <IconSettings className="h-4 w-4" />
            </button>
            <button
              type="button"
              aria-label="Keyboard shortcuts"
              onClick={() => setShortcutsOpen((open) => !open)}
              className="hidden h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-border text-[13px] font-medium text-muted transition-colors duration-150 hover:bg-surface-hover hover:text-ink lg:flex"
            >
              ?
            </button>
            {auth?.auth_enabled ? (
              <button
                type="button"
                aria-label="Sign out"
                onClick={() => void store.logout().catch(() => {})}
                className="h-8 shrink-0 rounded-lg px-2.5 text-[13px] font-medium text-muted transition-colors duration-150 hover:bg-surface-hover hover:text-ink"
              >
                Sign out
              </button>
            ) : null}
          </div>
        </header>

        <header className="edition-mobile-chrome edition-glass-bar sticky top-0 z-20 pt-[var(--safe-top)] md:hidden">
          <div
            data-testid="mobile-header-row"
            className="edition-mobile-header-row flex min-h-[52px] items-center gap-1.5 pl-2 pr-[calc(0.5rem+var(--safe-right))] py-1"
          >
            {store.scope === 'topic' || store.scope === 'feed' ? (
              <button
                type="button"
                data-testid="mobile-back-to-edition"
                aria-label="Back to Edition"
                onClick={() => selectScope('frontpage', null)}
                className="flex h-11 w-11 shrink-0 items-center justify-center rounded-full focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-cobalt"
              >
                <span className="edition-glass-orb">
                  <IconArrowLeft className="h-4 w-4" />
                </span>
              </button>
            ) : null}

            <h1 className="min-w-0 flex-1 truncate text-[17px] font-bold tracking-[-0.02em] text-ink">
              {title}
            </h1>

            {store.scope === 'frontpage' ? (
              <>
                <button
                  type="button"
                  aria-label="Settings"
                  onClick={() => setSettingsOpen(true)}
                  className="flex h-11 w-11 shrink-0 items-center justify-center rounded-full focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-cobalt"
                >
                  <span className="edition-glass-orb">
                    <IconSettings className="h-4 w-4" />
                  </span>
                </button>
                <button
                  type="button"
                  aria-label="Search"
                  data-testid="mobile-header-search"
                  onClick={handleToggleMobileSearch}
                  className="flex h-11 w-11 shrink-0 items-center justify-center rounded-full focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-cobalt"
                >
                  <span className="edition-glass-orb">
                    <IconSearch className="h-4 w-4" />
                  </span>
                </button>
              </>
            ) : (
              <>
                {store.scope === 'all' ||
                store.scope === 'topic' ||
                store.scope === 'feed' ||
                store.scope === 'saved' ? (
                  <div
                    role="group"
                    aria-label="Mobile read filter"
                    className="edition-glass-segment shrink-0 px-0.5"
                  >
                    <button
                      type="button"
                      aria-pressed={filter === 'all'}
                      onClick={() => store.setFilter('all')}
                      className="edition-glass-segment-btn"
                    >
                      All
                    </button>
                    <button
                      type="button"
                      aria-pressed={filter === 'unread'}
                      onClick={() => store.setFilter('unread')}
                      className="edition-glass-segment-btn"
                    >
                      Unread
                    </button>
                  </div>
                ) : null}
                <div
                  ref={mobileStreamMenuRef}
                  className="relative flex shrink-0 items-center gap-1.5"
                >
                  <button
                    type="button"
                    data-testid="mobile-stream-options"
                    aria-label="Stream options"
                    aria-expanded={mobileStreamMenuOpen}
                    onClick={() => setMobileStreamMenuOpen((open) => !open)}
                    className="flex h-11 w-11 shrink-0 items-center justify-center rounded-full focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-cobalt"
                  >
                    <span className="edition-glass-orb">
                      <IconSliders className="h-4 w-4" />
                    </span>
                  </button>
                  {mobileStreamMenuOpen ? (
                    <div
                      data-testid="mobile-stream-options-popover"
                      className="edition-glass-popover absolute right-0 top-full z-30 mt-2 w-64 max-w-[calc(100vw-2rem)] rounded-2xl p-1"
                    >
                      <StreamOptionButton
                        label="Ranked"
                        selected={sort === 'ranked'}
                        onClick={() => {
                          store.setSort('ranked')
                          setMobileStreamMenuOpen(false)
                        }}
                      />
                      <StreamOptionButton
                        label="Chronological"
                        selected={sort === 'chrono'}
                        onClick={() => {
                          store.setSort('chrono')
                          setMobileStreamMenuOpen(false)
                        }}
                      />
                      <div className="my-1 h-px bg-border/70" />
                      {store.scope === 'all' ||
                      store.scope === 'topic' ||
                      store.scope === 'feed' ? (
                        <>
                          <StreamOptionButton
                            label={`Mark loaded as read${
                              loadedUnreadCount > 0
                                ? ` (${loadedUnreadCount})`
                                : ''
                            }`}
                            onClick={() => {
                              setMobileStreamMenuOpen(false)
                              void store.markLoadedRead()
                            }}
                          />
                          <StreamOptionButton
                            label={`${wholeScopeLabel}${
                              wholeScopeUnreadCount > 0
                                ? ` (${wholeScopeUnreadCount})`
                                : ''
                            }`}
                            onClick={() => {
                              setMobileStreamMenuOpen(false)
                              markWholeStreamRead()
                            }}
                          />
                        </>
                      ) : null}
                      {activeFeed ? (
                        <StreamOptionButton
                          label="Edit feed"
                          onClick={() => {
                            setMobileStreamMenuOpen(false)
                            openFeedManager(activeFeed.id)
                          }}
                        />
                      ) : null}
                      {activeCustomTopic ? (
                        <StreamOptionButton
                          label="Edit topic"
                          onClick={() => {
                            setMobileStreamMenuOpen(false)
                            openTopicManager(activeCustomTopic.id)
                          }}
                        />
                      ) : null}
                    </div>
                  ) : null}
                  <button
                    type="button"
                    aria-label="Search"
                    data-testid="mobile-header-search"
                    onClick={handleToggleMobileSearch}
                    className="flex h-11 w-11 shrink-0 items-center justify-center rounded-full focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-cobalt"
                  >
                    <span className="edition-glass-orb">
                      <IconSearch className="h-4 w-4" />
                    </span>
                  </button>
                </div>
              </>
            )}
          </div>

          {mobileSearchOpen || query.length > 0 ? (
            <div
              data-testid="mobile-search-bar"
              className="flex flex-wrap items-center gap-2 border-t border-border-subtle safe-px-4 py-2.5"
            >
              <div className="relative min-w-0 flex-1">
                <IconSearch className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-subtle" />
                <input
                  ref={mobileSearchRef}
                  type="search"
                  aria-label="Search stories"
                  placeholder="Search stories..."
                  value={query}
                  onChange={(event) => store.setQuery(event.target.value)}
                  className="h-9 w-full rounded-lg border border-transparent bg-surface pl-8 pr-3 text-sm text-ink placeholder:text-subtle focus:border-cobalt focus:bg-canvas focus:outline-none"
                />
              </div>
              {store.scope !== 'saved' ? (
                <button
                  type="button"
                  onClick={() => {
                    if (query.length > 0) {
                      void store.markLoadedRead()
                    } else {
                      markWholeStreamRead()
                    }
                  }}
                  className="min-h-[44px] shrink-0 rounded-lg border border-border bg-canvas px-2.5 text-[13px] font-medium text-prose transition-colors duration-150 hover:bg-surface-hover"
                >
                  {query.length > 0 ? 'Mark results as read' : 'Mark all as read'}
                </button>
              ) : null}
            </div>
          ) : null}
        </header>
        {store.isOffline || store.pendingSyncCount > 0 ? (
          <div
            role="status"
            data-testid="offline-status-bar"
            className="flex items-center justify-between gap-3 border-b border-border bg-surface safe-px-banner py-1.5 text-[13px] text-muted"
          >
            <span className="inline-flex min-w-0 items-center gap-2">
              {store.syncing ? (
                <IconRefresh className="h-3.5 w-3.5 shrink-0 animate-spin text-cobalt" />
              ) : (
                <IconCloudOff className="h-3.5 w-3.5 shrink-0 text-subtle" />
              )}
              <span className="truncate">
                {store.syncing
                  ? 'Syncing changes...'
                  : store.isOffline
                    ? store.pendingSyncCount > 0
                      ? `Offline · ${store.pendingSyncCount} ${store.pendingSyncCount === 1 ? 'change' : 'changes'} waiting to sync`
                      : store.syncMeta && store.syncMeta.articleCount > 0
                        ? `Offline · ${store.syncMeta.articleCount} stories ready`
                        : 'Offline · Reading cached stories'
                    : `${store.pendingSyncCount} ${store.pendingSyncCount === 1 ? 'change' : 'changes'} waiting to sync`}
              </span>
            </span>
            {!store.isOffline && !store.syncing && store.pendingSyncCount > 0 ? (
              <button
                type="button"
                onClick={() => void store.syncNow()}
                className="shrink-0 font-medium text-cobalt hover:text-cobalt-hover"
              >
                Sync now
              </button>
            ) : null}
          </div>
        ) : null}

        {store.error ? (
          <div
            role="alert"
            className="flex items-center justify-between gap-3 border-b border-crimson-border bg-crimson-soft safe-px-banner py-2 text-sm text-crimson"
          >
            <span>{store.error}</span>
            <button
              type="button"
              aria-label="Dismiss error"
              onClick={store.clearError}
              className="flex h-6 w-6 shrink-0 items-center justify-center rounded text-base leading-none text-crimson transition-colors hover:bg-crimson-soft-hover"
            >
              ×
            </button>
          </div>
        ) : null}

        {saveToast ? (
          <div
            role="status"
            data-testid="save-status"
            className="flex items-center justify-between gap-3 border-b border-border bg-surface safe-px-banner py-1.5 text-[13px] text-muted"
          >
            <span>{saveToast}</span>
            <button
              type="button"
              aria-label="Dismiss save notification"
              onClick={() => setSaveToast(null)}
              className="flex h-6 w-6 shrink-0 items-center justify-center rounded text-base leading-none text-subtle transition-colors hover:bg-surface-hover hover:text-ink"
            >
              ×
            </button>
          </div>
        ) : null}

        <main
          {...pullToRefresh.handlers}
          className="edition-main flex-1 pb-[calc(5.25rem+var(--safe-bottom))] md:pb-8"
        >
          {pullToRefresh.pullDistance > 0 || pullToRefresh.refreshing ? (
            <div
              role="status"
              data-testid="pull-to-refresh"
              style={{
                height: pullToRefresh.refreshing
                  ? 44
                  : Math.max(28, pullToRefresh.pullDistance),
              }}
              className="flex items-center justify-center gap-2 overflow-hidden border-b border-border-subtle bg-surface/70 text-[13px] font-medium text-muted transition-[height] duration-150 md:hidden"
            >
              <IconRefresh
                className={`h-4 w-4 ${
                  pullToRefresh.refreshing
                    ? 'animate-spin text-cobalt'
                    : pullToRefresh.armed
                      ? 'rotate-180 text-cobalt transition-transform duration-150'
                      : 'text-subtle transition-transform duration-150'
                }`}
              />
              <span>
                {pullToRefresh.refreshing
                  ? 'Refreshing...'
                  : pullToRefresh.armed
                    ? 'Release to refresh'
                    : 'Pull to refresh'}
              </span>
            </div>
          ) : null}
          {store.scope === 'frontpage' ? (
            <FrontPage
              edition={store.edition}
              editionList={store.editionList}
              selectedEditionId={store.selectedEditionId}
              editionLoading={store.editionLoading}
              generating={store.editionGenerating}
              aiEnabled={store.aiEnabled}
              sidebar={store.sidebar}
              isOffline={store.isOffline}
              onSelectTopic={openTopicFromFrontPage}
              onSelectAllUnread={() => selectScope('all', null)}
              onRefreshEdition={() => void store.refreshEdition()}
              onSelectEdition={(id) => void store.selectEdition(id)}
              onMarkTopicRead={(id) => void store.markTopicRead(id)}
              onTopicFeedback={(topicId, value) =>
                void store.setFeedback('topic', topicId, value)
              }
            />
          ) : (
            <>
              {store.scope === 'saved' ? (
                <SaveUrlBar
                  isOffline={store.isOffline}
                  onSaveUrl={(input) => store.saveUrl(input)}
                />
              ) : null}
              <StreamList
                items={items}
                sort={store.sort}
                focus={focus}
                openSubArticles={openSubArticles}
                openArticles={openArticles}
                foldedClusters={foldedClusters}
                compactCards={compactCards}
                defaultSourcesCollapsed={defaultSourcesCollapsed}
                expandedClusters={expandedClusters}
                swipeRightAction={settings.swipeRightAction}
                swipeLeftAction={settings.swipeLeftAction}
                peekUnfolded={peekUnfolded}
                articlesById={store.articles}
                loadingArticleIds={loadingArticleIds}
                loading={store.loading}
                swipe={swipe}
                previousCoverageByKey={store.previousCoverageByKey}
                loadingCoverageKeys={store.loadingCoverageKeys}
                coverageErrorsByKey={store.coverageErrorsByKey}
                onSelect={setFocus}
                onToggleSubArticles={toggleClusterSources}
                onToggleSubArticle={toggleSubArticle}
                onToggleStandalone={toggleStandalone}
                onPeek={peekItem}
                onLoadPreviousCoverage={(kind, id, refreshCoverage) =>
                  void store.loadPreviousCoverage(kind, id, refreshCoverage)
                }
                onArticleRead={handleArticleRead}
                onClusterRead={handleClusterRead}
                onSave={(articleId, isSaved) =>
                  void store.toggleSave(articleId, isSaved)
                }
                onRefetchSaved={async (articleId) => {
                  await store.refetchSaved(articleId)
                }}
                onUpdateSavedNote={async (articleId, note) => {
                  await store.updateSavedMeta(articleId, { note })
                }}
                onDeleteSaved={async (articleId) => {
                  await store.deleteSaved(articleId)
                }}
                onFeedback={(targetType, targetId, value) =>
                  void store.setFeedback(targetType, targetId, value)
                }
              />
              {store.hasMore || store.loadingMore || store.loadMoreError ? (
                <div
                  ref={loadMoreSentinelRef}
                  data-testid="stream-load-more-sentinel"
                  className="mx-auto flex max-w-[780px] flex-col items-center gap-2 border-t border-border safe-px-stream py-2"
                >
                  {store.loadingMore ? (
                    <span role="status" className="text-[13px] text-muted">
                      Loading more stories...
                    </span>
                  ) : store.loadMoreError ? (
                    <>
                      <span className="text-[13px] text-muted">
                        Couldn't load more stories
                      </span>
                      <button
                        type="button"
                        onClick={() => void store.loadMore()}
                        className="min-h-11 rounded-lg border border-border bg-canvas px-4 text-[13px] font-medium text-prose transition-colors duration-150 hover:bg-surface-hover hover:text-ink"
                      >
                        Retry
                      </button>
                    </>
                  ) : (
                    <span aria-hidden="true" className="h-8" />
                  )}
                </div>
              ) : null}
            </>
          )}
        </main>
      </div>

      <ShortcutsModal
        open={shortcutsOpen}
        onClose={() => setShortcutsOpen(false)}
      />
      <QuickSwitcher
        open={quickSwitcherOpen}
        topics={store.sidebar?.topics ?? []}
        feeds={store.sidebar?.feeds ?? []}
        onClose={() => setQuickSwitcherOpen(false)}
        onSelectTopic={(topic) => {
          selectScope('topic', topic.id)
          setQuickSwitcherOpen(false)
        }}
        onSelectFeed={(feed) => {
          selectScope('feed', feed.id)
          setQuickSwitcherOpen(false)
        }}
        onSaveUrl={(url) => {
          setQuickSwitcherOpen(false)
          selectScope('saved', null)
          void store.saveUrl({ url, saved_via: 'web' }).then(
            (res) =>
              setSaveToast(
                res.deduplicated
                  ? 'Already saved — moved to top'
                  : 'Saved to Read Later',
              ),
            () => setSaveToast('Could not save URL'),
          )
        }}
      />
      <FeedManagerModal
        open={feedManagerOpen}
        feeds={store.sidebar?.feeds ?? []}
        categories={store.sidebar?.categories ?? []}
        initialEditFeedId={editFeedId}
        onClose={() => {
          setFeedManagerOpen(false)
          setEditFeedId(null)
        }}
        exportOPMLUrl={apiClient.exportOPMLUrl}
        onDiscover={apiClient.discoverFeeds}
        onCreateFeed={async (input) => {
          await apiClient.createFeed(input)
          await store.refreshSidebar()
        }}
        onUpdateFeed={async (id, patch) => {
          await apiClient.updateFeed(id, patch)
          await store.refreshSidebar()
        }}
        onDeleteFeed={deleteFeedById}
        onImportOPML={async (file) => {
          await apiClient.importOPML(file)
          await store.refreshSidebar()
        }}
      />
      <TopicManagerModal
        open={topicManagerOpen}
        topics={store.sidebar?.topics ?? []}
        initialEditTopicId={editTopicId}
        onClose={() => {
          setTopicManagerOpen(false)
          setEditTopicId(null)
        }}
        onCreateTopic={async (input) => {
          await apiClient.createTopic(input)
          await store.refreshSidebar()
        }}
        onUpdateTopic={async (id, patch) => {
          await apiClient.updateTopic(id, patch)
          await store.refreshSidebar()
        }}
        onDeleteTopic={deleteTopicById}
        onPreviewTopic={apiClient.previewTopic}
      />

      <SettingsModal
        open={settingsOpen}
        settings={settings}
        onChange={updateSettings}
        onReset={resetSettings}
        onClose={() => setSettingsOpen(false)}
        isOffline={store.isOffline}
        auth={store.auth}
        onLoadPrompts={apiClient.getPrompts}
        onSavePrompt={apiClient.updatePrompt}
        onResetPrompt={apiClient.resetPrompt}
        onLoadTokens={() => apiClient.listTokens()}
        onCreateToken={(name) => apiClient.createToken(name)}
        onDeleteToken={(id) => apiClient.deleteToken(id)}
        onLoadPasskeys={accountEnabled ? apiClient.listPasskeys : undefined}
        onRegisterPasskey={accountEnabled ? store.registerPasskey : undefined}
        onDeletePasskey={
          accountEnabled
            ? async (id) => {
                await apiClient.deletePasskey(id)
                await store.refreshAuth()
              }
            : undefined
        }
        onChangePassword={accountEnabled ? apiClient.changePassword : undefined}
        onLogout={accountEnabled ? store.logout : undefined}
        onLogoutAll={accountEnabled ? store.logoutAll : undefined}
        releaseNotes={RELEASE_NOTES}
      />

      <PasskeyPromptModal
        open={store.offerPasskeyEnrollment}
        onRegisterPasskey={store.registerPasskey}
        onDismiss={store.dismissPasskeyPrompt}
      />

      <MobileTabBar
        activeScope={store.scope}
        libraryOpen={mobileOpen}
        unreadCount={store.sidebar?.all_unread ?? 0}
        savedCount={store.sidebar?.saved_count ?? 0}
        placement={mobileTabPlacement}
        searchOpen={mobileSearchOpen || query.length > 0}
        onSelectFrontPage={handleMobileFrontPageTab}
        onSelectStream={handleMobileStreamTab}
        onSelectSaved={handleMobileSavedTab}
        onToggleSearch={handleToggleMobileSearch}
        onOpenLibrary={() => {
          setMobileSearchOpen(false)
          setMobileOpen((open) => !open)
        }}
      />

      {store.toast ? (
        <div className="edition-mobile-toast pointer-events-none fixed inset-x-0 bottom-[calc(4.75rem+var(--safe-bottom))] z-50 flex justify-center safe-px-4 md:bottom-[calc(1.25rem+var(--safe-bottom))]">
          <div
            role="status"
            className="pointer-events-auto flex max-w-full items-center gap-3 rounded-lg border border-border/30 bg-toast-bg px-4 py-2.5 text-[13px] text-toast-ink shadow-lg"
          >
            <span>{store.toast.message}</span>
            {store.toast.undo ? (
              <button
                type="button"
                onClick={() => {
                  const undo = store.toast?.undo
                  if (undo) void undo()
                  store.dismissToast()
                }}
                className="font-medium text-blue-300 transition-colors hover:text-toast-ink hover:underline"
              >
                Undo
              </button>
            ) : null}
            <button
              type="button"
              aria-label="Dismiss notification"
              onClick={store.dismissToast}
              className="flex h-5 w-5 shrink-0 items-center justify-center rounded text-base leading-none text-toast-ink/70 transition-colors hover:text-toast-ink"
            >
              ×
            </button>
          </div>
        </div>
      ) : null}
    </div>
    </IgnoreContext.Provider>
  )
}
