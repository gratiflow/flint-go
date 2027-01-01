import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test, { type TestContext } from 'node:test'
import { runInNewContext } from 'node:vm'
import { act, createElement, StrictMode, useLayoutEffect } from 'react'
import { createRoot } from 'react-dom/client'
import { defaultOptions, type HttpRequest } from 'tus-js-client'
import { effectScope, ref, watch } from 'vue'

import { materialLabels, materialUpload, type Attachment } from '../../examples/starter/web/testdata/consumer/trainingSchedule.ts'
import { createTusUploadController, type TusUploadSession, type UseTusUploadOptions } from '../src/shared/tusController.ts'
import { uploadFingerprint, uploadTusWithStatus, watchMediaProcessing } from '../src/shared/tusUpload.ts'
import { useTusUpload } from '../src/vue/useTusUpload.ts'
import { useTusUpload as useReactTusUpload } from '../src/react/useTusUpload.ts'
import { createEditor } from '../src/shared/editor.ts'
import { canSaveGallery, createGalleryDraftEditor, createGalleryEditor } from '../src/shared/galleryEditor.ts'
import { trackHistoryCorrection } from '../src/shared/renderedPage.ts'
import { videoAttachmentPicker } from '../src/shared/richTextVideoPicker.ts'
import { richTextVideoActions, uploadRichTextMedia } from '../src/shared/richTextUpload.ts'
import type { FormProps, GalleryState } from '../src/shared/contracts.ts'

const origin = 'https://panel.test'
const endpoint = '/admin/uploads'
const location = origin + endpoint + '/one'
const target = 'draft-1'
const file = new File(['video'], 'clip.mp4', { type: 'video/mp4' })
const created = { kind: 'created', uploadUrl: location, target }
const resumed = { ...created, kind: 'resumed' }

type Reply = { status: number, headers?: Record<string, string>, body?: string }
type Respond = (method: string, url: string, headers: Headers) => Reply | undefined | Promise<Reply | undefined>

function assertUploadError(error: Error, message: string) {
  assert.ok(error instanceof Error)
  assert.equal(error.message, message)
  assert.doesNotMatch(error.stack ?? '', /panel\.test|private-/)
  for (const key of ['originalRequest', 'originalResponse', 'causingError', 'cause']) assert.equal(key in error, false)
}

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(done => { resolve = done })
  return { promise, resolve }
}

// Keep the real tus-js-client request, fallback and retry sequence.
function transport(t: TestContext, respond?: Respond, saved?: (key: string) => string | undefined) {
  const binding = 'b'.repeat(64)
  const meta = new Map([['flint-base-path', '/admin'], ['flint-session-binding', binding], ['csrf-token', 'private-csrf']])
  const tab = new Map([['flint:history-session:/admin/', binding]])
  const local = new Map<string, string>()
  const localStorage = {
    get length() { return local.size },
    getItem: (key: string) => local.get(key) ?? null,
    setItem: (key: string, value: string) => local.set(key, value),
    removeItem: (key: string) => local.delete(key),
    key: (i: number) => [...local.keys()][i] ?? null,
  }
  const browser = Object.assign(new EventTarget(), {
    location: { href: origin + '/admin' }, localStorage,
    sessionStorage: { getItem: (key: string) => tab.get(key) ?? null },
  })
  function pageDocument(tags: Map<string, string>) {
    return { querySelector(selector: string) {
      const content = tags.get(selector.split('"')[1]!)
      return content === undefined ? null : { content }
    } }
  }
  const document = Object.assign(new EventTarget(), pageDocument(meta))
  for (const [name, value] of Object.entries({ window: browser, document, localStorage })) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, name)
    Object.defineProperty(globalThis, name, { configurable: true, value })
    t.after(() => {
      if (previous) Object.defineProperty(globalThis, name, previous)
      else Reflect.deleteProperty(globalThis, name)
    })
  }
  const requests: string[] = []
  const aborted: string[] = []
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
      setProgressHandler() {}, abort: async () => { aborted.push(method) },
      async send(body: Blob | null) {
        requests.push(method + ' ' + new URL(url).pathname)
        if (method === 'PATCH' && body) chunks.push(body)
        const offset = Number(headers.get('Upload-Offset')) + (body?.size ?? 0)
        const reply = await respond?.(method, url, headers) ?? (
          method === 'POST' ? { status: 201, headers: { Location: location } } :
          method === 'HEAD' ? { status: 200, headers: { 'Upload-Length': String(file.size), 'Upload-Offset': '0' } } :
          method === 'PATCH' && !body?.size ? { status: 400 } :
          { status: 204, headers: { 'Upload-Offset': String(offset) } }
        )
        const response = new Headers(reply.headers)
        return {
          getStatus: () => reply.status, getHeader: name => response.get(name) ?? undefined,
          getBody: () => reply.body ?? '', getUnderlyingObject() {},
        }
      },
    }
  })
  const fetchStatus = t.mock.method(globalThis, 'fetch', async (url: string) =>
    Response.json(url.endsWith('/complete') ? { file: { id: 'receipt' } } : { ready: true }))
  async function webStorage() {
    // Node's default adapter is a no-op. Use the actual browser adapter with
    // a disposable Storage so keys, serialization and expiry are exercised.
    const { WebStorageUrlStorage } = await import('tus-js-client/lib.es5/browser/urlStorage.js')
    const store = new WebStorageUrlStorage()
    for (const method of ['findUploadsByFingerprint', 'addUpload', 'removeUpload'] as const) {
      t.mock.method(defaultOptions.urlStorage, method, store[method].bind(store))
    }
  }
  async function reload(otherTab?: Map<string, string>, resumeDigest?: Promise<void>) {
    const base = meta.get('flint-base-path')!
    const script = meta.has('flint-session-binding') ?
      { src: origin + base.replace(/\/$/, '') + '/csrf-native.js', hasAttribute: () => false } : null
    const data = otherTab ? new Map<string, string>() : tab
    const sessionStorage = {
      getItem: (key: string) => data.get(key) ?? null,
      setItem: (key: string, value: string) => data.set(key, value),
      removeItem: (key: string) => data.delete(key),
      get length() { return data.size },
      key: (i: number) => [...data.keys()][i] ?? null,
    }
    const done = deferred<void>()
    let hashing = false
    const subtle = { async digest(algorithm: string, bytes: Uint8Array) {
      hashing = true
      const result = await crypto.subtle.digest(algorithm, bytes)
      if (resumeDigest) await resumeDigest
      setImmediate(done.resolve)
      return result
    } }
    const key = 'flint:tus-session:' + encodeURIComponent(base.replace(/\/$/, '') + '/')
    const oldValue = localStorage.getItem(key)
    runInNewContext(readFileSync(new URL('../src/native/session-history.js', import.meta.url), 'utf8'), {
      document: { ...pageDocument(otherTab ?? meta), currentScript: script },
      window: otherTab ? Object.assign(new EventTarget(), { location: browser.location }) : browser,
      URL, sessionStorage, localStorage, crypto: { subtle, getRandomValues: crypto.getRandomValues.bind(crypto) }, TextEncoder,
    })
    if (hashing) await done.promise
    const newValue = localStorage.getItem(key)
    if (otherTab && oldValue !== newValue) {
      browser.dispatchEvent(Object.assign(new Event('storage'), { key, oldValue, newValue }))
    }
  }
  async function visitOtherTab(sameLogin = false) {
    const key = meta.has('flint-session-binding') ? 'flint-session-binding' : 'csrf-token'
    const other = new Map(meta)
    if (!sameLogin) other.set(key, 'c'.repeat(64))
    await reload(other)
  }
  return { requests, aborted, storage, chunks, fetchStatus, meta, tab, local, browser, webStorage, reload, visitOtherTab }
}

for (const mode of ['unbound host', 'memory only', 'missing tab storage']) {
  test(`TUS: the first login marker retires paused ${mode} work in another tab`, async t => {
    const { meta, tab, visitOtherTab, requests, storage } = transport(t)
    if (mode === 'unbound host') meta.delete('flint-session-binding')
    if (mode === 'missing tab storage') tab.clear()
    const controller = createTusUploadController({ endpoint, target, resumable: mode !== 'memory only',
      onSession() { controller.pause() },
    })
    t.after(controller.dispose)
    await controller.start(file)
    assert.ok(controller.getState().paused)
    assert.equal(storage.size, 0)
    await visitOtherTab(true)
    assert.ok(controller.getState().paused)
    await visitOtherTab()
    assert.equal(controller.getState().status, null)
    assert.equal(await controller.resume(), null)
    assert.deepEqual(requests, ['POST /admin/uploads'])
  })
}

function limitStorage(t: TestContext, storage: Pick<Storage, 'getItem' | 'setItem'>, allowGrowth = false) {
  const set = storage.setItem
  t.mock.method(storage, 'setItem', (key: string, value: string) => {
    const old = storage.getItem(key)
    if (old === null || (!allowGrowth && value.length > old.length)) throw new DOMException('Full', 'QuotaExceededError')
    return set(key, value)
  })
}

for (const auth of ['panel', 'host']) {
  test(`TUS ${auth}: a full store still retires the previous login`, async t => {
    const { meta, browser, requests, reload } = transport(t)
    if (auth === 'host') meta.delete('flint-session-binding')
    await reload()
    const config = { endpoint, target, ownerScope: 'author' }
    const old = createTusUploadController({ ...config, onSession() { old.pause() } })
    t.after(old.dispose)
    await old.start(file)
    assert.ok(old.getState().paused)
    limitStorage(t, browser.localStorage)
    const key = auth === 'host' ? 'csrf-token' : 'flint-session-binding'
    const next = new Map(meta).set(key, 'c'.repeat(64))
    await reload(next)
    assert.equal(old.getState().status, null)
    assert.deepEqual(requests, ['POST /admin/uploads'])
  })

  test(`TUS ${auth}: a standalone SDK transfer survives its own login at capacity`, async t => {
    const { meta, requests, browser, reload, webStorage } = transport(t)
    if (auth === 'host') meta.delete('flint-session-binding')
    await webStorage()
    const current = createTusUploadController({ endpoint, target, ownerScope: 'author',
      onSession(session) { if (session.kind === 'created') current.pause() },
    })
    t.after(current.dispose)
    await current.start(file)
    assert.ok(current.getState().paused)
    limitStorage(t, browser.localStorage)
    await reload(new Map(meta))
    assert.ok(current.getState().paused)
    assert.equal(await current.resume(), location)
    assert.deepEqual(requests, ['POST /admin/uploads', 'HEAD /admin/uploads/one', 'PATCH /admin/uploads/one'])
  })

  for (const full of [false, true]) for (const order of ['older first', 'latest first']) {
    test(`TUS ${auth}: the latest document wins overlapping rotations (${order}, full=${full})`, async t => {
      const { meta, tab, local, requests, reload, browser } = transport(t)
      if (auth === 'host') meta.delete('flint-session-binding')
      const key = auth === 'host' ? 'csrf-token' : 'flint-session-binding'
      await reload()
      const older = new Map(meta).set(key, 'c'.repeat(64))
      const latest = new Map(meta).set(key, 'd'.repeat(64))
      if (full) limitStorage(t, browser.localStorage)
      const gates = [deferred<void>(), deferred<void>()]
      const rotations = [reload(older, gates[0].promise), reload(latest, gates[1].promise)]
      for (const index of order === 'older first' ? [0, 1] : [1, 0]) {
        gates[index].resolve()
        await rotations[index]
      }
      const marker = 'flint:tus-session:%2Fadmin%2F'
      assert.deepEqual([...local.keys()], [marker + ':order', marker])
      assert.match(local.get(marker + ':order')!, /^\d+,\d+$/)
      assert.equal(local.get(marker + ':order')!.length, 21)
      meta.set(key, latest.get(key)!)
      if (auth === 'panel') tab.set('flint:history-session:/admin/', latest.get(key)!)
      const current = createTusUploadController({ endpoint, target, ownerScope: 'author' })
      t.after(current.dispose)
      assert.equal(await current.start(file), location)
      assert.deepEqual(requests, ['POST /admin/uploads', 'PATCH /admin/uploads/one'])
    })
  }

  test(`TUS ${auth}: promoting the old login cannot cancel a rotation with no free storage keys`, async t => {
    const { meta, tab, requests, reload, browser } = transport(t)
    if (auth === 'host') meta.delete('flint-session-binding')
    const key = auth === 'host' ? 'csrf-token' : 'flint-session-binding'
    await reload()
    limitStorage(t, browser.localStorage, true)
    const next = new Map(meta).set(key, 'c'.repeat(64))
    const gate = deferred<void>()
    const rotating = reload(next, gate.promise)
    const config = { endpoint, target, ownerScope: 'author' }
    const old = createTusUploadController({ ...config, onSession() { old.pause() } })
    t.after(old.dispose)
    await old.start(file)
    assert.equal(old.getState().paused, true)
    gate.resolve()
    await rotating
    assert.equal(old.getState().status, null)
    assert.equal(await old.resume(), null)
    assert.deepEqual(requests, ['POST /admin/uploads'])
    meta.set(key, next.get(key)!)
    if (auth === 'panel') tab.set('flint:history-session:/admin/', next.get(key)!)
    const current = createTusUploadController(config)
    t.after(current.dispose)
    assert.equal(await current.start(file), location)
    assert.deepEqual(requests, ['POST /admin/uploads', 'POST /admin/uploads', 'PATCH /admin/uploads/one'])
  })

  test(`TUS ${auth}: a form and first transfer wait for their own document rotation`, async t => {
    const { meta, requests, reload } = transport(t)
    if (auth === 'host') meta.delete('flint-session-binding')
    await reload()
    const token = 'c'.repeat(64)
    meta.set(auth === 'host' ? 'csrf-token' : 'flint-session-binding', token)
    const bytes = new TextEncoder().encode(auth + ':' + token)
    const expected = await crypto.subtle.digest('SHA-256', bytes)
    const gate = deferred<void>()
    const rotating = reload(undefined, gate.promise)
    // SDK login digests can resolve immediately while the document is still waiting.
    const digest = crypto.subtle.digest.bind(crypto.subtle)
    const fast = t.mock.method(crypto.subtle, 'digest', async (...args: Parameters<typeof digest>) =>
      args[1] instanceof Uint8Array && Buffer.from(args[1]).equals(bytes) ? expected : digest(...args))
    const editor = createEditor(videoForm(), () => {})
    t.after(editor.subscribe(() => {}))
    const current = createTusUploadController({ endpoint, target, ownerScope: 'author' })
    t.after(current.dispose)
    const transfer = current.start(file)
    await new Promise(resolve => setImmediate(resolve))
    fast.mock.restore()
    assert.deepEqual(requests, [])
    gate.resolve()
    await rotating
    assert.equal(await transfer, location)
    assert.deepEqual(requests, ['POST /admin/uploads', 'PATCH /admin/uploads/one'])
    assert.ok(!editor.getState().uploadsExpired)
    editor.adoptPendingUpload('video')
    assert.equal(editor.getState().tus.video?.receipt, 'pending')
  })

  for (const change of ['same', 'next', 'third']) {
    test(`TUS ${auth}: the first upload during document rotation preserves the ${change} login`, async t => {
      const { meta, tab, local, requests, reload, webStorage } = transport(t)
      await webStorage()
      if (auth === 'host') meta.delete('flint-session-binding')
      const key = auth === 'host' ? 'csrf-token' : 'flint-session-binding'
      const marker = 'flint:tus-session:%2Fadmin%2F'
      await reload()
      const initial = local.get(marker)!
      const next = new Map(meta)
      if (change !== 'same') next.set(key, 'c'.repeat(64))
      const gate = deferred<void>()
      const rotating = reload(next, gate.promise)
      const config = { endpoint, target, ownerScope: 'author' }
      const old = createTusUploadController({ ...config, onSession() { old.pause() } })
      t.after(old.dispose)
      await old.start(file)
      assert.equal(old.getState().paused, true)
      const promoted = local.get(marker)!
      assert.ok(promoted.startsWith(initial) && promoted !== initial)
      const entries = () => [...local.keys()].filter(k => k.startsWith('tus::flint-tus:'))
      assert.equal(entries().length, 1)
      const latest = new Map(next)
      if (change === 'third') {
        latest.set(key, 'd'.repeat(64))
        await reload(latest)
      }
      const before = local.get(marker)
      gate.resolve()
      await rotating
      if (change === 'same') {
        assert.equal(local.get(marker), promoted)
        assert.equal(old.getState().paused, true)
        assert.equal(entries().length, 1)
        return
      }
      if (change === 'third') assert.equal(local.get(marker), before)
      assert.equal(old.getState().status, null)
      assert.equal(entries().length, 0)
      meta.set(key, latest.get(key)!)
      if (auth === 'panel') tab.set('flint:history-session:/admin/', latest.get(key)!)
      const fresh = createTusUploadController(config)
      t.after(fresh.dispose)
      assert.equal(await fresh.start(file), location)
      assert.deepEqual(requests, ['POST /admin/uploads', 'POST /admin/uploads', 'PATCH /admin/uploads/one'])
    })
  }
}

