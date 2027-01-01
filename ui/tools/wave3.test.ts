import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test, { type TestContext } from 'node:test'
import { defaultOptions, type HttpRequest } from 'tus-js-client'

import { isGridInteractiveTarget } from '../src/datagrid/contract.ts'
import { dashboardCards, type Widget } from '../src/shared/dashboard.ts'
import { appendRetryNonce, resolveMediaKind } from '../src/shared/mediaPreview.ts'
import { createTusUploadController } from '../src/shared/tusController.ts'

test('Wave 3: datagrid interactive target guard ignores buttons/links/inputs inside rows', () => {
  const rowEl = { tagName: 'TR' } as unknown as HTMLElement
  const button = { closest: (sel: string) => (sel.includes('button') ? { tagName: 'BUTTON' } : null) } as unknown as Element
  const plainCell = { closest: () => null } as unknown as Element
  const selfRow = { closest: () => rowEl } as unknown as Element

  assert.equal(isGridInteractiveTarget(button, rowEl), true)
  assert.equal(isGridInteractiveTarget(plainCell, rowEl), false)
  assert.equal(isGridInteractiveTarget(selfRow, rowEl), false)
  assert.equal(isGridInteractiveTarget(null, rowEl), false)
})

test('Wave 3: MediaPreview resolves image, audio, video, pdf, and retry nonce', () => {
  assert.equal(resolveMediaKind({ mime: 'image/webp' }), 'image')
  assert.equal(resolveMediaKind({ mime: 'image/svg+xml' }), 'unknown')
  assert.equal(resolveMediaKind({ mime: 'audio/mpeg' }), 'audio')
  assert.equal(resolveMediaKind({ mime: 'video/mp4' }), 'video')
  assert.equal(resolveMediaKind({ mime: 'application/pdf' }), 'pdf')
  assert.equal(resolveMediaKind({ src: '/files/manual.pdf?download=1' }), 'pdf')
  assert.equal(resolveMediaKind({ kind: 'audio', src: '/files/opaque' }), 'audio')
  assert.equal(appendRetryNonce('/files/1', 2), '/files/1?_retry=2')
  assert.equal(appendRetryNonce('/files/1?sig=abc', 3), '/files/1?sig=abc&_retry=3')
})

test('Wave 3: dashboardCards supports table widget kind', () => {
  const widget: Widget = {
    key: 'recent_runs',
    title: 'Recent runs',
    kind: 'table',
    span: 6,
    table: {
      columns: [{ key: 'job', label: 'Job' }, { key: 'status', label: 'Status', align: 'right' }],
      rows: [{ job: { text: 'Sync' }, status: { text: 'OK', tone: 'success' } }],
    },
  }
  const cards = dashboardCards([widget], { order: ['recent_runs'], hidden: [] }, 'en')
  assert.equal(cards.length, 1)
  assert.equal(cards[0]!.widget.kind, 'table')
  assert.equal(cards[0]!.widget.table?.rows.length, 1)
})

test('Wave 3: tusController exposes pause/resume/cancel/reset lifecycle cleanly', async () => {
  const controller = createTusUploadController({ endpoint: '/uploads' })
  assert.equal(controller.getState().uploading, false)
  assert.equal(controller.getState().paused, false)
  assert.equal(await controller.resume(), null)
  await controller.cancel()
  controller.reset()
  controller.dispose()
  assert.equal(controller.getState().receipt, null)
})

