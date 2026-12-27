import type { Router } from '@inertiajs/core'

import type { Localized } from './contracts.ts'
import { confirmAction, notify, readNotification } from './feedback.ts'
import { currentLocale, localized, translate, type Language } from './locale.ts'
import { monitorTime } from './monitor.ts'
import { rejectionNotice, requestJSON } from './request.ts'

export interface APITokenScope {
  key: string
  label: string
  labels?: Localized
  description?: string
  descriptions?: Localized
}

export interface APITokenLifetime {
  days: number
  label: string
  labels?: Localized
}

export interface PersonalAPIToken {
  id: string
  name: string
  scopes: string[]
  createdAt: string
  lastUsedAt?: string
  expiresAt?: string
  status: 'active' | 'expired'
  revokeUrl?: string
}

export interface APITokensScreen {
  issueUrl: string
  revokeAllUrl?: string
  back: string
  backLabel: string
  canIssue: boolean
  freshSso?: boolean
  requiresMfa?: boolean
  codeLabel?: string
  ssoReauthUrl?: string
  sendCodeUrl?: string
  unavailable?: boolean
  unavailableReason?: string
  allowWildcard?: boolean
  allowNoExpiry?: boolean
  defaultLifetimeDays: number
  maxLifetimeDays?: number
  scopes: APITokenScope[]
  lifetimes: APITokenLifetime[]
  tokens: PersonalAPIToken[]
}

export interface AdminAPIToken {
  id: string
  userId: string
  ownerLabel: string
  ownerEmail?: string
  name: string
  scopes: string[]
  createdAt: string
  lastUsedAt?: string
  expiresAt?: string
  status: 'active' | 'expired'
  revokeUrl?: string
  revokeAllOwnerUrl?: string
}

export interface APITokensAdminScreen {
  url: string
  personalUrl?: string
  adminTokens?: boolean
  switchUrl?: string
  back: string
  backLabel: string
  query: string
  status: 'all' | 'active' | 'expired'
  userId: string
  page: number
  total: number
  previousUrl?: string
  nextUrl?: string
  canRevoke: boolean
  canPrune: boolean
  pruneUrl?: string
  pruneAfterHours: number
  tokens: AdminAPIToken[]
}

const tokenUncertain = 'Could not verify the result. Reload the token list before trying again.'

export function apiTokenView(
  token: Pick<PersonalAPIToken, 'status' | 'createdAt' | 'lastUsedAt' | 'expiresAt' | 'scopes'>,
  language: Language,
) {
  const active = token.status === 'active'
  return {
    status: translate(language, active ? 'Active token' : 'Expired token'),
    tone: active ? 'success' : 'neutral',
    created: translate(language, 'Created {time}', { time: monitorTime(token.createdAt, true, language) }),
    lastUsed: token.lastUsedAt
      ? translate(language, 'Last used {time}', { time: monitorTime(token.lastUsedAt, true, language) })
      : translate(language, 'Never used'),
    expires: token.expiresAt
      ? translate(language, 'Expires {time}', { time: monitorTime(token.expiresAt, true, language) })
      : translate(language, 'Never expires'),
    scopesText: token.scopes.length
      ? token.scopes.map(scope => scope === '*' ? translate(language, 'Full access (*)') : scope).join(', ')
      : translate(language, 'No scopes'),
  }
}

export function scopeLabel(scope: APITokenScope, language: Language) {
  return localized(language, scope.label, scope.labels)
}

export function scopeDescription(scope: APITokenScope, language: Language) {
  return scope.description ? localized(language, scope.description, scope.descriptions) : ''
}

export function lifetimeLabel(lifetime: APITokenLifetime, language: Language) {
  return localized(language, lifetime.label, lifetime.labels)
}

interface CreateTokenResponse {
  ok?: boolean
  token?: string
  record?: PersonalAPIToken
  notification?: unknown
}

interface ActionResponse {
  ok?: boolean
  revoked?: number
  pruned?: number
  notification?: unknown
}

function readError(response: Response, data: { notification?: unknown }) {
  if (typeof data.notification === 'string') return data.notification
  return readNotification(data.notification)?.message
    ?? rejectionNotice(response.status, response.headers)?.message
    ?? tokenUncertain
}