test('TUS: changing login during the first file hash retires the old transfer', async t => {
  const { requests, meta, tab, visitOtherTab } = transport(t)
  const started = deferred<void>()
  const release = deferred<void>()
  const slow = new File(['video'], file.name)
  t.mock.method(slow, 'slice', () => ({ async arrayBuffer() {
    started.resolve()
    await release.promise
    return file.arrayBuffer()
  } }))
  const controller = createTusUploadController({ endpoint, target })
  t.after(controller.dispose)
  const start = controller.start(slow)
  await started.promise
  await visitOtherTab()
  release.resolve()
  assert.equal(await start, null)
  assert.equal(controller.getState().status, null)
  assert.deepEqual(requests, [])
  meta.set('flint-session-binding', 'c'.repeat(64))
  tab.set('flint:history-session:/admin/', 'c'.repeat(64))
  const fresh = createTusUploadController({ endpoint, target })
  t.after(fresh.dispose)
  assert.equal(await fresh.start(file), location)
  assert.deepEqual(requests, ['POST /admin/uploads', 'PATCH /admin/uploads/one'])
})

function videoForm(): FormProps {
  const field = { kind: 'text', read: true, create: true, update: true,
    nullable: true, required: false, filter: false, sortable: false } as const
  const url = '/admin/lessons'
  return {
    mode: 'edit', submitUrl: url + '/1',
    resource: { key: 'lessons', title: 'Lessons', url, canCreate: false, fields: [
      { ...field, key: 'title', label: 'Title' },
      { ...field, key: 'video', label: 'Video', upload: { mode: 'tus', mediaTypes: [file.type], maxBytes: 100 } },
    ] },
    record: { id: '1', revision: '2', values: { title: 'Old', video: '/original' } },
    tusUploads: { video: { endpoint, statusUrl: '/status', chunkSize: 64,
      pending: { receipt: 'pending', name: file.name, expiresAt: new Date(Date.now() + 60000).toISOString() },
    } },
  }
}

for (const stage of ['offered', 'adopted', 'failed', 'ready', 'processing', 'processed', 'retry']) {
  test(`Editor: switching login retires ${stage} uploads and preserves text`, async t => {
    const { visitOtherTab, requests, fetchStatus, reload } = transport(t)
    await reload()
    const props = videoForm()
    const saves: unknown[] = []
    let retries = 0
    const processed = stage === 'processing' || stage === 'processed'
    if (processed) props.tusUploads!.video!.processingMetadata = { process: 'yes' }
    if (stage === 'retry') props.fileProcessing = { video: { statusUrl: '/processing', retryUrl: '/retry' } }
    let reads = 0
    fetchStatus.mock.mockImplementation(async (url: string, init?: RequestInit) => {
      if (url.endsWith('/complete')) return Response.json({ file: { id: 'receipt' } })
      if (url === props.submitUrl) {
        saves.push(JSON.parse(String(init?.body)))
        return Response.json({ location: props.resource.url })
      }
      if (url === '/retry') retries++
      if (stage === 'retry') return Response.json({ processing: 'failed', retryable: true })
      if (reads++ === 0) return Response.json({ ready: true })
      return Response.json({ processing: stage === 'processing' ? 'pending' : 'ready' })
    })
    const editor = createEditor(props, () => {})
    const observed = deferred<void>()
    t.after(editor.subscribe(() => {
      const { tus, savedProcessing } = editor.getState()
      if (savedProcessing.video?.retryable || tus.video?.step === 'failed' ||
          (processed ? tus.video?.processing : tus.video?.step === 'ready')) observed.resolve()
    }))
    editor.set('title', 'Draft')
    if (stage === 'adopted') editor.adoptPendingUpload('video')
    else if (stage === 'failed') editor.setFile('video', new File([], file.name))
    else if (stage !== 'offered' && stage !== 'retry') editor.setFile('video', file, processed)
    if (stage !== 'offered') await observed.promise
    await visitOtherTab(true)
    if (stage === 'offered') assert.equal(editor.pendingUpload('video')?.receipt, 'pending')
    if (stage === 'ready' || processed) assert.equal(editor.getState().tus.video?.receipt, 'receipt')
    if (processed) assert.equal(editor.getState().tus.video?.processing?.state, stage === 'processing' ? 'pending' : 'ready')
    if (stage === 'retry') assert.ok(editor.getState().savedProcessing.video?.retryable)
    const before = requests.slice()
    await visitOtherTab()
    assert.deepEqual(editor.getState().tus, {})
    assert.deepEqual(editor.getState().savedProcessing, {})
    assert.equal(editor.pendingUpload('video'), undefined)
    editor.adoptPendingUpload('video')
    editor.retryFile('video')
    await editor.retrySavedProcessing('video')
    assert.deepEqual(editor.getState().tus, {})
    assert.equal(editor.getState().values.title, 'Draft')
    assert.equal(retries, 0)
    assert.deepEqual(requests, before)
    await editor.submit('save')
    assert.deepEqual(saves, [{ values: { title: 'Draft' }, revision: '2' }])
  })
}

for (const change of ['remove', 'replace']) for (const status of [202, 403, 409]) {
  test(`Editor: a queued login change retires processing retry replies (${change}, ${status})`, async t => {
    const { reload, fetchStatus, local } = transport(t)
    await reload()
    const props = videoForm()
    props.fileProcessing = { video: { statusUrl: '/processing', retryUrl: '/retry' } }
    const retryable = deferred<void>()
    const calls: string[] = []
    fetchStatus.mock.mockImplementation(async (url: string) => {
      calls.push(new URL(url, origin).pathname)
      if (url === '/retry') {
        if (change === 'remove') local.delete('flint:tus-session:%2Fadmin%2F')
        else local.set('flint:tus-session:%2Fadmin%2F', 'c'.repeat(64) + ':-')
        return Response.json({}, { status })
      }
      return Response.json({ processing: 'failed', retryable: true })
    })
    const editor = createEditor(props, () => {})
    t.after(editor.subscribe(() => {
      if (editor.getState().savedProcessing.video?.retryable) retryable.resolve()
    }))
    await retryable.promise
    await editor.retrySavedProcessing('video')
    await new Promise(resolve => setImmediate(resolve))
    assert.deepEqual(calls, ['/processing', '/retry'])
    assert.deepEqual(editor.getState().savedProcessing, {})
    assert.equal(editor.getState().uploadsExpired, true)
    await editor.retrySavedProcessing('video')
    assert.deepEqual(calls, ['/processing', '/retry'])
  })
}

test('Editor: removing a previously observed login marker also retires a pending upload', async t => {
  const { local, browser, reload } = transport(t)
  await reload()
  const editor = createEditor(videoForm(), () => {})
  t.after(editor.subscribe(() => {}))
  editor.adoptPendingUpload('video')
  assert.equal(editor.getState().tus.video?.receipt, 'pending')
  const key = 'flint:tus-session:%2Fadmin%2F'
  assert.equal(local.delete(key), true)
  browser.dispatchEvent(Object.assign(new Event('storage'), { key, newValue: null }))
  assert.deepEqual(editor.getState().tus, {})
  assert.equal(editor.pendingUpload('video'), undefined)
})

for (const login of ['same', 'switched', 'queued']) {
  test(`Editor: staged video removal belongs to its login (${login})`, async t => {
    const { reload, fetchStatus, visitOtherTab, local } = transport(t)
    await reload()
    const props = videoForm()
    const video = props.resource.fields[1]!
    const photo = { ...video, key: 'photo', upload: { ...video.upload!, mode: 'multipart' as const } }
    props.resource.fields.push(photo)
    props.record!.values.photo = '/saved/photo'
    const payloads: unknown[] = []
    fetchStatus.mock.mockImplementation(async (_url: string, init?: RequestInit) => {
      payloads.push(JSON.parse(String(init?.body)))
      return Response.json({ location: '/admin/lessons' })
    })
    const editor = createEditor(props, () => {})
    const retired = deferred<void>()
    t.after(editor.subscribe(() => { if (editor.getState().uploadsExpired) retired.resolve() }))
    editor.set('title', 'Draft')
    editor.toggleFileRemoval(photo)
    editor.toggleFileRemoval(video)
    assert.equal(editor.fileRemovalState(video), 'staged')
    if (login === 'queued') {
      assert.ok(local.delete('flint:tus-session:%2Fadmin%2F'))
      await editor.submit('save')
      assert.deepEqual(payloads, [])
    } else await visitOtherTab(login === 'same')
    if (login !== 'same') {
      await retired.promise
      assert.equal(editor.getState().values.video, '/original')
      assert.equal(editor.getState().uploadsExpired, true)
      editor.toggleFileRemoval(video)
      assert.equal(editor.getState().values.video, '/original')
    }
    assert.equal(editor.fileRemovalState(photo), 'staged')
    assert.equal(await editor.leaveSave()!(), true)
    assert.deepEqual(payloads, [{ revision: '2', values: { title: 'Draft', photo: null, ...(login === 'same' && { video: null }) } }])
  })
}

test('Editor: saving remaining text on leave works after the old upload was retired', async t => {
  const { reload, fetchStatus, visitOtherTab } = transport(t)
  await reload()
  const payloads: unknown[] = []
  fetchStatus.mock.mockImplementation(async (_url: string, init?: RequestInit) => {
    payloads.push(JSON.parse(String(init?.body)))
    return Response.json({ location: '/admin/lessons' })
  })
  const editor = createEditor(videoForm(), () => assert.fail('the leave guard owns navigation'))
  const retired = deferred<void>()
  t.after(editor.subscribe(() => { if (editor.getState().uploadsExpired) retired.resolve() }))
  editor.set('title', 'Draft')
  editor.adoptPendingUpload('video')
  await visitOtherTab()
  await retired.promise
  assert.equal(editor.getState().uploadsExpired, true)
  assert.equal(editor.shouldGuardExit(), true)
  const saved = await editor.leaveSave()!()
  assert.deepEqual(payloads, [{ values: { title: 'Draft' }, revision: '2' }])
  assert.equal(editor.getState().committed, true)
  assert.equal(editor.shouldGuardExit(), false)
  assert.equal(saved, true)
})

