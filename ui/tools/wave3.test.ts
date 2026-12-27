import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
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

test('Wave 3: React and Vue monitor renderers expose expandable cell.history attempt log', () => {
  const reactMonitor = readFileSync(new URL('../src/react/MonitorPage.tsx', import.meta.url), 'utf8')
  const vueCell = readFileSync(new URL('../src/vue/MonitorCell.vue', import.meta.url), 'utf8')
  const ruLocale = readFileSync(new URL('../src/shared/locales/ru.ts', import.meta.url), 'utf8')
  for (const snippet of ['flint-monitor-history', 'cell.history', 'Attempt history', 'item.failedAt', 'item.error']) {
    assert.ok(reactMonitor.includes(snippet), `React MonitorPage missing ${snippet}`)
    assert.ok(vueCell.includes(snippet), `Vue MonitorCell missing ${snippet}`)
  }
  assert.ok(ruLocale.includes("'Attempt history': 'История попыток'"), 'Russian locale missing Attempt history translation')
})
