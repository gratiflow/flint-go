import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'

import { ensureLocale, translate } from '../src/shared/locale.ts'
import { createServiceKeys, serviceActions, type ServiceKeysScreen } from '../src/shared/serviceKeys.ts'

function setup(t: TestContext, overrides: Partial<ServiceKeysScreen> = {}) {
  const screen: ServiceKeysScreen = {
    url: '/panel/settings/service-keys',
    back: '/panel/settings',
    backLabel: 'Back',
    canManage: true,
    scopes: ['read', 'audit', 'write'],
    maxDays: 45,
    clients: [{
      id: 'service-1',
      name: 'Inventory',
      scopes: ['audit', 'read', 'legacy'],
      banned: false,
      keys: [{ id: 'key-1', name: 'Shop', generation: 7, revoked: false, scopes: ['read'] }],
    }],
    ...overrides,
  }
  const client = screen.clients[0]
  const key = client.keys[0]
  let navigate: (() => void) | undefined
  const controller = createServiceKeys(screen, {
    on(event: string, listener: () => void) {
      if (event === 'navigate') navigate = listener
      return () => { navigate = undefined }
    },
  })
  const reload = t.mock.fn(() => { assert.equal(controller.getState().token, '') })
  const window = Object.assign(new EventTarget(), { location: { reload } })
  const previous = Object.getOwnPropertyDescriptor(globalThis, 'window')
  Object.defineProperty(globalThis, 'window', { configurable: true, value: window })
  const stop = controller.start()
  t.after(() => {
    stop()
    if (previous) Object.defineProperty(globalThis, 'window', previous)
    else Reflect.deleteProperty(globalThis, 'window')
  })
  const calls: Array<{ url: string; init: RequestInit; body: Record<string, unknown> }> = []
  const replies: (() => Response | Promise<Response>)[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    calls.push({ url, init, body: JSON.parse(String(init.body)) })
    return replies.shift()?.() ?? Response.json({})
  })
  return { controller, screen, client, key, window, reload, calls, replies, stop, navigate: () => navigate?.() }
}

function input(name = ' Shop ', days = 14, scopes: string[] = ['audit', 'read']) {
  const form = new FormData()
  form.set('name', name)
  form.set('days', String(days))
  for (const scope of scopes) form.append('scopes', scope)
  return form
}

test('service key issue uses panel JSON, restricts scopes and erases the single display before reload', async t => {
  const { controller, screen, client, calls, replies, reload } = setup(t)
  const original = structuredClone(screen)
  replies.push(() => Response.json({ token: 'display-once' }))
  controller.open('issue', client)
  assert.deepEqual(controller.getState().scopes, ['read', 'audit'])
  for (const invalid of [input(' '), input('я'.repeat(129)), input('Shop', 0), input('Shop', 46), input('Shop', 1.5),
    input('Shop', 1, ['legacy']), input('Shop', 1, ['write'])]) {
    await controller.submit(invalid)
    assert.ok(controller.getState().error)
  }
  assert.equal(calls.length, 0)
  await controller.submit(input())
  assert.equal(calls[0].url, screen.url)
  assert.equal(calls[0].init.method, 'POST')
  assert.equal(calls[0].init.redirect, 'error')
  const headers = new Headers(calls[0].init.headers)
  assert.equal(headers.get('Content-Type'), 'application/json')
  assert.ok(headers.has('X-CSRF-TOKEN'))
  assert.ok(!headers.has('X-Inertia'))
  const { operationId, ...fields } = calls[0].body
  assert.match(String(operationId), /^[0-9a-f-]{36}$/)
  assert.deepEqual(fields, { action: 'issue', clientId: client.id, name: 'Shop', days: 14, scopes: ['read', 'audit'] })
  assert.deepEqual(screen, original)
  assert.equal(controller.getState().token, 'display-once')
  assert.equal(reload.mock.callCount(), 0)
  controller.open('disable', client)
  await controller.submit(input())
  assert.equal(calls.length, 1)
  controller.close()
  assert.equal(controller.getState().token, '')
  assert.equal(reload.mock.callCount(), 1)
})