test('Editor: a queued login change in a busy observer prevents the receipt write', async t => {
  const { reload, fetchStatus, local } = transport(t)
  await reload()
  const editor = createEditor(videoForm(), () => assert.fail('unexpected navigation'))
  t.after(editor.subscribe(() => {
    if (editor.getState().busy) local.delete('flint:tus-session:%2Fadmin%2F')
  }))
  editor.adoptPendingUpload('video')
  await editor.submit('save')
  assert.equal(fetchStatus.mock.callCount(), 0)
  assert.equal(editor.getState().uploadsExpired, true)
  assert.equal(editor.getState().busy, false)
  assert.ok(!editor.getState().committed)
})

for (const action of ['navigate', 'nested', 'leave']) {
  test(`Editor: a receipt commit observer can retire the login before ${action}`, async t => {
    const { reload, fetchStatus, local, browser } = transport(t)
    await reload()
    fetchStatus.mock.mockImplementation(async () => Response.json({ saved: true, location: '/admin/lessons' }))
    const navigate = t.mock.fn()
    const saved = t.mock.fn()
    const editor = createEditor(videoForm(), navigate, undefined, action === 'nested' ? { saved, dismiss() {} } : undefined)
    t.after(editor.subscribe(() => {
      if (!editor.getState().committed) return
      const key = 'flint:tus-session:%2Fadmin%2F'
      if (local.delete(key)) browser.dispatchEvent(Object.assign(new Event('storage'), { key, newValue: null }))
    }))
    editor.adoptPendingUpload('video')
    if (action === 'leave') assert.equal(await editor.leaveSave()!(), false)
    else await editor.submit('save')
    assert.equal(editor.getState().committed, true)
    assert.equal(editor.getState().uploadsExpired, true)
    assert.equal(navigate.mock.callCount(), 0)
    assert.equal(saved.mock.callCount(), 0)
    assert.equal(fetchStatus.mock.callCount(), 1)
  })
}

for (const outcome of ['success', 'denied', 'conflict', 'native', 'correction', 'same login']) {
  test(`Editor: a delayed file save belongs to the login that submitted it (${outcome})`, async t => {
    const { reload, visitOtherTab, fetchStatus, local, browser } = transport(t)
    await reload()
    const dispatched = deferred<RequestInit | undefined>()
    const response = deferred<Response>()
    const restored = deferred<void>()
    const committed = deferred<void>()
    t.after(() => restored.resolve())
    const props = videoForm()
    props.nativeForms = outcome === 'native' || outcome === 'same login'
    const navigate = t.mock.fn()
    const visit = t.mock.fn(() => dispatched.resolve(undefined))
    fetchStatus.mock.mockImplementation(async (_url: string, init?: RequestInit) => {
      dispatched.resolve(init)
      return response.promise
    })
    const editor = createEditor(props, navigate, { visit, on: () => () => {} })
    t.after(editor.subscribe(() => {
      if (editor.getState().committed) committed.resolve()
    }))
    editor.set('title', 'Draft')
    editor.adoptPendingUpload('video')
    const saving = editor.submit('save')
    const request = await dispatched.promise
    // An Inertia redirect is applied before onSuccess can validate its owner.
    assert.equal(visit.mock.callCount(), 0)
    assert.deepEqual(JSON.parse(String(request?.body)).uploads, { video: 'pending' })
    const destination = '/admin/lessons'
    if (outcome === 'correction') {
      trackHistoryCorrection(browser.location.href, restored.promise)
      response.resolve(Response.json({ location: destination }))
      await committed.promise
      await visitOtherTab()
      restored.resolve()
    } else {
      if (outcome === 'conflict') local.delete('flint:tus-session:%2Fadmin%2F') // storage event queued
      else await visitOtherTab(outcome === 'same login')
      response.resolve(outcome === 'denied' ? Response.json({ message: 'Old login' }, { status: 403 }) :
        outcome === 'conflict' ? Response.json({ record: props.record }, { status: 409 }) :
          Response.json({ location: destination }))
    }
    await saving
    const state = editor.getState()
    if (outcome === 'same login') {
      assert.equal(state.committed, true)
      assert.deepEqual(navigate.mock.calls.map(call => call.arguments), [[destination]])
    } else {
      assert.equal(navigate.mock.callCount(), 0)
      assert.equal(request?.signal?.aborted, true)
      assert.deepEqual(state.tus, {})
      assert.equal(state.values.title, 'Draft')
      if (outcome !== 'correction') {
        assert.ok(!state.committed)
        assert.equal(state.code, 'unconfirmed_mutation')
        assert.equal(state.conflict, undefined)
        assert.equal(editor.shouldGuardExit(), true)
      }
      await editor.submit('save')
    }
    assert.equal(fetchStatus.mock.callCount(), 1)
  })
}

// Only input events, button states and the session lifetime matter here.
// The paired rich text browser scenario exercises the rendered dialog.
function pickerElements(browser: EventTarget) {
  const nodes: Element[] = []
  class Element extends EventTarget {
    children: Element[] = []
    disabled = false
    textContent = ''
    readonly tag: string
    constructor(tag: string) { super(); this.tag = tag; nodes.push(this) }
    get childElementCount() { return this.children.length }
    append(...children: Element[]) { this.children.push(...children) }
    replaceChildren(...children: Element[]) { this.children = children; this.textContent = '' }
    setAttribute() {}
    remove() {}
    showModal() {}
  }
  Object.assign(document, { createElement: (tag: string) => new Element(tag), createTextNode: String })
  Object.assign(browser, { clearTimeout, setTimeout })
  const dialog = document.createElement('dialog')
  return { dialog, find: (tag: string, label = '') => nodes.find(n => n.tag === tag && n.textContent.startsWith(label))! }
}

for (const type of ['video/mp4', 'video/webm']) {
  test(`Video picker: a first selection after a login switch never reaches a host callback (${type})`, async t => {
    const { browser, reload, visitOtherTab } = transport(t)
    await reload()
    await visitOtherTab()
    const retired = deferred<void>()
    const { dialog, find } = pickerElements(browser)
    const actions: string[] = []
    const picker = videoAttachmentPicker(dialog, new AbortController().signal, () => ({
      disabled: false,
      translate(message) {
        if (message.startsWith('Your session expired')) retired.resolve()
        return message
      },
      videoActions: {
        ...richTextVideoActions,
        watch() { actions.push('watch'); return () => {} },
        async choices() { actions.push('read'); return { items: [] } },
        async upload() { actions.push('upload'); return 'receipt' },
      },
      async sendMedia() { actions.push('send'); return { uploaded: true as const } },
    }), () => {})
    picker.open(document.createElement('header'), '/admin/options', {
      createUrl: '/admin/create', choicesUrl: '/admin/options', fileField: 'video', idPrefix: '', values: {}, videoTypes: [type],
      video: { endpoint, maxBytes: 100, statusUrl: '/admin/status', confirmUrl: '/admin/confirm', chunkSize: 64 },
    })
    Object.assign(find('input'), { files: [new File(['video'], 'selection', { type })] }).dispatchEvent(new Event('change'))
    await retired.promise
    assert.deepEqual(actions, [])
  })
}

for (const action of ['choices', 'retry', 'confirm', 'upload']) for (const changed of [false, true]) {
  test(`Video picker: recheck the login after a delayed ${action} failure (changed=${changed})`, async t => {
    const lifetime = new AbortController()
    t.after(() => lifetime.abort())
    const { browser, local, reload } = transport(t)
    await reload()
    const { dialog, find } = pickerElements(browser)
    const ready = deferred<AbortSignal>()
    const started = deferred<void>()
    const reply = deferred<void>()
    async function fail(): Promise<never> {
      started.resolve()
      await reply.promise
      throw new Error('Rejected')
    }
    const picker = videoAttachmentPicker(dialog, lifetime.signal, () => ({
      disabled: false, translate: value => value,
      videoActions: {
        ...richTextVideoActions,
        watch(_, signal) { ready.resolve(signal); return () => {} },
        async choices() {
          if (action === 'choices') return fail()
          return { items: [{ id: '1', label: 'Clip', url: '/clip', kind: 'video', processing: 'failed', retryUrl: '/retry' }],
            pending: [{ name: 'Pending', receipt: 'receipt' }] }
        },
        retry: fail, confirm: fail, upload: fail,
      },
      sendMedia: fail,
    }), () => {})
    picker.open(document.createElement('header'), '/admin/options', {
      createUrl: '/admin/create', choicesUrl: '/admin/options', fileField: 'video', idPrefix: '', values: {},
      video: { endpoint, maxBytes: 100, statusUrl: '/admin/status', confirmUrl: '/admin/confirm', chunkSize: 64 },
    })
    const signal = await ready.promise
    await new Promise(resolve => setImmediate(resolve))
    const button = action === 'retry' || action === 'confirm'
      ? find('button', action === 'retry' ? 'Retry compressed copy' : 'Confirm attachment') : undefined
    if (button) {
      button.dispatchEvent(new Event('click'))
      assert.equal(button.disabled, true)
    }
    if (action === 'upload') Object.assign(find('input'), { files: [file] }).dispatchEvent(new Event('change'))
    await started.promise
    if (changed) local.set('flint:tus-session:%2Fadmin%2F', 'c'.repeat(64) + ':-')
    reply.resolve()
    await new Promise(resolve => setImmediate(resolve))
    assert.equal(signal.aborted, changed)
    if (button) assert.equal(button.disabled, changed)
    const choices = find('div')
    if (changed) {
      assert.equal(choices.childElementCount, 0)
      assert.equal(find('button', 'Choose a video').disabled, true)
      assert.ok(find('p', 'Your session expired.'))
    } else if (action === 'choices') assert.equal(choices.textContent, 'Attachments unavailable.')
    else {
      assert.equal(choices.childElementCount, 2)
      assert.ok(find('p', action === 'retry' ? 'Compressed copy failed.' :
        action === 'confirm' ? 'The attachment could not be uploaded.' : 'The upload result is unknown.'))
    }
  })
}

for (const state of ['open', 'closed', 'switched', 'unmounted']) {
  test(`Video picker: a multipart creation refreshes only the current open picker (${state})`, async t => {
    const lifetime = new AbortController()
    t.after(() => lifetime.abort())
    const { browser, reload, visitOtherTab, fetchStatus } = transport(t)
    await reload()
    Object.assign(browser.location, { origin })
    const { dialog, find } = pickerElements(browser)
    const started = deferred<void>()
    const created = deferred<Response>()
    const calls: string[] = []
    fetchStatus.mock.mockImplementation(async (url: string, init?: RequestInit) => {
      const request = new URL(url, origin)
      calls.push((init?.method ?? 'GET') + ' ' + request.pathname + request.search)
      if (init?.method === 'POST') {
        started.resolve()
        return created.promise
      }
      return Response.json({ items: [] })
    })
    const opened = deferred<void>()
    const picker = videoAttachmentPicker(dialog, lifetime.signal, () => ({
      disabled: false, translate: value => value, sendMedia: uploadRichTextMedia,
      videoActions: { ...richTextVideoActions, watch() { opened.resolve() } },
    }), () => {})
    picker.open(document.createElement('header'), '/admin/options', {
      createUrl: '/admin/create', choicesUrl: '/admin/options', fileField: 'video', idPrefix: 'v-', values: {},
      videoTypes: ['video/webm'], video: { endpoint, maxBytes: 100, statusUrl: '/admin/status', confirmUrl: '/admin/confirm', chunkSize: 64 },
    })
    await opened.promise
    await new Promise(resolve => setImmediate(resolve))
    Object.assign(find('input'), { files: [new File(['video'], 'selection.webm', { type: 'video/webm' })] })
      .dispatchEvent(new Event('change'))
    await started.promise
    if (state === 'switched') await visitOtherTab()
    if (state === 'closed') dialog.dispatchEvent(new Event('close'))
    if (state === 'unmounted') lifetime.abort()
    created.resolve(Response.json({ recordId: '42' }))
    await new Promise(resolve => setImmediate(resolve))
    assert.deepEqual(calls, ['GET /admin/options', 'POST /admin/create', ...(state === 'open' ? ['GET /admin/options'] : [])])
  })
}

