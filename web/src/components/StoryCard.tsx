import { IgnoreButton } from './IgnoreRules'
import { useEffect, useId, useState } from 'react'
import type { JSX, ReactNode } from 'react'
import type {
  Article,
  CoverageKind,
  PreviousCoverage,
  StreamItem,
} from '../api/types'
import type { FocusTarget } from '../hooks/useKeyboardNav'
import { DEFAULT_SWIPE_THRESHOLD } from '../hooks/useSwipeTriage'
import {
  articleExcerpt,
  cleanExcerptText,
  extractPreviewImageUrl,
  formatAge,
} from '../lib/format'
import { sanitizeHtml } from '../lib/sanitizeHtml'
import type { SwipeAction } from '../lib/uxSettings'
import { safeExternalUrl } from '../lib/url'
import { ExpandedArticle } from './ExpandedArticle'
import {
  IconBookmark,
  IconCheck,
  IconChevron,
  IconHistory,
  IconLibrary,
  IconMinus,
  IconSliders,
  IconThumbDown,
  IconThumbUp,
} from './Icons'
import { PreviousCoveragePanel } from './PreviousCoveragePanel'
import { SubArticleRow } from './SubArticleRow'
import type { SwipeRowHandlers } from './StreamList'

export interface StoryCardProps {
  item: StreamItem
  index: number
  focus: FocusTarget
  openSubArticles: ReadonlySet<number>
  openArticles: ReadonlySet<number>
  foldedClusters: ReadonlySet<number>
  peekUnfolded: ReadonlySet<number>
  articlesById: Record<number, Article>
  loadingArticleIds: ReadonlySet<number>
  previousCoverageByKey?: Record<string, PreviousCoverage>
  loadingCoverageKeys?: Record<string, boolean>
  coverageErrorsByKey?: Record<string, string>
  onLoadPreviousCoverage?: (
    kind: CoverageKind,
    id: number,
    refresh?: boolean,
  ) => void
  swipeHandlers?: SwipeRowHandlers
  swipeOffsetX?: number
  swipeThreshold?: number
  onFocus: (target: FocusTarget) => void
  onToggleSubArticles: (clusterId: number) => void
  onToggleSubArticle: (articleId: number) => void
  onToggleStandalone: (articleId: number) => void
  onPeek: (itemId: number) => void
  onArticleRead: (articleId: number, isRead: boolean) => void
  onClusterRead: (item: StreamItem, isRead: boolean) => void
  onSave: (articleId: number, isSaved: boolean) => void
  onRefetchSaved?: (articleId: number) => Promise<void> | void
  onUpdateSavedNote?: (articleId: number, note: string) => Promise<void> | void
  onDeleteSaved?: (articleId: number) => Promise<void> | void
  onFeedback: (
    targetType: 'article' | 'cluster',
    targetId: number,
    value: -1 | 0 | 1,
  ) => void
  defaultSourcesCollapsed?: boolean
  expandedClusters?: ReadonlySet<number>
  swipeRightAction?: SwipeAction
  swipeLeftAction?: SwipeAction
  compactCards?: boolean
}

const pillBaseClass =
  'inline-flex min-h-[44px] items-center gap-1.5 rounded-full border px-3.5 text-[14px] font-medium transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-cobalt sm:min-h-[32px] sm:px-3 sm:text-[13px]'

const pillQuietClass =
  'border-border bg-canvas text-muted hover:bg-surface-hover hover:text-ink'

const tuneButtonClass =
  'inline-flex min-h-[32px] items-center gap-1 rounded-full px-2 text-[13px] font-medium transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-cobalt'

const tuneButtonQuietClass =
  'text-muted hover:bg-surface-hover hover:text-ink'

const actionButtonClass =
  'edition-action-btn inline-flex items-center justify-center gap-1 whitespace-nowrap px-1 text-[11.5px] font-medium sm:gap-1.5 sm:px-2 sm:text-[13px]'

function unreadDotClass(isRead: boolean): string {
  return isRead
    ? 'h-[6.5px] w-[6.5px] shrink-0 rounded-full border border-subtle/60'
    : 'h-[6.5px] w-[6.5px] shrink-0 rounded-full bg-cobalt'
}

