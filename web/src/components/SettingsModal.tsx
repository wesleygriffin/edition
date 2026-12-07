import { IgnoreSettings } from './IgnoreRules'
import { useEffect, useRef, useState, type JSX } from 'react'
import type { APIToken, AuthStatus, CreateTokenResult, PasskeyRecord, PromptSetting } from '../api/types'
import type { ReleaseNoteEntry } from '../lib/changelog'
import type {
  CardViewPreference, CollapseSourcesPreference, DuoGutterPreference,
  SwipeAction, TextSizePreference, ThemePreference, UxSettings,
} from '../lib/uxSettings'
import { isPasskeySupported, suggestedPasskeyDeviceName } from '../lib/webauthn'

export interface SettingsModalProps {
  open: boolean
  settings: UxSettings
  onChange: (patch: Partial<UxSettings>) => void
  onReset: () => void
  onClose: () => void
  isOffline?: boolean
  onLoadPrompts?: () => Promise<PromptSetting[]>
  onSavePrompt?: (key: string, prompt: string) => Promise<PromptSetting>
  onResetPrompt?: (key: string) => Promise<PromptSetting>
  onLoadTokens?: () => Promise<APIToken[]>
  onCreateToken?: (name: string) => Promise<CreateTokenResult>
  onDeleteToken?: (id: number) => Promise<void>
  auth?: AuthStatus | null
  onLoadPasskeys?: () => Promise<PasskeyRecord[]>
  onRegisterPasskey?: (name: string) => Promise<PasskeyRecord>
  onDeletePasskey?: (id: number) => Promise<void>
  onChangePassword?: (currentPassword: string, newPassword: string) => Promise<void>
  onLogout?: () => Promise<void> | void
  onLogoutAll?: () => Promise<void> | void
  releaseNotes?: ReadonlyArray<ReleaseNoteEntry>
}

interface PillOption<T extends string> {
  value: T
  label: string
}

const SWIPE_OPTIONS: ReadonlyArray<PillOption<SwipeAction>> = [
  { value: 'read', label: 'Mark read' }, { value: 'save', label: 'Save' },
  { value: 'mute', label: 'Less like this' }, { value: 'off', label: 'Off' },
]

const GUTTER_OPTIONS: ReadonlyArray<PillOption<DuoGutterPreference>> = [
  { value: 'auto', label: 'Auto (Duo gutter)' }, { value: 'right', label: 'Right gutter' },
  { value: 'left', label: 'Left gutter' }, { value: 'bottom', label: 'Bottom bar' },
]

const TEXT_SIZE_OPTIONS: ReadonlyArray<PillOption<TextSizePreference>> = [
  { value: 'standard', label: 'Standard' }, { value: 'large', label: 'Large' },
]

const CARD_VIEW_OPTIONS: ReadonlyArray<PillOption<CardViewPreference>> = [
  { value: 'auto', label: 'Auto (mobile)' }, { value: 'compact', label: 'Compact' },
  { value: 'full', label: 'Full' },
]

const COLLAPSE_SOURCES_OPTIONS: ReadonlyArray<PillOption<CollapseSourcesPreference>> = [
  { value: 'mobile', label: 'Mobile only' }, { value: 'always', label: 'Always' },
  { value: 'never', label: 'Never' },
]

const THEME_OPTIONS: ReadonlyArray<PillOption<ThemePreference>> = [
  { value: 'system', label: 'Match device' },
  { value: 'light', label: 'Light' },
  { value: 'dark', label: 'Dark' },
]

const headingClass =
  'border-b border-border-subtle bg-surface/60 px-4 py-2 text-[11px] font-semibold uppercase tracking-[0.09em] text-muted sm:px-5'
const footerButtonClass =
  'inline-flex min-h-[44px] items-center rounded-lg px-3.5 text-[13px] font-medium transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-cobalt sm:min-h-[36px]'
const pillClass =
  'inline-flex min-h-[44px] items-center justify-center rounded-full border px-3.5 text-[13px] font-medium transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-cobalt sm:min-h-[34px]'
const promptButtonClass =
  'inline-flex min-h-[44px] items-center rounded-lg px-3.5 text-[13px] font-medium transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-cobalt disabled:cursor-not-allowed disabled:opacity-50 sm:min-h-[34px]'
const promptPrimaryClass = `${promptButtonClass} bg-cobalt-fill text-white hover:bg-cobalt-fill-hover`
const promptSecondaryClass = `${promptButtonClass} border border-border bg-canvas text-prose hover:bg-surface-hover hover:text-ink`
const confirmButtonClass =
  'inline-flex min-h-[44px] items-center rounded-lg px-3.5 text-[13px] font-medium transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-cobalt'
const accountFieldClass =
  'min-h-[44px] w-full rounded-lg border border-border bg-canvas px-3 text-sm text-ink placeholder:text-subtle focus:border-cobalt focus:outline-none sm:min-h-[34px]'
const tabPanelClass = 'min-w-0 flex-1 overflow-x-hidden overflow-y-auto'
const tabButtonClass = (active: boolean): string =>
  `flex min-h-[44px] flex-auto items-center justify-center whitespace-nowrap rounded-[6px] px-1.5 text-[12px] transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-cobalt sm:min-h-[34px] sm:flex-1 sm:px-3 sm:text-[13px] ${
    active ? 'bg-canvas font-medium text-ink shadow-[0_1px_2px_rgba(17,19,24,0.08)] dark:shadow-[0_1px_2px_rgba(0,0,0,0.45)]' : 'text-muted hover:text-ink'
  }`

type SettingsTab = 'ux' | 'prompts' | 'capture' | 'account' | 'releases'

