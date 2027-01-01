import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'
import { setImmediate } from 'node:timers/promises'

import {
  fetchResource, isPanelFetchError, panelFetch, PanelFetchError, type PanelFetchErrorCode, type PanelFetchOptions,
} from '../src/shared/panelFetch.ts'
import { panelRequest, postPanelCommand } from '../src/shared/panelRequest.ts'
import { sendStandaloneJSON } from '../src/shared/request.ts'

type Rule = ['panel' | 'host' | 'site' | '', string, string, string]

function refusal(code: PanelFetchErrorCode) {
  return (error: unknown) => {
    assert.ok(error instanceof PanelFetchError)
    assert.ok(error instanceof TypeError)
    assert.equal(isPanelFetchError(error), true)
    assert.equal(error.dispatched, false)
    assert.equal(error.code, code)
    return true
  }
}

function browser(t: TestContext, { base = '/office', independent = true, reverse = false, policy = true } = {}) {
  const panel = base === '/' ? '' : base
  const redirects: string[] = []
  const location = {
    href: 'https://app.test' + panel + '/dashboard?tab=new',
    assign: (url: string) => redirects.push(url),
  }
  const routes: Rule[] = [
    ['panel', 'GET HEAD', panel + '/download', ''],
    ['panel', 'POST PATCH', panel + '/write', ''],
    ['host', 'GET HEAD', '/reports/{id}', 'app.test'],
    ['', 'GET HEAD', '/reports/42', ''],
    ['', 'GET HEAD', '/reports/draft/{fallback...}', ''],
    ['', 'POST', '/reports/7', ''],
    [base === '/' ? 'panel' : 'site', 'GET HEAD', '/reports/93', ''],
    ['host', 'GET HEAD', '/reports/recent/active', ''],
    ['host', 'GET HEAD PATCH', '/api/me', ''],
    ['host', '', '/api/things', ''],
    ['host', 'GET', '/another', 'other.test'],
    ['host', 'POST', '/public', ''],
    ['site', 'POST', '/account', '{tenant}.test'],
  ]
  const manifest = { content: JSON.stringify({ independent, routes: reverse ? routes.reverse() : routes }) }
  const token = { content: 'panel-before' }
  const binding = { content: 'a'.repeat(64) }
  const meta = new Map([
    ['flint-base-path', { content: base }],
    ['csrf-token', token],
  ])
  if (independent) meta.set('flint-session-binding', binding)
  if (policy) meta.set('flint-fetch', manifest)
  const querySelector = (selector: string) => [...meta].find(([name]) => selector === 'meta[name="' + name + '"]')?.[1] ?? null
  const document = Object.assign(new EventTarget(), {
    head: { querySelector }, querySelector, cookie: 'another=value; XSRF-TOKEN=site%2Btoken%3D',
  })
  const window = Object.assign(new EventTarget(), { location })
  for (const [name, value] of Object.entries({ window, document })) {
    const original = Object.getOwnPropertyDescriptor(globalThis, name)
    Object.defineProperty(globalThis, name, { configurable: true, value })
    t.after(() => {
      if (original) Object.defineProperty(globalThis, name, original)
      else Reflect.deleteProperty(globalThis, name)
    })
  }
  return { token, binding, redirects, location, panel, manifest }
}

function mismatchHeaders(token = 'panel-after') {
  return {
    'X-Flint-CSRF-Recovery': 'same-session',
    'X-Flint-CSRF-Mismatch': '1',
    'X-Flint-CSRF-Token': token,
  }
}

function mismatch(token?: string) {
  return new Response('not dispatched', { status: 419, headers: mismatchHeaders(token) })
}

function changedSession() {
  return new Response('session changed', { status: 401, headers: { 'X-Flint-CSRF-Recovery': 'session-changed' } })
}

