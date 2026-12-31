import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'
import { defaultOptions, type HttpRequest } from 'tus-js-client'

import { createTusUploadController, type TusUploadSession, type UseTusUploadOptions } from '../src/shared/tusController.ts'

const origin = 'https://panel.test'
const endpoint = '/admin/uploads'
const location = origin + endpoint + '/one'
const target = 'draft-1'
const file = new File(['video'], 'clip.mp4', { type: 'video/mp4' })
const created = { kind: 'created', uploadUrl: location, target }
const resumed = { ...created, kind: 'resumed' }

type Reply = { status: number, headers?: Record<string, string> }
type Respond = (method: string, url: string) => Reply | undefined | Promise<Reply | undefined>

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(done => { resolve = done })
  return { promise, resolve }
}

// Keep the real tus-js-client request, fallback and retry sequence.
function transport(t: TestContext, respond?: Respond, saved?: (key: string) => string | undefined) {
  const previousWindow = Object.getOwnPropertyDescriptor(globalThis, 'window')
  Object.defineProperty(globalThis, 'window', { configurable: true, value: { location: { href: origin + '/admin' } } })
  t.after(() => {
    if (previousWindow) Object.defineProperty(globalThis, 'window', previousWindow)
    else Reflect.deleteProperty(globalThis, 'window')
  })
  const requests: string[] = []
  const chunks: Blob[] = []
  const storage = new Map<string, string>()
  t.mock.method(defaultOptions.urlStorage, 'findUploadsByFingerprint', async (key: string) => {
    const uploadUrl = storage.get(key) ?? saved?.(key)
    return uploadUrl ? [{ uploadUrl, urlStorageKey: key }] : []
  })
  t.mock.method(defaultOptions.urlStorage, 'addUpload', async (key: string, upload: { uploadUrl: string }) => {
    storage.set(key, upload.uploadUrl)
    return key
  })
  t.mock.method(defaultOptions.urlStorage, 'removeUpload', async (key: string) => { storage.delete(key) })
  t.mock.method(defaultOptions.fileReader, 'openFile', async (input: File) => ({
    size: input.size,
    slice: async (start: number, end: number) => ({ value: input.slice(start, end), done: start >= input.size }),
    close() {},
  }))
  t.mock.method(defaultOptions.httpStack, 'createRequest', (method: string, url: string): HttpRequest => {
    const headers = new Headers()
    return {
      getMethod: () => method, getURL: () => url, getUnderlyingObject() {},
      getHeader: name => headers.get(name) ?? undefined, setHeader: (name, value) => headers.set(name, value),
      setProgressHandler() {}, abort: async () => {},
      async send(body: Blob | null) {
        requests.push(method + ' ' + new URL(url).pathname)
        if (method === 'PATCH' && body) chunks.push(body)
        const offset = Number(headers.get('Upload-Offset')) + (body?.size ?? 0)
        const reply = await respond?.(method, url) ?? (
          method === 'POST' ? { status: 201, headers: { Location: location } } :
          method === 'HEAD' ? { status: 200, headers: { 'Upload-Length': String(file.size), 'Upload-Offset': '0' } } :
          method === 'PATCH' && !body?.size ? { status: 400 } :
          { status: 204, headers: { 'Upload-Offset': String(offset) } }
        )
        const response = new Headers(reply.headers)
        return {
          getStatus: () => reply.status, getHeader: name => response.get(name) ?? undefined,
          getBody: () => '', getUnderlyingObject() {},
        }
      },
    }
  })
  t.mock.method(globalThis, 'fetch', async (url: string) =>
    Response.json(url.endsWith('/complete') ? { file: { id: 'receipt' } } : { ready: true }))
  return { requests, storage, chunks }
}