const TAB_UX_ID = 'settings-tab-ux'
const TAB_PROMPTS_ID = 'settings-tab-prompts'
const TAB_CAPTURE_ID = 'settings-tab-capture'
const TAB_ACCOUNT_ID = 'settings-tab-account'
const TAB_RELEASES_ID = 'settings-tab-releases'
const PANEL_UX_ID = 'settings-panel-ux'
const PANEL_PROMPTS_ID = 'settings-panel-prompts'
const PANEL_CAPTURE_ID = 'settings-panel-capture'
const PANEL_ACCOUNT_ID = 'settings-panel-account'
const PANEL_RELEASES_ID = 'settings-panel-releases'
const TAB_IDS: Record<SettingsTab, string> = { ux: TAB_UX_ID, prompts: TAB_PROMPTS_ID, capture: TAB_CAPTURE_ID, account: TAB_ACCOUNT_ID, releases: TAB_RELEASES_ID }
const PANEL_IDS: Record<SettingsTab, string> = { ux: PANEL_UX_ID, prompts: PANEL_PROMPTS_ID, capture: PANEL_CAPTURE_ID, account: PANEL_ACCOUNT_ID, releases: PANEL_RELEASES_ID }
const TAB_LABELS: Record<SettingsTab, string> = { ux: 'Reading', prompts: 'Prompts', capture: 'Capture', account: 'Account', releases: 'Releases' }
const SHORTCUT_BODY = '{"url":"<Shortcut Input>","saved_via":"shortcut","wait":false}'

function errorText(error: unknown, fallback: string): string {
  return error instanceof Error && error.message ? error.message : fallback
}

const FOCUSABLE_SELECTOR =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

function SwitchRow({
  id,
  label,
  description,
  checked,
  onToggle,
}: {
  id: string
  label: string
  description: string
  checked: boolean
  onToggle: (checked: boolean) => void
}): JSX.Element {
  return (
    <div className="flex items-center justify-between gap-4 px-4 py-3 sm:px-5">
      <div className="min-w-0">
        <p id={`${id}-label`} className="text-sm font-medium text-ink">{label}</p>
        <p className="mt-0.5 text-[13px] leading-[1.45] text-muted">{description}</p>
      </div>
      <button
        type="button" role="switch" aria-checked={checked} aria-labelledby={`${id}-label`}
        onClick={() => onToggle(!checked)}
        className="flex min-h-[44px] min-w-[44px] shrink-0 items-center justify-center rounded-lg focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-cobalt sm:min-h-[36px] sm:min-w-[36px]"
      >
        <span aria-hidden="true" className={`relative inline-flex h-6 w-10 items-center rounded-full transition-colors duration-150 ${checked ? 'bg-cobalt-fill' : 'bg-border'}`}>
          <span className={`inline-block h-[18px] w-[18px] rounded-full bg-canvas dark:bg-ink shadow transition-transform duration-150 ${checked ? 'translate-x-[20px]' : 'translate-x-[3px]'}`} />
        </span>
      </button>
    </div>
  )
}

function PillGroup<T extends string>({
  label,
  description,
  value,
  options,
  onChange,
}: {
  label: string
  description?: string
  value: T
  options: ReadonlyArray<PillOption<T>>
  onChange: (value: T) => void
}): JSX.Element {
  return (
    <div className="px-4 py-3 sm:px-5">
      <p className="text-sm font-medium text-ink">{label}</p>
      {description ? <p className="mt-0.5 text-[13px] leading-[1.45] text-muted">{description}</p> : null}
      <div role="group" aria-label={label} className="mt-2 flex flex-wrap gap-1.5">
        {options.map((option) => (
          <button
            key={option.value} type="button" aria-pressed={option.value === value} onClick={() => onChange(option.value)}
            className={`${pillClass} ${option.value === value ? 'border-cobalt/40 bg-cobalt-soft text-cobalt' : 'border-border bg-canvas text-muted hover:bg-surface-hover hover:text-ink'}`}
          >
            {option.label}
          </button>
        ))}
      </div>
    </div>
  )
}