for (const base of ['/', '/office']) {
  for (const reverse of [false, true]) {
    test('route scope and method precede fetch at ' + base + ' (reverse=' + reverse + ')', async t => {
      const { location, panel } = browser(t, { base, reverse })
      const sent: [string, string, string | null][] = []
      t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
        sent.push([url, init.method!, new Headers(init.headers).get('X-Flint-Fetch')])
        return new Response(null)
      })
      const allowed = '/reports/7?active=1'
      await panelFetch(new URL(allowed, location.href))
      await panelFetch(allowed, { method: 'head' })
      await panelFetch(panel + '/download')
      await panelFetch(panel + '/write', { method: 'patch' })
      const expected = [
        ['https://app.test' + allowed, 'GET', 'host'],
        ['https://app.test' + allowed, 'HEAD', 'host'],
        ['https://app.test' + panel + '/download', 'GET', 'panel'],
        ['https://app.test' + panel + '/write', 'PATCH', 'panel'],
      ]
      assert.deepEqual(sent, expected)
      await assert.rejects(panelFetch('/reports/draft', { method: 'HEAD' }), refusal('conflicting_scope'))
      for (const url of ['/reports/draft', '/reports/42', '/reports/%34%32', '/reports/93']) {
        await assert.rejects(panelFetch(url), refusal('conflicting_scope'), url)
      }
      for (const url of ['/reports/7/details', '/reports/recent/hidden', '/another', '/unregistered']) {
        await assert.rejects(panelFetch(url), refusal('route_not_enabled'), url)
      }
      for (const url of ['https://other.test/reports/7', '//other.test/reports/7', 'https://app.test:8443/reports/7',
        'https://user@app.test/reports/7', '/reports/a%2Fb', '/reports/a%5Cb', '/reports/a%252Fb']) {
        await assert.rejects(panelFetch(url), refusal('invalid_target'), url)
      }
      await assert.rejects(panelFetch('/reports/7', { method: 'POST' }), refusal('conflicting_scope'))
      await assert.rejects(panelFetch(panel + '/download', { method: 'DELETE' }), refusal('route_not_enabled'))
      await assert.rejects(panelFetch(panel + '/write'), refusal('route_not_enabled'))
      await assert.rejects(fetchResource('/reports/42'), refusal('conflicting_scope'))
      if (base !== '/') {
        location.href = 'https://app.test/office-old/dashboard'
        await assert.rejects(panelFetch('/reports/7'), refusal('invalid_target'))
      }
      assert.deepEqual(sent, expected, 'no disallowed request reached fetch, including the compatibility path')
    })
  }
}

test('nested grants, Match and Any use the methods from the document without granting adjacent routes', async t => {
  browser(t)
  const methods: string[] = []
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    methods.push(init.method!)
    return new Response(null)
  })
  await panelFetch('/reports/recent/active')
  await panelFetch('/api/me', { method: 'HEAD' })
  await panelFetch('/api/me', { method: 'PATCH' })
  await panelFetch('/api/things', { method: 'DELETE' })
  await assert.rejects(panelFetch('/api/me', { method: 'POST' }), refusal('route_not_enabled'))
  await assert.rejects(panelFetch('/api/token'), refusal('route_not_enabled'))
  await assert.rejects(panelFetch('/api/things', { method: 'GET POST' }), refusal('invalid_method'))
  assert.deepEqual(methods, ['GET', 'HEAD', 'PATCH', 'DELETE'])
})

test('standalone resource reads do not give an ordinary HTML page access to panelFetch', async t => {
  browser(t, { policy: false })
  const send = t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    assert.equal(url, '/data')
    assert.equal(init.redirect, 'error')
    assert.equal(init.credentials, 'same-origin')
    assert.equal(new Headers(init.headers).has('X-Flint-Fetch'), false)
    assert.equal(new Headers(init.headers).has('X-CSRF-TOKEN'), false)
    return new Response('standalone')
  })
  await assert.rejects(panelFetch('/office/download'), refusal('missing_document'))
  assert.equal(send.mock.callCount(), 0)
  assert.equal(await (await fetchResource('/data')).text(), 'standalone')
  assert.equal(send.mock.callCount(), 1)
})

test('malformed manifest cannot select the standalone compatibility path', async t => {
  const { manifest } = browser(t)
  const send = t.mock.method(globalThis, 'fetch', async () => new Response(null))
  for (const content of ['{bad', '{"independent":true}']) {
    manifest.content = content
    await assert.rejects(fetchResource('/data'), refusal('invalid_policy'))
    await assert.rejects(panelFetch('/office/download'), refusal('invalid_policy'))
  }
  assert.equal(send.mock.callCount(), 0)
})

