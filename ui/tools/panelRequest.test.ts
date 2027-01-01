import assert from 'node:assert/strict'
import { getEventListeners } from 'node:events'
import test, { type TestContext } from 'node:test'
import { PanelFetchError } from '../src/shared/panelFetch.ts'
import { createPanelRequest, panelRequest, type PanelRequestState } from '../src/shared/panelRequest.ts'
import { createEditor } from '../src/shared/editor.ts'

function setup(t: TestContext, base = '/office') {
  const meta = { 'csrf-token': { content: 'before' }, 'flint-session-binding': { content: 'a'.repeat(64) }, 'flint-base-path': { content: base } }
  Object.defineProperty(globalThis, 'window', { configurable: true, value: { location: { href: 'https://example.test/office/reviews' } } })
  const document = Object.assign(new EventTarget(), {
    visibilityState: 'visible',
    querySelector: (selector: string) => Object.entries(meta).find(([key]) => selector.includes(key))?.[1],
  })
  Object.defineProperty(globalThis, 'document', { configurable: true, value: document })
  t.after(() => {
    Reflect.deleteProperty(globalThis, 'document')
    Reflect.deleteProperty(globalThis, 'window')
  })
  return {
    visibility(state: 'visible' | 'hidden') {
      document.visibilityState = state
      document.dispatchEvent(new Event('visibilitychange'))
    },
    listeners: () => getEventListeners(document, 'visibilitychange').length,
  }
}

const idle: PanelRequestState<unknown> = {
  data: undefined, status: undefined, loading: false, error: '', outcome: undefined,
  lastSuccessAt: undefined, stale: false, unavailable: false, empty: false,
}

test('a reused external signal is detached after each result, error and explicit cancellation', async t => {
  setup(t)
  const control = new AbortController()
  const options = { signal: control.signal }
  const listeners = () => getEventListeners(control.signal, 'abort').length
  const state = {}
  const request = createPanelRequest(change => Object.assign(state, change))
  const execute = () => request.execute('/office/count', options)
  let calls = 0
  t.mock.method(globalThis, 'fetch', async () => {
    if (++calls === 2) throw new Error('Disconnected')
    return Response.json('failed', { status: 422 })
  })
  assert.equal((await execute())?.status, 422)
  assert.deepEqual(state, { ...idle, data: 'failed', status: 422, error: 'Request failed with status 422', outcome: 'validation' })
  assert.equal(listeners(), 0)
  assert.equal(await execute(), undefined)
  const disconnected = { ...idle, status: 422, error: 'Disconnected', outcome: 'unknown', unavailable: true }
  assert.deepEqual(state, disconnected)
  assert.equal(listeners(), 0)
  const old = execute()
  const latest = execute()
  assert.equal(listeners(), 1)
  request.abort()
  assert.equal(listeners(), 0)
  assert.deepEqual(await Promise.all([old, latest]), [undefined, undefined])
  assert.deepEqual(state, disconnected)
  control.abort()
  assert.equal(await execute(), undefined)
  assert.equal(calls, 4)
  assert.equal(listeners(), 0)
})

test('external cancellation clears loading even before the transport settles and cannot overwrite its successor', async t => {
  setup(t)
  const state = {}
  const request = createPanelRequest(change => Object.assign(state, change), { now: () => 101 })
  const control = new AbortController()
  const old = Promise.withResolvers<Response>()
  const current = Promise.withResolvers<Response>()
  const results = [old, current]
  let signal: AbortSignal | undefined
  t.mock.method(globalThis, 'fetch', (_: string, init: RequestInit) => {
    signal = init.signal!
    return results.shift()!.promise
  })
  const first = request.execute('/office/first', { signal: control.signal })
  const reason = new Error('Cancelled by host')
  control.abort(reason)
  assert.equal(signal?.reason, reason)
  assert.deepEqual(state, { loading: false, error: '' })
  const second = request.execute('/office/second')
  old.reject(reason)
  assert.equal(await first, undefined)
  assert.deepEqual(state, { loading: true, error: '' })
  current.resolve(Response.json('latest'))
  assert.equal((await second)?.data, 'latest')
  assert.deepEqual(state, { ...idle, data: 'latest', status: 200, outcome: 'ok', lastSuccessAt: 101 })
})