test('ambiguous issuance reuses a stable operation on retry and ignores any secret on replay', async t => {
  const { controller, client, calls, replies, reload } = setup(t)
  replies.push(
    () => { throw new TypeError('lost response') },
    () => new Response('<html>login</html>', { status: 200 }),
    () => Response.json({}),
    () => Response.json({ replayed: true, token: 'never-render' }),
  )
  controller.open('issue', client)
  await controller.submit(input())
  assert.match(controller.getState().error, /same details/)
  controller.close()
  controller.open('issue', client)
  await controller.submit(input('Shop', 14, ['read', 'audit']))
  await controller.submit(input('Other'))
  await controller.submit(input())
  assert.deepEqual(calls[0].body, calls[1].body)
  assert.notEqual(calls[0].body.operationId, calls[2].body.operationId)
  assert.deepEqual(calls[0].body, calls[3].body)
  assert.doesNotMatch(JSON.stringify(controller.getState()), /never-render/)
  assert.equal(controller.getState().refresh, true)
  await controller.submit(input())
  assert.equal(calls.length, 4)
  controller.close()
  assert.equal(reload.mock.callCount(), 1)
})

test('rotation sends the generation, preserves the operation on rejection and never renders error bodies', async t => {
  const { controller, client, key, calls, replies } = setup(t)
  controller.open('rotate', client, key)
  assert.equal(controller.getState().form?.danger, true)
  for (const status of [403, 422, 503, 409]) {
    replies.push(() => Response.json({ token: 'never-render', notification: 'never-render' }, { status }))
    await controller.submit(input())
    assert.ok(controller.getState().error)
    assert.doesNotMatch(JSON.stringify(controller.getState()), /never-render/)
    assert.equal(controller.getState().refresh, status === 409)
    assert.deepEqual(calls.at(-1)?.body, calls[0].body)
  }
  const { operationId, ...fields } = calls[0].body
  assert.ok(operationId)
  assert.deepEqual(fields, { action: 'rotate', clientId: client.id, keyId: key.id, generation: 7, days: 14 })
})

test('confirm, revoke and client changes require an explicit submission and send only the selected operation', async t => {
  const { controller, client, key, calls, reload, navigate } = setup(t)
  const empty = input('Shop', 2, [])
  controller.open('disable', client)
  controller.close()
  await controller.submit(empty)
  assert.equal(calls.length, 0)
  controller.open('create')
  await controller.submit(input())
  navigate()
  controller.open('scopes', client)
  await controller.submit(empty)
  navigate()
  key.pending = { operationId: 'prior', versionId: 'new', deadline: '2027-02-01', canConfirm: true }
  for (const action of ['confirm', 'revoke', 'revokeAll', 'disable', 'enable'] as const) {
    client.banned = action === 'enable'
    controller.open(action, client, action === 'confirm' || action === 'revoke' ? key : undefined)
    assert.equal(controller.getState().form?.action, action)
    await controller.submit(input())
    navigate()
  }
  const clientId = client.id
  const keyId = key.id
  assert.deepEqual(calls.map(call => call.body), [
    { action: 'create', name: 'Shop', scopes: ['read', 'audit'] },
    { action: 'scopes', clientId, scopes: [] },
    { action: 'confirm', clientId, keyId, operationId: 'prior', versionId: 'new' },
    { action: 'revoke', clientId, keyId },
    { action: 'revokeAll', clientId },
    { action: 'disable', clientId },
    { action: 'enable', clientId },
  ])
  assert.equal(reload.mock.callCount(), 7)
})

test('expired rotation can be rolled back without confirmation rights on that version', async t => {
  const { controller, client, key, calls } = setup(t)
  key.pending = { operationId: 'expired-op', versionId: 'version', deadline: '2026-02-01', canConfirm: false, expired: true }
  assert.deepEqual(controller.keyActions(client, key), ['expire', 'revoke'])
  controller.open('confirm', client, key)
  assert.equal(controller.getState().form, undefined)
  controller.open('expire', client, key)
  assert.equal(controller.getState().form?.danger, true)
  assert.equal(calls.length, 0)
  await controller.submit(input())
  assert.deepEqual(calls[0].body, {
    action: 'expire', clientId: client.id, keyId: key.id, operationId: 'expired-op', versionId: 'version',
  })
})

