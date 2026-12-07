import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { apiClient } from '../api/client'
import { IgnoreContext, IgnoreDialog, IgnoreSettings } from './IgnoreRules'

const article = { id: 42, feedId: 7, title: 'Winter promo codes' }
const feeds = [{ id: 7, title: 'WIRED', kind: 'rss', url: 'https://example.org', unread_count: 1, error_count: 0, paused: false }]
const context = { feeds, open: vi.fn(), refresh: vi.fn(async () => {}), offline: false }
afterEach(() => { vi.restoreAllMocks() })

it('defaults to one article and can instead scope a phrase to its feed', async () => {
  HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) { this.open = true })
  HTMLDialogElement.prototype.close = vi.fn()
  const add = vi.spyOn(apiClient, 'addIgnoreRule').mockResolvedValue([])
  const close = vi.fn()
  render(<IgnoreContext.Provider value={context}><IgnoreDialog article={article} close={close} /></IgnoreContext.Provider>)
  fireEvent.click(screen.getByText('Ignore article'))
  await waitFor(() => expect(close).toHaveBeenCalled())
  expect(add).toHaveBeenCalledWith({ article_id: 42 })
  fireEvent.click(screen.getByLabelText('A keyword or phrase'))
  fireEvent.change(screen.getByLabelText('Keyword or phrase'), { target: { value: ' promo code ' } })
  fireEvent.click(screen.getByText('Ignore matches'))
  await waitFor(() => expect(add).toHaveBeenCalledWith({ phrase: 'promo code', feed_id: 7 }))
  expect(context.refresh).toHaveBeenCalled()
})

it('lists and removes rules in Reading settings', async () => {
  vi.spyOn(apiClient, 'getIgnoreRules').mockResolvedValue([{ id: 9, phrase: 'coupon', feed_id: 7 }])
  const remove = vi.spyOn(apiClient, 'removeIgnoreRule').mockResolvedValue([])
  render(<IgnoreContext.Provider value={context}><IgnoreSettings /></IgnoreContext.Provider>)
  fireEvent.click(screen.getByRole('button', { name: /Ignored keywords/ }))
  fireEvent.click(await screen.findByRole('button', { name: 'Remove coupon' }))
  await waitFor(() => expect(screen.queryByText('coupon')).toBeNull())
  expect(remove).toHaveBeenCalledWith(9)
})