test('invalid targets, disabled routes, ambiguous grants and invalid options refuse before fetch', async t => {
  const { location } = browser(t)
  const send = t.mock.method(globalThis, 'fetch', async () => new Response(null))
  for (const url of ['https://[bad', 'https://other.test/reports/7', '/reports/../office/download',
    '/reports/%2e%2e/office/download', ...['%2f', '%5c', '%25', '%00', '%ZZ'].map(part => '/reports/' + part)]) {
    await assert.rejects(panelFetch(url), refusal('invalid_target'), url)
  }
  await assert.rejects(panelRequest('/reports/7'), refusal('invalid_target'))
  await assert.rejects(panelFetch('/unregistered'), refusal('route_not_enabled'))
  await assert.rejects(panelFetch('/office/download', { method: 'DELETE' }), refusal('route_not_enabled'))
  await assert.rejects(panelFetch('/reports/93'), refusal('conflicting_scope'))
  await assert.rejects(panelFetch('/reports/7', { method: 'POST' }), refusal('conflicting_scope'))
  await assert.rejects(panelFetch('/api/things', { method: 'GET POST' }), refusal('invalid_method'))
  for (const headers of [{ 'bad name': 'value' }, { 'X-Test': 'bad\nvalue' }]) {
    await assert.rejects(panelFetch('/office/download', { headers }), refusal('invalid_headers'))
  }
  location.href = 'https://app.test/office-old/dashboard'
  await assert.rejects(panelFetch('/reports/7'), refusal('invalid_target'))
  assert.equal(send.mock.callCount(), 0)
})

for (const base of ['/office', '/']) {
  for (const independent of [true, false]) {
    test(`explicit application scopes at ${base} isolate credentials (independent=${independent})`, async t => {
      browser(t, { base, independent })
      const sent: RequestInit[] = []
      t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
        sent.push(init)
        return Response.json({ saved: true })
      })
      for (const [scope, path] of [['host', '/public'], ['site', '/account']] as const) {
        const { data } = await sendStandaloneJSON(path, { method: 'POST', body: { id: 7 } }, scope)
        assert.deepEqual(data, { saved: true })
        const init = sent.at(-1)!
        const headers = new Headers(init.headers)
        const omit = independent && scope === 'host'
        assert.equal(init.credentials, omit ? 'omit' : 'same-origin')
        assert.equal(headers.get('X-Flint-Fetch'), scope)
        assert.equal(headers.get('X-Flint-Fetch-Method'), 'POST')
        assert.equal(headers.get('X-XSRF-TOKEN'), omit ? null : 'site+token=')
        assert.equal(headers.has('X-CSRF-Token'), false)
        assert.equal(headers.has('X-Flint-Session-Binding'), false)
      }
      assert.equal(sent.length, 2)
    })
  }

  for (const policy of [true, false]) {
    test(`explicit targets at ${base} require a matching grant (policy=${policy})`, async t => {
      const { panel } = browser(t, { base, policy })
      const send = t.mock.method(globalThis, 'fetch', async () => Response.json({}))
      for (const scope of ['host', 'site'] as const) {
        const submit = (path: string) => sendStandaloneJSON(path, { method: 'POST' }, scope)
        const other = scope === 'host' ? '/account' : '/public'
        await assert.rejects(submit(other), refusal(policy ? 'conflicting_scope' : 'missing_document'))
        await assert.rejects(submit(panel + '/write'), refusal(policy ? 'conflicting_scope' : 'missing_document'))
        await assert.rejects(submit(panel + '/unregistered'), refusal(policy ? 'route_not_enabled' : 'missing_document'))
      }
      assert.equal(send.mock.callCount(), 0)
    })
  }
}

