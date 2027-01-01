import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'

import {
  createOneTimeSecret, type OneTimeSecretClearReason, type OneTimeSecretController, secretCopy, secretState,
} from '../src/shared/oneTimeSecret.ts'

test('copy feedback belongs only to the current reveal, including late success or failure', async t => {
  let state = secretState('once')
  const copy = secretCopy(() => state, change => { state = { ...state, ...change } })
  const previous = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
  const writeText = t.mock.fn(async (_value: string) => {})
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
  t.after(() => {
    if (previous) Object.defineProperty(navigator, 'clipboard', previous)
    else Reflect.deleteProperty(navigator, 'clipboard')
  })
  await copy()
  assert.deepEqual(writeText.mock.calls[0].arguments, ['once'])
  assert.equal(state.copyStatus, 'copied')
  writeText.mock.mockImplementationOnce(async () => { throw new Error('blocked') })
  await copy()
  assert.equal(state.copyStatus, 'fallback')
  assert.equal(state.token, 'once')
  for (const fail of [false, true]) {
    const pending = Promise.withResolvers<void>()
    writeText.mock.mockImplementationOnce(() => pending.promise)
    const result = copy()
    state = secretState()
    await copy()
    state = secretState('another')
    if (fail) pending.reject(new Error('blocked'))
    else pending.resolve()
    await result
    assert.deepEqual(state, { token: 'another', copyStatus: 'idle' })
  }
  assert.equal(writeText.mock.callCount(), 4)
})

const plaintext = 'synthetic-private-value'
const identity = { scope: 'billing', target: 'invoice-1', owner: 'operator-1', authorized: true }

function replace(t: TestContext, target: object, key: string, value: unknown) {
  const descriptor = Object.getOwnPropertyDescriptor(target, key)
  Object.defineProperty(target, key, { configurable: true, value })
  t.after(() => {
    if (descriptor) Object.defineProperty(target, key, descriptor)
    else Reflect.deleteProperty(target, key)
  })
}

function clipboard(t: TestContext) {
  const writeText = t.mock.fn(async (_value: string) => {})
  replace(t, navigator, 'clipboard', { writeText })
  return writeText
}

function browser(t: TestContext) {
  const key = 'flint:history-session:/office/'
  const binding = { content: 'session-1' }
  let stored = binding.content
  const document = Object.assign(new EventTarget(), {
    visibilityState: 'visible',
    querySelector(selector: string) {
      if (selector === 'meta[name="flint-base-path"]') return { content: '/office' }
      if (selector === 'meta[name="flint-session-binding"]') return binding
      return null
    },
  })
  const write = t.mock.fn()
  const trap = { set() { write(); return true } }
  const storage = (getItem: (name: string) => string | null) =>
    new Proxy({ getItem, setItem: write, removeItem: write, clear: write }, trap)
  const sessionStorage = storage(name => name === key ? stored : null)
  const localStorage = storage(() => null)
  const history = new Proxy({ replaceState: write, pushState: write }, trap)
  const window = Object.assign(new EventTarget(), { document, localStorage, sessionStorage, history })
  for (const [name, value] of Object.entries({ window, document, localStorage, sessionStorage, history })) {
    replace(t, globalThis, name, value)
  }
  t.after(() => assert.equal(write.mock.callCount(), 0, 'secret handling must not write to storage or history'))
  return {
    window, document, binding, key,
    store(value: string) { stored = value },
    storageEvent(name: string) { window.dispatchEvent(Object.assign(new Event('storage'), { key: name })) },
  }
}

function assertCleared(controller: OneTimeSecretController, expired = false) {
  const state = controller.getState()
  assert.equal(state.token, '')
  assert.equal(state.visible, false)
  assert.equal(state.expired, expired)
  assert.equal(state.concealed, false)
  assert.equal(state.expiresAt, undefined)
  assert.equal(state.copyStatus, 'idle')
}

test('begin reserves a single-use ticket and a newer request invalidates earlier work', t => {
  browser(t)
  const controller = createOneTimeSecret()
  const first = controller.begin()
  assert.equal(controller.reveal(plaintext, first), true)
  const revealed = controller.getState()
  assert.equal(controller.reveal('duplicate', first), false)
  assert.equal(controller.getState(), revealed)
  assert.equal(revealed.token, plaintext)
  const pending = controller.begin()
  assert.ok(pending > first)
  assertCleared(controller)
  assert.equal(revealed.token, '')
  const latest = controller.begin()
  assert.ok(latest > pending)
  assert.equal(controller.reveal('late', pending), false)
  assert.equal(controller.reveal(plaintext, latest), true)
  assert.equal(revealed.token, '')
  assert.equal(controller.getState().token, plaintext)
  controller.dispose()
  assertCleared(controller)
  assert.equal(controller.reveal(plaintext), false)
})