for (const mode of ['custom', 'client']) {
  function options(): UseTusUploadOptions {
    return mode === 'custom' ? { endpoint, target } : { client: { endpoint, statusUrl: '/status', chunkSize: 64 }, target }
  }
  const result = mode === 'custom' ? location : 'receipt'

  test(`TUS ${mode}: option getters and callbacks keep their receiver across a run`, async t => {
    let reject = false
    transport(t, method => reject && method === 'POST' ? { status: 400 } : undefined)
    class Client {
      get endpoint() { return endpoint }
      get statusUrl() { return '/status' }
      get chunkSize() { return 64 }
    }
    class Options {
      readonly log: string[] = []
      get endpoint() { return mode === 'custom' ? endpoint : undefined }
      get client() { return mode === 'client' ? new Client() : undefined }
      get target() { return target }
      onSession(session: TusUploadSession) { this.log.push(session.kind, session.target) }
      onComplete(receipt: string) { this.log.push(receipt) }
      onError() { this.log.push('failed') }
    }
    const config = new Options()
    const controller = createTusUploadController(config)
    assert.equal(await controller.start(file), result)
    assert.deepEqual(config.log, ['created', target, result])
    reject = true
    assert.equal(await controller.start(file), null)
    assert.deepEqual(config.log, ['created', target, result, 'failed'])
    controller.dispose()
  })

  test(`TUS ${mode}: missing chunkSize sends the entire file, explicit chunkSize still splits it`, async t => {
    const { chunks } = transport(t)
    const config = options()
    // Plain JavaScript clients can omit this even though TusClient declares it required.
    if (config.client) Reflect.deleteProperty(config.client, 'chunkSize')
    const controller = createTusUploadController(config)
    const receipt = await controller.start(file)
    assert.deepEqual(await Promise.all(chunks.map(chunk => chunk.text())), ['video'])
    assert.equal(receipt, result)
    chunks.length = 0
    if (config.client) config.client.chunkSize = 2
    else config.chunkSize = 2
    assert.equal(await controller.start(file), result)
    assert.deepEqual(await Promise.all(chunks.map(chunk => chunk.text())), ['vi', 'de', 'o'])
    controller.dispose()
  })

  test(`TUS ${mode}: notify before PATCH, independent of observer latency and repeated HEAD`, async t => {
    const events: TusUploadSession[] = []
    const timeline: string[] = []
    let attempts = 0
    const { requests } = transport(t, method => {
      if (method === 'PATCH') {
        timeline.push('PATCH')
        if (++attempts === 1) return { status: 503 }
      }
    })
    const controller = createTusUploadController({
      ...options(), async onSession(session) {
        events.push(session)
        timeline.push('session')
        await new Promise(resolve => setImmediate(resolve))
        timeline.push('observer finished')
      },
    })
    assert.equal(await controller.start(file), result)
    assert.deepEqual(events, [created])
    assert.deepEqual(timeline.slice(0, 2), ['session', 'PATCH'])
    assert.deepEqual(requests.map(line => line.split(' ')[0]), ['POST', 'PATCH', 'HEAD', 'PATCH'])
    controller.dispose()
  })

  test(`TUS ${mode}: resume keeps the original draft and callback, a fresh start uses new options`, async t => {
    const patch = deferred<void>()
    const waiting = deferred<undefined>()
    let blocked = true
    const { requests } = transport(t, (method, url) => {
      if (method === 'PATCH' && blocked) {
        blocked = false
        patch.resolve()
        return waiting.promise
      }
      if (method === 'POST' && url.endsWith('/other')) return { status: 201, headers: { Location: '/other/two' } }
    })
    const first: TusUploadSession[] = []
    const second: TusUploadSession[] = []
    const config = options()
    config.onSession = session => { first.push(session) }
    const controller = createTusUploadController(config)
    const initial = controller.start(file)
    config.target = 'draft-2'
    config.onSession = session => { second.push(session) }
    if (config.client) config.client.endpoint = '/other'
    else config.endpoint = '/other'
    await Promise.race([patch.promise, initial.then(() => assert.fail('upload ended before PATCH'))])
    controller.pause()
    waiting.resolve(undefined)
    assert.equal(await initial, null)
    assert.equal(await controller.resume(), result)
    assert.deepEqual(first, [created, resumed])
    assert.deepEqual(second, [])
    assert.deepEqual(requests.slice(0, 3), ['POST /admin/uploads', 'PATCH /admin/uploads/one', 'HEAD /admin/uploads/one'])
    await controller.start(file)
    assert.deepEqual(second, [{ kind: 'created', uploadUrl: origin + '/other/two', target: 'draft-2' }])
    controller.dispose()
  })

  test(`TUS ${mode}: an expired saved URL reports only the replacement creation`, async t => {
    const { requests } = transport(t, method => method === 'HEAD' ? { status: 410 } : undefined, () => location + '-expired')
    const events: TusUploadSession[] = []
    const controller = createTusUploadController({ ...options(), onSession(session) { events.push(session) } })
    assert.equal(await controller.start(file), result)
    assert.deepEqual(requests, ['HEAD /admin/uploads/one-expired', 'POST /admin/uploads', 'PATCH /admin/uploads/one'])
    assert.deepEqual(events, [created])
    controller.dispose()
  })

  test(`TUS ${mode}: pausing in the callback retains the relative endpoint after navigation`, async t => {
    const { requests } = transport(t)
    window.location.href = origin + '/admin/edit'
    const events: TusUploadSession[] = []
    const config = options()
    if (config.client) config.client.endpoint = 'uploads'
    else config.endpoint = 'uploads'
    const controller = createTusUploadController({
      ...config, onSession(session) {
        events.push(session)
        if (events.length === 1) controller.pause()
      },
    })
    assert.equal(await controller.start(file), null)
    assert.equal(controller.getState().paused, true)
    window.location.href = origin + '/different/edit'
    assert.equal(await controller.resume(), result)
    assert.deepEqual(events, [created, resumed])
    assert.deepEqual(requests, ['POST /admin/uploads', 'HEAD /admin/uploads/one', 'PATCH /admin/uploads/one'])
    controller.dispose()
  })

  test(`TUS ${mode}: a late handler cannot resume a disposed upload, storage survives a new mount`, async t => {
    const { requests, storage } = transport(t)
    const saved = deferred<void>()
    const late = deferred<string | null>()
    const events: TusUploadSession[] = []
    const controller = createTusUploadController({
      ...options(), async onSession(session) {
        events.push(session)
        if (session.kind !== 'created') return
        controller.pause()
        await saved.promise
        late.resolve(await controller.resume())
      },
    })
    assert.equal(await controller.start(file), null)
    controller.dispose()
    saved.resolve()
    assert.equal(await late.promise, null)
    assert.deepEqual(events, [created])
    assert.deepEqual(requests, ['POST /admin/uploads'])
    assert.deepEqual([...storage.values()], [location])
    const next = createTusUploadController({ ...options(), onSession(session) { events.push(session) } })
    assert.equal(await next.start(file), result)
    assert.deepEqual(events, [created, resumed])
    next.dispose()
  })

  test(`TUS ${mode}: retry creating a different session reports its own URL`, async t => {
    const replacement = location + '-new'
    let posts = 0
    transport(t, (method, url) => {
      if (method === 'POST' && posts++ > 0) return { status: 201, headers: { Location: replacement } }
      if (method === 'PATCH' && url === location) return { status: 503 }
      if (method === 'HEAD') return { status: 404 }
    })
    const events: TusUploadSession[] = []
    const controller = createTusUploadController({ ...options(), onSession(session) { events.push(session) } })
    assert.equal(await controller.start(file), mode === 'custom' ? replacement : result)
    assert.deepEqual(events, [created, { ...created, uploadUrl: replacement }])
    controller.dispose()
  })

  test(`TUS ${mode}: ignore delayed creations after pause, cancel, reset, disposal or replacement`, async t => {
    let pending: ReturnType<typeof deferred<Reply>>
    let sent: ReturnType<typeof deferred<void>>
    const { storage } = transport(t, method => {
      if (method !== 'POST') return
      sent.resolve()
      return pending.promise
    })
    for (const action of ['pause', 'cancel', 'reset', 'dispose', 'replace'] as const) {
      storage.clear()
      const events: TusUploadSession[] = []
      const controller = createTusUploadController({ ...options(), onSession(session) { events.push(session) } })
      sent = deferred<void>()
      pending = deferred<Reply>()
      const old = controller.start(file)
      await Promise.race([sent.promise, old.then(() => assert.fail('upload ended before POST'))])
      const delayed = pending
      if (action === 'replace') {
        pending = deferred<Reply>()
        pending.resolve({ status: 201, headers: { Location: location } })
        assert.equal(await controller.start(file), result)
      } else await controller[action]()
      delayed.resolve({ status: 201, headers: { Location: location + '-late' } })
      assert.equal(await old, null)
      await new Promise(resolve => setImmediate(resolve))
      assert.deepEqual(events, action === 'replace' ? [created] : [], action)
      controller.dispose()
    }
  })

  test(`TUS ${mode}: reject unsafe Location even for an empty file without PATCH`, async t => {
    let unsafe = ''
    const { requests } = transport(t, () => ({ status: 201, headers: { Location: unsafe } }))
    const events: TusUploadSession[] = []
    const controller = createTusUploadController({ ...options(), onSession(session) { events.push(session) } })
    const invalid = ['https://other.test/admin/uploads/one', '/admin/uploads-other/one',
      'https://user:pass@panel.test/admin/uploads/one', location + '?token=private', location + '#private', endpoint, endpoint + '/']
    for (unsafe of invalid) {
      assert.equal(await controller.start(new File([], 'empty')), null)
      assert.equal(controller.getState().status?.step, 'failed')
    }
    assert.deepEqual(events, [])
    assert.deepEqual(requests, Array(invalid.length).fill('POST /admin/uploads'))
    controller.dispose()
  })
}