for (const independent of [false, true]) {
  const login = independent ? 'independent' : 'shared'

  test(login + ' login fixes credentials, redirects and reserved headers for each scope', async t => {
    const { binding } = browser(t, { independent, base: '/' })
    const requests: RequestInit[] = []
    t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
      requests.push(init)
      return new Response(null)
    })
    // JavaScript callers can supply keys outside the TypeScript surface.
    const options = {
      credentials: 'include', mode: 'cors', redirect: 'follow', cache: 'no-store', method: 'post',
      headers: {
        'X-CSRF-token': 'caller', 'X-Xsrf-Token': 'caller', 'X-FLINT-session-binding': 'caller',
        'x-flint-fetch': 'caller', 'X-Report': 'chart',
      },
    } as const
    await panelFetch('/public', options)
    await panelFetch('/account', options)
    await panelFetch('/write', options)
    await panelFetch('/download', { ...options, method: 'GET' })
    assert.deepEqual(requests.map(request => request.method), ['POST', 'POST', 'POST', 'GET'])
    const observed = requests.map(request => {
      assert.equal(request.redirect, 'error')
      assert.equal(request.mode, 'same-origin')
      assert.equal(request.cache, 'no-store')
      const headers = new Headers(request.headers)
      assert.equal(headers.get('X-Report'), 'chart')
      return [
        request.credentials, headers.get('X-Flint-Fetch'), headers.get('X-CSRF-TOKEN'),
        headers.get('X-XSRF-TOKEN'), headers.get('X-Flint-Session-Binding'),
      ]
    })
    assert.deepEqual(observed, [
      [independent ? 'omit' : 'same-origin', 'host', null, independent ? null : 'site+token=', null],
      ['same-origin', 'site', null, 'site+token=', null],
      ['same-origin', 'panel', 'panel-before', null, independent ? binding.content : null],
      ['same-origin', 'panel', null, null, null],
    ])
    assert.equal(options.headers['X-CSRF-token'], 'caller')
  })

  test(login + ' application 419 and 401 cannot recover or redirect Flint even under a root mount', async t => {
    const { token, redirects } = browser(t, { independent, base: '/' })
    const replies = [mismatch('site-token'), changedSession(), mismatch('site-token'), changedSession()]
    const send = t.mock.method(globalThis, 'fetch', async () => replies.shift()!)
    for (const url of ['/public', '/account']) {
      for (const status of [419, 401]) {
        const response = await panelFetch(url, { method: 'POST', body: 'change', retryOnCsrf: true })
        assert.equal(response.status, status)
        assert.equal(response.bodyUsed, false)
        assert.equal(await response.text(), status === 419 ? 'not dispatched' : 'session changed')
        assert.equal(token.content, 'panel-before')
        assert.deepEqual(redirects, [])
      }
    }
    assert.equal(send.mock.callCount(), 4)
  })
}

test('a default rejection stays readable and refreshes the next request without repeating the first', async t => {
  const { token } = browser(t)
  const requests: string[] = []
  let writes = 0
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    requests.push(new Headers(init.headers).get('X-CSRF-TOKEN')!)
    if (requests.at(-1) !== 'panel-after') return mismatch()
    writes++
    return new Response('saved')
  })
  const write = () => panelFetch('/office/write', { method: 'POST', body: 'first' })
  const rejected = await write()
  assert.equal(rejected.status, 419)
  assert.equal(rejected.bodyUsed, false)
  assert.equal(rejected.headers.get('X-Flint-CSRF-Token'), 'panel-after')
  assert.equal(await rejected.text(), 'not dispatched')
  assert.deepEqual(requests, ['panel-before'])
  assert.equal(writes, 0)
  assert.equal(token.content, 'panel-after')
  assert.equal(await (await write()).text(), 'saved')
  assert.deepEqual(requests, ['panel-before', 'panel-after'])
  assert.equal(writes, 1)
})

