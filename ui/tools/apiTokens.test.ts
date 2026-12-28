import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'

import { apiTokenView, createAPITokens, createAPITokensAdmin, type APITokensAdminScreen, type APITokensScreen } from '../src/shared/apiTokens.ts'
import { installFeedback, type Notification } from '../src/shared/feedback.ts'
import { ensureLocale, translate } from '../src/shared/locale.ts'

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

function tokenForm(t: TestContext) {
  class Field {
    value = ''
    reportValidity() { return Boolean(this.value) }
  }
  class Form extends EventTarget {
    current = new Field()
    code = new Field()
    elements = { namedItem: (name: 'current' | 'code') => this[name] }
    reset() { this.current.value = this.code.value = '' }
  }
  const original = FormData
  Object.assign(globalThis, {
    HTMLFormElement: Form,
    HTMLInputElement: Field,
    FormData: class extends original {
      constructor(form: Form) {
        super()
        this.set('name', '  Automation  ')
        this.set('current', form.current.value)
        this.set('code', form.code.value)
      }
    },
  })
  t.after(() => {
    globalThis.FormData = original
    Reflect.deleteProperty(globalThis, 'HTMLFormElement')
    Reflect.deleteProperty(globalThis, 'HTMLInputElement')
  })
  return new Form()
}

test('issue and revoke-all only send the required credentials and keep them out of props and state', async t => {
  const form = tokenForm(t)
  const calls: unknown[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    calls.push({ url, body: JSON.parse(String(init.body)) })
    return Response.json({ ok: true, token: 'issued-once', record: { ...basePersonalScreen().tokens[0], id: '2' } })
  })
  for (const options of [{}, { freshSso: true }, { requiresMfa: true }, { freshSso: true, requiresMfa: true }]) {
    const screen = { ...basePersonalScreen(), ...options }
    const original = structuredClone(screen)
    const ctrl = createAPITokens(screen, { on: () => () => {} })
    const required = {
      current: screen.freshSso ? '' : 'fixture-password',
      ...(screen.requiresMfa && { code: 'fixture-recovery' }),
    }
    for (const issue of [true, false]) {
      if (issue) {
        ctrl.open()
        ctrl.toggleScope('profile:read', true)
      } else {
        ctrl.openRevokeAll()
      }
      ctrl.bindForm(form)
      form.current.value = 'fixture-password'
      form.code.value = ' fixture-recovery '
      await (issue ? ctrl.submit(form) : ctrl.submitRevokeAll(form))
      assert.deepEqual(calls.shift(), issue
        ? { url: screen.issueUrl, body: { name: 'Automation', days: 30, scopes: ['profile:read'], wildcard: false, ...required } }
        : { url: screen.revokeAllUrl, body: required })
      assert.equal(form.current.value, '')
      assert.equal(form.code.value, '')
      assert.equal(ctrl.getState().token, issue ? 'issued-once' : '')
      assert.equal(ctrl.getState().tokens.length, issue ? 2 : 0)
      assert.doesNotMatch(JSON.stringify(ctrl.getState()), /fixture-/)
      assert.deepEqual(screen, original)
      ctrl.close()
      assert.equal(ctrl.getState().token, '')
    }
  }
  assert.deepEqual(calls, [])
})

test('a rejected verification clears private inputs and allows a fresh attempt', async t => {
  const form = tokenForm(t)
  const error = 'The provided password or verification code is incorrect.'
  t.mock.method(globalThis, 'fetch', async () => Response.json({ notification: error }, { status: 422 }))
  const ctrl = createAPITokens({ ...basePersonalScreen(), requiresMfa: true }, { on: () => () => {} })
  ctrl.openRevokeAll()
  ctrl.bindForm(form)
  form.current.value = 'fixture-password'
  form.code.value = '123456'
  await ctrl.submitRevokeAll(form)
  assert.equal(ctrl.getState().error, error)
  assert.equal(ctrl.getState().revokingAll, true)
  assert.equal(ctrl.getState().busy, false)
  assert.equal(ctrl.getState().tokens.length, 1)
  assert.equal(form.current.value, '')
  assert.equal(form.code.value, '')
  form.current.value = 'replacement'
  form.code.value = '654321'
  ctrl.close()
  assert.equal(form.current.value, '')
  assert.equal(form.code.value, '')
})

test('email code requests use only the current password, or fresh SSO, without submitting a token action', async t => {
  const form = tokenForm(t)
  const calls: unknown[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    calls.push({ url, body: JSON.parse(String(init.body)) })
    return Response.json({ ok: true })
  })
  for (const freshSso of [false, true]) {
    const screen = { ...basePersonalScreen(), freshSso, requiresMfa: true, sendCodeUrl: '/panel/send-code' }
    const ctrl = createAPITokens(screen, { on: () => () => {} })
    if (freshSso) ctrl.openRevokeAll()
    else ctrl.open()
    ctrl.bindForm(form)
    if (!freshSso) {
      await ctrl.sendCode()
      assert.deepEqual(calls, [])
      form.current.value = 'fixture-password'
    }
    form.code.value = 'stale-code'
    await ctrl.sendCode()
    assert.deepEqual(calls.shift(), { url: screen.sendCodeUrl, body: { current: freshSso ? '' : 'fixture-password' } })
    assert.equal(form.current.value, freshSso ? '' : 'fixture-password')
    assert.equal(form.code.value, '')
    assert.equal(ctrl.getState().notice, 'Check your email for a verification code.')
    assert.equal(ctrl.getState().tokens.length, 1)
    ctrl.close()
  }
  assert.deepEqual(calls, [])
})