test('Wave 3: tusController ignores superseded upload abort when switching from File A to File B', async () => {
  const prevWindow = (globalThis as { window?: unknown }).window
  const prevDocument = (globalThis as { document?: unknown }).document
  ;(globalThis as { window?: unknown }).window = { location: { href: 'https://panel.example.test/admin/lessons' } }
  ;(globalThis as { document?: unknown }).document = { cookie: '' }
  try {
    let releaseA!: () => void
    let releaseB!: () => void
    const fileA = {
      name: 'recording-a.mp4',
      size: 1024,
      type: 'video/mp4',
      slice: () => ({ arrayBuffer: () => new Promise<ArrayBuffer>(resolve => { releaseA = () => resolve(new ArrayBuffer(8)) }) }),
    } as unknown as File
    const fileB = {
      name: 'recording-b.mp4',
      size: 2048,
      type: 'video/mp4',
      slice: () => ({ arrayBuffer: () => new Promise<ArrayBuffer>(resolve => { releaseB = () => resolve(new ArrayBuffer(8)) }) }),
    } as unknown as File

    const controller = createTusUploadController({ endpoint: '/uploads/tus', resumable: false })
    const promiseA = controller.start(fileA)
    await new Promise(resolve => setTimeout(resolve, 0))
    assert.equal(controller.getState().uploading, true)
    assert.equal(controller.getState().status?.name, 'recording-a.mp4')

    // Switch immediately to File B while File A is still hashing/reading.
    const promiseB = controller.start(fileB)
    // Release File A so its superseded catch/finally block settles while File B is running.
    releaseA()
    assert.equal(await promiseA, null)

    // File B MUST still report uploading=true and pause() MUST work on File B.
    assert.equal(controller.getState().uploading, true)
    assert.equal(controller.getState().status?.name, 'recording-b.mp4')

    controller.pause()
    assert.equal(controller.getState().uploading, false)
    assert.equal(controller.getState().paused, true)

    releaseB()
    assert.equal(await promiseB, null)
    assert.equal(controller.getState().paused, true)
    controller.dispose()
  } finally {
    ;(globalThis as { window?: unknown }).window = prevWindow
    ;(globalThis as { document?: unknown }).document = prevDocument
  }
})

test('Wave 3: tusController delivers watchMediaProcessing updates after start() resolves and aborts watcher on cancel/reset', async t => {
  const origin = 'https://panel.example.test'
  const endpoint = '/admin/media/tus'
  const statusUrl = '/admin/media/tus-status'
  const file = new File(['video bytes'], 'clip.mp4', { type: 'video/mp4' })
  Object.defineProperty(globalThis, 'window', { configurable: true, value: { location: { href: origin + '/admin/lessons' } } })
  t.after(() => {
    Reflect.deleteProperty(globalThis, 'window')
  })

  t.mock.method(defaultOptions.urlStorage, 'findUploadsByFingerprint', async () => [])
  t.mock.method(defaultOptions.urlStorage, 'addUpload', async () => 'k1')
  t.mock.method(defaultOptions.urlStorage, 'removeUpload', async () => {})
  t.mock.method(defaultOptions.fileReader, 'openFile', async () => ({
    size: file.size,
    slice: async (start: number, end: number) => ({ value: await file.slice(start, end).arrayBuffer(), done: start >= file.size }),
    close() {},
  }))
  t.mock.method(defaultOptions.httpStack, 'createRequest', (method: string, url: string): HttpRequest => {
    const headers = new Headers()
    return {
      getMethod: () => method, getURL: () => url,
      setHeader: (name, value) => headers.set(name, value), getHeader: name => headers.get(name) ?? undefined,
      setProgressHandler() {}, abort: async () => {}, getUnderlyingObject() {},
      async send() {
        const reply = new Headers()
        if (method === 'POST') {
          reply.set('Location', origin + endpoint + '/rec1')
          return { getStatus: () => 201, getHeader: name => reply.get(name) ?? undefined, getBody: () => '', getUnderlyingObject() {} }
        }
        reply.set('Upload-Offset', String(file.size))
        return { getStatus: () => 204, getHeader: name => reply.get(name) ?? undefined, getBody: () => '', getUnderlyingObject() {} }
      },
    }
  })

  let statusCalls = 0
  let watchSignal: AbortSignal | undefined
  let releasePendingPoll!: () => void
  t.mock.method(globalThis, 'fetch', async (input: string, init?: RequestInit) => {
    const pathname = new URL(input, origin).pathname
    if (pathname === `${endpoint}/rec1/complete`) {
      return Response.json({ file: { id: 'rec1' } })
    }
    if (pathname === statusUrl) {
      statusCalls++
      if (statusCalls === 1) {
        return Response.json({ ready: true })
      }
      // Subsequent calls come from watchMediaProcessing after start() has returned.
      watchSignal = init?.signal ?? undefined
      if (statusCalls === 2) {
        return Response.json({ processing: 'pending' })
      }
      await new Promise<void>(resolve => {
        releasePendingPoll = resolve
        init?.signal?.addEventListener('abort', () => resolve(), { once: true })
      })
      return Response.json({ processing: 'ready' })
    }
    return new Response(null, { status: 404 })
  })

  const observed: Array<string | undefined> = []
  const controller = createTusUploadController({
    client: { endpoint, statusUrl, chunkSize: 1024 },
  })
  controller.subscribe(() => {
    observed.push(controller.getState().status?.processing?.state)
  })

  const receipt = await controller.start(file, { processing: true })
  assert.equal(receipt, 'rec1')

  // Allow watchMediaProcessing to emit the initial 'pending' state AFTER start() settled.
  await new Promise(resolve => setTimeout(resolve, 25))
  assert.equal(controller.getState().status?.processing?.state, 'pending')
  assert.ok(observed.includes('pending'), 'processing updates must not be dropped after start() returns')
  assert.ok(watchSignal && !watchSignal.aborted, 'watcher signal must stay live while watching')

  // Resetting or cancelling must abort the background media watcher so it does not leak.
  controller.reset()
  assert.equal(watchSignal?.aborted, true, 'reset() must abort active watchMediaProcessing signal')
  releasePendingPoll?.()
  controller.dispose()
})