// Keep credentials in uncontrolled form inputs and the one-time plaintext token
// strictly in this mounted controller state, never in Inertia props or history.
export function createAPITokens(screen: APITokensScreen, router: Pick<Router, 'on'>) {
  const listeners = new Set<() => void>()
  let pending: AbortController | undefined
  let activeForm: HTMLFormElement | undefined
  let state = {
    tokens: screen.tokens,
    creating: false,
    revokingAll: false,
    selectedScopes: [] as string[],
    wildcard: false,
    token: '',
    busy: false,
    error: '',
    notice: '',
  }

  function update(change: Partial<typeof state>) {
    state = { ...state, ...change }
    listeners.forEach(listener => listener())
  }

  function abort() {
    pending?.abort()
    pending = undefined
  }

  function close() {
    abort()
    activeForm?.reset()
    update({ creating: false, revokingAll: false, selectedScopes: [], wildcard: false, token: '', busy: false, error: '', notice: '' })
  }

  function clearCredentials(form: HTMLFormElement) {
    for (const name of ['current', 'code']) {
      const field = form.elements.namedItem(name)
      if (field instanceof HTMLInputElement) field.value = ''
    }
  }

  function verification(form: HTMLFormElement, input: FormData) {
    clearCredentials(form)
    return {
      current: screen.freshSso ? '' : String(input.get('current') ?? ''),
      ...(screen.requiresMfa && { code: String(input.get('code') ?? '').trim() }),
    }
  }

  async function post<R extends { ok?: boolean; notification?: unknown }>(
    url: string, body: object, onSuccess: (data: Partial<R>) => void,
  ) {
    if (pending) return
    pending = new AbortController()
    const { signal } = pending
    update({ busy: true, error: '', notice: '' })
    try {
      const { response, data } = await requestJSON<R>(url, 'POST', body, {}, signal)
      if (signal.aborted) return
      if (response.ok && !response.redirected) onSuccess(data)
      else update({ error: readError(response, data) })
    } catch {
      if (!signal.aborted) update({ error: tokenUncertain })
    } finally {
      if (!signal.aborted) {
        // Keep the password for the final submission only after a successful code request.
        if (state.error && activeForm) clearCredentials(activeForm)
        pending = undefined
        update({ busy: false })
      }
    }
  }

  return {
    codeLabel: screen.sendCodeUrl ? 'Email code or recovery code' : screen.codeLabel || 'Authenticator code or recovery code',
    getState: () => state,
    subscribe(listener: () => void) {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    start() {
      const off = router.on('navigate', close)
      const hasWindow = typeof window !== 'undefined'
      if (hasWindow) window.addEventListener('pagehide', close)
      return () => {
        if (hasWindow) window.removeEventListener('pagehide', close)
        off()
        close()
      }
    },
    open() {
      if (!screen.canIssue || state.busy) return
      const defaultWildcard = screen.scopes.length === 0 && Boolean(screen.allowWildcard)
      update({ creating: true, revokingAll: false, selectedScopes: [], wildcard: defaultWildcard, token: '', error: '', notice: '' })
    },
    openRevokeAll() {
      if (!screen.revokeAllUrl || state.busy) return
      update({ creating: false, revokingAll: true, token: '', error: '', notice: '' })
    },
    close,
    bindForm(element: unknown) {
      activeForm = element instanceof HTMLFormElement ? element : undefined
    },
    sendCode() {
      if (!activeForm || !screen.requiresMfa || !screen.sendCodeUrl || state.busy || !(state.creating || state.revokingAll)) return
      let current = ''
      if (!screen.freshSso) {
        const password = activeForm.elements.namedItem('current')
        if (!(password instanceof HTMLInputElement) || !password.reportValidity()) return
        current = password.value
      }
      const code = activeForm.elements.namedItem('code')
      if (code instanceof HTMLInputElement) code.value = ''
      return post<ActionResponse>(screen.sendCodeUrl, { current }, data => {
        if (!data.ok) return update({ error: tokenUncertain })
        update({ notice: 'Check your email for a verification code.' })
      })
    },
    toggleScope(key: string, checked: boolean) {
      if (state.busy || !state.creating) return
      const next = checked
        ? [...new Set([...state.selectedScopes, key])]
        : state.selectedScopes.filter(item => item !== key)
      update({ selectedScopes: next, wildcard: false, error: '' })
    },
    toggleWildcard(checked: boolean) {
      if (state.busy || !state.creating || !screen.allowWildcard) return
      update({ wildcard: checked, selectedScopes: checked ? [] : state.selectedScopes, error: '' })
    },
    submit(form: EventTarget | null) {
      if (!(form instanceof HTMLFormElement) || state.busy || !state.creating) return
      const input = new FormData(form)
      const credentials = verification(form, input)
      const name = String(input.get('name') ?? '').trim()
      const daysRaw = input.get('days')
      const days = daysRaw !== null && daysRaw !== '' ? Number(daysRaw) : screen.defaultLifetimeDays
      if (!name) return update({ error: 'Enter a token name between 1 and 80 characters.' })
      if (!state.wildcard && state.selectedScopes.length === 0) {
        return update({ error: 'Select at least one token scope.' })
      }
      return post<CreateTokenResponse>(screen.issueUrl, {
        name,
        scopes: state.wildcard ? ['*'] : state.selectedScopes,
        wildcard: state.wildcard,
        days,
        ...credentials,
      }, data => {
        if (!data.token || !data.record) return update({ error: tokenUncertain })
        form.reset()
        update({
          creating: false,
          selectedScopes: [],
          wildcard: false,
          token: data.token,
          tokens: [data.record, ...state.tokens],
          notice: '',
        })
      })
    },
    submitRevokeAll(form: EventTarget | null) {
      if (!(form instanceof HTMLFormElement) || !screen.revokeAllUrl || state.busy || !state.revokingAll) return
      return post<ActionResponse>(screen.revokeAllUrl, verification(form, new FormData(form)), data => {
        if (!data.ok) return update({ error: tokenUncertain })
        form.reset()
        update({ revokingAll: false, tokens: [], notice: 'All API tokens revoked.' })
      })
    },
    async copy() {
      if (!state.token) return
      const source = state
      try {
        await navigator.clipboard.writeText(state.token)
        if (state === source) update({ notice: 'Token copied.', error: '' })
      } catch {
        if (state === source) update({ error: 'Select and copy the token manually.' })
      }
    },
    async revoke(item: PersonalAPIToken) {
      if (!item.revokeUrl || state.busy) return
      const { language } = currentLocale.getState()
      const source = state
      if (!await confirmAction({
        title: translate(language, 'Revoke token'),
        message: translate(language, 'Revoke “{name}” permanently? Clients using this token will lose access immediately.', { name: item.name }),
        confirmLabel: translate(language, 'Revoke'),
        cancelLabel: translate(language, 'Cancel'),
        danger: true,
      }) || state !== source) return
      return post<ActionResponse>(item.revokeUrl, {}, data => {
        if (!data.ok) return update({ error: tokenUncertain })
        update({
          tokens: state.tokens.filter(existing => existing.id !== item.id),
          notice: 'Token revoked.',
        })
      })
    },
  }
}

export function createAPITokensAdmin(
  screen: APITokensAdminScreen,
  router: Pick<Router, 'get' | 'on'>,
) {
  const labels = screen.adminTokens ? {
    title: 'Administrator API tokens',
    switchTitle: 'User API tokens',
    empty: 'No administrator API tokens found.',
    search: 'Token name, owner, or administrator ID',
    revokeAll: 'Revoke all for administrator',
    revokeAllTitle: 'Revoke all administrator tokens',
  } : {
    title: 'User API tokens',
    switchTitle: 'Administrator API tokens',
    empty: 'No user API tokens found.',
    search: 'Token name, owner, or user ID',
    revokeAll: 'Revoke all for user',
    revokeAllTitle: 'Revoke all user tokens',
  }
  const listeners = new Set<() => void>()
  let pending: AbortController | undefined
  let state = {
    tokens: screen.tokens,
    total: screen.total,
    busy: false,
    error: '',
    notice: '',
  }

  function update(change: Partial<typeof state>) {
    state = { ...state, ...change }
    listeners.forEach(listener => listener())
  }

  function abort() {
    pending?.abort()
    pending = undefined
  }

  async function post(url: string, onSuccess: (data: Partial<ActionResponse>) => void) {
    if (pending) return
    pending = new AbortController()
    const { signal } = pending
    update({ busy: true, error: '', notice: '' })
    try {
      const { response, data } = await requestJSON<ActionResponse>(url, 'POST', {}, {}, signal)
      if (signal.aborted) return
      if (response.ok && !response.redirected) onSuccess(data)
      else update({ error: readError(response, data) })
    } catch {
      if (!signal.aborted) update({ error: tokenUncertain })
    } finally {
      if (!signal.aborted) {
        pending = undefined
        update({ busy: false })
      }
    }
  }

  function reloadCurrent(pageOverride?: number) {
    const page = pageOverride ?? screen.page
    router.get(screen.url, {
      ...(screen.query ? { q: screen.query } : {}),
      ...(screen.status !== 'all' ? { status: screen.status } : {}),
      ...(screen.userId ? { user_id: screen.userId } : {}),
      ...(page > 1 ? { page: String(page) } : {}),
    }, { preserveScroll: true, replace: true })
  }

  return {
    labels,
    getState: () => state,
    subscribe(listener: () => void) {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    start() {
      const off = router.on('navigate', abort)
      return () => {
        off()
        abort()
      }
    },
    applyFilters(query: string, status: string, userId: string) {
      const params: Record<string, string> = {}
      const trimmedQ = query.trim()
      const trimmedUser = userId.trim()
      if (trimmedQ) params.q = trimmedQ
      if (status && status !== 'all') params.status = status
      if (trimmedUser) params.user_id = trimmedUser
      router.get(screen.url, params, { preserveState: true, preserveScroll: true, replace: true })
    },
    async revoke(item: AdminAPIToken) {
      if (!item.revokeUrl || state.busy) return
      const { language } = currentLocale.getState()
      const source = state
      if (!await confirmAction({
        title: translate(language, 'Revoke token'),
        message: translate(language, 'Revoke “{name}” for {owner} permanently?', { name: item.name, owner: item.ownerLabel }),
        confirmLabel: translate(language, 'Revoke'),
        cancelLabel: translate(language, 'Cancel'),
        danger: true,
      }) || state !== source) return
      return post(item.revokeUrl, data => {
        if (!data.ok) return update({ error: tokenUncertain })
        const message = translate(currentLocale.getState().language, 'Token revoked.')
        notify({ type: 'success', message })
        update({
          tokens: state.tokens.filter(existing => existing.id !== item.id),
          total: Math.max(0, state.total - 1),
          notice: message,
        })
        reloadCurrent()
      })
    },
    async revokeAllForOwner(item: AdminAPIToken) {
      if (!item.revokeAllOwnerUrl || state.busy) return
      const { language } = currentLocale.getState()
      const source = state
      if (!await confirmAction({
        title: translate(language, labels.revokeAllTitle),
        message: translate(language, 'Revoke every personal access token owned by {owner}?', { owner: item.ownerLabel }),
        confirmLabel: translate(language, 'Revoke all'),
        cancelLabel: translate(language, 'Cancel'),
        danger: true,
      }) || state !== source) return
      return post(item.revokeAllOwnerUrl, data => {
        if (!data.ok) return update({ error: tokenUncertain })
        const removedOnPage = state.tokens.filter(existing => existing.userId === item.userId).length
        const count = data.revoked ?? removedOnPage
        const message = translate(currentLocale.getState().language, 'Revoked {count} token(s).', { count })
        notify({ type: 'success', message })
        update({
          tokens: state.tokens.filter(existing => existing.userId !== item.userId),
          total: Math.max(0, state.total - removedOnPage),
          notice: message,
        })
        reloadCurrent()
      })
    },
    async prune() {
      if (!screen.pruneUrl || state.busy) return
      const { language } = currentLocale.getState()
      const source = state
      if (!await confirmAction({
        title: translate(language, 'Prune expired tokens'),
        message: translate(
          language,
          'Delete tokens that expired more than {hours} hours ago?',
          { hours: screen.pruneAfterHours },
        ),
        confirmLabel: translate(language, 'Prune expired'),
        cancelLabel: translate(language, 'Cancel'),
        danger: true,
      }) || state !== source) return
      return post(screen.pruneUrl, data => {
        if (!data.ok) return update({ error: tokenUncertain })
        const pruned = data.pruned ?? 0
        if (pruned > 0) {
          const message = translate(currentLocale.getState().language, 'Pruned {count} expired token(s).', { count: pruned })
          notify({ type: 'success', message })
          reloadCurrent(1)
          return
        }
        update({
          notice: translate(currentLocale.getState().language, 'No expired tokens were ready to prune.'),
        })
      })
    },
  }
}