for (const mode of ['multipart', 'tus'] as const) {
  function videoGallery(): GalleryState {
    return {
      field: 'gallery', revision: '1', allowCover: true, canSave: true, canUpload: true, canDelete: true,
      items: ['1', '2'].map((id, i) => ({ id, label: id, revision: '1', kind: 'image', position: i + 1,
        cover: !i, previewUrl: '/gallery/' + id })),
      uploadUrl: endpoint, saveUrl: '/admin/gallery', loadUrl: '/admin/gallery', upload: { mode, mediaTypes: [file.type], maxBytes: 100,
        tus: mode === 'tus' ? { endpoint, chunkSize: 64 } : undefined },
    }
  }

  for (const action of ['same login', 'new login', 'reload', 'remove', 'discard', 'dispose']) {
    test(`Gallery ${mode}: check the first selection before calling host uploadFile (${action})`, async t => {
      const { reload, visitOtherTab, requests } = transport(t)
      await reload()
      const activity: string[] = []
      const gallery = videoGallery()
      const editor = createGalleryEditor(gallery, {
        async loadGallery() { activity.push('load'); return gallery },
        async uploadFile(_, input, signal) {
          activity.push(signal.aborted ? 'aborted' : 'upload')
          return { receipt: 'accepted', label: input.name, mime: input.type, size: input.size, kind: 'video' }
        },
      })
      t.after(editor.dispose)
      t.after(editor.subscribe(() => {
        const state = editor.getState()
        if (state.items.some(item => item.uploadReceipt)) activity.push('adopt')
        if (!state.canUpload) activity.push('retire')
      }))
      const switched = action === 'new login' || action === 'reload'
      await visitOtherTab(!switched)
      const checked = deferred<void>()
      const digest = crypto.subtle.digest.bind(crypto.subtle)
      t.mock.method(crypto.subtle, 'digest', async (...args: Parameters<typeof digest>) => {
        const value = await digest(...args)
        setImmediate(checked.resolve)
        return value
      })
      editor.addFiles([file])
      if (action === 'reload') await editor.reload()
      if (action === 'remove') editor.toggleRemove(editor.getState().items.at(-1)!.uid)
      if (action === 'discard') editor.discard()
      if (action === 'dispose') editor.dispose()
      await checked.promise
      assert.deepEqual(activity, action === 'same login' ? ['upload', 'adopt'] : switched ? ['retire'] : [])
      assert.deepEqual(requests, [])
    })
  }

  for (const action of ['save', 'leave', 'conflict', 'reload', 'upload']) {
    test(`Gallery ${mode}: a queued login change takes precedence over a delayed ${action}`, async t => {
      const { reload, local } = transport(t)
      await reload()
      const gallery = videoGallery()
      const fresh = { ...gallery, revision: '2', items: [...gallery.items,
        { ...gallery.items[1], id: '3', position: 3 }] }
      const staged = deferred<void>()
      const onSaved = t.mock.fn()
      const gallerySaved = t.mock.fn()
      function switchLogin() {
        assert.ok(local.delete('flint:tus-session:%2Fadmin%2F'))
      }
      const editor = createGalleryDraftEditor(gallery, {
        onSaved, async uploadFile() {
          if (action === 'upload') switchLogin()
          return { receipt: 'staged', label: file.name, mime: file.type, size: file.size, kind: 'video' }
        },
        async saveGallery() {
          switchLogin()
          return action === 'conflict' ? { status: 409, data: { current: fresh } } : { status: 200, data: { gallery: fresh } }
        },
        async loadGallery() { switchLogin(); return fresh },
      }, { gallerySaved })
      t.after(editor.dispose)
      t.after(editor.subscribe(() => {
        if (!editor.getState().busyUploading) staged.resolve()
      }))
      editor.addFiles([file])
      await staged.promise
      if (action === 'reload') await editor.reload()
      else if (action !== 'upload') {
        assert.ok(canSaveGallery(editor.getState()))
        assert.equal(await (action === 'leave' ? editor.saveForLeave!() : editor.save()), false)
      }
      assert.equal(gallerySaved.mock.callCount(), 0)
      assert.equal(onSaved.mock.callCount(), 0)
      const state = editor.getState()
      assert.equal(state.canSave, false)
      assert.equal(state.revision, '1')
      assert.equal(state.conflictCurrent, undefined)
      assert.deepEqual(state.items.map(item => item.id), ['1', '2'])
    })
  }

  for (const action of ['busy', 'reset', 'save', 'leave', 'reload', 'dispose', 'owner', 'saved', 'same']) {
    test(`Gallery ${mode}: check for synchronous withdrawal while publishing a revision (${action})`, async t => {
      const { reload, local, browser } = transport(t)
      await reload()
      const gallery = videoGallery()
      const fresh = { ...gallery, revision: '2', items: [...gallery.items,
        { ...gallery.items[1], id: '3', position: 3 }] }
      const staged = deferred<void>()
      function retire() {
        const key = 'flint:tus-session:%2Fadmin%2F'
        if (local.delete(key)) browser.dispatchEvent(Object.assign(new Event('storage'), { key, newValue: null }))
      }
      const gallerySaved = t.mock.fn(() => { if (action === 'owner') retire() })
      const onSaved = t.mock.fn(() => { if (action === 'saved') retire() })
      const onComponentSaved = t.mock.fn()
      const saveGallery = t.mock.fn(async () => ({ status: 200, data: { gallery: fresh } }))
      const editor = createGalleryDraftEditor(gallery, {
        onSaved,
        async uploadFile() { return { receipt: 'staged', label: file.name, mime: file.type, size: file.size, kind: 'video' } },
        saveGallery,
        async loadGallery() { return fresh },
      }, { gallerySaved }, onComponentSaved)
      t.after(editor.dispose)
      t.after(editor.subscribe(() => {
        const state = editor.getState()
        if (canSaveGallery(state)) staged.resolve()
        if (action === 'same') return
        if (action === 'busy' && state.write.busy) retire()
        if (action === 'reset' && state.revision === '1' && state.write.epoch > 1 && state.write.phase === 'idle') retire()
        if (state.revision !== '2') return
        if (action === 'dispose') editor.dispose()
        else if (action !== 'owner' && action !== 'saved') retire()
      }))
      editor.addFiles([file])
      await staged.promise
      const result = await (action === 'reload' ? editor.reload() : action === 'leave' ? editor.saveForLeave!() : editor.save())
      assert.equal(saveGallery.mock.callCount(), Number(action !== 'busy' && action !== 'reload'))
      assert.equal(editor.getState().revision, action === 'reset' || action === 'busy' ? '1' : '2')
      if (action !== 'dispose') assert.equal(editor.getState().canSave, action === 'same')
      assert.equal(gallerySaved.mock.callCount(), Number(['owner', 'saved', 'same'].includes(action)))
      assert.equal(onSaved.mock.callCount(), Number(action === 'saved' || action === 'same'))
      assert.equal(onComponentSaved.mock.callCount(), Number(action === 'same'))
      if (action !== 'reload') assert.equal(result, action === 'same')
    })
  }

  test(`Gallery ${mode}: a previously saveable receipt cannot be submitted after switching login`, async t => {
    const { reload, visitOtherTab } = transport(t)
    await reload()
    const staged = deferred<void>()
    const save = t.mock.fn(async () => ({ status: 409, data: {} }))
    const editor = createGalleryEditor(videoGallery(), {
      saveGallery: save,
      async uploadFile() { return { receipt: 'ready', label: file.name, mime: file.type, size: file.size, kind: 'video' } },
    })
    t.after(editor.dispose)
    t.after(editor.subscribe(() => {
      if (canSaveGallery(editor.getState())) staged.resolve()
    }))
    editor.addFiles([file])
    await staged.promise
    await visitOtherTab()
    assert.equal(await editor.save(), false)
    assert.equal(save.mock.callCount(), 0)
    assert.equal(editor.saveForLeave, undefined)
    assert.deepEqual(editor.getState().items.map(item => item.id), ['1', '2'])
  })

  test(`Gallery ${mode}: switching login drops staged, failed and active files but keeps saved item edits`, async t => {
    const { reload, visitOtherTab } = transport(t)
    await reload()
    const gallery = videoGallery()
    const waiting = deferred<void>()
    const staged = deferred<void>()
    const revoked = t.mock.method(URL, 'revokeObjectURL')
    const save = t.mock.fn(async () => ({ status: 409, data: {} }))
    const calls: AbortSignal[] = []
    const editor = createGalleryEditor(gallery, { saveGallery: save, async uploadFile(_url, input, signal) {
      calls.push(signal)
      if (input.name === 'wait.mp4') await waiting.promise
      return { receipt: 'staged', label: input.name, mime: input.type, size: input.size, kind: 'video' }
    } })
    t.after(editor.dispose)
    t.after(editor.subscribe(() => {
      if (editor.getState().items.some(item => item.uploadReceipt)) staged.resolve()
    }))
    editor.moveItem(1, 0)
    editor.setCover(editor.getState().items[0].uid)
    editor.addFiles([file])
    await staged.promise
    await visitOtherTab(true)
    assert.ok(canSaveGallery(editor.getState()))
    editor.addFiles([new File(['waiting'], 'wait.mp4', { type: file.type }), new File(['bad'], 'invalid', { type: 'text/plain' })])
    const invalid = editor.getState().items.at(-1)!
    assert.equal(invalid.status, 'failed')
    assert.equal(editor.getState().busyUploading, true)
    await visitOtherTab()
    waiting.resolve()
    await new Promise(resolve => setImmediate(resolve))
    const current = editor.getState()
    assert.deepEqual(current.items.map(item => item.id), ['2', '1'])
    assert.equal(current.coverUid, current.items[0].uid)
    assert.equal(current.busyUploading, false)
    assert.equal(current.announcement, '')
    assert.equal(current.dirty, true)
    assert.equal(calls[1].aborted, true)
    assert.equal(revoked.mock.callCount(), 2)
    editor.retryUpload(invalid.uid)
    assert.equal(calls.length, 2)
    assert.equal(canSaveGallery(current), false)
    assert.equal(await editor.save(), false)
    assert.equal(save.mock.callCount(), 0)
    editor.discard()
    assert.equal(editor.getState().canUpload, false)
    assert.equal(editor.getState().canSave, false)
  })
}

test('TUS: a standalone processing read retires on a different login in another tab', async t => {
  const { fetchStatus, visitOtherTab } = transport(t)
  const pending = deferred<Response>()
  const sent = deferred<AbortSignal>()
  fetchStatus.mock.mockImplementation(async (_url: string, init?: RequestInit) => {
    sent.resolve(init!.signal!)
    return pending.promise
  })
  const show = t.mock.fn()
  const watching = watchMediaProcessing({ statusUrl: '/status' }, new AbortController().signal, show)
  const signal = await sent.promise
  await visitOtherTab()
  pending.resolve(Response.json({ processing: 'ready' }))
  await watching
  assert.equal(signal.aborted, true)
  assert.equal(show.mock.callCount(), 0)
})

for (const input of ['ref', 'getter']) test(`Vue TUS: ${input} keeps paused options until a fresh start`, async t => {
  const { requests } = transport(t, (method, url) => method === 'POST' && url.endsWith('/other')
    ? { status: 201, headers: { Location: '/other/two' } } : undefined)
  const scope = effectScope()
  t.after(() => scope.stop())
  const first: TusUploadSession[] = []
  const second: TusUploadSession[] = []
  const options = ref<UseTusUploadOptions>({ endpoint, target, onSession(session) {
    first.push(session)
    if (session.kind === 'created') upload.pause()
  } })
  const upload = scope.run(() => useTusUpload(input === 'ref' ? options : () => options.value))!
  const started = upload.start(file)
  options.value = { endpoint: '/other', target: 'draft-2', onSession(session) { second.push(session) } }
  assert.equal(await started, null)
  assert.equal(upload.state.value.paused, true)
  assert.equal(await upload.resume(), location)
  assert.deepEqual(first, [created, resumed])
  assert.deepEqual(second, [])
  assert.equal(await upload.start(file), origin + '/other/two')
  assert.deepEqual(second, [{ kind: 'created', uploadUrl: origin + '/other/two', target: 'draft-2' }])
  assert.deepEqual(requests, ['POST /admin/uploads', 'HEAD /admin/uploads/one', 'PATCH /admin/uploads/one', 'POST /other', 'PATCH /other/two'])
})