test('Wave 3: React and Vue SDK entrypoints export useTusUpload and MediaPreview', () => {
  const reactIndex = readFileSync(new URL('../src/react/index.tsx', import.meta.url), 'utf8')
  const vueIndex = readFileSync(new URL('../src/vue/index.ts', import.meta.url), 'utf8')
  for (const symbol of ['MediaPreview', 'useTusUpload']) {
    assert.ok(reactIndex.includes(symbol), `React SDK missing export ${symbol}`)
    assert.ok(vueIndex.includes(symbol), `Vue SDK missing export ${symbol}`)
  }
})

function uploadDocument(t: TestContext, origin: string) {
  const binding = 'b'.repeat(64)
  let marker: string | null = null
  Object.defineProperty(globalThis, 'window', { configurable: true, value: {
    location: { href: origin + '/admin/lessons' },
    sessionStorage: { getItem: (key: string) => key === 'flint:history-session:/admin/' ? binding : null },
    localStorage: { getItem: () => marker, setItem: (_key: string, value: string) => { marker = value } },
  } })
  Object.defineProperty(globalThis, 'document', { configurable: true, value: {
    querySelector: (key: string) => key.includes('flint-base-path') ? { content: '/admin' } :
      key.includes('flint-session-binding') ? { content: binding } : null,
  } })
  t.after(() => {
    Reflect.deleteProperty(globalThis, 'window')
    Reflect.deleteProperty(globalThis, 'document')
  })
}

