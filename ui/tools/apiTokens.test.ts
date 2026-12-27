import assert from 'node:assert/strict'
import test from 'node:test'

import { apiTokenView, createAPITokens, createAPITokensAdmin, type APITokensAdminScreen, type APITokensScreen } from '../src/shared/apiTokens.ts'
import { installFeedback, type Notification } from '../src/shared/feedback.ts'
import { ensureLocale } from '../src/shared/locale.ts'

function basePersonalScreen(): APITokensScreen {
  return {
    issueUrl: '/admin/settings/api-tokens',
    revokeAllUrl: '/admin/settings/api-tokens/revoke-all',
    back: '/admin',
    backLabel: 'Back to dashboard',
    canIssue: true,
    allowWildcard: true,
    allowNoExpiry: true,
    defaultLifetimeDays: 30,
    maxLifetimeDays: 90,
    scopes: [
      { key: 'profile:read', label: 'Read profile' },
      { key: 'catalog:read', label: 'Read catalog' },
    ],
    lifetimes: [
      { days: 7, label: '7 days' },
      { days: 30, label: '30 days' },
      { days: 0, label: 'Never expires' },
    ],
    tokens: [
      {
        id: '1',
        name: 'Existing token',
        scopes: ['profile:read'],
        createdAt: '2026-12-27T10:00:00Z',
        status: 'active',
        revokeUrl: '/admin/settings/api-tokens/1/revoke',
      },
    ],
  }
}

test('createAPITokens enforces scope selection, wildcard exclusivity, and clears ephemeral secret on navigate/close', t => {
  let onNavigate: (() => void) | undefined
  const router = {
    on(event: string, listener: () => void) {
      if (event === 'navigate') onNavigate = listener
      return () => { onNavigate = undefined }
    },
  }
  const ctrl = createAPITokens(basePersonalScreen(), router)
  const stop = ctrl.start()
  t.after(stop)

  ctrl.open()
  assert.equal(ctrl.getState().creating, true)
  ctrl.toggleScope('profile:read', true)
  ctrl.toggleScope('catalog:read', true)
  assert.deepEqual(ctrl.getState().selectedScopes, ['profile:read', 'catalog:read'])

  // Toggling wildcard clears explicit scopes; selecting a scope clears wildcard.
  ctrl.toggleWildcard(true)
  assert.equal(ctrl.getState().wildcard, true)
  assert.deepEqual(ctrl.getState().selectedScopes, [])
  ctrl.toggleScope('profile:read', true)
  assert.equal(ctrl.getState().wildcard, false)
  assert.deepEqual(ctrl.getState().selectedScopes, ['profile:read'])

  // Navigate clears transient state cleanly.
  onNavigate?.()
  assert.equal(ctrl.getState().creating, false)
  assert.equal(ctrl.getState().token, '')
  assert.deepEqual(ctrl.getState().selectedScopes, [])
})

test('createAPITokensAdmin omits default/empty params when applying filters', () => {
  const calls: Array<{ url: string; params: Record<string, string> }> = []
  const router = {
    get(url: string, params: Record<string, string>) {
      calls.push({ url, params })
    },
    on() {
      return () => {}
    },
  }
  const screen: APITokensAdminScreen = {
    url: '/admin/settings/user-api-tokens',
    back: '/admin',
    backLabel: 'Back to dashboard',
    query: '',
    status: 'all',
    userId: '',
    page: 1,
    total: 0,
    canRevoke: true,
    canPrune: true,
    pruneUrl: '/admin/settings/user-api-tokens/prune',
    pruneAfterHours: 24,
    tokens: [],
  }
  const ctrl = createAPITokensAdmin(screen, router as never)
  ctrl.applyFilters('  mobile  ', 'active', ' 42 ')
  assert.deepEqual(calls[0], {
    url: '/admin/settings/user-api-tokens',
    params: { q: 'mobile', status: 'active', user_id: '42' },
  })

  ctrl.applyFilters('', 'all', '')
  assert.deepEqual(calls[1], {
    url: '/admin/settings/user-api-tokens',
    params: {},
  })
})

