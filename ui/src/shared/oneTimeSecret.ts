import type { Router } from '@inertiajs/core'

import { panelBasePath } from './panelPath.ts'
import type { FocusTarget } from './writeState.ts'

const keyLabels = {
  title: 'Save your key now',
  copy: 'Copy key',
  copied: 'Key copied.',
  fallback: 'Select and copy the key manually.',
}

export const secretLabels = {
  api: {
    title: 'Save your API token now',
    hint: 'You can only see this token once. Store it securely and send it in the Authorization: Bearer header.',
    copy: 'Copy token',
    copied: 'Token copied.',
    fallback: 'Select and copy the token manually.',
  },
  mcp: {
    ...keyLabels,
    hint: 'You can only see this key once. Store it in your MCP client’s secret manager.',
  },
  service: {
    ...keyLabels,
    hint: 'This key is shown only once. Store it securely before closing.',
  },
}

export interface SecretState {
  token: string
  copyStatus: 'idle' | 'copied' | 'fallback'
}

export interface SecretProps {
  kind: keyof typeof secretLabels
  state: SecretState
  onCopy: () => void
  onClose: () => void
}

export type OneTimeSecretKind = keyof typeof secretLabels
export type OneTimeSecretClearReason =
  | 'close' | 'expired' | 'navigation' | 'scope' | 'target' | 'owner' | 'unauthorized' | 'unmount' | 'replaced'

export interface OneTimeSecretCopy {
  title?: string
  hint?: string
  copy?: string
  copied?: string
  fallback?: string
  close?: string
  reveal?: string
  hide?: string
  expired?: string
}

export interface OneTimeSecretOptions {
  scope?: string
  target?: string
  owner?: string
  authorized?: boolean
  concealable?: boolean
  defaultConcealed?: boolean
  expiresInMs?: number
  onClear?: (reason: OneTimeSecretClearReason) => void
}

export interface OneTimeSecretState extends SecretState {
  visible: boolean
  concealed: boolean
  expired: boolean
  generation: number
  expiresAt?: number
}

export interface OneTimeSecretProps {
  kind?: OneTimeSecretKind
  title?: string
  hint?: string
  copyLabel?: string
  copiedLabel?: string
  fallbackLabel?: string
  closeLabel?: string
  revealLabel?: string
  hideLabel?: string
  expiredMessage?: string
  state: SecretState | OneTimeSecretState
  concealable?: boolean
  onToggleConcealed?: () => void
  onCopy: () => void
  onClose: () => void
  focusReturn?: FocusTarget
}

export interface OneTimeSecretController {
  getState(): OneTimeSecretState
  subscribe(listener: () => void): () => void
  /** Reserve a single-use ticket before dispatching an asynchronous request. */
  begin(): number
  /** Omit the ticket only for synchronous values. */
  reveal(token: string, generation?: number): boolean
  copy(): Promise<void>
  toggleConcealed(): void
  setConcealed(concealed: boolean): void
  close(): void
  clear(reason?: OneTimeSecretClearReason): void
  sync(options: Pick<OneTimeSecretOptions,
    'scope' | 'target' | 'owner' | 'authorized' | 'concealable' | 'defaultConcealed' | 'expiresInMs'>): void
  start(router?: Pick<Router, 'on'>): () => void
  dispose(): void
}

export function resolveOneTimeSecretLabels(props: Partial<OneTimeSecretProps>): Required<OneTimeSecretCopy> {
  const preset = props.kind && secretLabels[props.kind]
  return {
    title: props.title ?? preset?.title ?? 'Save your secret now',
    hint: props.hint ?? preset?.hint ?? 'You can only see this secret once. Store it securely before closing.',
    copy: props.copyLabel ?? preset?.copy ?? 'Copy secret',
    copied: props.copiedLabel ?? preset?.copied ?? 'Secret copied.',
    fallback: props.fallbackLabel ?? preset?.fallback ?? 'Select and copy the secret manually.',
    close: props.closeLabel ?? 'Close',
    reveal: props.revealLabel ?? 'Show secret',
    hide: props.hideLabel ?? 'Hide secret',
    expired: props.expiredMessage ?? 'This secret expired and was cleared.',
  }
}

export function oneTimeSecretView(props: OneTimeSecretProps, hiddenGeneration?: number) {
  const { state, concealable, onToggleConcealed } = props
  const generation = 'generation' in state ? state.generation : 0
  const masked = 'concealed' in state && state.concealed
  return {
    labels: resolveOneTimeSecretLabels(props),
    generation,
    expired: !state.token && 'expired' in state && state.expired,
    concealed: masked || !!(concealable && !onToggleConcealed && hiddenGeneration === generation),
    showToggle: masked || !!concealable || !!onToggleConcealed,
    toggleDisabled: masked && !onToggleConcealed,
  }
}