test('explicit retry snapshots URLSearchParams, headers and method after a pre-handler rejection', async t => {
  browser(t)
  const params = new URLSearchParams([['item', 'one'], ['item', 'two']])
  const headers = new Headers({ 'X-Action': 'save' })
  const options = { method: 'PATCH', headers, body: params, retryOnCsrf: true }
  const requests: string[][] = []
  let writes = 0
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    const sent = new Headers(init.headers)
    requests.push([init.method!, sent.get('X-Action')!, sent.get('X-CSRF-TOKEN')!, String(init.body)])
    if (requests.length === 1) return mismatch()
    writes++
    return new Response('saved')
  })
  const sent = panelFetch('/office/write', options)
  params.set('item', 'different')
  headers.set('X-Action', 'replace')
  options.method = 'DELETE'
  assert.equal(await (await sent).text(), 'saved')
  assert.deepEqual(requests, [
    ['PATCH', 'save', 'panel-before', 'item=one&item=two'],
    ['PATCH', 'save', 'panel-after', 'item=one&item=two'],
  ])
  assert.equal(writes, 1)
})

test('a second same-session rejection returns its own body without a third request', async t => {
  browser(t)
  let writes = 0
  const send = t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    const token = new Headers(init.headers).get('X-CSRF-TOKEN')
    if (token === 'panel-before') return mismatch()
    if (token === 'panel-after') return mismatch('panel-later')
    writes++
    return new Response('saved')
  })
  const response = await panelFetch('/office/write', { method: 'POST', retryOnCsrf: true })
  assert.equal(send.mock.callCount(), 2)
  assert.equal(writes, 0)
  assert.equal(response.status, 419)
  assert.equal(response.headers.get('X-Flint-CSRF-Token'), 'panel-later')
  assert.equal(await response.text(), 'not dispatched')
})

test('native multipart boundaries, file metadata and repeated fields survive an explicit retry', async t => {
  browser(t)
  const data = new FormData()
  data.append('tag', 'A')
  data.append('tag', 'B')
  data.append('file', new Blob(['content'], { type: 'text/plain' }), 'note.txt')
  const seen: [FormDataEntryValue[], string, string, string][] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    assert.equal(new Headers(init.headers).has('Content-Type'), false)
    const request = new Request(url, init)
    assert.match(request.headers.get('Content-Type')!, /^multipart\/form-data; boundary=/)
    const sent = await request.formData()
    const file = sent.get('file')
    assert.ok(file instanceof File)
    seen.push([sent.getAll('tag'), file.name, file.type, await file.text()])
    return seen.length === 1 ? mismatch() : new Response(null, { status: 204 })
  })
  const result = panelFetch('/office/write', { method: 'POST', body: data, retryOnCsrf: true })
  data.delete('file')
  data.set('tag', 'new')
  assert.equal((await result).status, 204)
  const expected = [['A', 'B'], 'note.txt', 'text/plain', 'content']
  assert.deepEqual(seen, [expected, expected])
})

test('binary uploads and downloads retain native bytes and custom response headers', async t => {
  browser(t)
  const bytes = Uint8Array.of(0, 1, 255)
  const body = new Blob([bytes], { type: 'application/octet-stream' })
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    const request = new Request(url, init)
    assert.equal(request.headers.get('Content-Type'), 'application/octet-stream')
    assert.deepEqual(new Uint8Array(await request.arrayBuffer()), bytes)
    return new Response(body, { headers: { 'Content-Disposition': 'attachment; filename=result.bin' } })
  })
  const response = await panelFetch('/office/write', { method: 'POST', body })
  assert.equal(response.bodyUsed, false)
  assert.equal(response.headers.get('Content-Disposition'), 'attachment; filename=result.bin')
  assert.deepEqual(new Uint8Array(await (await response.blob()).arrayBuffer()), bytes)
})

test('a stream exposes its first chunk while the producer is still open', async t => {
  browser(t)
  let producer!: ReadableStreamDefaultController<Uint8Array>
  const body = new ReadableStream<Uint8Array>({ start(controller) { producer = controller } })
  t.mock.method(globalThis, 'fetch', async () => new Response(body, { status: 206 }))
  producer.enqueue(Uint8Array.of(1))
  const first = (async () => {
    const response = await panelFetch('/office/download')
    assert.equal(response.status, 206)
    assert.equal(response.bodyUsed, false)
    const reader = response.body!.getReader()
    assert.deepEqual(await reader.read(), { done: false, value: Uint8Array.of(1) })
    return reader
  })()
  // No wall-clock threshold. A buffered implementation is still waiting for EOF.
  const reader = await Promise.race([first, setImmediate()])
  producer.enqueue(Uint8Array.of(2))
  producer.close()
  assert.ok(reader)
  assert.deepEqual(await reader.read(), { done: false, value: Uint8Array.of(2) })
  assert.equal((await reader.read()).done, true)
})