test('only a successful read replaces data, including when a validation response has its own payload', async t => {
  setup(t)
  let now = 0
  const state = {}
  const request = createPanelRequest(change => Object.assign(state, change), { now: () => now })
  const data = { total: 3 }
  const validation = { errors: { name: ['Required'] } }
  const invalid = Response.json(validation, { status: 422 })
  const replies = [Response.json(data), Response.json({ error: 'Offline' }, { status: 503 }),
    new Error('Disconnected'), Response.json({ total: 4 }), invalid]
  const send = t.mock.method(globalThis, 'fetch', async () => {
    const reply = replies.shift()!
    if (reply instanceof Error) throw reply
    return reply
  })
  const read = () => request.execute('/office/count')
  await read()
  const success = { ...idle, data, status: 200, outcome: 'ok', lastSuccessAt: 0 }
  assert.deepEqual(state, success)
  now = 100
  assert.deepEqual((await read())?.data, { error: 'Offline' })
  const failed = { ...success, status: 503, outcome: 'unknown', stale: true, unavailable: true }
  assert.deepEqual(state, { ...failed, error: 'Request failed with status 503' })
  assert.equal(await read(), undefined)
  assert.deepEqual(state, { ...failed, error: 'Disconnected' })
  assert.equal(await request.execute('/outside'), undefined)
  assert.equal(send.mock.callCount(), 3)
  assert.deepEqual(state, { ...failed, outcome: 'local_refusal', error: 'Expected a URL inside the current Flint panel' })
  await read()
  const recovered = { ...success, data: { total: 4 }, lastSuccessAt: 100 }
  assert.deepEqual(state, recovered)
  now = 200
  const result = await read()
  assert.equal(result?.response, invalid)
  assert.deepEqual(result, { response: invalid, data: validation, ok: false, status: 422 })
  assert.deepEqual(state, { ...recovered, stale: true, status: 422, outcome: 'validation', error: 'Request failed with status 422' })
})

test('access and session refusals remove the last read and its freshness immediately', async t => {
  setup(t)
  const state = {}
  const request = createPanelRequest(change => Object.assign(state, change), { now: () => 42 })
  let reply: Response
  t.mock.method(globalThis, 'fetch', async () => reply)
  for (const [status, outcome, csrf] of [
    [401, 'session_changed'], [403, 'denied'], [404, 'denied'], [419, 'session_changed'], [403, 'session_changed', true],
  ] as const) {
    reply = Response.json([])
    await request.execute('/office/items')
    assert.deepEqual(state, { ...idle, data: [], empty: true, status: 200, outcome: 'ok', lastSuccessAt: 42 })
    reply = Response.json({ error: 'Private' }, { status, headers: csrf ? { 'X-CSRF-Error': 'token-mismatch' } : {} })
    await request.execute('/office/items')
    assert.deepEqual(state, { ...idle, status, outcome, unavailable: true, error: 'Request failed with status ' + status })
  }
})

test('scope changes clear data before dispatch and obsolete replies cannot restore the old scope', async t => {
  setup(t)
  const state = {}
  const request = createPanelRequest(change => Object.assign(state, change), { scope: 'a', now: () => 42 })
  const late = Promise.withResolvers<Response>()
  const fresh = Promise.withResolvers<Response>()
  const replies = [Response.json('private'), late.promise, Response.json([]), fresh.promise]
  const send = t.mock.method(globalThis, 'fetch', async (_url: string, _init: RequestInit) => replies.shift()!)
  const url = '/office/items'
  await request.execute(url)
  request.setScope('a')
  assert.deepEqual(state, { ...idle, data: 'private', status: 200, outcome: 'ok', lastSuccessAt: 42 })
  const old = request.execute(url)
  request.setScope('b')
  assert.deepEqual(state, idle)
  assert.equal(send.mock.calls[1].arguments[1]?.signal?.aborted, true)
  await request.execute(url)
  assert.deepEqual(state, { ...idle, data: [], empty: true, status: 200, outcome: 'ok', lastSuccessAt: 42 })
  const current = request.execute(url, { scope: 'c' })
  assert.deepEqual(state, { ...idle, loading: true })
  late.resolve(Response.json('obsolete'))
  assert.equal(await old, undefined)
  assert.deepEqual(state, { ...idle, loading: true })
  fresh.resolve(Response.json('fresh'))
  await current
  assert.deepEqual(state, { ...idle, data: 'fresh', status: 200, outcome: 'ok', lastSuccessAt: 42 })
})