// Only merge these fields into a mounted controller snapshot, never page props.
export function secretState(token = ''): SecretState {
  return { token, copyStatus: 'idle' }
}

export function secretCopy(read: () => SecretState, update: (change: Pick<SecretState, 'copyStatus'>) => void) {
  return async () => {
    const source = read()
    if (!source.token) return
    try {
      await navigator.clipboard.writeText(source.token)
      if (read() === source) update({ copyStatus: 'copied' })
    } catch {
      if (read() === source) update({ copyStatus: 'fallback' })
    }
  }
}

export function clearOnExit(router: Pick<Router, 'on'>, clear: () => void) {
  const off = router.on('navigate', clear)
  if (typeof window !== 'undefined') window.addEventListener('pagehide', clear)
  return () => {
    if (typeof window !== 'undefined') window.removeEventListener('pagehide', clear)
    off()
    clear()
  }
}

function currentSessionBinding() {
  if (typeof document === 'undefined' || !document.querySelector) return
  const mount = panelBasePath()
  const key = 'flint:history-session:' + (mount === '/' ? mount : mount + '/')
  const binding = document.querySelector<HTMLMetaElement>('meta[name="flint-session-binding"]')?.content
  let stored: string | null | undefined
  if (binding && typeof window !== 'undefined') {
    try {
      stored = window.sessionStorage?.getItem(key)
    } catch {
      // When tab storage is blocked, the document binding still detects rotation.
    }
  }
  const mismatch = binding !== undefined && (!binding.trim() || (stored !== undefined && stored !== binding))
  return { key, binding, mismatch }
}