function clusterSourceLabel(item: StreamItem): string {
  if (item.distinct_feed_count >= 2) return `${item.distinct_feed_count} sources`
  return `${item.article_count} ${item.article_count === 1 ? 'post' : 'posts'}`
}

function mutedBadge(item: StreamItem): string {
  if (item.kind === 'cluster') {
    const count =
      item.distinct_feed_count >= 2
        ? item.distinct_feed_count
        : item.article_count
    return `Muted · ${count} ${count === 1 ? 'source' : 'sources'}`
  }
  return `Muted · ${item.feed_title ?? 'Source'}`
}

function SwipeRowFrame({
  offsetX = 0,
  threshold = DEFAULT_SWIPE_THRESHOLD,
  isRead,
  isSaved,
  isMuted,
  swipeRightAction = 'read',
  swipeLeftAction = 'save',
  surfaceClassName,
  children,
}: {
  offsetX?: number
  threshold?: number
  isRead: boolean
  isSaved: boolean
  isMuted: boolean
  swipeRightAction?: SwipeAction
  swipeLeftAction?: SwipeAction
  surfaceClassName: string
  children: ReactNode
}): JSX.Element {
  const swipingRight = offsetX > 0
  const swipingLeft = offsetX < 0
  const armed = Math.abs(offsetX) >= threshold
  const rightTray = swipingRight
    ? swipeTray(swipeRightAction, { isRead, isSaved, isMuted })
    : null
  const leftTray = swipingLeft
    ? swipeTray(swipeLeftAction, { isRead, isSaved, isMuted })
    : null

  return (
    <div className="relative overflow-hidden">
      {rightTray ? (
        <div
          aria-hidden="true"
          data-swipe-tray="right"
          className={`pointer-events-none absolute inset-0 flex items-center justify-start px-5 transition-colors duration-150 ${
            armed ? rightTray.armedClass : rightTray.idleClass
          }`}
        >
          <span className="inline-flex items-center gap-2 text-[13px] font-semibold tracking-[-0.01em]">
            {rightTray.icon}
            <span>{rightTray.label}</span>
          </span>
        </div>
      ) : null}
      {leftTray ? (
        <div
          aria-hidden="true"
          data-swipe-tray="left"
          className={`pointer-events-none absolute inset-0 flex items-center justify-end px-5 transition-colors duration-150 ${
            armed ? leftTray.armedClass : leftTray.idleClass
          }`}
        >
          <span className="inline-flex items-center gap-2 text-[13px] font-semibold tracking-[-0.01em]">
            <span>{leftTray.label}</span>
            {leftTray.icon}
          </span>
        </div>
      ) : null}
      <div
        data-swipe-surface="true"
        style={{
          transform: offsetX ? `translateX(${offsetX}px)` : undefined,
        }}
        className={`${surfaceClassName} relative ${
          offsetX ? '' : 'transition-transform duration-200 ease-out'
        }`}
      >
        {children}
      </div>
    </div>
  )
}

function swipeTray(
  action: SwipeAction,
  state: { isRead: boolean; isSaved: boolean; isMuted: boolean },
): { armedClass: string; idleClass: string; label: string; icon: JSX.Element } | null {
  switch (action) {
    case 'read':
      return {
        armedClass: 'bg-cobalt-fill text-white',
        idleClass: 'bg-cobalt-soft text-cobalt',
        label: state.isRead ? 'Mark unread' : 'Mark read',
        icon: <IconCheck className="h-4 w-4" />,
      }
    case 'save':
      return {
        armedClass: 'bg-amber-save text-white dark:text-canvas',
        idleClass: 'bg-amber-save/10 text-amber-save',
        label: state.isSaved ? 'Unsave' : 'Save',
        icon: <IconBookmark filled={!state.isSaved} className="h-4 w-4" />,
      }
    case 'mute':
      return {
        armedClass: 'bg-muted text-white dark:text-canvas',
        idleClass: 'bg-surface-hover text-prose',
        label: state.isMuted ? 'Unmute' : 'Less like this',
        icon: <IconMinus className="h-4 w-4" />,
      }
    default:
      return null
  }
}