test('a failed code request clears credentials, and navigation discards a late retry response', async t => {
  const form = tokenForm(t)
  const screen = { ...basePersonalScreen(), requiresMfa: true, sendCodeUrl: '/panel/send-code' }
  let navigate: (() => void) | undefined
  const ctrl = createAPITokens(screen, {
    on(_event: string, listener: () => void) {
      navigate = listener
      return () => { navigate = undefined }
    },
  })
  t.after(ctrl.start())
  let request = 0
  let signal: AbortSignal | null | undefined
  const retry = Promise.withResolvers<Response>()
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    signal = init.signal
    return request++ === 0 ? Response.json({ notification: 'Try again.' }, { status: 422 }) : retry.promise
  })
  ctrl.open()
  ctrl.bindForm(form)
  form.current.value = 'wrong-password'
  await ctrl.sendCode()
  assert.equal(form.current.value, '')
  assert.equal(ctrl.getState().error, 'Try again.')
  form.current.value = 'fixture-password'
  const pending = ctrl.sendCode()
  assert.equal(ctrl.getState().busy, true)
  navigate?.()
  assert.equal(signal?.aborted, true)
  assert.equal(form.current.value, '')
  retry.resolve(Response.json({ ok: true }))
  await pending
  assert.equal(ctrl.getState().busy, false)
  assert.equal(ctrl.getState().creating, false)
  assert.equal(ctrl.getState().notice, '')
})

test('a stale SSO session offers no issue or revoke-all form and explains reauthentication in EN and RU', async () => {
  await ensureLocale('ru')
  const reason = 'Sign in again with SSO before managing API tokens.'
  const screen = { ...basePersonalScreen(), canIssue: false, revokeAllUrl: undefined, unavailableReason: reason }
  const ctrl = createAPITokens(screen, { on: () => () => {} })
  ctrl.open()
  assert.equal(ctrl.getState().creating, false)
  ctrl.openRevokeAll()
  assert.equal(ctrl.getState().revokingAll, false)
  assert.equal(translate('en', reason), reason)
  assert.equal(translate('ru', reason), 'Чтобы управлять API-токенами, войдите снова через SSO.')
})

test('verification labels respect the available factor and recovery-only mode', async () => {
  await ensureLocale('ru')
  const screen = { ...basePersonalScreen(), requiresMfa: true }
  const router = { on: () => () => {} }
  const label = (options: Partial<APITokensScreen>) => createAPITokens({ ...screen, ...options }, router).codeLabel
  assert.equal(label({}), 'Authenticator code or recovery code')
  assert.equal(translate('ru', label({ codeLabel: 'Verification or recovery code' })), 'Код подтверждения или резервный код')
  assert.equal(translate('ru', label({ sendCodeUrl: '/panel/send-code' })), 'Код из письма или резервный код')
  assert.equal(translate('ru', label({ codeLabel: 'Recovery code' })), 'Резервный код')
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

test('administrator and user token lists retain their own titles, filters and empty states in EN and RU', async () => {
  await ensureLocale('ru')
  const calls: string[] = []
  const router = { on: () => () => {}, get: (url: string) => { calls.push(url) } }
  const users: APITokensAdminScreen = {
    url: '/staff/settings/user-api-tokens', switchUrl: '/staff/settings/admin-api-tokens',
    back: '/staff', backLabel: 'Back', query: '', status: 'all', userId: '',
    page: 1, total: 0, canRevoke: false, canPrune: false, pruneAfterHours: 24, tokens: [],
  }
  const admins = { ...users, adminTokens: true, url: users.switchUrl!, switchUrl: users.url }
  const first = createAPITokensAdmin(users, router)
  const second = createAPITokensAdmin(admins, router)
  assert.equal(first.labels.title, 'User API tokens')
  assert.equal(first.labels.switchTitle, second.labels.title)
  assert.equal(second.labels.switchTitle, first.labels.title)
  assert.equal(second.labels.title, 'Administrator API tokens')
  assert.equal(translate('ru', 'To create your own token, go to'), 'Чтобы создать свой токен, перейдите в раздел')
  assert.equal(translate('ru', second.labels.title), 'API-токены администраторов')
  assert.equal(translate('ru', first.labels.empty), 'API-токены пользователей не найдены.')
  assert.equal(translate('ru', second.labels.empty), 'API-токены администраторов не найдены.')
  for (const [list, owner] of [[first, 'пользователя'], [second, 'администратора']] as const) {
    for (const message of [list.labels.revokeMessage, list.labels.revokeAllMessage]) {
      assert.ok(translate('ru', message, { owner: 'Анна', name: 'Склад' }).includes(owner + ' Анна'))
    }
    for (const label of Object.values(list.labels)) assert.notEqual(translate('ru', label), label)
    list.applyFilters('', 'all', '37')
  }
  assert.deepEqual(calls, [users.url, admins.url])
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