test('cancelling an open reader reaches the producer without another request', async t => {
  browser(t)
  let stopped: unknown
  const stream = new ReadableStream({
    start(controller) { controller.enqueue(Uint8Array.of(7)) },
    cancel(reason) { stopped = reason },
  })
  const send = t.mock.method(globalThis, 'fetch', async () => new Response(stream))
  const reader = (await panelFetch('/office/download')).body!.getReader()
  assert.deepEqual((await reader.read()).value, Uint8Array.of(7))
  await reader.cancel('enough')
  assert.equal(stopped, 'enough')
  assert.equal(send.mock.callCount(), 1)
})

test('a one-shot upload is neither read ahead nor repeated after a recoverable rejection', async t => {
  const { token } = browser(t)
  let pulls = 0
  const body = new ReadableStream({
    pull(controller) {
      pulls++
      controller.enqueue(Uint8Array.of(7))
      controller.close()
    },
  }, { highWaterMark: 0 })
  const send = t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    assert.equal(init.body, body)
    assert.equal(pulls, 0)
    const request = new Request(url, init)
    assert.deepEqual(new Uint8Array(await request.arrayBuffer()), Uint8Array.of(7))
    return mismatch()
  })
  const response = await panelFetch('/office/write', { method: 'POST', body, retryOnCsrf: true })
  assert.equal(response.status, 419)
  assert.equal(pulls, 1)
  assert.equal(send.mock.callCount(), 1)
  assert.equal(token.content, 'panel-after')
})

const repeat: PanelFetchOptions = { method: 'POST', body: 'change', retryOnCsrf: true }

test('a signal cancels before dispatch and during a write without replaying it', async t => {
  browser(t)
  const controller = new AbortController()
  const send = t.mock.method(globalThis, 'fetch', (_url: string, init: RequestInit) => {
    assert.equal(init.signal, controller.signal)
    return new Promise<Response>((_, reject) => {
      init.signal!.addEventListener('abort', () => reject(init.signal!.reason), { once: true })
    })
  })
  const write = () => panelFetch('/office/write', { ...repeat, signal: controller.signal })
  const pending = write()
  assert.equal(send.mock.callCount(), 1)
  const reason = new Error('left page')
  controller.abort(reason)
  await assert.rejects(pending, error => error === reason && !isPanelFetchError(error))
  await assert.rejects(write(), error => error === reason && !isPanelFetchError(error))
  assert.equal(send.mock.callCount(), 1)
})

test('native AbortError before and after dispatch is never a policy refusal', async t => {
  browser(t)
  const send = t.mock.method(globalThis, 'fetch', (_url: string, init: RequestInit) =>
    new Promise<Response>((_, reject) => init.signal!.addEventListener('abort', () => reject(init.signal!.reason))))
  const controller = new AbortController()
  const write = () => panelFetch('/office/write', { ...repeat, signal: controller.signal })
  const pending = write()
  assert.equal(send.mock.callCount(), 1)
  controller.abort()
  const cancelled = (error: unknown) =>
    error instanceof DOMException && error.name === 'AbortError' && !isPanelFetchError(error)
  await assert.rejects(pending, cancelled)
  await assert.rejects(write(), cancelled)
  assert.equal(send.mock.callCount(), 1)
})