export function SummaryThumbnail({
  src,
  muted = false,
  compact = false,
}: {
  src?: string
  muted?: boolean
  compact?: boolean
}): JSX.Element | null {
  const [failed, setFailed] = useState(false)
  const safe = safeExternalUrl(src)
  if (!safe || failed) return null
  return (
    <img
      data-summary-thumbnail="true"
      src={safe}
      alt=""
      loading="lazy"
      decoding="async"
      referrerPolicy="no-referrer"
      onError={() => setFailed(true)}
      className={`float-right mb-1.5 ml-3 h-[68px] w-[78px] rounded-[9px] bg-surface object-cover ring-1 ring-inset ring-ink/10 transition-[filter,opacity] duration-200 ${
        compact ? '' : 'sm:ml-5 sm:h-[92px] sm:w-[136px] sm:rounded-lg'
      } ${muted ? 'grayscale opacity-65' : ''}`}
    />
  )
}

interface MutedStripProps {
  item: StreamItem
  index: number
  focused: boolean
  isSaved: boolean
  swipeRightAction?: SwipeAction
  swipeLeftAction?: SwipeAction
  swipeHandlers?: SwipeRowHandlers
  swipeOffsetX?: number
  swipeThreshold?: number
  onFocus: () => void
  onPeek: (itemId: number) => void
  onFeedback: (
    targetType: 'article' | 'cluster',
    targetId: number,
    value: -1 | 0 | 1,
  ) => void
}

function MutedStrip({
  item,
  index,
  focused,
  isSaved,
  swipeRightAction,
  swipeLeftAction,
  swipeHandlers,
  swipeOffsetX,
  swipeThreshold,
  onFocus,
  onPeek,
  onFeedback,
}: MutedStripProps): JSX.Element {
  return (
    <li
      data-focus-key={`item-${index}`}
      data-focus-index={index}
      data-dimmed="true"
      data-read={item.is_read ? 'true' : undefined}
      aria-selected={focused}
      style={{ scrollMarginTop: 68, touchAction: 'pan-y' }}
      {...swipeHandlers}
      className={`border-l-2 transition-colors duration-150 ${
        item.is_read ? 'bg-surface-read' : 'bg-canvas'
      } ${focused ? 'border-l-cobalt' : 'border-l-transparent'}`}
    >
      <SwipeRowFrame
        offsetX={swipeOffsetX}
        threshold={swipeThreshold}
        isRead={item.is_read}
        isSaved={isSaved}
        isMuted={true}
        swipeRightAction={swipeRightAction}
        swipeLeftAction={swipeLeftAction}
        surfaceClassName={`py-3 pl-4 pr-3 sm:pl-5 sm:pr-4 ${
          item.is_read ? 'bg-surface-read' : 'bg-canvas'
        }`}
      >
        <div
          onClick={() => {
            onFocus()
            onPeek(item.id)
          }}
          className="flex cursor-pointer items-center gap-2.5 text-[13px]"
        >
          <span aria-hidden="true" className={unreadDotClass(item.is_read)} />
          <span className="min-w-0 flex-1 truncate text-muted">
            {item.headline}
          </span>
          <span className="hidden shrink-0 text-[13px] text-subtle sm:inline">
            {mutedBadge(item)}
          </span>
          <button
            type="button"
            onClick={(event) => {
              event.stopPropagation()
              onPeek(item.id)
            }}
            className="min-h-[44px] shrink-0 rounded-md px-3 py-1 text-[13px] font-medium text-muted transition-colors duration-150 hover:bg-surface-hover hover:text-ink sm:min-h-[32px] sm:px-2"
          >
            Show
          </button>
          <button
            type="button"
            aria-label="Unmute"
            onClick={(event) => {
              event.stopPropagation()
              onFeedback(item.kind, item.id, 0)
            }}
            className="min-h-[44px] shrink-0 rounded-md px-3 py-1 text-[13px] font-medium text-subtle transition-colors duration-150 hover:bg-surface-hover hover:text-ink sm:min-h-[32px] sm:px-2"
          >
            Undo
          </button>
        </div>
      </SwipeRowFrame>
    </li>
  )
}