for (const [kind, token] of [['blank', '   '], ['empty', ''], ['non-string', null as unknown as string]] as const) {
  test(`a rejected reply (${kind}) consumes only its own reservation`, () => {
    const reasons: OneTimeSecretClearReason[] = []
    const controller = createOneTimeSecret({ onClear: reason => reasons.push(reason) })
    const ticket = controller.begin()
    assert.equal(controller.reveal(token, ticket), false)
    assertCleared(controller)
    assert.equal(controller.reveal('valid-token', ticket), false)
    assertCleared(controller)
    assert.ok(controller.getState().generation > ticket)

    const next = controller.begin()
    assert.deepEqual(reasons, [], 'no pending reservation left to replace')
    assert.equal(controller.reveal(token, ticket), false)
    assert.equal(controller.reveal('valid-token', next), true)
    assert.equal(controller.getState().token, 'valid-token')
  })
}

test('synchronous reveal rejects blank or unauthorized values and retires a pending request', async t => {
  browser(t)
  const write = clipboard(t)
  const controller = createOneTimeSecret({ authorized: false })
  assert.equal(controller.reveal(plaintext), false)
  const denied = controller.begin()
  controller.sync({ authorized: true })
  assert.equal(controller.reveal(plaintext, denied), false)
  for (const token of ['', ' \t\n']) assert.equal(controller.reveal(token), false)
  assertCleared(controller)
  const pending = controller.begin()
  assert.equal(controller.reveal(plaintext), true)
  assert.equal(controller.reveal('late', pending), false)
  assert.equal(controller.getState().token, plaintext)
  assert.equal(controller.getState().visible, true)
  controller.sync({ authorized: false })
  await controller.copy()
  assert.equal(write.mock.callCount(), 0)
  assertCleared(controller)
})

for (const [action, reason] of [
  ['close', 'close'], ['clear', 'close'], ['scope', 'scope'], ['target', 'target'],
  ['owner', 'owner'], ['authorized', 'unauthorized'], ['dispose', 'unmount'],
] as const) {
  test(`${action} immediately retires visible and pending-only secrets`, t => {
    browser(t)
    for (const pending of [true, false]) {
      const reasons: OneTimeSecretClearReason[] = []
      const controller = createOneTimeSecret({ ...identity, onClear: reason => reasons.push(reason) })
      const ticket = controller.begin()
      if (!pending) assert.equal(controller.reveal(plaintext, ticket), true)
      const before = controller.getState()
      if (action === 'close' || action === 'clear' || action === 'dispose') controller[action]()
      else controller.sync({ ...identity, [action]: action === 'authorized' ? false : 'other' })
      assertCleared(controller)
      assert.ok(controller.getState().generation > ticket)
      assert.equal(before.token, '')
      assert.deepEqual(reasons, [reason])
      controller.sync(identity)
      assert.equal(controller.reveal('late', ticket), false)
      assertCleared(controller)
    }
  })
}

for (const [from, to] of [[true, undefined], [undefined, true]] as const) {
  for (const phase of ['visible', 'pending']) {
    test(`changing authorized from ${from} to ${to} retires a ${phase} secret and permits a fresh reveal`, () => {
      const reasons: OneTimeSecretClearReason[] = []
      const controller = createOneTimeSecret({ authorized: from, onClear: reason => reasons.push(reason) })
      const ticket = controller.begin()
      if (phase === 'visible') assert.equal(controller.reveal(plaintext, ticket), true)
      const before = controller.getState()
      controller.sync({ authorized: to })
      assert.deepEqual(reasons, ['unauthorized'])
      assertCleared(controller)
      assert.equal(before.token, '')
      assert.equal(controller.reveal('late', ticket), false)
      assertCleared(controller)
      assert.equal(controller.reveal('fresh'), true)
      assert.equal(controller.getState().token, 'fresh')
    })
  }
}