export function createOneTimeSecret(options: OneTimeSecretOptions = {}): OneTimeSecretController {
  const listeners = new Set<() => void>()
  const session = currentSessionBinding()
  let settings = { ...options }
  let generation = 0
  let pendingTicket: number | undefined
  let activeToken = ''
  let concealed = false
  let expired = false
  let copyStatus: SecretState['copyStatus'] = 'idle'
  let copySeq = 0
  let revealedAt = 0
  let expiresAt: number | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let stop: (() => void) | undefined
  let disposed = false
  let state = snapshot()

  function snapshot(): OneTimeSecretState {
    const data = Object.freeze({
      visible: !!activeToken, concealed, expired, generation, copyStatus,
      ...(expiresAt !== undefined && { expiresAt }),
    })
    // Neither spreading nor serializing a snapshot should copy the plaintext.
    // A held snapshot loses access on retirement, even if the next token is identical.
    return Object.defineProperties({
      ...data,
      get token() { return data.visible && data.generation === generation ? activeToken : '' },
    }, {
      token: { enumerable: false },
      toJSON: { value: () => data },
    })
  }

  function publish(reason?: OneTimeSecretClearReason) {
    state = snapshot()
    listeners.forEach(listener => listener())
    if (reason) options.onClear?.(reason)
  }

  function cancelExpiry() {
    if (timer !== undefined) clearTimeout(timer)
    timer = undefined
    expiresAt = undefined
  }

  function retire() {
    const hadWork = !!activeToken || pendingTicket !== undefined
    cancelExpiry()
    pendingTicket = undefined
    generation++
    activeToken = ''
    concealed = false
    expired = false
    copyStatus = 'idle'
    return hadWork
  }

  function clear(reason: OneTimeSecretClearReason = 'close') {
    if (disposed) return
    const hadWork = retire()
    expired = reason === 'expired'
    publish(hadWork || expired ? reason : undefined)
  }

  function checkSession(event?: StorageEvent, ticketConsumed = false) {
    const current = currentSessionBinding()
    if (session?.mismatch || current?.mismatch || session?.key !== current?.key || session?.binding !== current?.binding ||
      (event && session && event.key === session.key)) {
      if (ticketConsumed) publish('owner')
      else clear('owner')
      return false
    }
    return true
  }

  function checkExpiry() {
    if (expiresAt === undefined || Date.now() < expiresAt) return true
    clear('expired')
    return false
  }

  function scheduleExpiry(now = Date.now()) {
    cancelExpiry()
    const duration = settings.expiresInMs
    if (!duration || duration <= 0 || !Number.isFinite(duration)) return
    const ticket = generation
    const deadline = revealedAt + duration
    const remaining = deadline - now
    if (remaining <= 0) return clear('expired')
    expiresAt = deadline
    // Browsers clamp an overflowing timeout to a few milliseconds.
    const delay = Math.min(remaining, 2_147_483_647)
    timer = setTimeout(() => {
      if (disposed || generation !== ticket || expiresAt !== deadline) return
      if (remaining > delay) scheduleExpiry()
      else clear('expired')
    }, delay)
  }

  function begin() {
    if (disposed) return generation
    const replaced = retire()
    const ticket = generation
    pendingTicket = ticket
    publish(replaced ? 'replaced' : undefined)
    return ticket
  }

  function reveal(token: string, expectedGeneration?: number) {
    if (disposed) return false
    const reserved = expectedGeneration !== undefined
    if (reserved) {
      if (expectedGeneration !== pendingTicket || expectedGeneration !== generation) return false
      // The first matching completion consumes the ticket even when its payload is rejected.
      retire()
    }
    if (!checkSession(undefined, reserved)) return false
    if (settings.authorized === false || typeof token !== 'string' || !token.trim()) {
      if (reserved) publish()
      return false
    }
    const replaced = !reserved && retire()
    activeToken = token
    concealed = !!(settings.concealable && settings.defaultConcealed)
    revealedAt = Date.now()
    scheduleExpiry(revealedAt)
    publish(replaced ? 'replaced' : undefined)
    return true
  }

  async function copy() {
    const seq = ++copySeq
    const activeGeneration = generation
    const token = activeToken
    if (disposed || !checkSession() || !token || settings.authorized === false || !checkExpiry()) return
    let status: SecretState['copyStatus']
    try {
      await navigator.clipboard.writeText(token)
      status = 'copied'
    } catch {
      status = 'fallback'
    }
    if (disposed || seq !== copySeq || generation !== activeGeneration || activeToken !== token ||
        !checkSession() || !checkExpiry()) return
    copyStatus = status
    publish()
  }

  function setConcealed(value: boolean) {
    if (disposed || !settings.concealable || !activeToken || !checkSession() || !checkExpiry() || concealed === value) return
    concealed = value
    publish()
  }

  const sync: OneTimeSecretController['sync'] = next => {
    if (disposed) return
    const previous = settings
    settings = { ...next }
    if (!activeToken && pendingTicket === undefined) return
    if (settings.authorized === false || !Object.is(settings.authorized, previous.authorized)) return clear('unauthorized')
    if (!checkSession()) return
    if (settings.owner !== previous.owner) return clear('owner')
    if (settings.scope !== previous.scope) return clear('scope')
    if (settings.target !== previous.target) return clear('target')
    if (!activeToken || !checkExpiry()) return
    if (!settings.concealable) concealed = false
    if (settings.expiresInMs !== previous.expiresInMs) scheduleExpiry()
    if (state.concealed !== concealed || state.expiresAt !== expiresAt) publish()
  }

  function start(router?: Pick<Router, 'on'>) {
    if (disposed) return () => {}
    if (stop) return stop
    const browser = typeof window !== 'undefined' ? window : undefined
    const page = typeof document !== 'undefined' ? document : undefined
    const navigate = () => clear('navigation')
    const resume = () => {
      if (page?.visibilityState === 'visible' && checkSession()) checkExpiry()
    }
    const off = router?.on('navigate', navigate)
    // The native session guard can consume popstate and dispatch history-revalidate.
    const navigationEvents = ['pagehide', 'popstate', 'flint:history-change', 'flint:history-revalidate']
    for (const event of navigationEvents) browser?.addEventListener?.(event, navigate)
    browser?.addEventListener?.('storage', checkSession)
    page?.addEventListener?.('visibilitychange', resume)
    function teardown() {
      if (stop !== teardown) return
      stop = undefined
      off?.()
      for (const event of navigationEvents) browser?.removeEventListener?.(event, navigate)
      browser?.removeEventListener?.('storage', checkSession)
      page?.removeEventListener?.('visibilitychange', resume)
      clear('unmount')
    }
    stop = teardown
    return teardown
  }

  return {
    getState: () => state,
    subscribe(listener) {
      if (!disposed) listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    begin, reveal, copy, setConcealed, clear, sync, start,
    toggleConcealed: () => setConcealed(!concealed),
    close: () => clear('close'),
    dispose() {
      if (disposed) return
      disposed = true
      const hadWork = retire()
      stop?.()
      try {
        publish(hadWork ? 'unmount' : undefined)
      } finally {
        listeners.clear()
      }
    },
  }
}