for (const change of ['relative endpoint', 'transport', 'target', 'resumable option']) {
  test(`TUS: cancelling a new start after changing the ${change} preserves the paused draft`, async t => {
    const { requests, storage } = transport(t)
    window.location.href = origin + '/admin/edit'
    const config: UseTusUploadOptions = {
      endpoint: 'uploads',
      onSession() { controller.pause() },
    }
    if (change === 'transport') config.client = { endpoint, statusUrl: '', chunkSize: 64 }
    const controller = createTusUploadController(config)
    assert.equal(await controller.start(file), null)
    assert.equal(controller.getState().paused, true)
    assert.deepEqual([...storage.values()], [location])
    if (change === 'relative endpoint') window.location.href = origin + '/different/edit'
    if (change === 'transport') config.client!.statusUrl = '/status'
    if (change === 'target') config.target = 'draft-2'
    if (change === 'resumable option') config.resumable = false
    const next = controller.start(file)
    await controller.cancel()
    assert.equal(await next, null)
    assert.deepEqual(requests, ['POST /admin/uploads'])
    assert.deepEqual([...storage.values()], [location])
    controller.dispose()
  })
}

test('TUS client: a successful HEAD without a verified legacy prefix is not a resumed session', async t => {
  const { requests } = transport(t, undefined, key => JSON.parse(key)[0] === 'flint-tus' ? location + '-legacy' : undefined)
  const events: TusUploadSession[] = []
  const controller = createTusUploadController({
    client: { endpoint, statusUrl: '/status', chunkSize: 64 }, target,
    onSession(session) { events.push(session) },
  })
  assert.equal(await controller.start(file), 'receipt')
  assert.deepEqual(requests, ['HEAD /admin/uploads/one-legacy', 'POST /admin/uploads', 'PATCH /admin/uploads/one'])
  assert.deepEqual(events, [created])
  controller.dispose()
})

test('TUS observer failures are isolated and never log uploads or application data', async t => {
  const { requests } = transport(t)
  const log = t.mock.method(console, 'error', () => {})
  const error = new Error('private data')
  for (const onSession of [() => { throw error }, async () => { throw error }]) {
    const controller = createTusUploadController({ endpoint, target, onSession })
    assert.equal(await controller.start(file), location)
    controller.dispose()
  }
  assert.deepEqual(requests, ['POST /admin/uploads', 'PATCH /admin/uploads/one', 'POST /admin/uploads', 'PATCH /admin/uploads/one'])
  assert.deepEqual(log.mock.calls.map(call => call.arguments), Array(2).fill(['Flint upload session handler failed.']))
})