test('apiTokenView formats active, expired, and wildcard scopes cleanly in EN and RU', async () => {
  await ensureLocale('ru')
  const active = apiTokenView({
    status: 'active',
    createdAt: '2026-12-27T10:00:00Z',
    scopes: ['*'],
  }, 'en')
  assert.equal(active.tone, 'success')
  assert.equal(active.status, 'Active token')
  assert.equal(active.lastUsed, 'Never used')
  assert.equal(active.expires, 'Never expires')
  assert.equal(active.scopesText, 'Full access (*)')

  const activeRu = apiTokenView({
    status: 'active',
    createdAt: '2026-12-27T10:00:00Z',
    scopes: ['profile:read'],
  }, 'ru')
  assert.equal(activeRu.status, 'Активен')

  const expired = apiTokenView({
    status: 'expired',
    createdAt: '2026-12-27T10:00:00Z',
    expiresAt: '2026-12-27T11:00:00Z',
    scopes: ['profile:read', 'catalog:read'],
  }, 'en')
  assert.equal(expired.tone, 'neutral')
  assert.equal(expired.status, 'Expired token')
  assert.equal(expired.scopesText, 'profile:read, catalog:read')

  const expiredRu = apiTokenView({
    status: 'expired',
    createdAt: '2026-12-27T10:00:00Z',
    expiresAt: '2026-12-27T11:00:00Z',
    scopes: ['profile:read'],
  }, 'ru')
  assert.equal(expiredRu.status, 'Истёк')
})

test('createAPITokensAdmin notifies and reloads page 1 after prune without wiping feedback', async t => {
  const document = Object.assign(new EventTarget(), {
    querySelector: () => null,
    body: { append() {} },
    activeElement: { isConnected: true },
    createElement: () => ({ className: '', hidden: false, append() {}, setAttribute() {}, remove() {} }),
  })
  const window = Object.assign(new EventTarget(), { location: { href: 'https://app.test/admin/settings/user-api-tokens' } })
  const saved = Object.entries({ document, window }).map(([name, value]) => {
    const previous = Object.getOwnPropertyDescriptor(globalThis, name)
    Object.defineProperty(globalThis, name, { configurable: true, value })
    return { name, previous }
  })
  const notices: Notification[] = []
  const dispose = installFeedback(
    { on: () => () => {} } as unknown as Parameters<typeof installFeedback>[0],
    msg => msg,
    {
      confirm: () => true,
      notify: item => notices.push(item),
    },
  )
  t.after(() => {
    dispose()
    for (const { name, previous } of saved) {
      if (previous) Object.defineProperty(globalThis, name, previous)
      else Reflect.deleteProperty(globalThis, name)
    }
  })

  const originalFetch = globalThis.fetch
  t.after(() => { globalThis.fetch = originalFetch })
  globalThis.fetch = (async () => new Response(JSON.stringify({ ok: true, pruned: 3 }), {
    status: 200,
    headers: { 'Content-Type': 'application/json' },
  })) as typeof fetch

  const visits: Array<{ url: string; params: Record<string, string> }> = []
  const router = {
    get(url: string, params: Record<string, string>) {
      visits.push({ url, params })
    },
    on() {
      return () => {}
    },
  }
  const screen: APITokensAdminScreen = {
    url: '/admin/settings/user-api-tokens',
    back: '/admin',
    backLabel: 'Back to dashboard',
    query: 'demo',
    status: 'expired',
    userId: '',
    page: 2,
    total: 25,
    canRevoke: true,
    canPrune: true,
    pruneUrl: '/admin/settings/user-api-tokens/prune',
    pruneAfterHours: 24,
    tokens: [],
  }
  const ctrl = createAPITokensAdmin(screen, router as never)
  await ctrl.prune()

  assert.equal(notices.length, 1)
  assert.equal(notices[0]?.type, 'success')
  assert.match(notices[0]?.message ?? '', /Pruned 3 expired token/)
  assert.deepEqual(visits, [{
    url: '/admin/settings/user-api-tokens',
    params: { q: 'demo', status: 'expired' },
  }])
})