test('absence, measured zero, false and unavailability are distinct, with an optional domain empty rule', async t => {
  setup(t)
  const state = {}
  const update = (change: Partial<PanelRequestState<unknown>>) => Object.assign(state, change)
  const request = createPanelRequest(update, { now: () => 42 })
  let reply = Response.json({ error: 'Retry' }, { status: 503 })
  t.mock.method(globalThis, 'fetch', async () => reply)
  await request.execute('/office/count')
  assert.deepEqual(state, { ...idle, status: 503, outcome: 'unknown', unavailable: true, error: 'Request failed with status 503' })
  for (const [data, empty] of [[0, false], [false, false], [[], true], [null, true], ['', true], [undefined, true]] as const) {
    const status = data === undefined ? 204 : 200
    reply = status === 204 ? new Response(null, { status }) : Response.json(data)
    await request.execute('/office/count')
    assert.deepEqual(state, { ...idle, data, status, empty, outcome: 'ok', lastSuccessAt: 42 })
  }
  const custom = createPanelRequest(update, { now: () => 43, isEmpty: data => data === 'none' })
  for (const data of ['none', '']) {
    reply = Response.json(data)
    await custom.execute('/office/count')
    assert.deepEqual(state, { ...idle, data, status: 200, empty: data === 'none', outcome: 'ok', lastSuccessAt: 43 })
  }
})

test('background reads keep only the latest URL and wait for both visibility and editing', async t => {
  const { visibility, listeners } = setup(t)
  const send = t.mock.method(globalThis, 'fetch', async (url: string, _init: RequestInit) => Response.json(url))
  const request = createPanelRequest(() => {})
  const refresh = (url: string) => request.execute(url, { background: true })
  for (const first of ['hidden', 'editing']) {
    const count = send.mock.callCount()
    const hide = (active: boolean) => visibility(active ? 'hidden' : 'visible')
    const [pause, other] = first === 'hidden' ? [hide, request.setEditing] : [request.setEditing, hide]
    pause(true)
    const old = refresh('/office/old')
    const next = refresh('/office/next')
    other(true)
    const latest = refresh('/office/latest')
    assert.equal(listeners(), 1)
    assert.equal(send.mock.callCount(), count)
    pause(false)
    assert.deepEqual(await Promise.all([old, next]), [undefined, undefined])
    assert.equal(send.mock.callCount(), count)
    other(false)
    assert.equal((await latest)?.data, 'https://example.test/office/latest')
    assert.equal(send.mock.callCount(), count + 1)
    assert.equal(send.mock.calls[count].arguments[1]?.method, 'GET')
    assert.equal(listeners(), 0)
  }
})

for (const reason of ['hidden', 'editing']) {
  test(`reapplying the same scope preserves the coalesced background GET while ${reason}`, async t => {
    const { visibility, listeners } = setup(t)
    const send = t.mock.method(globalThis, 'fetch', async (url: string, _init: RequestInit) => Response.json(url))
    const update = t.mock.fn()
    const request = createPanelRequest(update, { scope: 'orders' })
    const pause = reason === 'editing' ? request.setEditing : (active: boolean) => visibility(active ? 'hidden' : 'visible')
    pause(true)
    const first = request.execute('/office/old', { background: true })
    const latest = request.execute('/office/latest', { background: true })
    assert.equal(await first, undefined)
    assert.equal(listeners(), 1)
    const [listener] = getEventListeners(document, 'visibilitychange')
    request.setScope('orders')
    assert.deepEqual(getEventListeners(document, 'visibilitychange'), [listener])
    assert.equal(update.mock.callCount(), 0)
    assert.equal(send.mock.callCount(), 0)
    pause(false)
    assert.equal((await latest)?.data, 'https://example.test/office/latest')
    assert.equal(send.mock.callCount(), 1)
    assert.equal(send.mock.calls[0].arguments[1]?.method, 'GET')
    assert.equal(listeners(), 0)
  })
}