test('Wave 3: delayed cancel() of Upload A never aborts or clears newly started Upload B (different file)', async t => {
  const origin = 'https://panel.example.test'
  const endpoint = '/uploads/tus'
  const fileA = new File(['payload-a'], 'file-a.mp4', { type: 'video/mp4' })
  const fileB = new File(['payload-b-longer'], 'file-b.mp4', { type: 'video/mp4' })

  uploadDocument(t, origin)

  const storage = new Map<string, { fingerprint: string; uploadUrl: string; urlStorageKey: string }>()
  let seq = 0
  t.mock.method(defaultOptions.urlStorage, 'findUploadsByFingerprint', async (fp: string) => {
    return [...storage.values()].filter(entry => entry.fingerprint === fp)
  })
  t.mock.method(defaultOptions.urlStorage, 'addUpload', async (fp: string, upload: { uploadUrl: string }) => {
    const key = `k-${++seq}`
    storage.set(key, { fingerprint: fp, uploadUrl: upload.uploadUrl, urlStorageKey: key })
    return key
  })
  t.mock.method(defaultOptions.urlStorage, 'removeUpload', async (key: string) => {
    storage.delete(key)
  })
  t.mock.method(defaultOptions.fileReader, 'openFile', async (input: File) => ({
    size: input.size,
    slice: async (start: number, end: number) => ({ value: await input.slice(start, end).arrayBuffer(), done: start >= input.size }),
    close() {},
  }))

  let postCount = 0
  let releasePatchA!: () => void
  let releaseDeleteA!: () => void
  let releasePatchB!: () => void
  let patchAReady!: () => void
  let deleteAStarted!: () => void
  let patchBReady!: () => void
  const patchAPromise = new Promise<void>(resolve => { patchAReady = resolve })
  const deleteAPromise = new Promise<void>(resolve => { deleteAStarted = resolve })
  const patchBPromise = new Promise<void>(resolve => { patchBReady = resolve })
  const abortedUrls: string[] = []

  t.mock.method(defaultOptions.httpStack, 'createRequest', (method: string, url: string): HttpRequest => {
    const headers = new Headers()
    let abortReject: ((err: Error) => void) | null = null
    return {
      getMethod: () => method, getURL: () => url,
      setHeader: (name, value) => headers.set(name, value), getHeader: name => headers.get(name) ?? undefined,
      setProgressHandler() {},
      abort: async () => {
        abortedUrls.push(`${method}:${url}`)
        abortReject?.(new Error('aborted'))
      },
      getUnderlyingObject() {},
      async send() {
        const reply = new Headers()
        if (method === 'POST') {
          const id = ++postCount === 1 ? 'upload-a' : 'upload-b'
          reply.set('Location', `${origin}${endpoint}/${id}`)
          return { getStatus: () => 201, getHeader: name => reply.get(name) ?? undefined, getBody: () => '', getUnderlyingObject() {} }
        }
        if (method === 'DELETE' && url.endsWith('/upload-a')) {
          deleteAStarted()
          await new Promise<void>(resolve => { releaseDeleteA = resolve })
          return { getStatus: () => 204, getHeader: () => undefined, getBody: () => '', getUnderlyingObject() {} }
        }
        if (method === 'PATCH' && url.endsWith('/upload-a')) {
          patchAReady()
          await new Promise<void>((resolve, reject) => { releasePatchA = resolve; abortReject = reject })
          reply.set('Upload-Offset', String(fileA.size))
          return { getStatus: () => 204, getHeader: name => reply.get(name) ?? undefined, getBody: () => '', getUnderlyingObject() {} }
        }
        if (method === 'PATCH' && url.endsWith('/upload-b')) {
          patchBReady()
          await new Promise<void>((resolve, reject) => { releasePatchB = resolve; abortReject = reject })
          reply.set('Upload-Offset', String(fileB.size))
          return { getStatus: () => 204, getHeader: name => reply.get(name) ?? undefined, getBody: () => '', getUnderlyingObject() {} }
        }
        return { getStatus: () => 404, getHeader: () => undefined, getBody: () => '', getUnderlyingObject() {} }
      },
    }
  })

  const controller = createTusUploadController({ endpoint })
  const promiseA = controller.start(fileA)
  await patchAPromise

  // Begin cancelling A; its DELETE (abort(true)) stays pending.
  const cancelPromise = controller.cancel()
  await deleteAPromise
  assert.equal(controller.getState().uploading, false)
  assert.equal(controller.getState().status, null)

  // Start B while A's abort(true) is still in flight.
  const promiseB = controller.start(fileB)
  await patchBPromise
  assert.equal(controller.getState().uploading, true)
  assert.equal(controller.getState().status?.name, 'file-b.mp4')

  // Now finish A's delayed abort(true) and settle cancel().
  releaseDeleteA()
  releasePatchA?.()
  await cancelPromise
  assert.equal(await promiseA, null)

  // B MUST still be uploading, must never have been aborted, and must finish with upload-b receipt.
  assert.equal(controller.getState().uploading, true)
  assert.equal(controller.getState().status?.name, 'file-b.mp4')
  assert.equal(abortedUrls.some(entry => entry.includes('/upload-b')), false, `Upload B was unexpectedly aborted: ${abortedUrls.join(', ')}`)

  releasePatchB()
  const receiptB = await promiseB
  assert.equal(receiptB, `${origin}${endpoint}/upload-b`)
  assert.equal(controller.getState().uploading, false)
  assert.equal(controller.getState().receipt, `${origin}${endpoint}/upload-b`)
  controller.dispose()
})