for (const mode of ['custom', 'client']) {
  function options(): UseTusUploadOptions {
    return mode === 'custom' ? { endpoint, target } : { client: { endpoint, statusUrl: '/status', chunkSize: 64 }, target }
  }
  const result = mode === 'custom' ? location : 'receipt'

  for (const flush of ['pre', 'post', 'sync'] as const) {
    test(`TUS ${mode}: ready is a single completed state for a Vue ${flush} watcher`, async t => {
      const { requests, webStorage } = transport(t)
      await webStorage()
      const scope = effectScope()
      t.after(() => scope.stop())
      const completed: string[] = []
      const snapshots: unknown[] = []
      const upload = scope.run(() => {
        const upload = useTusUpload({ ...options(), onComplete(receipt) { completed.push(receipt) } })
        watch(upload.state, state => {
          if (state.status?.step !== 'ready') return
          snapshots.push([state.uploading, state.paused, state.receipt])
          if (snapshots.length === 1) upload.pause()
        }, { flush })
        return upload
      })!
      const start = await upload.start(file)
      await new Promise(resolve => setImmediate(resolve))
      const resumed = await upload.resume()
      assert.deepEqual(requests, ['POST /admin/uploads', 'PATCH /admin/uploads/one'])
      assert.equal(start, result)
      assert.equal(resumed, null)
      assert.deepEqual(completed, [result])
      assert.ok(snapshots.length > 0)
      for (const snapshot of snapshots) assert.deepEqual(snapshot, [false, false, result])
    })
  }

  test(`TUS ${mode}: pausing during completion cleanup cannot restart an accepted transfer`, async t => {
    const { requests, webStorage } = transport(t)
    await webStorage()
    const removing = deferred<void>()
    const release = deferred<void>()
    const remove = defaultOptions.urlStorage.removeUpload.bind(defaultOptions.urlStorage)
    t.mock.method(defaultOptions.urlStorage, 'removeUpload', async (key: string) => {
      await remove(key)
      removing.resolve()
      await release.promise
    })
    const completed: string[] = []
    const current = createTusUploadController({ ...options(), onComplete(receipt) { completed.push(receipt) } })
    t.after(current.dispose)
    const start = current.start(file)
    await removing.promise
    current.pause()
    release.resolve()
    const started = await start
    const resumed = await current.resume()
    assert.deepEqual(requests, ['POST /admin/uploads', 'PATCH /admin/uploads/one'])
    assert.equal(started, result)
    assert.equal(resumed, null)
    assert.deepEqual(completed, [result])
    assert.equal(current.getState().paused, false)
  })

  test(`TUS ${mode}: pause during the first file read belongs to the original login`, async t => {
    const { requests, visitOtherTab } = transport(t)
    const started = deferred<void>()
    const release = deferred<void>()
    const slow = new File(['video'], file.name)
    t.mock.method(slow, 'slice', () => ({ async arrayBuffer() {
      started.resolve()
      await release.promise
      return file.arrayBuffer()
    } }))
    const controller = createTusUploadController(options())
    t.after(controller.dispose)
    const start = controller.start(slow)
    await started.promise
    controller.pause()
    release.resolve()
    assert.equal(await start, null)
    await visitOtherTab(true)
    assert.equal(controller.getState().paused, true)
    await visitOtherTab()
    assert.equal(controller.getState().status, null)
    assert.equal(controller.getState().paused, false)
    assert.equal(await controller.resume(), null)
    assert.deepEqual(requests, [])
  })

  test(`TUS ${mode}: scoped browser records survive reload but never cross mounts or logins`, async t => {
    const { meta, tab, local, requests, reload, webStorage, chunks } = transport(t, method =>
      method === 'HEAD' ? { status: 200, headers: { 'Upload-Length': '5', 'Upload-Offset': '2' } } : undefined)
    await webStorage()
    const sessions: TusUploadSession[] = []
    const config = options()
    if (config.client) config.client.metadata = { context: 'private-context' }
    else config.metadata = { context: 'private-context' }
    const save = async () => {
      const upload = createTusUploadController({ ...config, onSession(session) {
        sessions.push(session)
        upload.pause()
      } })
      assert.equal(await upload.start(file), null)
      assert.equal(upload.getState().paused, true)
      upload.dispose()
    }
    const entries = () => [...local.keys()].filter(key => key.startsWith('tus::flint-tus:'))
    const unscoped = 'tus::' + JSON.stringify(['flint-tus', target, origin + endpoint, file.name, file.size, file.lastModified]) + '::legacy'
    local.set(unscoped, JSON.stringify({ uploadUrl: location + '-unscoped' }))
    const digest = await uploadFingerprint(file, new AbortController().signal)
    const globalKey = mode === 'custom' ? ['flint-tus-custom-v1', target, origin + endpoint, file.name, file.size, digest] :
      ['flint-tus-sha256-blocks-v1', target, origin + endpoint, file.name, file.size, digest, null]
    local.set('tus::' + JSON.stringify(globalKey) + '::1', JSON.stringify({ uploadUrl: location + '-global' }))
    local.set('tus::other-app::1', 'keep')
    await save()
    const [admin] = entries()
    assert.ok(admin?.startsWith('tus::flint-tus:%2Fadmin%2F:'))
    for (const secret of [file.name, endpoint, target, meta.get('flint-session-binding')!, 'private-']) {
      assert.ok(!admin.includes(secret))
    }
    assert.equal(JSON.parse(local.get(admin)!).uploadUrl, location)
    assert.doesNotMatch(local.get(admin)!, /private-/)
    await reload()
    assert.ok(local.has(admin))
    const next = createTusUploadController({ ...config, onSession(session) { sessions.push(session) } })
    assert.equal(await next.start(file), result)
    assert.deepEqual(sessions.splice(0), [created, resumed])
    assert.deepEqual(await Promise.all(chunks.map(chunk => chunk.text())), ['deo'])
    assert.deepEqual(entries(), [])
    next.dispose()

    await save()
    const [old] = entries()
    for (const base of ['/', '/admin/sub', '/administrator']) {
      meta.set('flint-base-path', base)
      await reload()
      await save()
    }
    const [, root, nested, sibling] = entries()
    assert.equal(entries().length, 4)
    meta.set('flint-base-path', '/')
    meta.set('flint-session-binding', 'c'.repeat(64))
    await reload()
    assert.deepEqual(entries(), [old, nested, sibling])
    assert.ok(!local.has(root!))
    meta.set('flint-base-path', '/admin')
    await reload()
    assert.deepEqual(entries(), [nested, sibling])
    assert.equal(tab.get('flint:history-session:/admin/'), meta.get('flint-session-binding'))
    assert.ok(local.has(unscoped))
    assert.equal(local.get('tus::other-app::1'), 'keep')
    await save()
    assert.equal(entries().length, 3)
    assert.ok(!local.has(old!))
    assert.deepEqual(sessions, Array(5).fill(created))
    assert.deepEqual(requests, ['POST /admin/uploads', 'HEAD /admin/uploads/one', 'PATCH /admin/uploads/one',
      ...Array(5).fill('POST /admin/uploads')])
  })

  test(`TUS ${mode}: host login needs an explicit owner and rotating credential`, async t => {
    const { requests, meta, webStorage, reload, local } = transport(t)
    await webStorage()
    meta.delete('flint-session-binding')
    const sessions: TusUploadSession[] = []
    async function select(ownerScope?: string) {
      const controller = createTusUploadController({ ...options(), ownerScope, onSession(session) {
        sessions.push(session)
        controller.pause()
      } })
      assert.equal(await controller.start(file), null)
      assert.equal(controller.getState().paused, true)
      controller.dispose()
    }
    await select()
    await select()
    await select('  ')
    assert.equal(local.size, 0)
    await select('private-owner')
    assert.doesNotMatch([...local.keys()].join(''), /private-|draft|clip|uploads/)
    await reload()
    await select('private-owner')
    await select('different-owner')
    assert.equal([...local.keys()].filter(key => key.startsWith('tus::')).length, 1)
    meta.set('csrf-token', 'other-login')
    await reload()
    assert.equal([...local.keys()].filter(key => key.startsWith('tus::')).length, 0)
    await select('different-owner')
    assert.deepEqual(sessions, [created, created, created, created, resumed, created, created])
    assert.deepEqual(requests.map(request => request.split(' ')[0]), ['POST', 'POST', 'POST', 'POST', 'HEAD', 'POST', 'POST'])
  })

  for (const record of ['saved', 'unavailable', 'removed']) {
    test(`TUS ${mode}: concurrent identical starts resume and cancel their own URL (${record})`, async t => {
      const firstPost = deferred<void>()
      const release = deferred<void>()
      let posts = 0
      const { requests, webStorage, local } = transport(t, async method => {
        if (method !== 'POST') return
        const id = ++posts
        if (id === 1) {
          firstPost.resolve()
          await release.promise
        }
        return { status: 201, headers: { Location: location + id } }
      })
      await webStorage()
      const events: string[] = []
      const a = createTusUploadController({ ...options(), onSession(session) {
        events.push(session.uploadUrl)
        a.pause()
      } })
      const b = createTusUploadController({ ...options(), onSession(session) {
        if (session.kind === 'created') b.pause()
      } })
      t.after(a.dispose)
      t.after(b.dispose)
      const starting = a.start(file)
      await firstPost.promise
      await b.start(file)
      assert.equal(b.getState().paused, true)
      if (record === 'unavailable') t.mock.method(defaultOptions.urlStorage, 'addUpload', async () => { throw new Error('Full') })
      release.resolve()
      await starting
      assert.equal(a.getState().paused, true)
      const entries = () => [...local.keys()].filter(k => k.startsWith('tus::')).map(k => JSON.parse(local.get(k)!).uploadUrl)
      assert.deepEqual(entries(), record === 'unavailable' ? [location + '2'] : [location + '2', location + '1'])
      if (record === 'removed') {
        for (const key of local.keys()) {
          if (key.startsWith('tus::') && JSON.parse(local.get(key)!).uploadUrl === location + '1') local.delete(key)
        }
      }
      await a.resume()
      await a.cancel()
      const resumed = record === 'removed' ? '3' : '1'
      assert.deepEqual(events, [location + '1', location + resumed])
      assert.equal(await b.resume(), mode === 'custom' ? location + '2' : 'receipt')
      assert.deepEqual(requests, ['POST /admin/uploads', 'POST /admin/uploads',
        record === 'removed' ? 'POST /admin/uploads' : 'HEAD /admin/uploads/one1',
        ...(mode === 'custom' ? ['DELETE /admin/uploads/one' + resumed] : []), 'HEAD /admin/uploads/one2', 'PATCH /admin/uploads/one2'])
    })
  }

  for (const change of ['blocked', 'deleted', 'owner']) {
    test(`TUS ${mode}: pausing a verified reload keeps only its own offset (${change})`, async t => {
      const { requests, chunks, webStorage, reload, browser, local, meta } = transport(t, method => {
        if (method === 'HEAD') return { status: 200, headers: { 'Upload-Length': '5', 'Upload-Offset': '2' } }
      })
      await webStorage()
      await reload()
      const first = createTusUploadController({ ...options(), onSession() { first.pause() } })
      await first.start(file)
      assert.equal(first.getState().paused, true)
      first.dispose()
      await reload()
      const events: string[] = []
      const current = createTusUploadController({ ...options(), onSession(session) {
        events.push(session.kind)
        if (events.length === 1) current.pause()
      } })
      t.after(current.dispose)
      await current.start(file)
      assert.deepEqual(events, ['resumed'])
      assert.equal(current.getState().paused, true)
      if (change === 'deleted') {
        for (const key of local.keys()) if (key.startsWith('tus::')) local.delete(key)
      } else {
        const blocked = () => { throw new DOMException('Unavailable', 'SecurityError') }
        for (const key of ['getItem', 'setItem', 'removeItem', 'key'] as const) t.mock.method(browser.localStorage, key, blocked)
        if (change === 'owner') meta.set('flint-session-binding', 'c'.repeat(64))
      }
      const original = ['POST /admin/uploads', 'HEAD /admin/uploads/one']
      if (change === 'owner') {
        assert.equal(await current.resume(), null)
        assert.deepEqual(requests, original)
        assert.equal(current.getState().status, null)
        return
      }
      assert.equal(await current.resume(), result)
      assert.deepEqual(events, ['resumed', change === 'blocked' ? 'resumed' : 'created'])
      assert.deepEqual(requests, [...original, change === 'blocked' ? 'HEAD /admin/uploads/one' : 'POST /admin/uploads',
        'PATCH /admin/uploads/one'])
      assert.equal(chunks.length, 1)
      assert.equal(await chunks[0]!.text(), change === 'blocked' ? 'deo' : 'video')
    })
  }

  for (const auth of ['host', 'panel']) for (const change of ['same', 'switched', 'removed']) {
    test(`TUS ${mode}: a login observed after storage becomes readable still owns the pause (${auth}, ${change})`, async t => {
      const { browser, requests, storage, reload, visitOtherTab, local, meta } = transport(t)
      if (auth === 'host') meta.delete('flint-session-binding')
      await reload()
      const read = t.mock.method(browser.localStorage, 'getItem', () => { throw new DOMException('Unavailable', 'SecurityError') })
      const current = createTusUploadController({ ...options(), ownerScope: 'author', onSession(session) {
        if (session.kind === 'created') current.pause()
      } })
      t.after(current.dispose)
      await current.start(file)
      assert.equal(current.getState().paused, true)
      assert.equal(storage.size, 0)
      read.mock.restore()
      await visitOtherTab(change !== 'switched')
      if (change === 'removed') {
        browser.dispatchEvent(new Event('flint:history-change'))
        assert.ok(current.getState().paused)
        assert.ok(local.delete('flint:tus-session:%2Fadmin%2F'))
      }
      if (change === 'same') {
        assert.equal(await current.resume(), result)
        assert.deepEqual(requests, ['POST /admin/uploads', 'HEAD /admin/uploads/one', 'PATCH /admin/uploads/one'])
      } else {
        assert.equal(await current.resume(), null)
        assert.equal(current.getState().status, null)
        assert.deepEqual(requests, ['POST /admin/uploads'])
      }
    })
  }

  test(`TUS ${mode}: storage failures keep only this run resumable`, async t => {
    const { requests } = transport(t)
    const unavailable = () => { throw new Error('private-storage') }
    t.mock.method(defaultOptions.urlStorage, 'findUploadsByFingerprint', unavailable)
    t.mock.method(defaultOptions.urlStorage, 'addUpload', unavailable)
    const controller = createTusUploadController({ ...options(), onSession(session) {
      if (session.kind === 'created') controller.pause()
    } })
    assert.equal(await controller.start(file), null)
    assert.equal(await controller.resume(), result)
    assert.equal(await controller.start(file), null)
    assert.equal(controller.getState().paused, true)
    assert.deepEqual(requests, ['POST /admin/uploads', 'HEAD /admin/uploads/one', 'PATCH /admin/uploads/one', 'POST /admin/uploads'])
    controller.dispose()
  })

  test(`TUS ${mode}: a late storage write is retired on a Vue owner change`, async t => {
    const { requests, storage } = transport(t)
    const writing = deferred<void>()
    const release = deferred<void>()
    const scope = effectScope()
    const optionsRef = ref<UseTusUploadOptions>({ ...options(), ownerScope: 'first' })
    const observer = deferred<AbortSignal | undefined>()
    optionsRef.value.onSession = (_, signal) => observer.resolve(signal)
    const upload = scope.run(() => useTusUpload(optionsRef))!
    t.mock.method(defaultOptions.urlStorage, 'addUpload', async (key: string, value: { uploadUrl: string }) => {
      writing.resolve()
      await release.promise
      storage.set(key, value.uploadUrl)
      return key
    })
    const start = upload.start(file)
    await writing.promise
    optionsRef.value.ownerScope = 'second'
    assert.equal((await observer.promise)?.aborted, true)
    assert.equal(upload.state.value.status, null)
    assert.equal(await upload.resume(), null)
    await upload.cancel()
    release.resolve()
    assert.equal(await start, null)
    await new Promise(resolve => setImmediate(resolve))
    assert.deepEqual(requests, ['POST /admin/uploads'])
    assert.equal(storage.size, 0)
    scope.stop()
  })

  for (const stage of ['HEAD', 'PATCH', 'paused']) test(`TUS ${mode}: session switch while ${stage} cannot retry, complete or delete`, async t => {
    const sent = deferred<void>()
    const pending = deferred<Reply>()
    let first = true
    const { requests, aborted, meta, tab, fetchStatus, browser } = transport(t, method => {
      if (first && method === stage) {
        sent.resolve()
        return pending.promise
      }
    }, () => first && stage === 'HEAD' ? location : undefined)
    const sessions: TusUploadSession[] = []
    const complete = t.mock.fn()
    const error = t.mock.fn()
    const controller = createTusUploadController({ ...options(), onSession(session) {
      sessions.push(session)
      if (first && stage === 'paused') controller.pause()
    }, onComplete: complete, onError: error })
    const start = controller.start(file)
    if (stage === 'paused') {
      assert.equal(await start, null)
      assert.equal(controller.getState().paused, true)
    } else await sent.promise
    meta.set('flint-session-binding', 'c'.repeat(64))
    tab.set('flint:history-session:/admin/', 'c'.repeat(64))
    browser.dispatchEvent(new Event('storage'))
    if (stage !== 'paused') assert.ok(aborted.includes(stage))
    assert.equal(controller.getState().status, null)
    assert.equal(await controller.resume(), null)
    await controller.cancel()
    pending.resolve({ status: stage === 'HEAD' ? 410 : 503 })
    assert.equal(await start, null)
    await new Promise(resolve => setImmediate(resolve))
    assert.deepEqual(sessions, stage === 'HEAD' ? [] : [created])
    assert.equal(complete.mock.callCount(), 0)
    assert.equal(error.mock.callCount(), 0)
    assert.equal(fetchStatus.mock.callCount(), 0)
    assert.deepEqual(requests, stage === 'HEAD' ? ['HEAD /admin/uploads/one'] :
      stage === 'paused' ? ['POST /admin/uploads'] : ['POST /admin/uploads', 'PATCH /admin/uploads/one'])
    first = false
    assert.equal(await controller.start(file), result)
    assert.deepEqual(sessions.at(-1), created)
    controller.dispose()
  })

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

  test(`TUS ${mode}: require an exact acknowledgement of every PATCH before completion`, async t => {
    let first: Reply
    let patch = 0
    const { requests, storage, chunks, fetchStatus } = transport(t, method => {
      if (method === 'PATCH' && ++patch === 1) return first
    })
    const completed: string[] = []
    const config = options()
    if (config.client) config.client.chunkSize = 2
    else config.chunkSize = 2
    const controller = createTusUploadController({ ...config, onComplete(receipt) { completed.push(receipt) } })
    const invalid = ['5x', '5', '2x', '2.0', '0', '-1', '1', '3', '6', '9007199254740992']
    const replies: Reply[] = invalid.map(offset => ({ status: 204, headers: { 'Upload-Offset': offset } }))
    replies.push({ status: 204 }, { status: 200, headers: { 'Upload-Offset': '2' } }, { status: 202, headers: { 'Upload-Offset': '2' } })
    for (first of replies) {
      patch = 0
      storage.clear()
      assert.equal(await controller.start(file), null, JSON.stringify(first))
      assert.equal(controller.getState().status?.step, 'failed')
      assert.equal(controller.getState().error, 'Invalid upload position.')
      assert.equal(controller.getState().receipt, null)
      assert.deepEqual(requests.splice(0), ['POST /admin/uploads', 'PATCH /admin/uploads/one'])
      assert.deepEqual(chunks.splice(0).map(chunk => chunk.size), [2])
    }
    assert.deepEqual(completed, [])
    assert.equal(fetchStatus.mock.callCount(), 0)
    if (mode === 'custom') {
      await controller.cancel()
      assert.deepEqual(requests, ['DELETE /admin/uploads/one'])
    }
    controller.dispose()
  })

  test(`TUS ${mode}: invalid chunk sizes fail before sending an empty or ambiguous PATCH`, async t => {
    const { requests } = transport(t)
    for (const size of [0, -1, 0.5, NaN]) {
      const config = options()
      if (config.client) config.client.chunkSize = size
      else config.chunkSize = size
      const controller = createTusUploadController(config)
      assert.equal(await controller.start(file), null)
      assert.equal(controller.getState().status?.step, 'failed')
      controller.dispose()
    }
    assert.deepEqual(requests, [])
  })

  test(`TUS ${mode}: a resumed PATCH must advance from its verified offset, including the final short chunk`, async t => {
    let bad = true
    const { requests, chunks } = transport(t, (method): Reply | undefined => {
      if (method === 'HEAD') return { status: 200, headers: { 'Upload-Length': '5', 'Upload-Offset': '2' } }
      if (method === 'PATCH' && bad) {
        bad = false
        return { status: 204, headers: { 'Upload-Offset': '2' } }
      }
    }, () => location)
    const config = options()
    if (config.client) config.client.chunkSize = 2
    else config.chunkSize = 2
    const controller = createTusUploadController(config)
    assert.equal(await controller.start(file), null)
    assert.equal(controller.getState().status?.step, 'failed')
    assert.deepEqual(requests.splice(0), ['HEAD /admin/uploads/one', 'PATCH /admin/uploads/one'])
    assert.equal(await controller.start(file), result)
    assert.deepEqual(requests, ['HEAD /admin/uploads/one', 'PATCH /admin/uploads/one', 'PATCH /admin/uploads/one'])
    assert.deepEqual(await Promise.all(chunks.map(chunk => chunk.text())), ['de', 'de', 'o'])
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

  for (const status of [401, 403, 429, 503]) test(`TUS ${mode}: HEAD ${status} never replaces a saved session`, async t => {
    let first = true
    const { requests, storage, fetchStatus, chunks } = transport(t, method => {
      if (method !== 'HEAD') return
      if (first) {
        first = false
        return { status, body: 'private-response' }
      }
      return { status: 200, headers: { 'Upload-Length': '5', 'Upload-Offset': '3' } }
    }, key => {
      storage.set(key, location)
      return location
    })
    const events: TusUploadSession[] = []
    const errors: Error[] = []
    const controller = createTusUploadController({
      ...options(), onSession(session) { events.push(session) }, onError(error) { errors.push(error) },
    })
    if (status === 401 || status === 403) {
      assert.equal(await controller.start(file), null)
      assert.deepEqual(requests, ['HEAD /admin/uploads/one'])
      assert.equal(controller.getState().status?.step, 'failed')
      assert.equal(controller.getState().error, 'Could not resume the upload.')
      assertUploadError(errors[0]!, 'Could not resume the upload.')
      assert.deepEqual([...storage.values()], [location])
      assert.deepEqual(events, [])
      assert.equal(fetchStatus.mock.callCount(), 0)
    }
    assert.equal(await controller.start(file), result)
    assert.deepEqual(requests, ['HEAD /admin/uploads/one', 'HEAD /admin/uploads/one', 'PATCH /admin/uploads/one'])
    assert.deepEqual(chunks.map(chunk => chunk.size), [2])
    assert.deepEqual(events, [resumed])
    assert.equal(errors.length, status === 401 || status === 403 ? 1 : 0)
    controller.dispose()
  })

  for (const failed of ['POST', 'PATCH']) test(`TUS ${mode}: ${failed} errors keep request and response data private`, async t => {
    const { requests } = transport(t, method => method === failed
      ? { status: 400, headers: { 'X-Detail': 'private-header' }, body: 'private-response' } : undefined)
    const errors: Error[] = []
    const controller = createTusUploadController({
      ...options(), headers: { 'X-Request-ID': 'private-id' }, onError(error) { errors.push(error) },
    })
    assert.equal(await controller.start(file), null)
    assert.deepEqual(requests, failed === 'POST' ? ['POST /admin/uploads'] : ['POST /admin/uploads', 'PATCH /admin/uploads/one'])
    assert.equal(controller.getState().error, 'Upload failed.')
    assert.equal(errors.length, 1)
    assertUploadError(errors[0]!, 'Upload failed.')
    controller.dispose()
  })

  test(`TUS ${mode}: reject invalid HEAD positions before reporting, sending or completing the upload`, async t => {
    let headers: Record<string, string> = {}
    const { requests, fetchStatus } = transport(t, method => method === 'HEAD' ? { status: 200, headers } : undefined, () => location)
    const events: TusUploadSession[] = []
    const completed: string[] = []
    const controller = createTusUploadController({
      ...options(), onSession(session) { events.push(session) }, onComplete(receipt) { completed.push(receipt) },
    })
    for (const [offset, length] of [
      ['3', '3'], ['6', '6'], ['0', '0'], ['0', '6'], ['6', '5'], ['-1', '5'], ['1.5', '5'], ['5x', '5'],
      ['5', '5x'], ['9007199254740992', '5'], [undefined, '5'], ['0', undefined],
    ]) {
      headers = {}
      if (offset !== undefined) headers['Upload-Offset'] = offset
      if (length !== undefined) headers['Upload-Length'] = length
      assert.equal(await controller.start(file), null, `offset=${offset} length=${length}`)
      assert.equal(controller.getState().status?.step, 'failed')
      assert.equal(controller.getState().error, 'Invalid upload position.')
      await controller.cancel()
      assert.deepEqual(requests.splice(0), ['HEAD /admin/uploads/one'])
    }
    assert.deepEqual(events, [])
    assert.deepEqual(completed, [])
    assert.equal(fetchStatus.mock.callCount(), 0)
    headers = { 'Upload-Offset': '5', 'Upload-Length': '5' }
    assert.equal(await controller.start(file), result)
    assert.deepEqual(requests, ['HEAD /admin/uploads/one'])
    assert.deepEqual(events, [resumed])
    assert.deepEqual(completed, [result])
    controller.dispose()
  })

  test(`TUS ${mode}: second start binds its destination before the old onSession abort handler`, async t => {
    const { browser, requests, fetchStatus } = transport(t, (method, url) => method === 'POST'
      ? { status: 201, headers: { Location: url + '/one' } } : undefined)
    browser.location.href = origin + '/admin/first/edit'
    const config: UseTusUploadOptions = mode === 'custom'
      ? { endpoint: 'uploads' } : { client: { endpoint: 'uploads', statusUrl: 'status', chunkSize: 64 } }
    config.target = 'first'
    config.onSession = (session, signal) => {
      if (session.target === 'first') signal!.addEventListener('abort', () => {
        browser.location.href = origin + '/admin/after-abort/edit'
      }, { once: true })
    }
    const controller = createTusUploadController(config)
    t.after(controller.dispose)
    assert.ok(await controller.start(file))
    await new Promise(resolve => setImmediate(resolve))
    config.target = 'second'
    browser.location.href = origin + '/admin/second/edit'
    const offset = fetchStatus.mock.callCount()
    assert.ok(await controller.start(file))
    await new Promise(resolve => setImmediate(resolve))
    assert.equal(browser.location.href, origin + '/admin/after-abort/edit')
    const paths = fetchStatus.mock.calls.slice(offset).map(call => new URL(call.arguments[0], origin).pathname)
    assert.deepEqual([...requests, ...paths], ['POST /admin/first/uploads', 'PATCH /admin/first/uploads/one',
      'POST /admin/second/uploads', 'PATCH /admin/second/uploads/one',
      ...(config.client ? ['/admin/second/uploads/one/complete', '/admin/second/status', '/admin/second/status'] : [])])
  })

  for (const action of ['reset', 'pause'] as const) test(`TUS ${mode}: ${action} from the prior handler affects the new file`, async t => {
    const { requests } = transport(t)
    const config = options()
    config.target = 'first'
    config.onSession = (session, signal) => {
      if (session.target === 'first') signal!.addEventListener('abort', controller[action], { once: true })
    }
    const controller = createTusUploadController(config)
    t.after(controller.dispose)
    assert.ok(await controller.start(file))
    await new Promise(resolve => setImmediate(resolve))
    config.target = 'second'
    assert.equal(await controller.start(new File([file], 'second.mp4', { type: file.type })), null)
    assert.deepEqual(requests, ['POST /admin/uploads', 'PATCH /admin/uploads/one'])
    assert.equal(controller.getState().uploading, false)
    assert.equal(controller.getState().paused, action === 'pause')
    if (action === 'pause') {
      assert.equal(controller.getState().status?.name, 'second.mp4')
      assert.equal(await controller.resume(), result)
    } else assert.equal(controller.getState().status, null)
  })

  for (const strict of [false, true]) test(`React TUS ${mode}: a child layout uses the committed file and destination (strict=${strict})`, async t => {
    const { browser, requests, chunks } = transport(t, (method, url) => method === 'POST'
      ? { status: 201, headers: { Location: url + '/one' } } : undefined)
    // Both components render null. React DOM only needs a fragment for event delegation.
    Object.assign(browser, { document, HTMLIFrameElement: class {} })
    const fragment = Object.assign(new EventTarget(), { nodeType: 11, ownerDocument: document })
    const root = createRoot(fragment as unknown as DocumentFragment)
    const completed: string[] = []
    const sessions: string[] = []
    let upload!: Promise<string | null>
    function Child({ start, input }: { start: ReturnType<typeof useReactTusUpload>['start'], input: File }) {
      useLayoutEffect(() => { upload = start(input) }, [input, start])
      return null
    }
    function Parent({ id, input }: { id: string, input: File }) {
      const endpoint = '/admin/' + id
      const { start } = useReactTusUpload({
        ...mode === 'custom' ? { endpoint } : { client: { endpoint, statusUrl: endpoint + '/status', chunkSize: 64 } },
        target: id,
        onSession(session) { sessions.push(session.target) },
        onComplete() { completed.push(id) },
      })
      return createElement(Child, { start, input })
    }
    const flag = 'IS_REACT_ACT_ENVIRONMENT'
    const original = Object.getOwnPropertyDescriptor(globalThis, flag)
    Object.defineProperty(globalThis, flag, { configurable: true, value: true })
    try {
      for (const id of ['first', 'second']) {
        const element = createElement(Parent, { id, input: new File([id], id + '.mp4') })
        await act(() => root.render(strict ? createElement(StrictMode, null, element) : element))
        await act(async () => { assert.ok(await upload, id) })
      }
      assert.deepEqual(requests, ['POST /admin/first', 'PATCH /admin/first/one', 'POST /admin/second', 'PATCH /admin/second/one'])
      assert.deepEqual(await Promise.all(chunks.map(chunk => chunk.text())), ['first', 'second'])
      assert.deepEqual(sessions, ['first', 'second'])
      assert.deepEqual(completed, ['first', 'second'])
    } finally {
      await act(() => root.unmount())
      if (original) Object.defineProperty(globalThis, flag, original)
      else Reflect.deleteProperty(globalThis, flag)
    }
  })

  test(`TUS ${mode}: cancelling a settled upload retires its session before a new start`, async t => {
    const { requests } = transport(t)
    let first!: AbortSignal
    const controller = createTusUploadController({ ...options(), onSession(_, signal) {
      if (first) return
      first = signal!
      first.addEventListener('abort', controller.reset, { once: true })
    } })
    t.after(controller.dispose)
    assert.equal(await controller.start(file), result)
    assert.equal(first.aborted, false)
    const cancel = controller.cancel()
    const aborted = first.aborted
    const next = controller.start(new File(['new'], 'next.mp4'))
    await cancel
    assert.equal(aborted, true)
    assert.equal(await next, result)
    assert.equal(controller.getState().receipt, result)
    assert.deepEqual(requests, ['POST /admin/uploads', 'PATCH /admin/uploads/one', 'POST /admin/uploads', 'PATCH /admin/uploads/one'])
  })

  test(`TUS ${mode}: layout replay can start a file before the store subscribes again`, async t => {
    const { requests } = transport(t)
    const controller = createTusUploadController(options())
    const unmount = controller.mount()
    const initial = controller.start(file)
    unmount()
    assert.equal(await controller.start(file), null)
    const cleanup = controller.mount()
    t.after(cleanup)
    const replay = controller.start(file)
    t.after(controller.subscribe(() => {}))
    assert.equal(await initial, null)
    assert.equal(await replay, result)
    assert.deepEqual(requests, ['POST /admin/uploads', 'PATCH /admin/uploads/one'])
  })

  for (const change of ['owner', 'login', 'reset', 'cancel', 'pause', 'none'] as const) {
    test(`Vue TUS ${mode}: start under a new owner with synchronous abort action ${change}`, async t => {
      const { meta, tab, requests, storage } = transport(t, (method, url) => method === 'POST'
        ? { status: 201, headers: { Location: url + '/one' } } : undefined)
      if (change === 'login') tab.clear() // No durable marker to catch the stale login.
      const scope = effectScope()
      t.after(() => scope.stop())
      const config = options()
      const sessions: string[] = []
      function select(id: string) {
        config.ownerScope = id
        config.target = id
        if (config.client) config.client.endpoint = '/admin/' + id
        else config.endpoint = '/admin/' + id
      }
      select('first')
      config.onSession = ({ target }, signal) => {
        sessions.push(target)
        if (target !== 'first') return
        signal!.addEventListener('abort', () => {
          if (change === 'owner') select('third')
          else if (change === 'login') {
            meta.set('flint-session-binding', 'c'.repeat(64))
            tab.set('flint:history-session:/admin/', 'c'.repeat(64))
          } else if (change !== 'none') void upload[change]()
        }, { once: true })
      }
      const upload = scope.run(() => useTusUpload(config))!
      assert.ok(await upload.start(file))
      select('second')
      const saved = await upload.start(file)
      if (change !== 'none') {
        assert.equal(saved, null)
        assert.deepEqual(requests, ['POST /admin/first', 'PATCH /admin/first/one'])
        assert.deepEqual(sessions, ['first'])
        assert.equal(storage.size, 0)
        assert.equal(upload.state.value.uploading, false)
        assert.equal(upload.state.value.paused, change === 'pause')
        if (change !== 'pause') {
          assert.equal(await upload.resume(), null)
          assert.equal(upload.state.value.status, null)
          return
        }
        assert.ok(await upload.resume())
      } else assert.ok(saved)
      assert.deepEqual(sessions, ['first', 'second'])
      assert.deepEqual(requests.slice(2), ['POST /admin/second', 'PATCH /admin/second/one'])
    })
  }

  for (const action of ['pause', 'cancel', 'resume'] as const) {
    test(`Vue TUS ${mode}: ${action} cannot act on a file started while checking ownership`, async t => {
      const patch = deferred<void>()
      const release = deferred<Reply>()
      const { requests } = transport(t, method => {
        if (method === 'PATCH' && !next) {
          patch.resolve()
          return release.promise
        }
      })
      const scope = effectScope()
      t.after(() => scope.stop())
      const config = options()
      config.ownerScope = 'first'
      let next: Promise<string | null> | undefined
      config.onSession = (session, signal) => {
        if (session.target !== target) return
        signal!.addEventListener('abort', () => {
          config.target = 'latest'
          next = upload.start(new File([file], 'new.mp4', { type: file.type }))
          if (action === 'resume') upload.pause()
        }, { once: true })
      }
      const upload = scope.run(() => useTusUpload(config))!
      const first = upload.start(file)
      await patch.promise
      config.ownerScope = 'second'
      const performed = upload[action]()
      release.resolve({ status: 503 })
      assert.equal(await first, null)
      assert.ok(next)
      if (action === 'resume') {
        assert.equal(await performed, null)
        assert.equal(await next, null)
        assert.ok(upload.state.value.paused)
        assert.equal(upload.state.value.status?.name, 'new.mp4')
        assert.equal(await upload.resume(), result)
      } else {
        await performed
        assert.equal(await next, result)
      }
      assert.equal(upload.state.value.receipt, result)
      assert.deepEqual(requests, ['POST /admin/uploads', 'PATCH /admin/uploads/one', 'POST /admin/uploads', 'PATCH /admin/uploads/one'])
    })
  }

  for (const action of ['pause', 'reset', 'cancel', 'replace', 'dispose'] as const) {
    test(`TUS ${mode}: a new upload started from an abort handler respects ${action}`, async t => {
      const { requests } = transport(t)
      const config = options()
      let next: Promise<string | null> | undefined
      let cancelled: Promise<void> | undefined
      let immediate: ReturnType<typeof controller.getState> | undefined
      config.onSession = (session, signal) => {
        if (session.target !== target) return
        signal!.addEventListener('abort', () => {
          config.target = 'latest'
          next = controller.start(new File([file], 'latest.mp4', { type: file.type }))
        }, { once: true })
        if (action === 'replace') {
          config.target = 'intermediate'
          cancelled = controller.start(file).then(value => { assert.equal(value, null) })
        } else if (action === 'cancel') cancelled = controller.cancel()
        else controller[action]()
        immediate = controller.getState()
      }
      const controller = createTusUploadController(config)
      t.after(controller.dispose)
      assert.equal(await controller.start(file), null)
      await cancelled
      assert.ok(next)
      const saved = await next
      assert.equal(immediate?.paused, false)
      if (action === 'dispose') {
        assert.equal(immediate?.status, null)
        assert.equal(saved, null)
        assert.deepEqual(requests, ['POST /admin/uploads'])
      } else {
        assert.equal(immediate?.status?.name, 'latest.mp4')
        assert.equal(immediate?.uploading, true)
        assert.equal(saved, result)
        assert.equal(controller.getState().receipt, result)
        assert.equal(requests.filter(request => request === 'POST /admin/uploads').length, 2)
      }
    })
  }

  test(`TUS ${mode}: the first render and immediate pause cannot change the relative destination`, async t => {
    const { requests, fetchStatus, browser } = transport(t)
    browser.location.href = origin + '/admin/edit'
    const config = options()
    if (config.client) Object.assign(config.client, { endpoint: 'uploads', statusUrl: 'status' })
    else config.endpoint = 'uploads'
    const controller = createTusUploadController(config)
    t.after(controller.dispose)
    t.after(controller.subscribe(() => { browser.location.href = origin + '/admin/different/edit' }))
    const first = controller.start(file)
    controller.pause()
    assert.equal(await first, null)
    const resumed = await controller.resume()
    assert.deepEqual(requests, ['POST /admin/uploads', 'PATCH /admin/uploads/one'])
    assert.equal(resumed, result)
    if (config.client) {
      // Receipt verification and the processing watcher each read the status.
      await new Promise(resolve => setImmediate(resolve))
      const urls = fetchStatus.mock.calls.map(call => new URL(call.arguments[0], origin).pathname)
      assert.deepEqual(urls, ['/admin/uploads/one/complete', '/admin/status', '/admin/status'])
    }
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
      assert.equal(controller.getState().error, 'Invalid upload URL.')
    }
    assert.deepEqual(events, [])
    assert.deepEqual(requests, Array(invalid.length).fill('POST /admin/uploads'))
    controller.dispose()
  })
}

for (const stage of ['complete', 'receipt', 'processing']) test(`TUS client: revoke stale ${stage} responses and associated status`, async t => {
  const { fetchStatus, browser, local, requests } = transport(t)
  const pending = deferred<Response>()
  const sent = deferred<AbortSignal>()
  const stages = ['complete', 'receipt', 'processing']
  let call = 0
  fetchStatus.mock.mockImplementation(async (url: string, init?: RequestInit) => {
    if (stages[call++] === stage) {
      sent.resolve(init!.signal!)
      return pending.promise
    }
    return Response.json(url.endsWith('/complete') ? { file: { id: 'receipt' } } : { ready: true })
  })
  const complete = t.mock.fn()
  const error = t.mock.fn()
  const controller = createTusUploadController({
    client: { endpoint, statusUrl: '/status', chunkSize: 64 }, target, onComplete: complete, onError: error,
  })
  const start = controller.start(file)
  const signal = await sent.promise
  assert.equal(controller.getState().status?.step, stage === 'processing' ? 'ready' : 'finalizing')
  if (stage === 'processing') assert.equal(await start, 'receipt')
  const key = 'flint:tus-session:%2Fadmin%2F'
  local.set(key, 'other-session')
  browser.dispatchEvent(Object.assign(new Event('storage'), { key }))
  assert.equal(signal.aborted, true)
  pending.resolve(Response.json({ file: { id: 'late' }, ready: true, processing: 'ready' }))
  assert.equal(await start, stage === 'processing' ? 'receipt' : null)
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(controller.getState().status, null)
  assert.equal(controller.getState().receipt, null)
  assert.equal(error.mock.callCount(), 0)
  assert.equal(complete.mock.callCount(), Number(stage === 'processing'))
  assert.equal(call, stages.indexOf(stage) + 1)
  assert.equal(await controller.start(file), null)
  assert.equal(local.get(key), 'other-session')
  assert.deepEqual(requests, ['POST /admin/uploads', 'PATCH /admin/uploads/one'])
  controller.dispose()
})

test('TUS client: a lost completion reply stays unconfirmed until a verified reselect', async t => {
  const { requests, fetchStatus, chunks, webStorage, reload } = transport(t, method => method === 'HEAD'
    ? { status: 200, headers: { 'Upload-Length': '5', 'Upload-Offset': '5' } } : undefined)
  await webStorage()
  fetchStatus.mock.mockImplementationOnce(async () => { throw new Error('private-location') })
  const complete = t.mock.fn()
  const sessions: TusUploadSession[] = []
  const config = { client: { endpoint, statusUrl: '/status', chunkSize: 64 }, target,
    onSession(session: TusUploadSession) { sessions.push(session) }, onComplete: complete }
  const first = createTusUploadController(config)
  assert.equal(await first.start(file), null)
  assert.equal(first.getState().receipt, null)
  assert.equal(first.getState().status?.step, 'failed')
  assert.equal(first.getState().status?.percent, 100)
  assert.equal(first.getState().error, 'Upload failed.')
  assert.equal(complete.mock.callCount(), 0)
  assert.equal(fetchStatus.mock.callCount(), 1)
  first.dispose()
  await reload()
  const next = createTusUploadController(config)
  assert.equal(await next.start(file), 'receipt')
  assert.deepEqual(sessions, [created, resumed])
  assert.deepEqual(requests, ['POST /admin/uploads', 'PATCH /admin/uploads/one', 'HEAD /admin/uploads/one'])
  assert.equal(chunks.length, 1)
  assert.deepEqual(complete.mock.calls.map(call => call.arguments), [['receipt']])
  next.dispose()
})

test('TUS client: direct uploads never expose transport or malformed JSON details', async t => {
  let deny = true
  const { fetchStatus } = transport(t, method => deny && method === 'POST'
    ? { status: 400, body: 'private-response' } : undefined)
  const upload = () => uploadTusWithStatus(file, target, { endpoint, statusUrl: '/status', chunkSize: 64 },
    new AbortController().signal, () => {})
  const safe = (error: Error) => {
    assertUploadError(error, 'Upload failed.')
    return true
  }
  await assert.rejects(upload(), safe)
  deny = false
  fetchStatus.mock.mockImplementation(async () => new Response('private-response'))
  await assert.rejects(upload(), safe)
  fetchStatus.mock.mockImplementation(async (url: string) => url.endsWith('/complete')
    ? Response.json({ file: { id: 'receipt' } }) : new Response('private-status'))
  await assert.rejects(upload(), safe)
  fetchStatus.mock.mockImplementation(async (url: string) => { throw new Error('private-error ' + url) })
  await assert.rejects(upload(), safe)
})

for (const { status, pause, fallback } of [
  { status: 200, pause: false }, { status: 200, pause: true },
  { status: 403, pause: false }, { status: 404, pause: true },
  { status: 404, pause: false, fallback: true },
]) test(`TUS: cancellation preserves candidates on late HEAD ${status} (pause=${pause}, fallback=${!!fallback})`, async t => {
  const head = deferred<void>()
  const pending = deferred<Reply>()
  const { requests, storage } = transport(t, method => {
    if (method === 'HEAD') {
      head.resolve()
      return pending.promise
    }
  }, key => {
    storage.set(key, location)
    return location
  })
  const sessions: TusUploadSession[] = []
  const config = fallback
    ? { client: { endpoint, statusUrl: '/status', chunkSize: 64, processingRequired: true, processingMetadata: { format: 'webm' } } }
    : { endpoint }
  const controller = createTusUploadController({ ...config, target, onSession(session) { sessions.push(session) } })
  const start = controller.start(file)
  await Promise.race([head.promise, start.then(() => assert.fail('upload ended before HEAD'))])
  if (pause) controller.pause()
  await controller.cancel()
  pending.resolve({ status, headers: { 'Upload-Length': '8', 'Upload-Offset': '0' } })
  assert.equal(await start, null)
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(requests, ['HEAD /admin/uploads/one'])
  assert.deepEqual([...storage.values()], fallback ? [location, location] : [location])
  assert.deepEqual(sessions, [])
  controller.dispose()
})

for (const replaced of [false, true]) test(`TUS custom: cancellation during resume honors the confirmed URL (replaced=${replaced})`, async t => {
  const head = deferred<void>()
  const pending = deferred<Reply>()
  const { requests, storage } = transport(t, method => {
    if (method === 'HEAD') {
      head.resolve()
      return pending.promise
    }
  })
  const controller = createTusUploadController({ endpoint, target, onSession() { controller.pause() } })
  assert.equal(await controller.start(file), null)
  if (replaced) for (const key of storage.keys()) storage.set(key, location + '-other')
  const resume = controller.resume()
  await Promise.race([head.promise, resume.then(() => assert.fail('upload ended before HEAD'))])
  await controller.cancel()
  pending.resolve({ status: 200, headers: { 'Upload-Length': '5', 'Upload-Offset': '0' } })
  assert.equal(await resume, null)
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(requests, replaced
    ? ['POST /admin/uploads', 'HEAD /admin/uploads/one-other']
    : ['POST /admin/uploads', 'HEAD /admin/uploads/one', 'DELETE /admin/uploads/one'])
  assert.deepEqual([...storage.values()], replaced ? [location + '-other'] : [])
  controller.dispose()
})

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

for (const length of ['5', '3']) test(`TUS client: unverified legacy HEAD with length ${length} falls back to creation`, async t => {
  const headers = { 'Upload-Offset': length, 'Upload-Length': length }
  const { requests } = transport(t, method => method === 'HEAD' ? { status: 200, headers } : undefined,
    key => key.endsWith(':legacy-' + file.lastModified) ? location + '-legacy' : undefined)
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

test('TUS client: only a scoped legacy upload with the exact server prefix can send the remaining bytes', async t => {
  const digest = await uploadFingerprint(file.slice(0, 2), new AbortController().signal)
  const { requests, chunks, webStorage, reload, local } = transport(t, (method, _, headers) => {
    if (method === 'HEAD') {
      assert.equal(headers.get('X-Flint-Upload-Prefix'), '1')
      return { status: 200, headers: { 'Upload-Length': '5', 'Upload-Offset': '2', 'X-Flint-Upload-Prefix': digest } }
    }
    if (method === 'POST' && requests.length > 1) return { status: 413 }
  })
  await webStorage()
  const config = { client: { endpoint, statusUrl: '/status', chunkSize: 64 }, target }
  const first = createTusUploadController({ ...config, onSession() { first.pause() } })
  assert.equal(await first.start(file), null)
  first.dispose()
  const key = [...local.keys()].find(key => key.startsWith('tus::flint-tus:'))!
  const legacy = key.replace(/:[0-9a-f]{64}::[^:]+$/, ':legacy-' + file.lastModified + '::legacy')
  assert.notEqual(key, legacy)
  local.set(legacy, local.get(key)!)
  local.delete(key)
  await reload()

  const sessions: TusUploadSession[] = []
  const next = createTusUploadController({ ...config, onSession(session) { sessions.push(session) } })
  assert.equal(await next.start(new File(['Xideo'], file.name, { lastModified: file.lastModified })), null)
  assert.deepEqual(sessions, [])
  assert.equal(chunks.length, 0)
  assert.ok(local.has(legacy))
  assert.equal(await next.start(file), 'receipt')
  assert.deepEqual(sessions, [resumed])
  assert.deepEqual(requests, ['POST /admin/uploads', 'HEAD /admin/uploads/one', 'POST /admin/uploads',
    'HEAD /admin/uploads/one', 'PATCH /admin/uploads/one'])
  assert.deepEqual(await Promise.all(chunks.map(chunk => chunk.text())), ['deo'])
  assert.ok(!local.has(legacy))
  next.dispose()
})

test('Training desk: separate files, draft acknowledgement, uncertain processing and a stale job read', async t => {
  const draft = '/admin/training/1/draft'
  const video = origin + draft + '/recordings/private-video'
  const { requests, webStorage } = transport(t, (method, url) => {
    if (method === 'POST' && url.endsWith('/recordings')) return { status: 201, headers: { Location: video } }
    if (method === 'HEAD') return { status: 200, headers: { 'Upload-Length': '6', 'Upload-Offset': '3' } }
  })
  await webStorage()
  const row = { id: '1', draft, handouts: endpoint, preview: '', publish: '', sections: { heading: {}, venue: {} } }
  const attachments: Attachment[] = []
  const recordings: Attachment[] = []
  const sent: unknown[] = []
  let reads = 0
  const late = deferred<Response>()
  const request: Parameters<typeof materialUpload>[3] = async <T>(url: string, init: { method: string; body?: unknown }) => {
    if (init.method === 'POST') {
      sent.push({ url, session: init.body })
      return { response: new Response(null, { status: 204 }), data: undefined as T }
    }
    assert.equal(url, draft + '/recording')
    if (++reads === 1) throw new Error('private-status')
    return { response: reads === 2 ? Response.json({}) : await late.promise, data: { processing: reads === 2 ? 'pending' : 'ready' } as T }
  }
  const handout = createTusUploadController(materialUpload('handout', 'owner', row, request, result => {
    attachments.push(result)
    if (result.status === 'created') handout.pause()
  }))
  const recording = createTusUploadController(materialUpload('recording', 'owner', row, request, result => recordings.push(result)))
  const selected = handout.start(new File(['lesson'], 'plan.txt'))
  assert.equal(await recording.start(file), video)
  assert.equal(await selected, null)
  assert.equal(handout.getState().paused, true)
  assert.equal(recording.getState().status?.step, 'ready')
  assert.equal(await handout.resume(), location)
  assert.deepEqual(recordings.map(value => value.status), ['created'])
  await recordings.at(-1)!.check!()
  assert.equal(recordings.at(-1)!.status, 'unknown')
  await recordings.at(-1)!.check!()
  assert.equal(recordings.at(-1)!.status, 'processing')
  const polling = recordings.at(-1)!.check!()
  recording.reset()
  late.resolve(Response.json({}))
  await polling
  assert.deepEqual(recordings.map(value => value.status), ['created', 'checking', 'unknown', 'checking', 'processing', 'checking'])
  assert.equal(requests.filter(line => line.startsWith('POST')).length, 2)
  assert.equal(sent.length, 3)
  assert.deepEqual(new Set(sent), new Set([
    { url: draft, session: { ...created, target: 'training:1' } },
    { url: draft, session: { ...resumed, target: 'training:1' } },
    { url: draft + '/recording', session: { ...created, target: 'recording:1', uploadUrl: video } },
  ]))
  assert.deepEqual(attachments.map(item => item.status), ['created', 'resumed'])
  assert.doesNotMatch(JSON.stringify({ recordings, attachments }), /private-|panel\.test/)
  assert.equal(materialLabels('ru').attachment('recording', 'processing'), 'Запись обрабатывается')
  assert.equal(materialLabels('en').attachment('handout', 'resumed'), 'Draft handout resumed')
  handout.dispose()
  recording.dispose()
})

test('TUS: an independently bound custom draft and a built-in field do not displace each other', async t => {
  let seq = 0
  const { requests, webStorage, local } = transport(t, method => method === 'POST'
    ? { status: 201, headers: { Location: location + ++seq } } : undefined)
  await webStorage()
  const draft = createTusUploadController({ endpoint, target, ownerScope: 'workspace',
    onSession(event) { if (event.kind === 'created') draft.pause() },
  })
  const field = createTusUploadController({ client: { endpoint, statusUrl: '/status', chunkSize: 64 }, target,
    onSession(event) { if (event.kind === 'created') field.pause() },
  })
  assert.equal(await draft.start(file), null)
  assert.equal(await field.start(file), null)
  assert.equal([...local.keys()].filter(key => key.startsWith('tus::')).length, 2)
  assert.equal(await draft.resume(), location + '1')
  assert.equal(await field.resume(), 'receipt')
  assert.deepEqual(requests, ['POST /admin/uploads', 'POST /admin/uploads', 'HEAD /admin/uploads/one1',
    'PATCH /admin/uploads/one1', 'HEAD /admin/uploads/one2', 'PATCH /admin/uploads/one2'])
  assert.equal([...local.keys()].filter(key => key.startsWith('tus::')).length, 0)
  draft.dispose()
  field.dispose()
})

test('TUS: invalid or unavailable document bindings cannot read or persist a candidate', async t => {
  const { meta, tab, storage, requests, browser } = transport(t, undefined, () => location + '-stale')
  const config = { client: { endpoint, statusUrl: '/status', chunkSize: 64 }, target }
  const first = createTusUploadController(config)
  tab.set('flint:history-session:/admin/', 'bad-binding')
  assert.equal(await first.start(file), null)
  assert.deepEqual(requests, [])
  tab.clear()
  assert.equal(await first.start(file), 'receipt')
  meta.set('flint-base-path', '/bad//mount')
  assert.equal(await first.start(file), 'receipt')
  meta.set('flint-base-path', '/admin')
  t.mock.method(browser.sessionStorage, 'getItem', () => { throw new Error('unavailable') })
  assert.equal(await first.start(file), 'receipt')
  const custom = createTusUploadController({ endpoint, target, ownerScope: 'explicit' })
  assert.equal(await custom.start(file), location)
  assert.deepEqual(requests, Array(4).fill(['POST /admin/uploads', 'PATCH /admin/uploads/one']).flat())
  assert.equal(storage.size, 0)
  custom.dispose()
  first.dispose()
})

test('Vue TUS: changing owner aborts an in-flight DELETE and suppresses retries', async t => {
  const terminating = deferred<void>()
  const pending = deferred<Reply>()
  const { requests, aborted } = transport(t, method => {
    if (method === 'DELETE') {
      terminating.resolve()
      return pending.promise
    }
  })
  const scope = effectScope()
  const options = ref<UseTusUploadOptions>({ ownerScope: 'first', endpoint, target, onSession() { upload.pause() } })
  const upload = scope.run(() => useTusUpload(options))!
  assert.equal(await upload.start(file), null)
  const cancelled = upload.cancel()
  await terminating.promise
  options.value.ownerScope = 'next'
  assert.ok(aborted.includes('DELETE'))
  pending.resolve({ status: 503 })
  await cancelled
  assert.deepEqual(requests, ['POST /admin/uploads', 'DELETE /admin/uploads/one'])
  assert.equal(upload.state.value.status, null)
  scope.stop()
})