test('in-flight background GETs share a read only with the same cancellation signal', async t => {
  setup(t)
  const old = Promise.withResolvers<Response>()
  const current = Promise.withResolvers<Response>()
  const replies = [old, current]
  const send = t.mock.method(globalThis, 'fetch', () => replies.shift()!.promise)
  const request = createPanelRequest(() => {})
  const first = new AbortController()
  const second = new AbortController()
  const refresh = (signal: AbortSignal) => request.execute('/office/items', { background: true, signal })
  const pending = refresh(first.signal)
  const duplicate = refresh(first.signal)
  assert.equal(send.mock.callCount(), 1)
  const replacement = refresh(second.signal)
  first.abort()
  assert.equal(send.mock.callCount(), 2)
  assert.equal(send.mock.calls[0].arguments[1]?.signal?.aborted, true)
  assert.equal(send.mock.calls[1].arguments[1]?.signal?.aborted, false)
  current.resolve(Response.json('current'))
  assert.equal((await replacement)?.data, 'current')
  old.resolve(Response.json('old'))
  assert.deepEqual(await Promise.all([pending, duplicate]), [undefined, undefined])
})

test('replacing or cancelling deferred reads releases visibility and signal listeners without a later dispatch', async t => {
  const { visibility, listeners } = setup(t)
  const send = t.mock.method(globalThis, 'fetch', async (url: string) => Response.json(url))
  const request = createPanelRequest(() => {})
  const control = new AbortController()
  for (const cancel of [request.abort, request.reset, () => request.setScope('b'),
    () => request.execute('/office/foreground'), () => control.abort()]) {
    visibility('hidden')
    const deferred = request.execute('/office/refresh', { background: true, signal: control.signal })
    assert.equal(listeners(), 1)
    assert.equal(getEventListeners(control.signal, 'abort').length, 1)
    await cancel()
    assert.equal(listeners(), 0)
    assert.equal(getEventListeners(control.signal, 'abort').length, 0)
    visibility('visible')
    assert.equal(await deferred, undefined)
  }
  assert.deepEqual(send.mock.calls.map(call => call.arguments[0]), ['https://example.test/office/foreground'])
})

test('background POSTs are dispatched individually even while hidden and editing', async t => {
  const { visibility, listeners } = setup(t)
  visibility('hidden')
  const request = createPanelRequest(() => {})
  request.setEditing(true)
  const send = t.mock.method(globalThis, 'fetch', async (_url: string, _init: RequestInit) => Response.json('saved'))
  const write = (body: number) => request.execute('/office/save', { method: 'POST', background: true, body })
  const writes = [write(1), write(2)]
  assert.deepEqual(send.mock.calls.map(({ arguments: [, init] }) => [init?.method, init?.body]), [['POST', '1'], ['POST', '2']])
  assert.equal(listeners(), 0)
  assert.equal((await Promise.all(writes))[1]?.data, 'saved')
})

test('invalid precognition methods refuse locally before any fetch', async t => {
  setup(t)
  const send = t.mock.method(globalThis, 'fetch', async () => Response.json({}))
  await assert.rejects(panelRequest('/office/reviews', { precognition: true }), error =>
    error instanceof PanelFetchError && error.code === 'invalid_precognition_method' && error.dispatched === false)
  assert.equal(send.mock.callCount(), 0)
})

test('only current panel targets acquire request credentials', async t => {
  setup(t)
  const send = t.mock.method(globalThis, 'fetch', async () => Response.json({}))
  for (const url of ['', '//outside.test/office', 'https://u@example.test/office', '/office-old/items', '/office/../other',
    '/office/%2e%2e/other', '/office/..%2fother', '/office/%252e%252e/other', '/office\\..\\other', 'data:,test']) {
    await assert.rejects(panelRequest(url, { method: 'POST' }), TypeError)
  }
  assert.equal(send.mock.callCount(), 0)
})

