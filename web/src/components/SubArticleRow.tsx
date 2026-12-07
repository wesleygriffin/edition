import { IgnoreButton } from './IgnoreRules'
import type { JSX } from 'react'
import type { Article } from '../api/types'
import { articleExcerpt, formatAge } from '../lib/format'
import { safeExternalUrl } from '../lib/url'
import { ExpandedArticle } from './ExpandedArticle'
import { IconChevron, IconExternal, IconStar } from './Icons'

export interface SubArticleRowProps {
  article: Article
  itemIndex: number
  subIndex: number
  focused: boolean
  open: boolean
  loading: boolean
  cached?: Article
  onFocus: () => void
  onToggleOpen: () => void
  onToggleRead: (isRead: boolean) => void
  onToggleSave: (isSaved: boolean) => void
}

const iconButtonClass =
  'inline-flex h-11 w-11 items-center justify-center rounded-lg text-subtle transition-colors duration-150 hover:bg-surface-hover hover:text-ink focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-cobalt sm:h-7 sm:w-7 sm:rounded-md'

export function SubArticleRow({
  article,
  itemIndex,
  subIndex,
  focused,
  open,
  loading,
  cached,
  onFocus,
  onToggleOpen,
  onToggleRead,
  onToggleSave,
}: SubArticleRowProps): JSX.Element {
  const display = cached ?? article
  const brief = articleExcerpt(display)
  const externalUrl = safeExternalUrl(display.url)

  return (
    <li
      data-focus-key={`sub-${itemIndex}-${subIndex}`}
      data-read={display.is_read ? 'true' : undefined}
      aria-selected={focused}
      style={{ scrollMarginTop: 68 }}
      className={`rounded-r-md border-l-2 transition-colors duration-150 ${
        focused
          ? 'border-l-cobalt bg-cobalt-soft/75'
          : 'border-l-transparent hover:bg-surface/80'
      }`}
    >
      <div className="py-2 pl-3 pr-2">
        <div className="flex items-start gap-2">
          <button
            type="button"
            aria-expanded={open}
            onClick={() => {
              onFocus()
              onToggleOpen()
            }}
            className="flex min-h-[44px] min-w-0 flex-1 flex-col items-start text-left focus:outline-none focus-visible:underline focus-visible:decoration-cobalt focus-visible:underline-offset-2"
          >
            <span className="flex w-full min-w-0 items-center gap-1.5 overflow-hidden whitespace-nowrap text-[13px] text-subtle">
              <IconChevron open={open} className="h-3 w-3 shrink-0" />
              <span
                className={`min-w-0 truncate font-medium ${
                  display.is_read ? 'text-subtle' : 'text-muted'
                }`}
              >
                {display.feed_title || 'Source'}
              </span>
              <span aria-hidden="true" className="shrink-0">
                ·
              </span>
              <time
                dateTime={display.published_at}
                className="shrink-0 tabular-nums"
              >
                {formatAge(display.published_at)}
              </time>
            </span>
            <span
              className={`mt-1 text-[15px] font-medium leading-[1.35] ${
                display.is_read ? 'text-muted' : 'text-ink'
              }`}
            >
              {display.title}
            </span>
            {!open && brief ? (
              <span
                className={`mt-1 line-clamp-3 max-w-[64ch] text-[14px] leading-[1.58] ${
                  display.is_read ? 'text-subtle' : 'text-muted'
                }`}
              >
                {brief}
              </span>
            ) : null}
          </button>
          <div className="flex shrink-0 items-center gap-0.5">
            {!display.is_saved && <IgnoreButton article={{ id: display.id, title: display.title, feedId: display.feed_id }} />}
            <button
              type="button"
              aria-label={display.is_saved ? 'Unsave' : 'Save'}
              title={display.is_saved ? 'Unsave' : 'Save'}
              onClick={(event) => {
                event.stopPropagation()
                onToggleSave(!display.is_saved)
              }}
              className={`${iconButtonClass} ${
                display.is_saved ? 'text-amber-save' : ''
              }`}
            >
              <IconStar filled={display.is_saved} />
            </button>
            {externalUrl ? (
              <a
                aria-label="Open original"
                title="Open original"
                href={externalUrl}
                target="_blank"
                rel="noopener noreferrer"
                onClick={(event) => event.stopPropagation()}
                className={iconButtonClass}
              >
                <IconExternal />
              </a>
            ) : null}
          </div>
        </div>

        {open ? (
          loading && !cached ? (
            <p className="px-1 py-3 text-[13px] text-subtle">Loading article...</p>
          ) : (
            <ExpandedArticle
              article={display}
              onToggleRead={onToggleRead}
              onToggleSave={onToggleSave}
              onFeedback={() => undefined}
              showFeedback={false}
              embedded
            />
          )
        ) : null}
      </div>
    </li>
  )
}