for (const scenario of ['active', 'paused', 'resuming', 'failed', 'remounted']) {
  test(`Wave 3: delayed cancel() preserves a new upload of the same file (${scenario})`, async t => {
    const origin = 'https://panel.example.test'
    const endpoint = '/uploads/tus'
    const sameFile = new File(['identical-bytes'], 'same.mp4', { type: 'video/mp4' })

    uploadDocument(t, origin)

    const storage = new Map<string, { fingerprint: string; uploadUrl: string; urlStorageKey: string }>()
    let seq = 0
    let releaseStorageLookupA!: () => void
    let storageLookupAStarted!: () => void
    const storageLookupAPromise = new Promise<void>(resolve => { storageLookupAStarted = resolve })
    let findCalls = 0

    t.mock.method(defaultOptions.urlStorage, 'findUploadsByFingerprint', async (fp: string) => {
      findCalls++
      // Call 1: Upload A initial lookup. Call 2: Upload B initial lookup. Call 3: cancel() delayed cleanup lookup.
      if (findCalls === 3) {
        storageLookupAStarted()
        await new Promise<void>(resolve => { releaseStorageLookupA = resolve })
      }
      return [...storage.values()].filter(entry => entry.fingerprint === fp)
    })
    t.mock.method(defaultOptions.urlStorage, 'addUpload', async (fp: string, upload: { uploadUrl: string }) => {
      const key = `k-${++seq}`
      storage.set(key, { fingerprint: fp, uploadUrl: upload.uploadUrl, urlStorageKey: key })
      return key
    })
    const removedKeys: string[] = []
    t.mock.method(defaultOptions.urlStorage, 'removeUpload', async (key: string) => {
      removedKeys.push(key)
      storage.delete(key)
    })
    t.mock.method(defaultOptions.fileReader, 'openFile', async (input: File) => ({
      size: input.size,
      slice: async (start: number, end: number) => ({ value: await input.slice(start, end).arrayBuffer(), done: start >= input.size }),
      close() {},
    }))

    let postCount = 0
    const resumedUrls: string[] = []
    let releaseDeleteA!: () => void
    let releasePatchB!: () => void
    let patchAReady!: () => void
    let deleteAStarted!: () => void
    let patchBReady!: () => void
    const patchAPromise = new Promise<void>(resolve => { patchAReady = resolve })
    const deleteAPromise = new Promise<void>(resolve => { deleteAStarted = resolve })
    const patchBPromise = new Promise<void>(resolve => { patchBReady = resolve })

    t.mock.method(defaultOptions.httpStack, 'createRequest', (method: string, url: string): HttpRequest => {
      const headers = new Headers()
      let abortReject: ((err: Error) => void) | null = null
      return {
        getMethod: () => method, getURL: () => url,
        setHeader: (name, value) => headers.set(name, value), getHeader: name => headers.get(name) ?? undefined,
        setProgressHandler() {},
        abort: async () => { abortReject?.(new Error('aborted')) },
        getUnderlyingObject() {},
        async send() {
          const reply = new Headers()
          if (method === 'POST') {
            const id = ++postCount === 1 ? 'same-a' : 'same-b'
            reply.set('Location', `${origin}${endpoint}/${id}`)
            return { getStatus: () => 201, getHeader: name => reply.get(name) ?? undefined, getBody: () => '', getUnderlyingObject() {} }
          }
          if (method === 'DELETE' && url.endsWith('/same-a')) {
            deleteAStarted()
            await new Promise<void>(resolve => { releaseDeleteA = resolve })
            return { getStatus: () => 204, getHeader: () => undefined, getBody: () => '', getUnderlyingObject() {} }
          }
          if (method === 'HEAD' && url.endsWith('/same-a')) {
            // The server can still see A while DELETE is pending.
            resumedUrls.push(url)
            reply.set('Upload-Offset', '0')
            reply.set('Upload-Length', String(sameFile.size))
            return { getStatus: () => 200, getHeader: name => reply.get(name) ?? undefined, getBody: () => '', getUnderlyingObject() {} }
          }
          if (method === 'PATCH' && url.endsWith('/same-a')) {
            if (resumedUrls.length) {
              return { getStatus: () => 404, getHeader: () => undefined, getBody: () => '', getUnderlyingObject() {} }
            }
            patchAReady()
            if (scenario === 'failed') {
              return { getStatus: () => 403, getHeader: () => undefined, getBody: () => '', getUnderlyingObject() {} }
            }
            await new Promise<void>((_resolve, reject) => { abortReject = reject })
            return { getStatus: () => 204, getHeader: () => undefined, getBody: () => '', getUnderlyingObject() {} }
          }
          if (method === 'PATCH' && url.endsWith('/same-b')) {
            patchBReady()
            await new Promise<void>((resolve, reject) => { releasePatchB = resolve; abortReject = reject })
            reply.set('Upload-Offset', String(sameFile.size))
            return { getStatus: () => 204, getHeader: name => reply.get(name) ?? undefined, getBody: () => '', getUnderlyingObject() {} }
          }
          return { getStatus: () => 404, getHeader: () => undefined, getBody: () => '', getUnderlyingObject() {} }
        },
      }
    })

    let sessionA!: AbortSignal
    const controller = createTusUploadController({ endpoint, onSession(_, signal) {
      if (sessionA) return
      sessionA = signal!
      if (scenario === 'failed') sessionA.addEventListener('abort', controller.reset, { once: true })
    } })
    const promiseA = controller.start(sameFile)
    await patchAPromise

    if (scenario === 'failed') {
      assert.equal(await promiseA, null)
      assert.equal(controller.getState().status?.step, 'failed')
    }
    if (scenario === 'paused' || scenario === 'resuming') {
      controller.pause()
      assert.equal(await promiseA, null)
      assert.equal(controller.getState().paused, true)
    }
    const resumed = scenario === 'resuming' ? controller.resume() : null
    const cancelPromise = controller.cancel()
    assert.equal(sessionA.aborted, true, 'cancel must retire the session without waiting for DELETE')
    await Promise.race([deleteAPromise, cancelPromise])
    assert.equal(typeof releaseDeleteA, 'function', 'cancel must terminate the previous upload')
    if (resumed) assert.equal(await resumed, null)

    // Re-select the exact same file while A is still cancelling.
    const next = scenario === 'remounted' ? createTusUploadController({ endpoint }) : controller
    if (next !== controller) controller.dispose()
    const promiseB = next.start(sameFile)
    await Promise.race([patchBPromise, promiseB])
    assert.deepEqual(resumedUrls, [], 'must not resume a URL being deleted')
    assert.equal(postCount, 2)

    // Release A's DELETE so A enters delayed fingerprint cleanup while B's entry is live in urlStorage.
    releaseDeleteA()
    await storageLookupAPromise
    releaseStorageLookupA()
    await cancelPromise
    assert.equal(await promiseA, null)

    // B's storage entry MUST still exist while B is uploading, while A's stale entry was cleaned up.
    const remainingUrls = [...storage.values()].map(item => item.uploadUrl)
    assert.deepEqual(remainingUrls, [`${origin}${endpoint}/same-b`])
    assert.equal(next.getState().uploading, true)

    releasePatchB()
    const receiptB = await promiseB
    assert.equal(receiptB, `${origin}${endpoint}/same-b`)
    assert.ok(removedKeys.length >= 1)
    next.dispose()
  })
}