test('panelRequest preserves arbitrary JSON and the HTTP response', async t => {
  setup(t, '/')
  const replies = [Response.json([1, 2]), Response.json(null), Response.json(42), Response.json(false),
    Response.json('error', { status: 422 }), new Response(null, { status: 204 }), new Response('<html>')]
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    assert.equal(init.redirect, 'error')
    assert.equal(new Headers(init.headers).has('X-CSRF-TOKEN'), false)
    return replies.shift()!
  })
  for (const value of [[1, 2], null, 42, false, 'error', undefined]) {
    const result = await panelRequest('/api')
    assert.deepEqual(result.data, value)
    assert.equal(result.response.ok, value !== 'error')
  }
  await assert.rejects(panelRequest('/api'), TypeError)
})

test('panelRequest retains the body across same-session recovery and respects cancellation', async t => {
  setup(t)
  const abort = new AbortController()
  const send = t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    assert.equal(url, 'https://example.test/office/write')
    assert.equal(init.redirect, 'error')
    assert.equal(init.body, '[1,2]')
    assert.equal(init.signal, abort.signal)
    abort.signal.throwIfAborted()
    const headers = new Headers(init.headers)
    assert.equal(headers.get('X-Flint-Session-Binding'), 'a'.repeat(64))
    if (headers.get('X-CSRF-TOKEN') === 'after') return Response.json({ saved: true })
    return new Response(null, { status: 419, headers: {
      'X-Flint-CSRF-Recovery': 'same-session', 'X-Flint-CSRF-Mismatch': '1', 'X-Flint-CSRF-Token': 'after',
    } })
  })
  const write = () => panelRequest('/office/write', { method: 'POST', body: [1, 2], signal: abort.signal })
  assert.deepEqual((await write()).data, { saved: true })
  assert.equal(send.mock.callCount(), 2)
  abort.abort()
  await assert.rejects(write(), { name: 'AbortError' })
})

test('live validation opts into the native protocol on mutation URLs only', async t => {
  setup(t)
  const send = t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    const headers = new Headers(init.headers)
    assert.equal(headers.get('Precognition'), 'true')
    assert.equal(headers.get('Precognition-Validate-Only'), 'title,notes')
    return new Response(null, { status: 204, headers: { 'Precognition-Success': 'true' } })
  })
  await panelRequest('/office/reviews', { method: 'PATCH', precognition: ['title', 'notes'] })
  await assert.rejects(panelRequest('/office/reviews', { precognition: true }), /POST/)
  await assert.rejects(panelRequest('/elsewhere', { method: 'POST', precognition: true }), /panel/)
  assert.equal(send.mock.callCount(), 1)
})

test('a live validation result cannot overwrite a newer edit or leave an error after correction', async t => {
  setup(t)
  let complete!: (response: Response) => void
  const late = new Promise<Response>(resolve => { complete = resolve })
  const requests: RequestInit[] = []
  const valid = () => new Response(null, { status: 204, headers: { 'Precognition-Success': 'true' } })
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    requests.push(init)
    if (requests.length === 1) return late
    if (requests.length === 2) return Response.json({ errors: { value: ['Current error'] } }, { status: 422 })
    return valid()
  })
  const editor = createEditor({
    mode: 'create', submitUrl: '/office/reviews',
    resource: {
      key: 'reviews', url: '/office/reviews', title: 'Reviews', canCreate: true,
      fields: [{ key: 'title', kind: 'text', label: 'Title', read: true, create: true, update: true,
        required: false, nullable: false, filter: false, precognitive: true }],
    },
  }, () => {})
  editor.set('title', 'old')
  const previous = editor.validateField('title')
  editor.set('title', 'new')
  await editor.validateField('title')
  assert.equal(requests[0]!.signal?.aborted, true)
  assert.deepEqual(JSON.parse(String(requests[1]!.body)), { value: 'new' })
  complete(valid())
  await previous
  assert.equal(editor.getState().errors.title, 'Current error')
  editor.set('title', 'valid')
  await editor.validateField('title')
  assert.equal(editor.getState().errors.title, undefined)
})