test('copy and concealment retain the original deadline and redact every serializable snapshot', async t => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  browser(t)
  const write = clipboard(t)
  const reasons: OneTimeSecretClearReason[] = []
  const settings = { concealable: true, defaultConcealed: true, expiresInMs: 100 }
  const controller = createOneTimeSecret({ ...settings, onClear: reason => reasons.push(reason) })
  const unsubscribe = controller.subscribe(() => {
    const state = controller.getState()
    const json = JSON.stringify(state)
    const data = JSON.parse(json)
    assert.equal(data.visible, state.visible)
    assert.equal(json.includes(plaintext), false)
    assert.equal(Object.hasOwn(data, 'token'), false)
    // An explicit property list can read non-enumerable properties without toJSON.
    if (state.visible) assert.equal(JSON.stringify(state, ['token']).includes(plaintext), false)
    assert.equal(Object.hasOwn({ ...state }, 'token'), false)
  })
  t.after(unsubscribe)
  const deadline = Date.now() + 100
  assert.equal(controller.reveal(plaintext, controller.begin()), true)
  const original = controller.getState()
  assert.equal(original.token, plaintext)
  assert.equal(original.concealed, true)
  assert.equal(original.expiresAt, deadline)
  await controller.copy()
  assert.deepEqual(write.mock.calls[0].arguments, [plaintext])
  t.mock.timers.tick(40)
  controller.toggleConcealed()
  assert.equal(controller.getState().concealed, false)
  assert.equal(controller.getState().copyStatus, 'copied')
  controller.setConcealed(true)
  assert.equal(controller.getState().concealed, true)
  controller.sync({ ...settings, concealable: false })
  controller.toggleConcealed()
  assert.equal(controller.getState().concealed, false)
  assert.equal(controller.getState().copyStatus, 'copied')
  assert.equal(controller.getState().expiresAt, deadline)
  t.mock.timers.tick(59)
  assert.equal(controller.getState().token, plaintext)
  assert.deepEqual(reasons, [])
  t.mock.timers.tick(1)
  assertCleared(controller, true)
  assert.equal(original.token, '')
  assert.deepEqual(reasons, ['expired'])
  await controller.copy()
  assert.equal(write.mock.callCount(), 1)
})

test('already queued expiry callbacks cannot clear a closed or replaced generation with the same deadline', t => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  const timers = t.mock.method(globalThis, 'setTimeout')
  const reasons: OneTimeSecretClearReason[] = []
  const controller = createOneTimeSecret({ expiresInMs: 50, onClear: reason => reasons.push(reason) })
  controller.reveal(plaintext)
  const fireAfterClose = timers.mock.calls[0].arguments[0] as () => void
  controller.close()
  const closed = controller.getState()
  fireAfterClose()
  assert.equal(controller.getState(), closed)
  assertCleared(controller)
  controller.reveal(plaintext)
  const fireAfterReplacement = timers.mock.calls[1].arguments[0] as () => void
  controller.reveal(plaintext)
  const current = controller.getState()
  fireAfterReplacement()
  assert.equal(controller.getState(), current)
  assert.equal(current.token, plaintext)
  assert.deepEqual(reasons, ['close', 'replaced'])
  t.mock.timers.tick(50)
  assertCleared(controller, true)
  assert.deepEqual(reasons, ['close', 'replaced', 'expired'])
})

for (const status of ['copied', 'fallback']) {
  test(`the latest copy keeps its ${status} status when an older copy of the same secret settles`, async t => {
    const write = clipboard(t)
    const controller = createOneTimeSecret()
    assert.equal(controller.reveal(plaintext), true)
    const generation = controller.getState().generation
    const pending = Promise.withResolvers<void>()
    write.mock.mockImplementationOnce(() => pending.promise)
    const first = controller.copy()
    if (status === 'fallback') write.mock.mockImplementationOnce(async () => { throw new Error('Blocked') })
    await controller.copy()
    assert.deepEqual(write.mock.calls.map(call => call.arguments), [[plaintext], [plaintext]])
    assert.equal(controller.getState().copyStatus, status)
    if (status === 'copied') pending.reject(new Error('Blocked'))
    else pending.resolve()
    await first
    assert.equal(controller.getState().copyStatus, status)
    assert.equal(controller.getState().generation, generation)
    assert.equal(controller.getState().token, plaintext)
  })
}

