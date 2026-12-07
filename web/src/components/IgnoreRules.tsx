import { createContext, useContext, useEffect, useRef, useState } from 'react'
import { apiClient, type IgnoreRule } from '../api/client'
import type { SidebarFeed } from '../api/types'

export type IgnoreTarget = { id: number; title: string; feedId?: number }
export const IgnoreContext = createContext<{
  feeds: SidebarFeed[]
  open: (article: IgnoreTarget) => void
  refresh: () => Promise<void>
  offline: boolean
} | null>(null)

const field = 'w-full min-w-0 rounded-lg border border-border bg-canvas px-3 py-2 text-base text-ink'
const button = 'min-h-11 rounded-lg px-3 text-sm font-medium text-cobalt hover:bg-surface-hover disabled:opacity-50'
const primary = 'min-h-11 rounded-lg bg-cobalt-fill hover:bg-cobalt-fill-hover px-4 text-sm font-medium text-white disabled:opacity-50'

export function IgnoreButton({ article, className }: { article: IgnoreTarget; className?: string }) {
  const ctx = useContext(IgnoreContext)
  if (!ctx) return null
  return (
    <button type="button" className={className ?? button} disabled={ctx.offline}
      title="Ignore this article or a keyword" onClick={event => {
        event.stopPropagation()
        ctx.open(article)
      }}>Ignore</button>
  )
}

export function IgnoreSettings() {
  const ctx = useContext(IgnoreContext)
  const [open, setOpen] = useState(false)
  if (!ctx) return null
  return (
    <section className="border-t border-border px-4 py-3 sm:px-5">
      <button type="button" aria-expanded={open} className="flex min-h-11 w-full items-center justify-between text-left font-medium text-ink"
        onClick={() => setOpen(!open)}>Ignored keywords and articles <span aria-hidden="true">{open ? '−' : '+'}</span></button>
      {open && (ctx.offline ? <p>Connect to manage ignore rules.</p> : <RuleEditor />)}
    </section>
  )
}

export function IgnoreDialog({ article, close }: { article: IgnoreTarget; close: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    return () => dialog.close()
  }, [])
  return (
    <dialog ref={ref} aria-labelledby="ignore-heading" onCancel={close}
      onKeyDown={event => event.stopPropagation()}
      className="m-auto w-[min(28rem,92vw)] rounded-xl border border-border bg-canvas p-5 text-ink shadow-xl backdrop:bg-scrim">
      <h2 id="ignore-heading" className="text-lg font-semibold">Ignore in Edition</h2>
      <p className="my-3 line-clamp-3 text-sm text-muted">{article.title}</p>
      <RuleEditor article={article} close={close} />
    </dialog>
  )
}

function RuleEditor({ article, close }: { article?: IgnoreTarget; close?: () => void }) {
  const ctx = useContext(IgnoreContext)!
  const [rules, setRules] = useState<IgnoreRule[] | null>(null)
  const [phrase, setPhrase] = useState(article?.title ?? '')
  const [feed, setFeed] = useState(article?.feedId ?? 0)
  const [single, setSingle] = useState(Boolean(article))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    if (article) return
    let active = true
    void apiClient.getIgnoreRules().then(data => {
      if (active) setRules(data)
    }).catch(() => { if (active) setError('Could not load ignore rules.') })
    return () => { active = false }
  }, [article])

  async function change(action: () => Promise<IgnoreRule[]>) {
    setBusy(true)
    setError('')
    try {
      setRules(await action())
      setPhrase('')
      await ctx.refresh()
      close?.()
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not update ignore rules.')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="space-y-3 text-sm">
      <p className="leading-relaxed text-muted">Hide matches from the reader and future briefings. Saved articles and published editions stay intact. Remove a rule in Settings to show matches again.</p>
      <form className="space-y-3" onSubmit={event => {
        event.preventDefault()
        if (!busy) void change(() => apiClient.addIgnoreRule(single && article
          ? { article_id: article.id }
          : { phrase: phrase.trim(), feed_id: feed }))
      }}>
        {article && <fieldset className="space-y-1">
          <legend className="sr-only">What to ignore</legend>
          <label className="flex min-h-10 items-center gap-2"><input type="radio" name="ignore" checked={single} onChange={() => setSingle(true)} />Only this article</label>
          <label className="flex min-h-10 items-center gap-2"><input type="radio" name="ignore" checked={!single} onChange={() => setSingle(false)} />A keyword or phrase</label>
        </fieldset>}
        {!single && <>
          <label className="block space-y-1"><span>Keyword or phrase</span>
            <input className={field} required maxLength={512} value={phrase} placeholder="e.g. promo code"
              onChange={event => setPhrase(event.target.value)} /></label>
          <label className="block space-y-1"><span>Apply to</span>
            <select className={field} value={feed} onChange={event => setFeed(Number(event.target.value))}>
              <option value={0}>All feeds</option>
              {ctx.feeds.map(f => <option key={f.id} value={f.id}>{f.title}</option>)}
            </select></label>
          <p className="text-muted">Matches any part of a headline or URL, ignoring capitalization. All-feed rules also hide matching automatic topic names.</p>
        </>}
        <div className="flex justify-end gap-2">
          {close && <button type="button" className={button} onClick={close}>Cancel</button>}
          <button className={primary} disabled={busy || (!single && !phrase.trim()) || (!article && !rules)}>
            {single ? 'Ignore article' : 'Ignore matches'}
          </button>
        </div>
      </form>
      {error && <p role="alert">{error}</p>}
      {!article && rules && <ul aria-label="Ignore rules" className="divide-y divide-border-subtle">
        {rules.map(rule => <li key={rule.id} className="flex items-center justify-between gap-2 py-2">
          <div className="min-w-0 break-words"><div>{rule.title || rule.phrase}</div>
            <div className="text-xs text-muted">{rule.article_id ? 'One article' : rule.feed_id
              ? ctx.feeds.find(f => f.id === rule.feed_id)?.title ?? 'Inactive feed' : 'All feeds'}</div>
          </div>
          <button type="button" className={button} disabled={busy} aria-label={`Remove ${rule.title || rule.phrase}`}
            onClick={() => void change(() => apiClient.removeIgnoreRule(rule.id))}>Remove</button>
        </li>)}
      </ul>}
    </div>
  )
}