for (const reason of ['abort', 'navigation', 'binding', 'return visit', 'history traversal', 'pagehide']) {
  test('a late rejection after ' + reason + ' cannot update the document, retry, or redirect', async t => {
    const { token, binding, location, redirects } = browser(t)
    const controller = new AbortController()
    const result = Promise.withResolvers<Response>()
    const session = Promise.withResolvers<Response>()
    const replies = [result, session]
    const send = t.mock.method(globalThis, 'fetch', () => replies.shift()?.promise ?? Promise.resolve(Response.json({})))
    const write = () => panelFetch('/office/write', { ...repeat, signal: controller.signal })
    const pending = Promise.all([write(), write()])
    assert.equal(send.mock.callCount(), 2)
    if (reason === 'abort') controller.abort()
    if (reason === 'navigation') location.href = 'https://app.test/office/other'
    if (reason === 'return visit' || reason === 'history traversal') {
      const start = location.href
      for (const address of ['https://app.test/office/other', start]) {
        location.href = address
        if (reason === 'return visit') document.dispatchEvent(new Event('inertia:navigate'))
        else window.dispatchEvent(new Event('popstate'))
      }
    }
    if (reason === 'pagehide') window.dispatchEvent(new Event('pagehide'))
    if (reason === 'binding') binding.content = 'b'.repeat(64)
    result.resolve(mismatch())
    session.resolve(changedSession())
    await pending
    assert.equal(send.mock.callCount(), 2)
    assert.equal(token.content, 'panel-before')
    assert.deepEqual(redirects, [])
  })
}

test('a session change on a panel write returns the denial and directs only this document to login', async t => {
  const { token, redirects } = browser(t)
  const send = t.mock.method(globalThis, 'fetch', async () => changedSession())
  const response = await panelFetch('/office/write', repeat)
  assert.equal(response.status, 401)
  assert.equal(await response.text(), 'session changed')
  assert.equal(send.mock.callCount(), 1)
  assert.equal(token.content, 'panel-before')
  assert.deepEqual(redirects, ['/office/login?return_to=%2Foffice%2Fdashboard%3Ftab%3Dnew'])
})

test('ordinary rejections, server failures and a lost response after a write cannot trigger a retry', async t => {
  const { token } = browser(t)
  let writes = 0
  const replies = [
    new Response('expired', { status: 419 }),
    new Response('unmarked', { status: 419, headers: {
      'X-Flint-CSRF-Recovery': 'same-session', 'X-Flint-CSRF-Token': 'untrusted',
    } }),
    new Response('failed', { status: 503, headers: mismatchHeaders() }),
  ]
  const lost = new TypeError('response lost')
  const send = t.mock.method(globalThis, 'fetch', async () => {
    if (replies.length) return replies.shift()!
    writes++
    throw lost
  })
  for (const status of [419, 419, 503]) {
    const response = await panelFetch('/office/write', repeat)
    assert.equal(response.status, status)
  }
  await assert.rejects(panelFetch('/office/write', repeat), error => error === lost && !isPanelFetchError(error))
  assert.equal(send.mock.callCount(), 4)
  assert.equal(writes, 1)
  assert.equal(token.content, 'panel-before')
})

test('malformed error JSON preserves HTTP status and recovery headers, malformed success remains unconfirmed', async t => {
  browser(t)
  const headers = { 'Content-Type': 'application/json' }
  const send = t.mock.method(globalThis, 'fetch', async () => new Response('{bad', { headers }))
  for (const [status, name, value] of [
    [403, 'X-CSRF-Error', 'token-mismatch'],
    [401, 'X-Flint-CSRF-Recovery', 'session-changed'],
    [419, 'X-Flint-CSRF-Recovery', 'session-changed'],
  ] as const) {
    send.mock.mockImplementationOnce(async () => new Response('{bad', { status, headers: { ...headers, [name]: value } }))
    const { response, data } = await panelRequest('/office/write', { method: 'POST' })
    assert.equal(response.status, status)
    assert.equal(response.headers.get(name), value)
    assert.equal(data, undefined)
  }
  await assert.rejects(panelRequest('/office/write', { method: 'POST' }),
    error => error instanceof TypeError && !isPanelFetchError(error))
  assert.equal(send.mock.callCount(), 4)
})