test('late clipboard success and failure cannot change a closed, expired or replaced secret', async t => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] })
  const write = clipboard(t)
  const controller = createOneTimeSecret({ expiresInMs: 10 })
  controller.reveal(plaintext)
  write.mock.mockImplementationOnce(async () => { throw new Error('Blocked') })
  await controller.copy()
  assert.equal(controller.getState().copyStatus, 'fallback')
  for (const action of ['close', 'expire', 'replace']) {
    for (const reject of [false, true]) {
      controller.reveal(plaintext)
      const pending = Promise.withResolvers<void>()
      write.mock.mockImplementationOnce(() => pending.promise)
      const copying = controller.copy()
      if (action === 'close') controller.close()
      if (action === 'expire') t.mock.timers.tick(10)
      if (action === 'replace') controller.reveal(plaintext)
      const retired = controller.getState()
      if (reject) pending.reject(new Error('Blocked'))
      else pending.resolve()
      await copying
      assert.equal(controller.getState(), retired)
      assert.equal(retired.copyStatus, 'idle')
      assert.equal(retired.token, action === 'replace' ? plaintext : '')
      assert.equal(retired.expired, action === 'expire')
    }
  }
  assert.equal(write.mock.callCount(), 7)
  controller.dispose()
})

for (const event of ['navigate', 'pagehide', 'popstate', 'flint:history-change', 'flint:history-revalidate', 'unmount']) {
  test(`${event} clears one-time secrets immediately and teardown removes every exit listener`, t => {
    const { window } = browser(t)
    const router = new EventTarget()
    const navigate = () => (event === 'navigate' ? router : window).dispatchEvent(new Event(event))
    for (const pending of [true, false]) {
      const reasons: OneTimeSecretClearReason[] = []
      const controller = createOneTimeSecret({ onClear: reason => reasons.push(reason) })
      const stop = controller.start({
        on(name, callback) {
          router.addEventListener(name, callback as EventListener)
          return () => router.removeEventListener(name, callback as EventListener)
        },
      })
      const ticket = controller.begin()
      if (!pending) assert.equal(controller.reveal(plaintext, ticket), true)
      if (event === 'unmount') stop()
      else navigate()
      assertCleared(controller)
      assert.equal(controller.reveal('late', ticket), false)
      assert.deepEqual(reasons, [event === 'unmount' ? 'unmount' : 'navigation'])
      stop()
      const inactive = controller.getState()
      navigate()
      assert.equal(controller.getState(), inactive)
    }
  })
}

for (const event of ['visibilitychange', 'storage']) {
  test(`${event} detects session rotation even before a pending secret has been revealed`, t => {
    const tab = browser(t)
    for (const pending of [true, false]) {
      const reasons: OneTimeSecretClearReason[] = []
      const controller = createOneTimeSecret({ onClear: reason => reasons.push(reason) })
      const stop = controller.start()
      const ticket = controller.begin()
      if (!pending) assert.equal(controller.reveal(plaintext, ticket), true)
      const before = controller.getState()
      tab.storageEvent('flint:history-session:/other/')
      tab.document.dispatchEvent(new Event('visibilitychange'))
      assert.equal(controller.getState(), before)
      if (event === 'visibilitychange') {
        tab.binding.content = 'session-2'
        tab.store('session-2')
        tab.document.dispatchEvent(new Event('visibilitychange'))
      } else {
        // The value may already have changed back by the time the event is delivered.
        tab.storageEvent(tab.key)
      }
      assertCleared(controller)
      assert.deepEqual(reasons, ['owner'])
      tab.binding.content = 'session-1'
      tab.store('session-1')
      assert.equal(controller.reveal('late', ticket), false)
      stop()
      const inactive = controller.getState()
      tab.store('session-2')
      tab.storageEvent(tab.key)
      tab.document.dispatchEvent(new Event('visibilitychange'))
      assert.equal(controller.getState(), inactive)
      tab.store('session-1')
    }
  })
}

test('reveal, copy and clipboard completion recheck the session without waiting for a browser event', async t => {
  const tab = browser(t)
  const write = clipboard(t)
  const reasons: OneTimeSecretClearReason[] = []
  const controller = createOneTimeSecret({ onClear: reason => reasons.push(reason) })
  const ticket = controller.begin()
  tab.store('session-2')
  assert.equal(controller.reveal(plaintext, ticket), false)
  tab.store('session-1')
  assert.equal(controller.reveal(plaintext, ticket), false)
  assert.equal(controller.reveal(plaintext), true)
  tab.store('session-2')
  await controller.copy()
  assertCleared(controller)
  assert.equal(write.mock.callCount(), 0)
  tab.store('session-1')
  assert.equal(controller.reveal(plaintext), true)
  const pending = Promise.withResolvers<void>()
  write.mock.mockImplementationOnce(() => pending.promise)
  const copying = controller.copy()
  tab.binding.content = 'session-2'
  tab.store('session-2')
  pending.resolve()
  await copying
  assertCleared(controller)
  assert.equal(write.mock.callCount(), 1)
  assert.deepEqual(reasons, ['owner', 'owner', 'owner'])
})