test('read-only, suspended, pending and revoked states expose only supported actions', async t => {
  const { controller, screen, client, key, calls } = setup(t, { canManage: false })
  assert.deepEqual(controller.clientActions(client), [])
  assert.deepEqual(controller.keyActions(client, key), [])
  controller.open('create')
  await controller.submit(input())
  assert.equal(calls.length, 0)
  screen.canManage = true
  client.banned = true
  assert.ok(!controller.clientActions(client).includes('issue'))
  assert.deepEqual(controller.keyActions(client, key), ['revoke'])
  client.banned = false
  key.pending = { operationId: 'op', versionId: 'version', deadline: '2027-02-01', canConfirm: false }
  assert.deepEqual(controller.keyActions(client, key), ['revoke'])
  controller.open('confirm', client, key)
  assert.equal(controller.getState().form, undefined)
  key.revoked = true
  assert.deepEqual(controller.keyActions(client, key), [])
  assert.ok(!controller.clientActions(client).includes('revokeAll'))
  client.nextKeysUrl = '/panel/settings/service-keys?after=key-1'
  assert.ok(controller.clientActions(client).includes('revokeAll'))
})

for (const event of ['navigate', 'pagehide', 'unmount']) {
  test(event + ' cancels late responses and clears any displayed secret', async t => {
    const { controller, client, key, calls, replies, window, stop, navigate, reload } = setup(t)
    const finish = event === 'navigate' ? navigate : event === 'pagehide' ? () => window.dispatchEvent(new Event('pagehide')) : stop
    const deferred = Promise.withResolvers<Response>()
    replies.push(() => Response.json({ token: 'temporary' }), () => deferred.promise)
    controller.open('rotate', client, key)
    await controller.submit(input())
    assert.equal(controller.getState().token, 'temporary')
    finish()
    assert.equal(controller.getState().token, '')
    if (event === 'unmount') t.after(controller.start())
    controller.open('issue', client)
    const pending = controller.submit(input())
    await controller.submit(input())
    assert.equal(calls.length, 2)
    finish()
    assert.equal(calls[1].init.signal?.aborted, true)
    deferred.resolve(Response.json({ token: 'late' }))
    await pending
    assert.equal(controller.getState().token, '')
    assert.equal(controller.getState().busy, false)
    assert.equal(reload.mock.callCount(), 0)
  })
}

test('all service key action labels have a Russian translation', async () => {
  await ensureLocale('ru')
  for (const label of Object.values(serviceActions)) assert.notEqual(translate('ru', label), label)
})

for (const action of ['issue', 'rotate', 'disable'] as const) {
  test(action + ' locks the stale list through a slow reload', async t => {
    const { controller, client, key, calls, replies, reload, navigate } = setup(t)
    const response = Promise.withResolvers<Response>()
    replies.push(() => response.promise)
    controller.open(action, client, action === 'rotate' ? key : undefined)
    const first = controller.submit(input())
    controller.close()
    await controller.submit(input())
    assert.equal(controller.getState().busy, true)
    assert.equal(calls.length, 1)
    response.resolve(Response.json(action === 'disable' ? {} : { token: 'temporary' }))
    await first
    if (action !== 'disable') {
      assert.equal(controller.getState().token, 'temporary')
      assert.equal(reload.mock.callCount(), 0)
      controller.close()
    }
    assert.equal(controller.getState().busy, true)
    assert.equal(controller.getState().token, '')
    controller.close()
    controller.open('issue', client)
    await controller.submit(input())
    assert.equal(calls.length, 1)
    assert.equal(reload.mock.callCount(), 1)
    navigate()
    assert.equal(controller.getState().busy, false)
  })
}