export function StoryCard({
  item,
  index,
  focus,
  openSubArticles,
  openArticles,
  foldedClusters,
  peekUnfolded,
  articlesById,
  loadingArticleIds,
  previousCoverageByKey = {},
  loadingCoverageKeys = {},
  coverageErrorsByKey = {},
  onLoadPreviousCoverage,
  swipeHandlers,
  swipeOffsetX,
  swipeThreshold,
  onFocus,
  onToggleSubArticles,
  onToggleSubArticle,
  onToggleStandalone,
  onPeek,
  onArticleRead,
  onClusterRead,
  onSave,
  onRefetchSaved,
  onUpdateSavedNote,
  onDeleteSaved,
  onFeedback,
  defaultSourcesCollapsed = false,
  expandedClusters,
  swipeRightAction = 'read',
  swipeLeftAction = 'save',
  compactCards = false,
}: StoryCardProps): JSX.Element {
  const [overviewExpanded, setOverviewExpanded] = useState(false)
  const [coverageOpen, setCoverageOpen] = useState(false)
  const [tuneOpen, setTuneOpen] = useState(false)
  const coveragePanelId = useId()

  useEffect(() => {
    if (!compactCards) setOverviewExpanded(false)
  }, [compactCards])

  const topFocused = focus.itemIndex === index && focus.subIndex === null
  const focusCard = (): void => onFocus({ itemIndex: index, subIndex: null })
  const isItemSaved =
    item.kind === 'cluster'
      ? item.is_saved ||
        item.articles.some(
          (article) => article.is_saved || articlesById[article.id]?.is_saved,
        )
      : (articlesById[item.id]?.is_saved ?? item.is_saved)
  const savedMemberIds =
    item.kind === 'cluster'
      ? item.articles
          .filter(
            (article) =>
              article.is_saved || articlesById[article.id]?.is_saved,
          )
          .map((article) => article.id)
      : []

  if (item.is_dimmed && !peekUnfolded.has(item.id)) {
    return (
      <MutedStrip
        item={item}
        index={index}
        focused={topFocused}
        isSaved={isItemSaved}
        swipeRightAction={swipeRightAction}
        swipeLeftAction={swipeLeftAction}
        swipeHandlers={swipeHandlers}
        swipeOffsetX={swipeOffsetX}
        swipeThreshold={swipeThreshold}
        onFocus={focusCard}
        onPeek={onPeek}
        onFeedback={onFeedback}
      />
    )
  }

  const topics = item.topics.slice(0, 2)
  const overviewHtml = item.overview_html?.trim() ?? ''
  const previewHtml = item.preview_html?.trim() ?? ''
  const thumbUrl = item.image_url || extractPreviewImageUrl(previewHtml)
  const sourcesFolded = defaultSourcesCollapsed
    ? !expandedClusters?.has(item.id)
    : foldedClusters.has(item.id)
  const sourceCount = item.articles.length
  const standaloneOpen = openArticles.has(item.id)
  const standaloneArticle = articlesById[item.id] ?? item.articles[0]
  const showRankFeedback = item.feed_kind !== 'manual'
  const standaloneBrief =
    cleanExcerptText(item.snippet ?? '') ||
    articleExcerpt(standaloneArticle ?? item)
  const mobileExcerpt = articleExcerpt({
    snippet: item.snippet,
    content_text: standaloneArticle?.content_text,
    extracted_text: standaloneArticle?.extracted_text,
    content_html: previewHtml || standaloneArticle?.content_html,
  })
  const previewHasImage = /<img\b/i.test(previewHtml)
  const surfaceBg = item.is_read ? 'bg-surface-read' : 'bg-canvas'
  const coverageKey = `${item.kind}:${item.id}`
  const coverage = previousCoverageByKey[coverageKey] ?? null
  const coverageLoading = loadingCoverageKeys[coverageKey] === true
  const coverageError = coverageErrorsByKey[coverageKey] ?? null

  const toggleCoverage = (): void => {
    const nextOpen = !coverageOpen
    setCoverageOpen(nextOpen)
    if (nextOpen && !coverage && !coverageLoading) {
      onLoadPreviousCoverage?.(item.kind, item.id)
    }
  }

  return (
    <li
      data-focus-key={`item-${index}`}
      data-focus-index={index}
      data-dimmed={item.is_dimmed ? 'true' : undefined}
      data-read={item.is_read ? 'true' : undefined}
      data-compact={compactCards ? 'true' : undefined}
      aria-selected={topFocused}
      style={{ scrollMarginTop: 68, touchAction: 'pan-y' }}
      {...swipeHandlers}
      className={`border-l-0 transition-colors duration-150 md:border-l-2 ${surfaceBg} ${
        topFocused ? 'border-l-cobalt' : 'border-l-transparent'
      }`}
    >
      <SwipeRowFrame
        offsetX={swipeOffsetX}
        threshold={swipeThreshold}
        isRead={item.is_read}
        isSaved={isItemSaved}
        isMuted={item.is_dimmed}
        swipeRightAction={swipeRightAction}
        swipeLeftAction={swipeLeftAction}
        surfaceClassName={`px-0 py-3 transition-colors duration-150 ${
          compactCards ? 'sm:pl-5 sm:pr-4' : 'sm:py-5 sm:pl-5 sm:pr-4'
        } border-l-0 ${surfaceBg}`}
      >
        {/* Calm single-line typographic metadata bar */}
        <div
          data-card-meta="true"
          className={`flex min-w-0 items-center gap-x-2 text-[12px] text-muted ${
            compactCards ? '' : 'sm:text-[13px]'
          }`}
        >
          <div className="flex min-w-0 flex-1 items-center gap-x-2 overflow-hidden">
            <span aria-hidden="true" className={unreadDotClass(item.is_read)} />
            {item.kind === 'cluster' ? (
              <span
                className={`shrink-0 font-medium ${
                  item.is_read ? 'text-subtle' : 'text-cobalt'
                }`}
              >
                {clusterSourceLabel(item)}
              </span>
            ) : (
              <span
                className={`min-w-0 truncate font-medium ${
                  item.is_read ? 'text-subtle' : 'text-prose'
                }`}
              >
                {item.feed_title ?? 'Source'}
              </span>
            )}
            <span aria-hidden="true" className="shrink-0 text-subtle">
              ·
            </span>
            <time
              dateTime={item.published_at}
              className="shrink-0 tabular-nums text-subtle"
            >
              {formatAge(item.published_at)}
            </time>
            {topics.map((topic, topicIndex) => (
              <span
                key={topic.id}
                className={`${
                  topicIndex === 0
                    ? 'hidden sm:inline-flex'
                    : 'hidden xl:inline-flex'
                } min-w-0 items-center gap-2 overflow-hidden text-subtle`}
              >
                <span aria-hidden="true" className="shrink-0">
                  ·
                </span>
                <span className="truncate">{topic.name}</span>
              </span>
            ))}
          </div>
        </div>

        {/* Editorial serif headline */}
        <h2
          className={`mt-1 font-serif leading-[1.2] tracking-[-0.02em] text-[18px] ${compactCards ? '' : 'sm:mt-1.5 sm:text-[21px]'} ${item.is_read ? 'font-normal text-muted' : 'font-medium text-ink'}`}
        >
          <button
            type="button"
            onClick={() => {
              focusCard()
              if (compactCards && item.kind === 'article')
                onToggleStandalone(item.id)
            }}
            className="max-w-full text-left focus:outline-none focus-visible:underline focus-visible:decoration-cobalt focus-visible:underline-offset-4"
          >
            {item.headline}
          </button>
        </h2>

        {item.note?.trim() && !standaloneOpen ? (
          <p data-card-note="true" title={item.note} className="mt-1 line-clamp-1 text-[13px] italic text-subtle">{item.note}</p>
        ) : null}

        {standaloneOpen && item.kind === 'article' ? (
          <button
            type="button"
            aria-label="Collapse article"
            onClick={() => onToggleStandalone(item.id)}
            className="edition-collapse-btn mt-2 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-cobalt"
          >
            Collapse
          </button>
        ) : null}

        {item.kind === 'cluster' ? (
          <div className="mt-1.5 flow-root">
            <SummaryThumbnail src={thumbUrl} muted={item.is_read} compact={compactCards} />
            {overviewHtml ? (
              <div
                data-card-overview="true"
                onClick={
                  compactCards
                    ? (event) => {
                        if ((event.target as HTMLElement).closest('a')) return
                        const selection = window.getSelection()
                        if (
                          selection &&
                          !selection.isCollapsed &&
                          selection.toString().trim().length > 0
                        )
                          return
                        setOverviewExpanded((expanded) => !expanded)
                      }
                    : undefined
                }
                className={`edition-prose edition-summary text-[13.5px] leading-[1.48] ${
                  compactCards
                    ? `cursor-pointer ${overviewExpanded ? '' : 'line-clamp-5'}`
                    : 'sm:text-[15px]'
                }`}
                dangerouslySetInnerHTML={{ __html: sanitizeHtml(overviewHtml) }}
              />
            ) : (
              <p className="text-sm italic text-subtle">
                Generating overview...
              </p>
            )}
          </div>
        ) : standaloneOpen ? (
          standaloneArticle ? (
            <ExpandedArticle
              article={standaloneArticle}
              onToggleRead={(isRead) => onArticleRead(standaloneArticle.id, isRead)}
              onToggleSave={(isSaved) => onSave(standaloneArticle.id, isSaved)}
              onFeedback={(value) =>
                onFeedback('article', standaloneArticle.id, value)
              }
              onRefetch={onRefetchSaved}
              onUpdateNote={onUpdateSavedNote}
              onDeleteSaved={onDeleteSaved}
              showFeedback={false}
              embedded
            />
          ) : (
            <p className="mt-3 text-sm text-subtle">Loading article...</p>
          )
        ) : compactCards ? (
          mobileExcerpt || thumbUrl ? (
            <button
              type="button"
              data-card-mobile-preview="true"
              aria-label="Open story"
              onClick={() => {
                focusCard()
                onToggleStandalone(item.id)
              }}
              className="mt-1.5 flow-root w-full cursor-pointer text-left"
            >
              <SummaryThumbnail src={thumbUrl} muted={item.is_read} compact />
              {mobileExcerpt ? (
                <span
                  data-card-excerpt="true"
                  className={`line-clamp-5 max-w-[65ch] text-[13.5px] leading-[1.46] ${
                    item.is_read ? 'text-subtle' : 'text-prose/85'
                  }`}
                >
                  {mobileExcerpt}
                </span>
              ) : null}
            </button>
          ) : null
        ) : (
          <div>
            {previewHtml ? (
              <div className="mt-3 flow-root">
                {previewHasImage ? null : (
                  <SummaryThumbnail src={thumbUrl} muted={item.is_read} />
                )}
                <div
                  className="edition-prose edition-summary"
                  dangerouslySetInnerHTML={{ __html: sanitizeHtml(previewHtml) }}
                />
                <button
                  type="button"
                  onClick={() => onToggleStandalone(item.id)}
                  className={`mt-2.5 -ml-2 inline-flex min-h-[44px] items-center px-2 text-[13px] font-medium transition-colors duration-150 sm:ml-0 sm:min-h-0 sm:px-0 ${
                    item.is_read
                      ? 'text-muted hover:text-ink'
                      : 'text-cobalt hover:text-cobalt-hover'
                  }`}
                >
                  Full article →
                </button>
              </div>
            ) : (
              <div className="mt-2.5 flow-root">
                <SummaryThumbnail src={thumbUrl} muted={item.is_read} />
                {standaloneBrief ? (
                  <p
                    data-card-excerpt="true"
                    className={`line-clamp-3 max-w-[65ch] text-[15px] leading-[1.64] sm:text-[14.5px] ${
                      item.is_read ? 'text-subtle' : 'text-muted'
                    }`}
                  >
                    {standaloneBrief}
                  </p>
                ) : null}
                <button
                  type="button"
                  onClick={() => onToggleStandalone(item.id)}
                  className={`mt-2.5 -ml-2 inline-flex min-h-[44px] items-center px-2 text-[13px] font-medium transition-colors duration-150 sm:ml-0 sm:min-h-0 sm:px-0 ${
                    item.is_read
                      ? 'text-muted hover:text-ink'
                      : 'text-cobalt hover:text-cobalt-hover'
                  }`}
                >
                  Read full post →
                </button>
              </div>
            )}
          </div>
        )}

        <footer
          role="group"
          aria-label={
            item.kind === 'cluster' ? 'Cluster actions' : 'Article actions'
          }
          className={`edition-action-strip ${compactCards ? 'mt-2' : 'mt-2.5 sm:mt-3.5'} flex flex-nowrap items-center`}
        >
          <button
            type="button"
            aria-pressed={item.is_read}
            aria-label={
              item.kind === 'cluster'
                ? item.is_read
                  ? 'Mark cluster unread'
                  : 'Mark cluster read'
                : item.is_read
                  ? 'Mark unread'
                  : 'Mark read'
            }
            title={
              item.kind === 'cluster'
                ? item.is_read
                  ? 'Mark cluster unread'
                  : 'Mark cluster read'
                : item.is_read
                  ? 'Mark unread'
                  : 'Mark read'
            }
            onClick={() =>
              item.kind === 'cluster'
                ? onClusterRead(item, !item.is_read)
                : onArticleRead(item.id, !item.is_read)
            }
            className={`${actionButtonClass} ${
              item.is_read ? 'edition-action-btn-active-blue' : ''
            }`}
          >
            <IconCheck className="h-3.5 w-3.5 shrink-0" />
            <span className="sm:hidden">Read</span>
            <span className="hidden sm:inline">
              {item.is_read ? 'Read' : 'Mark read'}
            </span>
          </button>

          {item.kind === 'article' || item.articles.length > 0 ? (
            <button
              type="button"
              aria-pressed={isItemSaved}
              aria-label={isItemSaved ? 'Unsave' : 'Save'}
              title={isItemSaved ? 'Unsave' : 'Save'}
              onClick={() => {
                if (item.kind === 'cluster') {
                  if (savedMemberIds.length > 0) {
                    for (const id of savedMemberIds) onSave(id, false)
                  } else if (item.articles[0]) {
                    onSave(item.articles[0].id, true)
                  }
                } else {
                  onSave(item.id, !isItemSaved)
                }
              }}
              className={`${actionButtonClass} ${
                isItemSaved ? 'edition-action-btn-active-amber' : ''
              }`}
            >
              <IconBookmark
                filled={isItemSaved}
                className="h-3.5 w-3.5 shrink-0"
              />
              <span>{isItemSaved ? 'Saved' : 'Save'}</span>
            </button>
          ) : null}

          {item.kind === 'article' && !isItemSaved && item.feed_kind !== 'manual' && (
            <IgnoreButton className={actionButtonClass} article={{ id: item.id, title: item.headline, feedId: item.feed_id }} />
          )}

          {item.kind === 'cluster' && sourceCount > 0 ? (
            <button
              type="button"
              aria-expanded={!sourcesFolded}
              onClick={() => onToggleSubArticles(item.id)}
              className={`${actionButtonClass} ${
                !sourcesFolded ? 'edition-action-btn-active-blue' : ''
              }`}
            >
              <IconLibrary className="h-3.5 w-3.5 shrink-0" />
              <span>{`${sourceCount} ${
                sourceCount === 1 ? 'src' : 'sources'
              }`}</span>
            </button>
          ) : null}

          <button
            type="button"
            aria-label="Previous coverage"
            aria-expanded={coverageOpen}
            aria-controls={coveragePanelId}
            onClick={toggleCoverage}
            className={`${actionButtonClass} ${
              coverageOpen ? 'edition-action-btn-active-blue' : ''
            }`}
          >
            <IconHistory className="h-3.5 w-3.5 shrink-0" />
            <span className="sm:hidden">Earlier</span>
            <span className="hidden sm:inline">Previous coverage</span>
          </button>

          {showRankFeedback ? (
            <button
              type="button"
              aria-label="Tune relevance"
              aria-expanded={tuneOpen}
              onClick={() => setTuneOpen((open) => !open)}
              className={`${actionButtonClass} sm:hidden`}
            >
              <IconSliders className="h-3.5 w-3.5 shrink-0" />
              <span>Tune</span>
            </button>
          ) : null}

          {showRankFeedback ? (
            <div className="ml-auto hidden items-center gap-1.5 sm:flex">
            <button
              type="button"
              aria-label="More like this"
              title="More like this"
              aria-pressed={item.feedback_value === 1}
              onClick={() =>
                onFeedback(
                  item.kind,
                  item.id,
                  item.feedback_value === 1 ? 0 : 1,
                )
              }
              className={`${tuneButtonClass} ${
                item.feedback_value === 1
                  ? 'bg-cobalt-soft text-cobalt hover:bg-cobalt-soft'
                  : tuneButtonQuietClass
              }`}
            >
              <IconThumbUp />
              <span>More</span>
            </button>
            <button
              type="button"
              aria-label="Less like this"
              title="Less like this"
              aria-pressed={item.feedback_value === -1}
              onClick={() =>
                onFeedback(
                  item.kind,
                  item.id,
                  item.feedback_value === -1 ? 0 : -1,
                )
              }
              className={`${tuneButtonClass} ${
                item.feedback_value === -1
                  ? 'bg-crimson-soft text-crimson hover:bg-crimson-soft'
                  : tuneButtonQuietClass
              }`}
            >
              <IconThumbDown />
              <span>Less</span>
            </button>
            </div>
          ) : null}
        </footer>

        {showRankFeedback && tuneOpen ? (
          <div className="mt-2 flex items-center gap-2 sm:hidden">
            <button
              type="button"
              aria-label="More like this"
              title="More like this"
              aria-pressed={item.feedback_value === 1}
              onClick={() =>
                onFeedback(
                  item.kind,
                  item.id,
                  item.feedback_value === 1 ? 0 : 1,
                )
              }
              className={`${pillBaseClass} flex-1 justify-center ${
                item.feedback_value === 1
                  ? 'border-cobalt/25 bg-cobalt-soft text-cobalt hover:bg-cobalt-soft/70'
                  : pillQuietClass
              }`}
            >
              <IconThumbUp className="h-4 w-4" />
              <span>More like this</span>
            </button>
            <button
              type="button"
              aria-label="Less like this"
              title="Less like this"
              aria-pressed={item.feedback_value === -1}
              onClick={() =>
                onFeedback(
                  item.kind,
                  item.id,
                  item.feedback_value === -1 ? 0 : -1,
                )
              }
              className={`${pillBaseClass} flex-1 justify-center ${
                item.feedback_value === -1
                  ? 'border-crimson/20 bg-crimson-soft text-crimson hover:bg-crimson-soft'
                  : pillQuietClass
              }`}
            >
              <IconThumbDown className="h-4 w-4" />
              <span>Less like this</span>
            </button>
          </div>
        ) : null}

        {item.kind === 'cluster' && sourceCount > 0 && !sourcesFolded ? (
          <section
            aria-label={`Sources for ${item.headline}`}
            className="mt-4 border-t border-border-subtle pt-3.5"
          >
            <div className="mb-2 flex items-center justify-between">
              <button
                type="button"
                aria-expanded={true}
                onClick={() => onToggleSubArticles(item.id)}
                className="inline-flex min-h-[44px] items-center gap-1.5 px-2.5 text-[13px] font-medium text-muted transition-colors duration-150 hover:text-ink sm:min-h-[32px] sm:px-2"
              >
                <IconChevron open={true} className="h-3.5 w-3.5 text-subtle" />
                <span>{`Sources (${sourceCount})`}</span>
              </button>
              <button
                type="button"
                aria-label="Collapse sources"
                title="Collapse sources (←)"
                onClick={() => onToggleSubArticles(item.id)}
                className="inline-flex min-h-[44px] items-center rounded px-2.5 text-[13px] text-subtle transition-colors duration-150 hover:bg-surface-hover hover:text-ink sm:min-h-[32px] sm:px-2"
              >
                Hide
              </button>
            </div>
            <ol className="space-y-1 border-l border-border pl-4">
              {item.articles.map((article, subIndex) => (
                <SubArticleRow
                  key={article.id}
                  article={article}
                  itemIndex={index}
                  subIndex={subIndex}
                  focused={
                    focus.itemIndex === index && focus.subIndex === subIndex
                  }
                  open={openSubArticles.has(article.id)}
                  loading={loadingArticleIds.has(article.id)}
                  cached={articlesById[article.id]}
                  onFocus={() => onFocus({ itemIndex: index, subIndex })}
                  onToggleOpen={() => onToggleSubArticle(article.id)}
                  onToggleRead={(isRead) =>
                    onArticleRead(article.id, isRead)
                  }
                  onToggleSave={(isSaved) => onSave(article.id, isSaved)}
                />
              ))}
            </ol>
          </section>
        ) : null}

        {coverageOpen ? (
          <div id={coveragePanelId}>
            <PreviousCoveragePanel
              coverage={coverage}
              loading={coverageLoading}
              error={coverageError}
              onRetry={() =>
                onLoadPreviousCoverage?.(item.kind, item.id, true)
              }
            />
          </div>
        ) : null}
      </SwipeRowFrame>
    </li>
  )
}