export function SettingsModal({
  open,
  settings,
  onChange,
  onReset,
  onClose,
  isOffline = false,
  onLoadPrompts,
  onSavePrompt,
  onResetPrompt,
  onLoadTokens,
  onCreateToken,
  onDeleteToken,
  auth,
  onLoadPasskeys,
  onRegisterPasskey,
  onDeletePasskey,
  onChangePassword,
  onLogout,
  onLogoutAll,
  releaseNotes,
}: SettingsModalProps): JSX.Element | null {
  const dialogRef = useRef<HTMLDivElement>(null)
  const previousFocusRef = useRef<HTMLElement | null>(null)
  const sessionGenRef = useRef(0)
  const requestCloseRef = useRef<() => void>(() => onClose())
  const wasOfflineRef = useRef(isOffline)
  const [activeTab, setActiveTab] = useState<SettingsTab>('ux')
  const [prompts, setPrompts] = useState<PromptSetting[] | null>(null)
  const [promptsLoading, setPromptsLoading] = useState(false)
  const [promptsError, setPromptsError] = useState<string | null>(null)
  const [drafts, setDrafts] = useState<Record<string, string>>({})
  const [busyKey, setBusyKey] = useState<string | null>(null)
  const [savedKey, setSavedKey] = useState<string | null>(null)
  const [promptErrors, setPromptErrors] = useState<Record<string, string>>({})
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false)
  const [tokens, setTokens] = useState<APIToken[] | null>(null)
  const [tokensLoading, setTokensLoading] = useState(false)
  const [tokensError, setTokensError] = useState<string | null>(null)
  const [tokenName, setTokenName] = useState('')
  const [createdPlaintext, setCreatedPlaintext] = useState<string | null>(null)
  const [copiedField, setCopiedField] = useState<string | null>(null)
  const [tokenBusy, setTokenBusy] = useState<'create' | number | null>(null)
  const [tokenActionError, setTokenActionError] = useState<string | null>(null)
  const [passkeys, setPasskeys] = useState<PasskeyRecord[] | null>(null)
  const [passkeysLoading, setPasskeysLoading] = useState(false)
  const [passkeysError, setPasskeysError] = useState<string | null>(null)
  const [passkeyName, setPasskeyName] = useState('')
  const [passkeyBusy, setPasskeyBusy] = useState<'register' | number | null>(null)
  const [passkeyMessage, setPasskeyMessage] = useState<string | null>(null)
  const [passkeyActionError, setPasskeyActionError] = useState<string | null>(null)
  const [currentPassword, setCurrentPassword] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [confirmPassword, setConfirmPassword] = useState('')
  const [passwordBusy, setPasswordBusy] = useState(false)
  const [passwordMessage, setPasswordMessage] = useState<string | null>(null)
  const [passwordError, setPasswordError] = useState<string | null>(null)
  const [logoutBusy, setLogoutBusy] = useState(false)

  const hasUnsavedDrafts =
    prompts?.some((item) => {
      const value = drafts[item.key] ?? item.prompt
      return value.trim() !== item.prompt.trim()
    }) ?? false

  useEffect(() => {
    requestCloseRef.current = requestClose
  })

  useEffect(() => {
    sessionGenRef.current += 1
    setPasskeys(null)
    setPasskeysLoading(false)
    setPasskeysError(null)
    setPasskeyName('')
    setPasskeyBusy(null)
    setPasskeyMessage(null); setPasskeyActionError(null)
    setCurrentPassword('')
    setNewPassword('')
    setConfirmPassword('')
    setPasswordBusy(false)
    setPasswordMessage(null); setPasswordError(null)
    setLogoutBusy(false)
    if (open) return
    setActiveTab('ux')
    setPrompts(null)
    setPromptsLoading(false)
    setPromptsError(null)
    setDrafts({})
    setBusyKey(null)
    setSavedKey(null)
    setPromptErrors({})
    setConfirmDiscardOpen(false)
    setTokens(null)
    setTokensLoading(false)
    setTokensError(null)
    setTokenName('')
    setCreatedPlaintext(null)
    setCopiedField(null)
    setTokenBusy(null)
    setTokenActionError(null)
  }, [open])

  useEffect(() => {
    if (!hasUnsavedDrafts) setConfirmDiscardOpen(false)
  }, [hasUnsavedDrafts])

  useEffect(() => {
    const wasOffline = wasOfflineRef.current
    wasOfflineRef.current = isOffline
    if (!wasOffline || isOffline) return
    if (!open) return
    if (activeTab === 'prompts' && prompts === null) void loadPrompts()
    if (activeTab === 'capture' && tokens === null) void loadTokens()
    if (activeTab === 'account' && passkeys === null) void loadPasskeys()
  }, [isOffline, open, activeTab, prompts, promptsLoading, promptsError, tokens, tokensLoading, tokensError, passkeys, passkeysLoading, passkeysError])

  useEffect(() => {
    if (!open) return
    previousFocusRef.current =
      document.activeElement instanceof HTMLElement
        ? document.activeElement
        : null
    dialogRef.current?.focus()

    const handleKeyDown = (event: KeyboardEvent): void => {
      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopPropagation()
        requestCloseRef.current()
        return
      }
      if (event.key !== 'Tab') return
      const dialog = dialogRef.current
      if (!dialog) return
      const focusable = Array.from(
        dialog.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR),
      )
      if (focusable.length === 0) {
        event.preventDefault()
        dialog.focus()
        return
      }
      const first = focusable[0]
      const last = focusable[focusable.length - 1]
      if (!dialog.contains(document.activeElement)) {
        event.preventDefault()
        const target = event.shiftKey ? last : first
        target.focus()
        return
      }
      if (event.shiftKey) {
        if (
          document.activeElement === first ||
          document.activeElement === dialog
        ) {
          event.preventDefault()
          last.focus()
        }
      } else if (document.activeElement === last) {
        event.preventDefault()
        first.focus()
      }
    }
    document.addEventListener('keydown', handleKeyDown)
    return () => {
      document.removeEventListener('keydown', handleKeyDown)
      const previousFocus = previousFocusRef.current
      if (previousFocus?.isConnected) previousFocus.focus()
    }
  }, [open])

  const visibleTabs: SettingsTab[] = ['ux']
  if (onLoadPrompts) visibleTabs.push('prompts')
  if (onLoadTokens) visibleTabs.push('capture')
  if (onLoadPasskeys || onLogout) visibleTabs.push('account')
  if (releaseNotes && releaseNotes.length > 0) visibleTabs.push('releases')
  const showTabs = visibleTabs.length > 1

  async function loadPrompts(): Promise<void> {
    if (!onLoadPrompts || promptsLoading) return
    const gen = sessionGenRef.current
    setPromptsLoading(true)
    setPromptsError(null)
    try {
      const loaded = await onLoadPrompts()
      if (gen !== sessionGenRef.current) return
      setPrompts(loaded)
    } catch (error) {
      if (gen !== sessionGenRef.current) return
      setPromptsError(errorText(error, 'Could not load prompts.'))
    } finally {
      if (gen === sessionGenRef.current) setPromptsLoading(false)
    }
  }

  async function loadTokens(): Promise<void> {
    if (!onLoadTokens || tokensLoading) return
    const gen = sessionGenRef.current
    setTokensLoading(true)
    setTokensError(null)
    try {
      const loaded = await onLoadTokens()
      if (gen !== sessionGenRef.current) return
      setTokens(loaded)
    } catch (error) {
      if (gen === sessionGenRef.current) setTokensError(errorText(error, 'Could not load tokens.'))
    } finally {
      if (gen === sessionGenRef.current) setTokensLoading(false)
    }
  }

  async function loadPasskeys(): Promise<void> {
    if (!onLoadPasskeys || passkeysLoading) return
    const gen = sessionGenRef.current
    setPasskeysLoading(true)
    setPasskeysError(null)
    try {
      const loaded = await onLoadPasskeys()
      if (gen !== sessionGenRef.current) return
      setPasskeys(loaded)
    } catch (error) {
      if (gen === sessionGenRef.current) setPasskeysError(errorText(error, 'Could not load passkeys.'))
    } finally {
      if (gen === sessionGenRef.current) setPasskeysLoading(false)
    }
  }

  function selectTab(tab: SettingsTab): void {
    setActiveTab(tab)
    setSavedKey(null)
    if (tab === 'prompts' && prompts === null && !promptsLoading && !promptsError && !isOffline) void loadPrompts()
    if (tab === 'capture' && tokens === null && !tokensLoading && !tokensError && !isOffline) void loadTokens()
    if (tab === 'account' && passkeys === null && !passkeysLoading && !passkeysError && !isOffline) void loadPasskeys()
  }

  function dropDraft(key: string): void {
    setDrafts((current) => {
      const next = { ...current }
      delete next[key]
      return next
    })
  }

  function updateDraft(key: string, value: string): void {
    setDrafts((current) => ({ ...current, [key]: value }))
    if (savedKey === key) setSavedKey(null)
  }

  function replacePrompt(updated: PromptSetting): void {
    setPrompts((current) => current?.map((item) => (item.key === updated.key ? updated : item)) ?? current)
    dropDraft(updated.key)
  }

  async function savePrompt(item: PromptSetting): Promise<void> {
    if (!onSavePrompt || isOffline || busyKey !== null) return
    const value = drafts[item.key] ?? item.prompt
    if (value.trim().length === 0 || value.trim() === item.prompt.trim()) return
    const gen = sessionGenRef.current
    setBusyKey(item.key)
    setSavedKey(null)
    setPromptErrors({})
    try {
      const updated = await onSavePrompt(item.key, value)
      if (gen !== sessionGenRef.current) return
      replacePrompt(updated)
      setSavedKey(item.key)
    } catch (error) {
      if (gen !== sessionGenRef.current) return
      setPromptErrors((current) => ({ ...current, [item.key]: errorText(error, 'Could not save prompt.') }))
    } finally {
      if (gen === sessionGenRef.current) setBusyKey(null)
    }
  }

  async function resetPromptItem(item: PromptSetting): Promise<void> {
    if (!onResetPrompt || isOffline || busyKey !== null) return
    const gen = sessionGenRef.current
    setBusyKey(item.key)
    setSavedKey(null)
    setPromptErrors({})
    try {
      const updated = await onResetPrompt(item.key)
      if (gen !== sessionGenRef.current) return
      replacePrompt(updated)
    } catch (error) {
      if (gen !== sessionGenRef.current) return
      setPromptErrors((current) => ({ ...current, [item.key]: errorText(error, 'Could not reset prompt.') }))
    } finally {
      if (gen === sessionGenRef.current) setBusyKey(null)
    }
  }

  async function copyField(field: string, text: string): Promise<void> {
    setTokenActionError(null)
    try {
      if (!navigator.clipboard) throw new Error('Clipboard unavailable')
      await navigator.clipboard.writeText(text)
      setCopiedField(field)
    } catch {
      setCopiedField(null)
      setTokenActionError('Could not copy automatically. Select the text and copy it instead.')
    }
  }

  function copyRow(text: string, field: string, label: string, testId?: string): JSX.Element {
    return (
      <div className="flex flex-wrap items-center gap-2">
        <code data-testid={testId} className="min-w-0 flex-1 break-all rounded-md border border-border bg-canvas px-2 py-1.5 font-mono text-[12px] text-ink">{text}</code>
        <button type="button" onClick={() => void copyField(field, text)} className={promptSecondaryClass}>{label}</button>
        {copiedField === field ? <span role="status" className="text-[13px] text-muted">Copied</span> : null}
      </div>
    )
  }

  async function createToken(): Promise<void> {
    if (!onCreateToken || isOffline || tokenBusy !== null) return
    const name = tokenName.trim()
    if (name.length === 0) return
    const gen = sessionGenRef.current
    setTokenBusy('create')
    setTokenActionError(null)
    setCopiedField(null)
    try {
      const result = await onCreateToken(name)
      if (gen !== sessionGenRef.current) return
      setTokens((current) => [result.token, ...(current ?? [])])
      setTokenName('')
      setCreatedPlaintext(result.plaintext)
    } catch (error) {
      if (gen === sessionGenRef.current) setTokenActionError(errorText(error, 'Could not create token.'))
    } finally {
      if (gen === sessionGenRef.current) setTokenBusy(null)
    }
  }

  async function revokeToken(token: APIToken): Promise<void> {
    if (!onDeleteToken || isOffline || tokenBusy !== null) return
    const gen = sessionGenRef.current
    setTokenBusy(token.id)
    setTokenActionError(null)
    setCopiedField(null)
    try {
      await onDeleteToken(token.id)
      if (gen !== sessionGenRef.current) return
      setTokens((current) => current?.filter((item) => item.id !== token.id) ?? current)
    } catch (error) {
      if (gen === sessionGenRef.current) setTokenActionError(errorText(error, 'Could not revoke token.'))
    } finally {
      if (gen === sessionGenRef.current) setTokenBusy(null)
    }
  }

  async function registerPasskey(): Promise<void> {
    if (!onRegisterPasskey || isOffline || passkeyBusy !== null || !canUsePasskeys) return
    const gen = sessionGenRef.current
    setPasskeyBusy('register')
    setPasskeyMessage(null)
    setPasskeyActionError(null)
    try {
      const created = await onRegisterPasskey(passkeyName.trim() || suggestedPasskeyDeviceName())
      if (gen !== sessionGenRef.current) return
      setPasskeys((current) => [...(current ?? []), created])
      setPasskeyName('')
      setPasskeyMessage('Passkey added')
    } catch (error) {
      if (gen === sessionGenRef.current) setPasskeyActionError(errorText(error, 'Could not add passkey.'))
    } finally {
      if (gen === sessionGenRef.current) setPasskeyBusy(null)
    }
  }

  async function removePasskey(item: PasskeyRecord): Promise<void> {
    if (!onDeletePasskey || isOffline || passkeyBusy !== null) return
    const gen = sessionGenRef.current
    setPasskeyBusy(item.id)
    setPasskeyMessage(null)
    setPasskeyActionError(null)
    try {
      await onDeletePasskey(item.id)
      if (gen !== sessionGenRef.current) return
      setPasskeys((current) => current?.filter((entry) => entry.id !== item.id) ?? current)
    } catch (error) {
      if (gen === sessionGenRef.current) setPasskeyActionError(errorText(error, 'Could not remove passkey.'))
    } finally {
      if (gen === sessionGenRef.current) setPasskeyBusy(null)
    }
  }

  async function updatePassword(): Promise<void> {
    if (!onChangePassword || isOffline || passwordBusy) return
    setPasswordMessage(null)
    setPasswordError(null)
    if (newPassword !== confirmPassword) return setPasswordError('New password and confirmation do not match.')
    if (new TextEncoder().encode(newPassword).length < 8 || new TextEncoder().encode(newPassword).length > 72) return setPasswordError('New password must be 8-72 bytes.')
    const gen = sessionGenRef.current
    setPasswordBusy(true)
    try {
      await onChangePassword(currentPassword, newPassword)
      if (gen !== sessionGenRef.current) return
      setCurrentPassword('')
      setNewPassword('')
      setConfirmPassword('')
      setPasswordMessage('Password updated. Other sessions were signed out.')
    } catch (error) {
      if (gen === sessionGenRef.current) setPasswordError(errorText(error, 'Could not update password.'))
    } finally {
      if (gen === sessionGenRef.current) setPasswordBusy(false)
    }
  }

  async function signOut(handler: () => Promise<void> | void): Promise<void> {
    if (logoutBusy) return
    const gen = sessionGenRef.current
    setLogoutBusy(true)
    setPasskeyActionError(null)
    try {
      await handler()
      if (gen !== sessionGenRef.current) return
      onClose()
    } catch (error) {
      if (gen === sessionGenRef.current) setPasskeyActionError(errorText(error, 'Could not sign out.'))
    } finally {
      if (gen === sessionGenRef.current) setLogoutBusy(false)
    }
  }

  function requestClose(): void {
    if (hasUnsavedDrafts) {
      setConfirmDiscardOpen(true)
      return
    }
    onClose()
  }

  function focusTab(tab: SettingsTab): void {
    document.getElementById(TAB_IDS[tab])?.focus()
  }

  function handleTabArrow(event: { key: string; preventDefault: () => void }): void {
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
    event.preventDefault()
    const index = Math.max(visibleTabs.indexOf(activeTab), 0)
    const step = event.key === 'ArrowRight' ? 1 : -1
    const next = visibleTabs[(index + step + visibleTabs.length) % visibleTabs.length]
    selectTab(next)
    focusTab(next)
  }

  if (!open) return null

  const sheetWidth = activeTab === 'ux' ? 'sm:max-w-lg' : 'sm:max-w-2xl'
  const showUxPanel = !showTabs || activeTab === 'ux'
  const canUsePasskeys = isPasskeySupported() && Boolean(auth?.passkeys_enabled)
  const signInMethod = auth?.auth_method === 'passkey' ? 'Signed in with passkey' : auth?.auth_method === 'password' ? 'Signed in with password' : 'Signed in'
  const origin = typeof window !== 'undefined' ? window.location.origin : ''
  const bookmarklet = `javascript:void(window.open('${origin}/?share=1&url='+encodeURIComponent(location.href)+'&title='+encodeURIComponent(document.title),'edition_save','width=520,height=640'))`

  return (
    <div
      data-testid="settings-backdrop"
      className="fixed inset-0 z-50 flex max-w-full items-center justify-center overflow-x-hidden bg-scrim safe-modal-backdrop backdrop-blur-[2px]"
      onClick={(event) => {
        if (event.target === event.currentTarget) requestClose()
      }}
    >
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-label="Reading & UX settings"
        tabIndex={-1}
        className={`flex h-full w-full max-w-full min-w-0 flex-col overflow-hidden bg-canvas outline-none safe-modal-sheet shadow-2xl sm:h-auto sm:max-h-[86dvh] sm:rounded-xl sm:border sm:border-border ${sheetWidth}`}
      >
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border px-4 py-3.5 sm:px-5">
          <h2 className="text-base font-semibold tracking-[-0.015em] text-ink">
            {showTabs ? 'Settings' : 'Reading & UX settings'}
          </h2>
          <button type="button" aria-label="Close settings" onClick={requestClose}
            className="flex h-11 w-11 shrink-0 items-center justify-center rounded-lg text-lg leading-none text-muted transition-colors duration-150 hover:bg-surface-hover hover:text-ink focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-cobalt sm:h-8 sm:w-8">
            &times;
          </button>
        </div>

        {showTabs ? (
          <div className="shrink-0 border-b border-border bg-surface/40 px-4 py-2 sm:px-5">
            <div role="tablist" aria-label="Settings sections"
              className="no-scrollbar flex items-center gap-0.5 overflow-x-auto rounded-lg bg-surface p-0.5 ring-1 ring-inset ring-border/80 sm:gap-1">
              {visibleTabs.map((tab) => (
                <button key={tab} type="button" role="tab" id={TAB_IDS[tab]} aria-selected={activeTab === tab}
                  aria-controls={PANEL_IDS[tab]}
                  tabIndex={activeTab === tab ? 0 : -1}
                  onClick={() => selectTab(tab)} onKeyDown={handleTabArrow} className={tabButtonClass(activeTab === tab)}>
                  {TAB_LABELS[tab]}
                </button>
              ))}
            </div>
          </div>
        ) : null}

        <div
          role={showTabs ? 'tabpanel' : undefined}
          id={showTabs ? PANEL_IDS[activeTab] : undefined}
          aria-labelledby={showTabs ? TAB_IDS[activeTab] : undefined}
          className={tabPanelClass}
        >
          {showUxPanel ? (
            <>
          <section aria-label="Appearance">
            <h3 className={headingClass}>Appearance</h3>
            <div className="divide-y divide-border-subtle">
              <PillGroup label="Theme"
                description="Match device follows your system light and dark appearance automatically."
                value={settings.theme} options={THEME_OPTIONS}
                onChange={(theme) => onChange({ theme })} />
            </div>
          </section>

          <IgnoreSettings />
          <section aria-label="Reading" className="border-t border-border">
            <h3 className={headingClass}>Reading</h3>
            <div className="divide-y divide-border-subtle">
              <SwitchRow id="settings-mark-read" label="Mark read on scroll"
                description="Automatically mark posts read as you scroll past them."
                checked={settings.autoMarkReadOnScroll}
                onToggle={(autoMarkReadOnScroll) => onChange({ autoMarkReadOnScroll })} />
              <PillGroup label="Card view"
                description="Compact view shows a 5-line preview with a small thumbnail on the right. Auto uses compact on phones and full on tablet and desktop."
                value={settings.cardView} options={CARD_VIEW_OPTIONS}
                onChange={(cardView) => onChange({ cardView })} />
              <PillGroup label="Collapse cluster sources"
                description="Keep multi-source story links closed until you expand them."
                value={settings.collapseSources} options={COLLAPSE_SOURCES_OPTIONS}
                onChange={(collapseSources) => onChange({ collapseSources })} />
            </div>
          </section>

          <section aria-label="Swipe gestures" className="border-t border-border">
            <h3 className={headingClass}>Swipe gestures</h3>
            <div className="divide-y divide-border-subtle">
              <PillGroup label="Swipe right" value={settings.swipeRightAction}
                options={SWIPE_OPTIONS} onChange={(swipeRightAction) => onChange({ swipeRightAction })} />
              <PillGroup label="Swipe left" value={settings.swipeLeftAction}
                options={SWIPE_OPTIONS} onChange={(swipeLeftAction) => onChange({ swipeLeftAction })} />
            </div>
          </section>

          <section aria-label="iPhone Duo & layout" className="border-t border-border">
            <h3 className={headingClass}>iPhone Duo &amp; layout</h3>
            <div className="divide-y divide-border-subtle">
              <PillGroup label="Navigation buttons"
                description="Moves mobile navigation buttons into the side gutter on the iPhone Duo cover screen."
                value={settings.duoGutterMode} options={GUTTER_OPTIONS}
                onChange={(duoGutterMode) => onChange({ duoGutterMode })} />
              <PillGroup label="Reading text size" value={settings.textSize}
                options={TEXT_SIZE_OPTIONS} onChange={(textSize) => onChange({ textSize })} />
            </div>
          </section>
            </>
          ) : activeTab === 'prompts' ? (
            <div className="space-y-3.5 px-4 py-4 sm:px-5">
              <p className="rounded-lg border border-border-subtle bg-surface/60 px-3.5 py-3 text-[13px] leading-[1.45] text-muted">
                Changes apply to the next generated story overview, Front Page edition, or topic
                refresh. Existing summaries keep their current text until regenerated.
              </p>
              {isOffline ? (
                <p role="status" className="rounded-lg border border-border-subtle bg-surface/60 px-3.5 py-3 text-[13px] leading-[1.45] text-muted">
                  Connect to the server to edit summarization prompts.
                </p>
              ) : null}
              {promptsLoading ? <p role="status" className="text-[13px] text-muted">Loading prompts...</p> : null}
              {promptsError ? (
                <div role="alert" className="rounded-lg border border-crimson-border bg-crimson-soft px-3.5 py-3">
                  <p className="text-[13px] leading-[1.45] text-crimson">{promptsError}</p>
                  <button type="button" onClick={() => void loadPrompts()} className={`${promptSecondaryClass} mt-2`}>
                    Retry
                  </button>
                </div>
              ) : null}
              {prompts?.map((item) => {
                const value = drafts[item.key] ?? item.prompt
                const changed = value !== item.prompt
                const dirty = value.trim() !== item.prompt.trim()
                const busy = busyKey !== null
                return (
                  <section key={item.key} aria-label={item.title} className="rounded-xl border border-border bg-surface/40 px-4 py-3.5 sm:px-5">
                    <div className="flex flex-wrap items-center gap-2">
                      <h4 className="text-sm font-semibold text-ink">{item.title}</h4>
                      {item.is_custom ? <span className="inline-flex items-center rounded-full bg-cobalt-soft px-2 py-0.5 text-[11px] font-semibold uppercase tracking-[0.06em] text-cobalt">Customized</span> : null}
                    </div>
                    <p className="mt-1 text-[13px] leading-[1.45] text-muted">{item.description}</p>
                    <p className="mt-1 text-[12px] leading-[1.5] text-subtle">{item.output_contract}</p>
                    <textarea aria-label={item.title} rows={6} value={value} onChange={(event) => updateDraft(item.key, event.target.value)}
                      className="mt-2.5 w-full resize-y rounded-lg border border-border bg-canvas px-3 py-2 text-sm leading-relaxed text-ink focus:border-cobalt focus:outline-none" />
                    <div className="mt-2.5 flex flex-wrap items-center gap-2">
                      <button type="button" onClick={() => void savePrompt(item)} disabled={!dirty || value.trim().length === 0 || isOffline || busy}
                        className={promptPrimaryClass}>{busyKey === item.key ? 'Saving...' : 'Save prompt'}</button>
                      {changed ? <button type="button" onClick={() => { dropDraft(item.key); setSavedKey(null) }} disabled={busy} className={promptSecondaryClass}>Discard</button> : null}
                      {item.is_custom ? <button type="button" onClick={() => void resetPromptItem(item)} disabled={isOffline || busy} className={promptSecondaryClass}>Reset to default</button> : null}
                      {savedKey === item.key ? <span role="status" className="text-[13px] text-muted">Saved</span> : null}
                    </div>
                    {promptErrors[item.key] ? <p role="alert" className="mt-2 text-[13px] leading-[1.45] text-crimson">{promptErrors[item.key]}</p> : null}
                  </section>
                )
              })}
            </div>
          ) : activeTab === 'capture' ? (
            <div className="space-y-3.5 px-4 py-4 sm:px-5">
              {isOffline ? <p role="status" className="rounded-lg border border-border-subtle bg-surface/60 px-3.5 py-3 text-[13px] leading-[1.45] text-muted">Connect to the server to manage API tokens.</p> : null}
              <section aria-label="API tokens" className="rounded-xl border border-border bg-surface/40 px-4 py-3.5 sm:px-5">
                <h3 className="text-sm font-semibold text-ink">API tokens</h3>
                <p className="mt-1 text-[13px] leading-[1.45] text-muted">Create a token for Apple Shortcuts, scripts, or other clients. Revoking a token blocks it immediately.</p>
                <div className="mt-2.5 flex flex-wrap items-center gap-2">
                  <input aria-label="Token name" placeholder="e.g. iPhone Shortcut" value={tokenName} onChange={(event) => setTokenName(event.target.value)} disabled={isOffline || tokenBusy !== null} className="min-h-[44px] min-w-0 flex-1 rounded-lg border border-border bg-canvas px-3 text-sm text-ink placeholder:text-subtle focus:border-cobalt focus:outline-none sm:min-h-[34px]" />
                  <button type="button" onClick={() => void createToken()} disabled={isOffline || tokenBusy !== null || tokenName.trim().length === 0} className={promptPrimaryClass}>{tokenBusy === 'create' ? 'Creating...' : 'Create token'}</button>
                </div>
                {createdPlaintext ? (
                  <div className="mt-3 rounded-lg border border-amber-save/30 bg-amber-soft px-3 py-2.5">
                    <p className="text-[12px] font-medium text-amber-ink">Copy this token now. It will not be shown again.</p>
                    <div className="mt-1.5">{copyRow(createdPlaintext, 'created', 'Copy token', 'created-token-plaintext')}</div>
                  </div>
                ) : null}
                {tokensLoading ? <p role="status" className="mt-3 text-[13px] text-muted">Loading tokens...</p> : null}
                {tokensError ? (
                  <div role="alert" className="mt-3 rounded-lg border border-crimson-border bg-crimson-soft px-3.5 py-3">
                    <p className="text-[13px] leading-[1.45] text-crimson">{tokensError}</p><button type="button" onClick={() => void loadTokens()} className={`${promptSecondaryClass} mt-2`}>Retry</button>
                  </div>
                ) : null}
                {!tokensLoading && !tokensError && tokens !== null && tokens.length === 0 ? <p className="mt-3 rounded-lg border border-border-subtle bg-canvas px-3 py-2.5 text-[13px] text-muted">No API tokens yet.</p> : null}
                {tokens !== null && tokens.length > 0 ? (
                  <ul className="mt-3 divide-y divide-border-subtle rounded-lg border border-border-subtle bg-canvas">
                    {tokens.map((token) => (
                      <li key={token.id} className="flex items-center justify-between gap-2 px-3 py-2">
                        <div className="min-w-0">
                          <p className="truncate text-sm font-medium text-ink">{token.name}</p>
                          <p className="mt-0.5 truncate text-[12px] text-subtle">{token.token_prefix}... · Created {token.created_at.slice(0, 10)} · Last used {token.last_used_at ? token.last_used_at.slice(0, 10) : 'Never'}</p>
                        </div>
                        <button type="button" onClick={() => void revokeToken(token)} disabled={isOffline || tokenBusy !== null} className={`${promptSecondaryClass} shrink-0`}>{tokenBusy === token.id ? 'Revoking...' : 'Revoke'}</button>
                      </li>
                    ))}
                  </ul>
                ) : null}
                {tokenActionError ? <p role="alert" className="mt-2 text-[13px] leading-[1.45] text-crimson">{tokenActionError}</p> : null}
              </section>
              <section aria-label="iOS Shortcut" className="rounded-xl border border-border bg-surface/40 px-4 py-3.5 sm:px-5">
                <h3 className="text-sm font-semibold text-ink">iOS / iPadOS / iPhone Duo Shortcut</h3>
                <ol className="mt-2 list-decimal space-y-1 pl-5 text-[13px] leading-[1.45] text-muted">
                  <li>Receive URLs from Share Sheet</li>
                  <li>Get Contents of URL: POST to the endpoint with header Authorization: Bearer &lt;token&gt; and the JSON body.</li>
                  <li>Show Result</li>
                </ol>
                <div className="mt-2.5 space-y-2">
                  {copyRow(`POST ${origin}/api/saved`, 'endpoint', 'Copy endpoint')}
                  {copyRow(SHORTCUT_BODY, 'body', 'Copy body')}
                </div>
              </section>
              <section aria-label="Browser bookmarklet" className="rounded-xl border border-border bg-surface/40 px-4 py-3.5 sm:px-5">
                <h3 className="text-sm font-semibold text-ink">Browser bookmarklet</h3>
                <p className="mt-1 text-[13px] leading-[1.45] text-muted">Save the current page with your existing browser session. Copy and save as a browser bookmark.</p>
                <div className="mt-2">{copyRow(bookmarklet, 'bookmarklet', 'Copy bookmarklet', 'bookmarklet-snippet')}</div>
              </section>
            </div>
          ) : activeTab === 'releases' && releaseNotes ? (
            <div className="space-y-3.5 px-4 py-4 sm:px-5">
              <div>
                <h3 className="font-serif text-lg font-semibold tracking-[-0.015em] text-ink">Release notes</h3>
                <p className="mt-1 text-[13px] leading-[1.45] text-muted">What's new in Edition. Bundled locally so release notes work offline too.</p>
              </div>
              <div className="space-y-3">
                {releaseNotes.map((entry, entryIndex) => (
                  <article key={`${entry.date}-${entryIndex}`} className="rounded-xl border border-border bg-surface/40 px-4 py-3.5 sm:px-5">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="inline-flex items-center rounded-full bg-cobalt-soft px-2 py-0.5 font-mono text-[11px] font-medium tabular-nums text-cobalt">{entry.date}</span>
                      <h4 className="font-serif text-[17px] font-semibold leading-snug text-ink">{entry.title}</h4>
                    </div>
                    {entry.sections.map((section, sectionIndex) => (
                      <section key={`${section.heading}-${sectionIndex}`} className="mt-3">
                        <h5 className="text-[11px] font-semibold uppercase tracking-[0.08em] text-muted">{section.heading}</h5>
                        <ul className="mt-1.5 list-disc space-y-1 pl-5 text-[13px] leading-[1.55] text-prose">
                          {section.items.map((segments, itemIndex) => (
                            <li key={itemIndex}>
                              {segments.map((segment, segmentIndex) =>
                                segment.kind === 'strong' ? (
                                  <strong key={segmentIndex} className="font-semibold text-ink">{segment.text}</strong>
                                ) : segment.kind === 'code' ? (
                                  <code key={segmentIndex} className="rounded border border-border bg-canvas px-1.5 py-0.5 font-mono text-[12px] text-ink">{segment.text}</code>
                                ) : (
                                  <span key={segmentIndex}>{segment.text}</span>
                                ),
                              )}
                            </li>
                          ))}
                        </ul>
                      </section>
                    ))}
                  </article>
                ))}
              </div>
            </div>
          ) : (
            <div className="space-y-3.5 px-4 py-4 sm:px-5">
              <section aria-label="Session" className="rounded-xl border border-border bg-surface/40 px-4 py-3.5 sm:px-5">
                <h3 className="text-sm font-semibold text-ink">Session</h3>
                {auth?.username ? <p className="mt-1 text-[13px] leading-[1.45] text-muted">Signed in as <span className="font-medium text-ink">{auth.username}</span></p> : null}
                <p className="mt-1 text-[13px] leading-[1.45] text-muted">{signInMethod}</p>
                <div className="mt-2.5 flex flex-wrap items-center gap-2">
                  {onLogout ? <button type="button" onClick={() => void signOut(onLogout)} disabled={logoutBusy} className={promptSecondaryClass}>{logoutBusy ? 'Signing out...' : 'Sign out'}</button> : null}
                  {onLogoutAll && auth?.username ? <button type="button" onClick={() => void signOut(onLogoutAll)} disabled={logoutBusy} className={promptSecondaryClass}>Sign out everywhere</button> : null}
                </div>
              </section>

              {onLoadPasskeys ? (
                <section aria-label="Passkeys" className="rounded-xl border border-border bg-surface/40 px-4 py-3.5 sm:px-5">
                  <h3 className="text-sm font-semibold text-ink">Passkeys</h3>
                  <p className="mt-1 text-[13px] leading-[1.45] text-muted">Sign in without a password using this device's screen lock.</p>
                  {!canUsePasskeys ? <p role="status" className="mt-2 rounded-lg border border-border-subtle bg-surface/60 px-3 py-2 text-[13px] leading-[1.45] text-muted">Passkeys require HTTPS (open Edition over Tailscale HTTPS).</p> : null}
                  {isOffline ? <p role="status" className="mt-2 rounded-lg border border-border-subtle bg-surface/60 px-3 py-2 text-[13px] leading-[1.45] text-muted">Connect to the server to manage passkeys.</p> : null}
                  <div className="mt-2.5 flex flex-wrap items-center gap-2">
                    <input aria-label="Passkey name" placeholder="e.g. MacBook Pro or iPhone Duo" value={passkeyName} onChange={(event) => setPasskeyName(event.target.value)} disabled={isOffline || passkeyBusy !== null} className={`${accountFieldClass} flex-1`} />
                    <button type="button" onClick={() => void registerPasskey()} disabled={isOffline || passkeyBusy !== null || !canUsePasskeys} className={promptPrimaryClass}>{passkeyBusy === 'register' ? 'Adding...' : 'Add passkey'}</button>
                  </div>
                  {passkeyMessage ? <p role="status" className="mt-2 text-[13px] leading-[1.45] text-muted">{passkeyMessage}</p> : null}
                  {passkeyActionError ? <p role="alert" className="mt-2 text-[13px] leading-[1.45] text-crimson">{passkeyActionError}</p> : null}
                  {passkeysError ? <div role="alert" className="mt-3 rounded-lg border border-crimson-border bg-crimson-soft px-3.5 py-3"><p className="text-[13px] leading-[1.45] text-crimson">{passkeysError}</p><button type="button" onClick={() => void loadPasskeys()} className={`${promptSecondaryClass} mt-2`}>Retry</button></div> : null}
                  {!passkeysLoading && !passkeysError && passkeys !== null && passkeys.length === 0 ? <p className="mt-3 rounded-lg border border-border-subtle bg-canvas px-3 py-2.5 text-[13px] text-muted">No passkeys registered yet.</p> : null}
                  {passkeys !== null && passkeys.length > 0 ? (
                    <ul className="mt-3 divide-y divide-border-subtle rounded-lg border border-border-subtle bg-canvas">
                      {passkeys.map((item) => (
                        <li key={item.id} className="flex items-center justify-between gap-2 px-3 py-2">
                          <div className="min-w-0">
                            <p className="truncate text-sm font-medium text-ink">{item.name}</p>
                            <p className="mt-0.5 truncate text-[12px] text-subtle">Created {item.created_at.slice(0, 10)} · Last used {item.last_used_at ? item.last_used_at.slice(0, 10) : 'Never'}</p>
                          </div>
                          <button type="button" onClick={() => void removePasskey(item)} disabled={isOffline || passkeyBusy !== null} className={`${promptSecondaryClass} shrink-0`}>{passkeyBusy === item.id ? 'Removing...' : 'Remove'}</button>
                        </li>
                      ))}
                    </ul>
                  ) : null}
                </section>
              ) : null}

              {onChangePassword && auth?.username ? (
                <section aria-label="Change password" className="rounded-xl border border-border bg-surface/40 px-4 py-3.5 sm:px-5">
                  <h3 className="text-sm font-semibold text-ink">Change password</h3>
                  <p className="mt-1 text-[13px] leading-[1.45] text-muted">Updating your password signs out every other session.</p>
                  <div className="mt-2.5 space-y-2">
                    <input aria-label="Current password" placeholder="Current password" type="password" autoComplete="current-password" value={currentPassword} onChange={(event) => setCurrentPassword(event.target.value)} disabled={isOffline || passwordBusy} className={accountFieldClass} />
                    <input aria-label="New password" placeholder="New password (8+ characters)" type="password" autoComplete="new-password" value={newPassword} onChange={(event) => setNewPassword(event.target.value)} disabled={isOffline || passwordBusy} className={accountFieldClass} />
                    <input aria-label="Confirm new password" placeholder="Confirm new password" type="password" autoComplete="new-password" value={confirmPassword} onChange={(event) => setConfirmPassword(event.target.value)} disabled={isOffline || passwordBusy} className={accountFieldClass} />
                    <button type="button" onClick={() => void updatePassword()} disabled={isOffline || passwordBusy} className={promptPrimaryClass}>{passwordBusy ? 'Updating...' : 'Update password'}</button>
                  </div>
                  {passwordMessage ? <p role="status" className="mt-2 text-[13px] leading-[1.45] text-muted">{passwordMessage}</p> : null}
                  {passwordError ? <p role="alert" className="mt-2 text-[13px] leading-[1.45] text-crimson">{passwordError}</p> : null}
                </section>
              ) : null}
            </div>
          )}
        </div>

        <div className={`flex shrink-0 flex-wrap items-center gap-2 border-t border-border bg-surface/40 px-4 py-3 sm:px-5 ${showUxPanel ? 'justify-between' : 'justify-end'}`}>
          {confirmDiscardOpen ? (
            <div role="status" className="flex w-full flex-wrap items-center justify-between gap-2 rounded-lg border border-border-subtle bg-surface/70 px-3 py-2 text-[13px] leading-[1.45] text-muted">
              <p>You have unsaved prompt changes.</p>
              <div className="flex flex-wrap items-center gap-2">
                <button type="button" onClick={() => setConfirmDiscardOpen(false)}
                  className={`${confirmButtonClass} border border-border bg-canvas text-prose hover:bg-surface-hover hover:text-ink`}>
                  Keep editing
                </button>
                <button type="button" onClick={() => { setConfirmDiscardOpen(false); onClose() }}
                  className={`${confirmButtonClass} bg-cobalt-fill text-white hover:bg-cobalt-fill-hover`}>
                  Discard &amp; close
                </button>
              </div>
            </div>
          ) : null}
          {showUxPanel ? (
            <button type="button" onClick={onReset}
              className={`${footerButtonClass} border border-border bg-canvas text-prose hover:bg-surface-hover hover:text-ink`}>
              Reset to defaults
            </button>
          ) : null}
          <button type="button" onClick={requestClose}
            className={`${footerButtonClass} bg-cobalt-fill px-4 text-white hover:bg-cobalt-fill-hover`}>
            Done
          </button>
        </div>
      </div>
    </div>
  )
}