test('legacy JSON calls retain validation and replay while explicit commands only refresh the token', async t => {
  const { token } = browser(t)
  const requests: string[] = []
  let writes = 0
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    const headers = new Headers(init.headers)
    assert.equal(headers.get('X-Flint-Fetch'), 'panel')
    assert.match(headers.get('Content-Type')!, /^application\/json/)
    assert.equal(init.body, '{"name":"Desk"}')
    requests.push(headers.get('X-CSRF-TOKEN')!)
    if (requests.length === 1) return Response.json({ error: 'expired' }, { status: 419, headers: mismatchHeaders() })
    if (requests.length === 2) return Response.json({}, { status: 419, headers: mismatchHeaders('third') })
    writes++
    return Response.json({ saved: true })
  })
  const body = { name: 'Desk' }
  const rejected = await postPanelCommand('/office/write', body, new AbortController().signal)
  assert.equal(rejected.response.status, 419)
  assert.deepEqual(rejected.data, { error: 'expired' })
  assert.equal(token.content, 'panel-after')
  assert.equal(writes, 0)
  assert.deepEqual(requests, ['panel-before'])
  const saved = await panelRequest('/office/write', { method: 'POST', body })
  assert.equal(saved.response.status, 200)
  assert.deepEqual(saved.data, { saved: true })
  await assert.rejects(panelRequest('/reports/7'), refusal('invalid_target'))
  assert.deepEqual(requests, ['panel-before', 'panel-after', 'third'])
  assert.equal(writes, 1)
})

for (const base of ['/', '/office']) {
  test('legacy JSON reads still receive HTTP refusals under ' + base + ' without widening panelFetch', async t => {
    const { panel } = browser(t, { base, independent: false })
    const send = t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
      assert.equal(new Headers(init.headers).has('X-Flint-Fetch'), false)
      assert.equal(init.redirect, 'error')
      assert.equal(init.credentials, 'same-origin')
      return Response.json({ error: 'denied' }, { status: 403 })
    })
    const url = panel + '/letters'
    await assert.rejects(panelFetch(url), refusal('route_not_enabled'))
    assert.equal(send.mock.callCount(), 0)
    const result = await panelRequest(url)
    assert.equal(result.response.status, 403)
    assert.deepEqual(result.data, { error: 'denied' })
    assert.equal(send.mock.callCount(), 1)
  })
}

test('legacy JSON on a root mount respects host session grants and cannot recover panel credentials', async t => {
  const { token } = browser(t, { base: '/' })
  const credentials: RequestCredentials[] = []
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    const headers = new Headers(init.headers)
    assert.equal(headers.has('X-Flint-Session-Binding'), false)
    assert.equal(headers.has('X-CSRF-Token'), false)
    credentials.push(init.credentials!)
    return Response.json({ result: 'expired' }, { status: 419, headers: mismatchHeaders() })
  })
  for (const url of ['/api', '/public', '/account']) {
    assert.equal((await panelRequest(url, { method: 'POST' })).response.status, 419)
  }
  await assert.rejects(panelRequest('/reports/42'), refusal('conflicting_scope'))
  assert.deepEqual(credentials, ['omit', 'omit', 'same-origin'])
  assert.equal(token.content, 'panel-before')
})

test('POST always uses the operation declared by its caller', async t => {
  browser(t)
  const send = t.mock.method(globalThis, 'fetch', async (_: string, init: RequestInit) => {
    assert.equal(new Headers(init.headers).get('X-Flint-Fetch-Method'), 'POST')
    return new Response(null)
  })
  const form = new FormData()
  form.append('_method', 'DELETE')
  const url = '/office/write'
  for (const options of [{ body: form }, { body: new URLSearchParams('_method=DELETE') },
    { headers: { 'X-HTTP-Method-Override': 'DELETE' } }]) {
    await assert.rejects(panelFetch(url, { method: 'POST', ...options }), refusal('method_override_forbidden'))
  }
  await assert.rejects(panelFetch(url + '?_method=PATCH', { method: 'POST' }), refusal('method_override_forbidden'))
  await assert.rejects(panelFetch(url + '?_method=', { method: 'POST' }), refusal('method_override_forbidden'))
  assert.equal(send.mock.callCount(), 0)
  await panelFetch(url, { method: 'POST', headers: { 'X-Flint-Fetch-Method': 'DELETE' } })
  assert.equal(send.mock.callCount(), 1)
})
