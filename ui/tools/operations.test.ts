import { ensureLocale } from '../src/shared/locale.ts'
import assert from 'node:assert/strict'
import { setImmediate } from 'node:timers/promises'
import test, { type TestContext } from 'node:test'

import type { ListProps } from '../src/shared/contracts.ts'
import { createImportPreview, importView } from '../src/shared/importPreview.ts'
import { createListExport } from '../src/shared/listExport.ts'
import { createOperations, type Operation, type OperationPage, type OperationRow } from '../src/shared/operations.ts'
import { queueCommand } from '../src/shared/operationQueue.ts'
import { createOperationsPage, operationView } from '../src/shared/operationView.ts'

const operation: Operation = {
  id: 'op1', kind: 'export', status: 'queued', resource: 'orders', format: 'csv', attempt: 1,
  processed: 0, rows: 0, skipped: 0, createdAt: '2026-12-13T12:00:00Z', unread: false,
}
const center = { url: '/panel/operations', active: 1, unread: 0 }
const preview: Operation = {
  ...operation, kind: 'import.preview', status: 'ready', previewUrl: '/review', applyUrl: '/apply', remapUrl: '/remap',
}
const options = { url: preview.previewUrl!, operation: preview, applyUrl: preview.applyUrl, formats: [] }
const data = {
  ready: true, headers: ['Name', 'SKU'], fields: [{ key: 'name', label: 'Name' }], sample: ['Lamp', 'abc'],
  mapping: { name: 1 }, total: 1, create: 1, update: 0, conflicts: 0, invalid: 0, errorCount: 0, errors: [],
  rows: [{ number: 2, status: 'create', values: { name: 'Lamp' } }], canApply: true,
}
const accepted = (op = operation) => Response.json(op, { status: 202 })

await ensureLocale('ru')

const mount = '/teams/desk'
const url = mount + '/operations'
const list = url + '?list=1'
const job: Extract<OperationRow, { kind: 'external' }> = {
  ...operation, kind: 'external', id: 'report', title: 'Daily report', titles: { ru: 'Ежедневный отчёт' },
  resource: '', format: '', attempt: 0, processed: 4, total: 10, detailUrl: mount + '/reports/1?day=today',
  cancelUrl: url + '/opaque-A_1/cancel', retryUrl: url + '/opaque.B-2/retry',
}
const jobs: OperationPage = { url, scope: 'actor', active: 3, unread: 2, items: [job], next: list + '&after=first' }

function openOperations(t: TestContext, page = jobs) {
  const token = { content: 'token' }
  const tab = Object.assign(new EventTarget(), {
    hidden: false,
    querySelector: (key: string) => key.includes('flint-base-path') ? { content: mount } :
      key.includes('flint-session-binding') ? { content: 'binding' } : key.includes('csrf-token') ? token : null,
  })
  Object.assign(globalThis, { document: tab, window: { location: { href: 'https://test.local' + url } } })
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const requests: {
    path: string, method: string, headers: Headers, body: unknown, signal: AbortSignal,
    reply(response: Response | Error): Promise<void>
  }[] = []
  t.mock.method(globalThis, 'fetch', (path: string, init: RequestInit) => new Promise<Response>((resolve, reject) => {
    requests.push({
      path, method: init.method!, headers: new Headers(init.headers), body: init.body, signal: init.signal!,
      async reply(response) {
        // The transport can deliver data or a denial despite an abort.
        if (response instanceof Error) reject(response)
        else resolve(response)
        await setImmediate()
      },
    })
  }))
  const controller = createOperationsPage(page)
  const stop = controller.subscribe(() => {})
  const cleanups = [stop]
  t.after(() => {
    for (const cleanup of cleanups) cleanup()
    Reflect.deleteProperty(globalThis, 'document')
    Reflect.deleteProperty(globalThis, 'window')
  })
  return {
    controller, requests, stop, cleanups, token, tab,
    calls: () => requests.map(request => request.method + ' ' + request.path),
    hide(hidden: boolean) { tab.hidden = hidden; tab.dispatchEvent(new Event('visibilitychange')) },
  }
}

test('external jobs show host titles, progress and the matching localized action only', t => {
  openOperations(t)
  for (const [status, en, ru, action, translated, progress] of [
    ['queued', 'Queued', 'В очереди', 'Cancel operation', 'Отменить операцию', true],
    ['running', 'Running', 'Выполняется', 'Cancel operation', 'Отменить операцию', true],
    ['failed', 'Failed', 'Ошибка', 'Retry operation', 'Повторить операцию', false],
    ['ready', 'Ready', 'Готово', undefined, undefined, false],
    ['expired', 'Expired', 'Срок хранения истёк', undefined, undefined, false],
  ] as const) {
    const row = { ...job, status, code: 'mcp_stopped', reportUrl: '/obsolete', expiresAt: operation.createdAt }
    for (const [language, title, label, command, counts] of [
      ['en', 'Daily report', en, action, '4 of 10'],
      ['ru', 'Ежедневный отчёт', ru, translated, '4 из 10'],
    ] as const) {
      const view = operationView(row, language, url)
      assert.deepEqual([view.title, view.status, view.action, view.progress, view.showProgressBar],
        [title, label, command, counts, progress])
      assert.equal(view.detailUrl, job.detailUrl)
      assert.equal(view.canOpen, false)
      assert.equal(view.reason, undefined)
      assert.ok(!view.expires)
    }
  }
  for (const [total, en, ru] of [[undefined, 'Processed · 0', 'Обработано · 0'], [0, '0 of 0', '0 из 0']] as const) {
    const row = { ...job, total, processed: 0 }
    assert.equal(operationView(row, 'en').progress, en)
    assert.equal(operationView(row, 'ru').progress, ru)
    assert.equal(operationView(row, 'en').showProgressBar, false)
  }
})

test('only explicit scoped grants can be displayed or posted on the current row', async t => {
  const invalid = [undefined, '', '/teams/operations/one/cancel', url + '-other/one/cancel',
    url + '/one/retry', url + '/one/cancel?id=2', url + '/one/cancel#fragment', url + '//cancel',
    url + '/a/b/cancel', url + '/../cancel', url + '/a%2fb/cancel', url + '/a\\b/cancel', 'https://host.test' + job.cancelUrl]
  const items = [
    ...invalid.map((cancelUrl, i) => ({ ...job, id: 'invalid' + i, cancelUrl })),
    { ...job, id: 'failed', status: 'failed' as const, retryUrl: undefined },
    { ...job, id: 'ready', status: 'ready' as const, unread: true, readUrl: '/mark', dismissUrl: '/dismiss', stopUrl: '/stop' },
    { ...job, id: 'expired', status: 'expired' as const },
    { ...operation, cancelUrl: job.cancelUrl },
  ]
  const { controller, requests } = openOperations(t, { ...jobs, items })
  for (const op of items) {
    assert.equal(operationView(op, 'en', url).action, undefined, op.id)
    void controller.runExternal(op)
  }
  const ready = items.find(row => row.id === 'ready')!
  void controller.markRead(ready)
  void controller.stop(ready)
  void controller.dismiss(ready)
  void controller.runExternal(job)
  await setImmediate()
  assert.equal(operationView(job, 'en', '/teams/operations').action, undefined)
  assert.equal(requests.length, 0)
  for (const detailUrl of ['https://host.test/x', '//host.test/x', 'javascript:alert(1)', 'relative', job.cancelUrl, job.retryUrl,
    '/teams/reports', mount + '-other/report', mount + '/%2e%2e/out', mount + '/a%2fb', mount + '/a\\b']) {
    const view = operationView({ ...job, detailUrl }, 'en')
    assert.equal(view.detailUrl, undefined, detailUrl)
    assert.equal(view.title, job.title)
  }
})

for (const status of ['queued', 'running', 'failed'] as const) {
  test(`one ${status} command supersedes old polls and holds actions until a scoped GET`, async t => {
    const op = { ...job, status }
    const path = status === 'failed' ? job.retryUrl : job.cancelUrl
    const { controller, requests, calls } = openOperations(t, { ...jobs, items: [op] })
    t.mock.timers.tick(2500)
    await controller.runExternal({ ...op })
    assert.deepEqual(calls(), ['GET ' + list])
    const pending = controller.runExternal(op)
    assert.equal(requests[0].signal.aborted, true)
    assert.equal(controller.getState().pending, 'writing')
    await controller.runExternal(op)
    controller.refresh()
    controller.next()
    t.mock.timers.tick(30_000)
    assert.deepEqual(calls(), ['GET ' + list, 'POST ' + path])
    assert.equal(requests[1].body, '{}')
    await requests[1].reply(Response.json({ ok: true }))
    assert.equal(controller.getState().pending, 'checking')
    await controller.runExternal(op)
    controller.next()
    assert.deepEqual(calls(), ['GET ' + list, 'POST ' + path, 'GET ' + list])
    for (const req of requests) assert.equal(req.headers.get('X-Flint-Operation-Scope'), jobs.scope)
    const fresh = { ...op, status: 'ready', unread: true }
    await requests[2].reply(Response.json({ ...jobs, items: [fresh], active: 0, unread: 7 }))
    await pending
    await requests[0].reply(Response.json({}, { status: 401 }))
    assert.deepEqual(controller.getState().page.items, [fresh])
    assert.deepEqual(controller.getSummary(), { url, active: 0, unread: 7 })
    assert.ok(!controller.getState().pending && !controller.getState().uncertain && !controller.getState().error)
    await controller.runExternal(op)
    await controller.runExternal(controller.getState().page.items[0])
    t.mock.timers.tick(30_000)
    assert.equal(requests.length, 3)
  })
}

for (const [label, reply, uncertain] of [
  ['declared refusal', () => Response.json({ message: 'private' }, { status: 403 }), false],
  ['missing job', () => Response.json({}, { status: 404 }), false],
  ['stale job', () => Response.json({}, { status: 409 }), false],
  ['provider failure', () => Response.json({ ok: true }, { status: 503 }), true],
  ['lost response', () => new Error('private'), true],
  ['missing result', () => Response.json({}), true],
  ['negative result', () => Response.json({ ok: false }), true],
  ['non-boolean result', () => Response.json({ ok: 'true' }), true],
  ['pending', () => Response.json({ ok: true }, { status: 202 }), true],
  ['empty response', () => new Response(null, { status: 204 }), true],
  ['HTML', () => new Response('private'), true],
  ['malformed JSON', () => new Response('{', { headers: { 'Content-Type': 'application/json' } }), true],
  ['redirect', () => Object.defineProperty(Response.json({ ok: true }), 'redirected', { value: true }), true],
] as const) {
  test(`external ${label} is not a confirmation and only triggers a read`, async t => {
    const { controller, requests, calls } = openOperations(t)
    const command = controller.runExternal(job)
    await requests[0].reply(reply())
    assert.deepEqual(calls(), ['POST ' + job.cancelUrl, 'GET ' + list])
    assert.equal(controller.getState().pending, 'checking')
    await requests[1].reply(Response.json({ ...jobs, active: 0, items: [preview] }))
    await command
    const state = controller.getState()
    assert.equal(state.uncertain, uncertain)
    assert.equal(state.error, uncertain ? undefined : 'The operation could not be completed.')
    assert.deepEqual(state.page.items, [preview])
    assert.equal(state.pending, undefined)
    await controller.runExternal(job)
    t.mock.timers.tick(30_000)
    assert.equal(requests.length, 2)
  })
}

for (const status of [401, 403, 419]) {
  test(`external command ${status} invalidates stale scope without replay`, async t => {
    const { controller, requests, calls, token } = openOperations(t)
    const command = controller.runExternal(job)
    const headers = { 'X-Flint-CSRF-Recovery': 'same-session', 'X-Flint-CSRF-Mismatch': '1', 'X-Flint-CSRF-Token': 'fresh' }
    await requests[0].reply(Response.json({ code: 'operation_scope_changed' }, { status, headers }))
    await command
    if (status === 419) assert.equal(token.content, 'fresh')
    assert.equal(controller.getSummary(), null)
    assert.equal(controller.getState().denied, true)
    assert.deepEqual(controller.getState().page.items, [])
    controller.refresh()
    await controller.runExternal(job)
    assert.equal(createOperationsPage(jobs).getSummary(), null)
    assert.deepEqual(calls(), ['POST ' + job.cancelUrl])
  })
}

test('a local route refusal cannot dispatch a POST or become an uncertain result', async t => {
  const { controller, requests, tab } = openOperations(t)
  const policy = { independent: false, routes: [['panel', 'GET', url, '']] }
  Object.assign(tab, { head: { querySelector: () => ({ content: JSON.stringify(policy) }) } })
  const command = controller.runExternal(job)
  await setImmediate()
  assert.deepEqual(requests.map(r => [r.method, r.path]), [['GET', 'https://test.local' + list]])
  await requests[0].reply(Response.json({ ...jobs, items: [] }))
  await command
  assert.equal(controller.getState().error, 'The operation could not be completed.')
  assert.equal(controller.getState().uncertain, false)
})

test('an accepted command stays locked through a non-final list response', async t => {
  const { controller, requests, calls } = openOperations(t)
  const command = controller.runExternal(job)
  await requests[0].reply(Response.json({ ok: true }))
  await requests[1].reply(Response.json({ ...jobs, items: [], active: 0 }, { status: 202 }))
  await command
  assert.equal(controller.getState().error, 'Could not refresh operations.')
  assert.equal(controller.getState().pending, 'checking')
  assert.equal(controller.getState().uncertain, false)
  assert.equal(controller.getSummary()?.active, jobs.active)
  await controller.runExternal(job)
  controller.refresh()
  await requests[2].reply(Response.json({ ...jobs, items: [], active: 0 }))
  assert.equal(controller.getState().pending, undefined)
  assert.equal(controller.getSummary()?.active, 0)
  assert.deepEqual(calls(), ['POST ' + job.cancelUrl, 'GET ' + list, 'GET ' + list])
})

test('a hidden tab and a failed recheck keep an uncertain snapshot read-only until recovery', async t => {
  const { controller, requests, calls, hide } = openOperations(t)
  const command = controller.runExternal(job)
  hide(true)
  await requests[0].reply(new Error('offline'))
  await command
  assert.equal(controller.getState().uncertain, true)
  assert.equal(requests.length, 1)
  hide(false)
  await requests[1].reply(new Error('offline'))
  assert.equal(controller.getState().error, 'Could not refresh operations.')
  assert.equal(controller.getState().uncertain, true)
  assert.deepEqual(controller.getSummary(), { url, active: 3, unread: 2 })
  await controller.runExternal(job)
  controller.refresh()
  await requests[2].reply(Response.json({ ...jobs, items: [{ ...job, cancelUrl: undefined }] }))
  const state = controller.getState()
  assert.equal(state.pending, undefined)
  assert.equal(state.error, undefined)
  assert.equal(operationView(state.page.items[0], 'en').action, undefined)
  await controller.runExternal(state.page.items[0])
  assert.deepEqual(calls(), ['POST ' + job.cancelUrl, 'GET ' + list, 'GET ' + list])
})

test('a refusal survives a deferred check and only the latest scoped read can release the page', async t => {
  const { controller, requests, calls, hide } = openOperations(t)
  const command = controller.runExternal(job)
  hide(true)
  await requests[0].reply(Response.json({}, { status: 403 }))
  await command
  assert.equal(requests.length, 1)
  hide(false)
  controller.refresh()
  assert.equal(requests[1].signal.aborted, true)
  await requests[1].reply(Response.json(jobs))
  assert.equal(controller.getState().pending, 'checking')
  await requests[2].reply(Response.json({ ...jobs, items: [preview] }))
  assert.deepEqual(controller.getState().page.items, [preview])
  assert.equal(controller.getState().error, 'The operation could not be completed.')
  assert.deepEqual(calls(), ['POST ' + job.cancelUrl, 'GET ' + list, 'GET ' + list])
})

for (const phase of ['writing', 'checking'] as const) {
  test(`leaving while ${phase} ignores late replies and an old controller cannot target the next scope`, async t => {
    const { controller, requests, stop, cleanups } = openOperations(t)
    const pending = controller.runExternal(job)
    if (phase === 'checking') await requests[0].reply(Response.json({ ok: true }))
    stop()
    assert.equal(requests.at(-1)!.signal.aborted, true)
    const next = createOperationsPage({ ...jobs, scope: 'second', unread: 5 })
    cleanups.push(next.subscribe(() => {}))
    await requests.at(-1)!.reply(Response.json({}, { status: 401 }))
    await pending
    await controller.runExternal(job)
    controller.refresh()
    assert.equal(next.getSummary()?.unread, 5)
    assert.equal(requests.length, phase === 'writing' ? 1 : 2)
  })
}

test('resubscribing during a pending command checks once and ignores its late scope refusal', async t => {
  const { controller, requests, stop, cleanups, calls } = openOperations(t)
  const command = controller.runExternal(job)
  stop()
  cleanups.push(controller.subscribe(() => {}))
  assert.equal(controller.getState().pending, 'checking')
  await controller.runExternal(job)
  await requests[0].reply(Response.json({ code: 'operation_scope_changed' }, { status: 403 }))
  await command
  await requests[1].reply(Response.json({ ...jobs, items: [preview], active: 0 }))
  assert.equal(controller.getState().pending, undefined)
  assert.deepEqual(controller.getState().page.items, [preview])
  assert.deepEqual(controller.getSummary(), { url, active: 0, unread: 2 })
  assert.deepEqual(calls(), ['POST ' + job.cancelUrl, 'GET ' + list])
})

for (const status of [200, 403, 503]) {
  test(`restoring stale external props after a ${status} command requires a fresh scoped list`, async t => {
    const failed = { ...job, status: 'failed' as const }
    const original = { ...jobs, active: 0, items: [failed] }
    const { controller, requests, calls, cleanups, stop, hide } = openOperations(t, original)
    const command = controller.runExternal(failed)
    await requests[0].reply(Response.json({ ok: status === 200 }, { status }))
    const fresh = { ...original, items: status === 403 ? [] : [{ ...failed, status: 'ready' }] }
    await requests[1].reply(Response.json(fresh))
    await command
    stop()
    hide(true)
    const restored = createOperationsPage(structuredClone(original))
    assert.deepEqual(restored.getState().page.items, [])
    cleanups.push(restored.subscribe(() => {}))
    await restored.runExternal(failed)
    restored.next()
    assert.deepEqual(calls(), ['POST ' + failed.retryUrl, 'GET ' + list])
    hide(false)
    assert.equal(requests[2].headers.get('X-Flint-Operation-Scope'), jobs.scope)
    await requests[2].reply(new Error('offline'))
    assert.deepEqual(restored.getState().page.items, [])
    restored.refresh()
    await requests[3].reply(Response.json(fresh))
    assert.deepEqual(restored.getState().page.items, fresh.items)
    assert.equal(restored.getState().pending, undefined)
    assert.deepEqual(calls(), ['POST ' + failed.retryUrl, 'GET ' + list, 'GET ' + list, 'GET ' + list])
  })
}

for (const status of [200, 404, 503]) {
  test(`a stale cursor after a ${status} command restarts once and never repeats the write`, async t => {
    const { controller, requests, calls } = openOperations(t)
    controller.next()
    await requests[0].reply(Response.json({ ...jobs, next: undefined }))
    const command = controller.runExternal(controller.getState().page.items[0])
    await requests[1].reply(Response.json({ ok: status === 200 }, { status }))
    await requests[2].reply(Response.json({}, { status: 422 }))
    assert.deepEqual(calls(), ['GET ' + jobs.next, 'POST ' + job.cancelUrl, 'GET ' + jobs.next, 'GET ' + list])
    assert.equal(controller.getState().previous, false)
    assert.equal(controller.getState().pending, 'checking')
    controller.previous()
    await controller.runExternal(job)
    await requests[3].reply(Response.json({ ...jobs, active: 0, items: [] }))
    await command
    assert.equal(controller.getState().error, status === 404 ? 'The operation could not be completed.' : undefined)
    assert.equal(!!controller.getState().uncertain, status === 503)
    assert.equal(controller.getState().pending, undefined)
    assert.equal(requests.length, 4)
  })
}

test('a refused cursor and failed first page stay on the first URL without a retry loop', async t => {
  const { controller, requests, calls } = openOperations(t)
  controller.next()
  await requests[0].reply(Response.json({ ...jobs, next: undefined }))
  controller.refresh()
  await requests[1].reply(Response.json({}, { status: 422 }))
  assert.equal(requests[2]?.path, list)
  await requests[2].reply(Response.json({}, { status: 422 }))
  t.mock.timers.tick(60_000)
  assert.equal(controller.getState().error, 'Could not refresh operations.')
  assert.equal(controller.getState().previous, false)
  assert.deepEqual(controller.getState().page.items, [])
  controller.refresh()
  assert.deepEqual(calls(), ['GET ' + jobs.next, 'GET ' + jobs.next, 'GET ' + list, 'GET ' + list])
  await requests[3].reply(Response.json(jobs))
  assert.equal(controller.getState().pending, undefined)
})

test('partial pagination keeps healthy work, drops all old cursors and recovers on page one', async t => {
  const { controller, requests, calls } = openOperations(t)
  const partial = { ...jobs, active: 0, unread: 4, items: [preview, { ...job, status: 'failed' }], partial: true }
  controller.next()
  await requests[0].reply(Response.json(partial))
  assert.deepEqual(controller.getState().page.items, partial.items)
  assert.deepEqual(controller.getSummary(), { url, active: 0, unread: 4, partial: true })
  assert.equal(controller.getState().page.next, undefined)
  assert.equal(controller.getState().previous, false)
  controller.next()
  controller.previous()
  assert.deepEqual(calls(), ['GET ' + jobs.next])
  t.mock.timers.tick(8000)
  await requests[1].reply(Response.json(partial))
  t.mock.timers.tick(60_000)
  assert.deepEqual(calls(), ['GET ' + jobs.next, 'GET ' + list])
  controller.refresh()
  const renewal = { ...jobs, next: list + '&after=fresh' }
  await requests[2].reply(Response.json(renewal))
  assert.deepEqual(controller.getSummary(), { url, active: 3, unread: 2 })
  controller.next()
  await requests[3].reply(Response.json({ ...jobs, items: [] }))
  assert.equal(controller.getState().previous, true)
  assert.deepEqual(calls(), ['GET ' + jobs.next, 'GET ' + list, 'GET ' + list, 'GET ' + renewal.next])
})

test('an incomplete initial page cannot advance and only a fresh handle can dispatch', async t => {
  const { controller, requests, calls } = openOperations(t, { ...jobs, partial: true })
  controller.next()
  assert.equal(controller.getState().page.next, undefined)
  assert.equal(controller.getSummary()?.partial, true)
  controller.refresh()
  const rotated = { ...job, cancelUrl: url + '/new-handle/cancel' }
  await requests[0].reply(Response.json({ ...jobs, items: [rotated] }))
  await controller.runExternal(job)
  const pending = controller.runExternal(controller.getState().page.items[0])
  assert.deepEqual(calls(), ['GET ' + list, 'POST ' + rotated.cancelUrl])
  await requests[1].reply(Response.json({ ok: true }))
  await requests[2].reply(Response.json({ ...jobs, scope: 'new-owner' }))
  await pending
  assert.equal(controller.getSummary(), null)
  assert.equal(controller.getState().denied, true)
  assert.deepEqual(controller.getState().page.items, [])
})

test('pagination cannot turn a command URL into a GET or follow a different center', async t => {
  const { controller, requests, calls } = openOperations(t, { ...jobs, next: job.cancelUrl })
  assert.equal(controller.getState().page.next, undefined)
  controller.next()
  controller.refresh()
  await requests[0].reply(Response.json({ ...jobs, next: '/other/operations?list=1' }))
  assert.equal(controller.getState().page.next, undefined)
  controller.next()
  controller.refresh()
  await requests[1].reply(Response.json({ ...jobs, url: '/other/operations' }))
  assert.equal(controller.getState().denied, true)
  assert.equal(controller.getSummary(), null)
  assert.deepEqual(calls(), ['GET ' + list, 'GET ' + list])
})

test('invalid status, counts or progress cannot replace the last known list', async t => {
  const { controller, requests } = openOperations(t)
  const previous = controller.getSummary()
  for (const invalid of [
    { unread: -1 }, { active: Number.MAX_SAFE_INTEGER + 1 }, { partial: 'false' },
    ...[{ processed: -1 }, { processed: 1.5 }, { total: 3 }, { status: 'unknown' }, { title: '' },
      { kind: 'unknown' }].map(change => ({ items: [{ ...job, ...change }] })),
  ]) {
    controller.refresh()
    await requests.at(-1)!.reply(Response.json({ ...jobs, active: 10, ...invalid }))
    assert.equal(controller.getState().error, 'Could not refresh operations.')
    assert.equal(controller.getSummary(), previous)
    assert.deepEqual(controller.getState().page.items, [job])
  }
})

test('an external list item never confirms a native 202 or consumes its idempotency key', async t => {
  const { requests, controller } = openOperations(t)
  const enqueue = queueCommand()
  const send = () => enqueue(mount + '/export/queue', {}, new AbortController().signal)
  const bad = send()
  await requests[0].reply(Response.json(job, { status: 202 }))
  assert.equal((await bad)?.uncertain, true)
  assert.equal(requests.length, 1)
  assert.equal(controller.getSummary()?.active, jobs.active)
  const retry = send()
  assert.ok(requests[0].headers.get('Idempotency-Key'))
  assert.equal(requests[0].headers.get('Idempotency-Key'), requests[1].headers.get('Idempotency-Key'))
  await requests[1].reply(accepted())
  assert.equal(await retry, undefined)
  assert.equal(requests[2].method, 'GET')
  assert.equal(requests[2].path, list)
  await requests[2].reply(Response.json({ ...jobs, items: [operation, job], active: 4 }))
  assert.equal(controller.getSummary()?.active, 4)
})

test('queue export retains query, projection and IDs with a stable key across a lost response', async t => {
  const list: ListProps = {
    resource: { key: 'orders', title: 'Orders', fields: [], url: '/panel/orders', canCreate: false },
    exportQueueUrl: '/panel/orders/export/queue?sort=-id&filter.status=open', exportFormats: ['csv', 'xlsx'],
    exportUrl: '/panel/orders/export', exportContext: 'scope', exportMaxSelected: 500, page: 1, pageSize: 25, total: 200,
  }
  const calls: { url: string, body: URLSearchParams, key: string }[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    calls.push({ url, body: init.body as URLSearchParams, key: new Headers(init.headers).get('Idempotency-Key')! })
    if (calls.length === 1) throw new Error('lost response')
    return accepted()
  })
  const exporter = createListExport()
  exporter.apply(['total', 'id'])
  exporter.start()
  await exporter.queue(list, 'csv')
  await exporter.queue({ ...list, exportQueueUrl: undefined }, 'csv')
  exporter.toggle(['9007199254740993', '2'], true, 500)
  await exporter.queue({ ...list, exportMaxSelected: 1 }, 'csv')
  assert.equal(calls.length, 0)
  await exporter.queue(list, 'csv')
  assert.equal(exporter.getState().error, true)
  await exporter.queue(list, 'csv')
  assert.equal(exporter.getState().error, false)
  assert.ok(calls[0].key)
  assert.equal(calls[0].key, calls[1].key)
  assert.equal(calls[1].url, list.exportQueueUrl)
  assert.deepEqual(Object.fromEntries(calls[1].body), {
    format: 'csv', mode: 'selected', ids: '["9007199254740993","2"]', exportContext: 'scope', fields: '["total","id"]',
  })
  await exporter.queue(list, 'csv')
  assert.notEqual(calls[1].key, calls[2].key)
  exporter.exit()
  await exporter.queue(list, 'xlsx')
  assert.deepEqual(Object.fromEntries(calls[3].body), { format: 'xlsx', fields: '["total","id"]' })
})

test('operations poll only active work, pause hidden tabs, resume and paginate using server URLs', async t => {
  const tab = Object.assign(new EventTarget(), { hidden: false, querySelector: () => null })
  Object.defineProperty(globalThis, 'document', { configurable: true, value: tab })
  t.after(() => Reflect.deleteProperty(globalThis, 'document'))
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const ready = { ...operation, status: 'ready', unread: true, readUrl: '/mark' }
  const first = { ...center, items: [ready], active: 0, unread: 1, next: '/panel/operations?list=1&after=op1' }
  const requests: string[] = []
  const responses = [
    { ...center, items: [operation] }, first, { ...first, items: [], next: undefined },
    first, {}, { ...first, items: [{ ...ready, unread: false }], unread: 0 },
  ]
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    requests.push(init.method + ' ' + url)
    return Response.json(responses.shift())
  })
  const controller = createOperations(center, { ...center, items: [operation] })
  const stop = controller.subscribe(() => {})
  t.mock.timers.tick(3000)
  await setImmediate()
  tab.hidden = true
  tab.dispatchEvent(new Event('visibilitychange'))
  t.mock.timers.tick(30000)
  assert.deepEqual(requests, ['GET /panel/operations?list=1'])
  tab.hidden = false
  tab.dispatchEvent(new Event('visibilitychange'))
  await setImmediate()
  assert.equal(controller.getState().page.unread, 1)
  t.mock.timers.tick(30000)
  assert.equal(requests.length, 2)
  controller.next()
  await setImmediate()
  assert.equal(controller.getState().previous, true)
  assert.equal(controller.getState().page.items.length, 0)
  assert.equal(requests[2], 'GET ' + first.next)
  controller.previous()
  await setImmediate()
  assert.equal(controller.getState().previous, false)
  await controller.markRead(controller.getState().page.items[0])
  assert.deepEqual(requests.slice(-2), ['POST /mark', 'GET /panel/operations?list=1'])
  assert.equal(controller.getState().page.unread, 0)
  stop()
  tab.dispatchEvent(new Event('visibilitychange'))
  assert.equal(requests.length, 6)
})

test('progress reports actual counts, unknown totals and safe error messages in both languages', () => {
  assert.equal(operationView({ ...operation, processed: 80 }, 'en').progress, 'Processed 80 rows')
  const view = operationView({ ...operation, title: 'Demo orders', titles: { ru: 'Заказы' },
    status: 'ready', total: 12, processed: 11, skipped: 1 }, 'ru')
  assert.equal(view.title, 'Экспорт · Заказы · CSV')
  assert.equal(view.status, 'Готово')
  assert.equal(view.progress, '11 из 12 · Пропущено 1')
  assert.equal(view.download, 'Скачать CSV')
  assert.equal(operationView({ ...operation, code: 'selection_empty' }, 'ru').reason, 'Нет доступных записей, обновите выбор.')
  assert.equal(operationView({ ...operation, code: 'untrusted detail' }, 'en').reason, undefined)
})

test('row progress cannot confirm an import and reconciliation never opens a stale report', () => {
  const applying: Operation = { ...operation, kind: 'import.apply', status: 'running', processed: 20,
    total: 20, reportUrl: '/obsolete' }
  const running = operationView({ ...applying, processed: 9 }, 'en')
  assert.equal(running.showProgressBar, true)
  assert.equal(running.status, 'Running')
  const finalizing = operationView(applying, 'en')
  assert.equal(finalizing.progress, '20 of 20')
  assert.equal(finalizing.showProgressBar, false)
  assert.equal(finalizing.status, 'Finalizing import')
  assert.equal(finalizing.canOpen, false)
  const checking = operationView({ ...applying, code: 'reconciling' }, 'ru')
  assert.equal(checking.status, 'Проверяем результат импорта')
  assert.equal(checking.tone, 'info')
  assert.equal(checking.reason, 'Статус обновится автоматически.')
  assert.equal(checking.showProgressBar, false)
  assert.equal(checking.canOpen, false)
  assert.equal(operationView({ ...applying, code: 'reconciling', processed: 0 }, 'en').progress, undefined)
  assert.equal(operationView({ ...applying, kind: 'export' }, 'en').status, 'Running')
})

test('a reconciling import polls until the report is published even if the active count is stale', async t => {
  const tab = Object.assign(new EventTarget(), { hidden: false, querySelector: () => null })
  Object.defineProperty(globalThis, 'document', { configurable: true, value: tab })
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const applying: Operation = { ...operation, kind: 'import.apply', status: 'running', code: 'reconciling',
    processed: 250, total: 250, reportUrl: '/report' }
  const published: Operation = { ...applying, code: undefined, status: 'ready', rows: 250 }
  const page = { ...center, active: 0, items: [] }
  const requests: string[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    requests.push(init.method + ' ' + url)
    return Response.json({ ...page, items: [requests.length === 1 ? applying : published] })
  })
  const controller = createOperations(page, page)
  const stop = controller.subscribe(() => {})
  t.after(() => {
    stop()
    Reflect.deleteProperty(globalThis, 'document')
  })
  const view = () => operationView(controller.getState().page.items[0], 'ru')
  controller.refresh()
  await setImmediate()
  assert.equal(view().status, 'Проверяем результат импорта')
  assert.equal(view().canOpen, false)
  assert.deepEqual(requests, ['GET /panel/operations?list=1'])
  t.mock.timers.tick(2500)
  await setImmediate()
  assert.equal(view().status, 'Готово')
  assert.equal(view().canOpen, true)
  t.mock.timers.tick(30_000)
  assert.deepEqual(requests, ['GET /panel/operations?list=1', 'GET /panel/operations?list=1'])
})

test('a missing or expired import report preserves the committed outcome without exposing an action or deadline', () => {
  const report: Operation = { ...operation, kind: 'import.apply', status: 'ready',
    expiresAt: '2026-12-14T12:00:00Z', reportUrl: '/report' }
  assert.equal(operationView(report, 'en').canOpen, true)
  assert.equal(operationView(preview, 'en').canOpen, true)
  for (const [language, status, missing, expired] of [
    ['en', 'Import applied', 'The report is unavailable.', 'The report has expired.'],
    ['ru', 'Импорт применён', 'Отчёт недоступен.', 'Срок хранения отчёта истёк.'],
  ] as const) {
    const lost = operationView({ ...report, code: 'applied_report_unavailable' }, language)
    const past = operationView({ ...report, status: 'expired', code: 'applied_report_expired' }, language)
    assert.equal(lost.reason, missing)
    assert.equal(past.reason, expired)
    for (const row of [lost, past]) {
      assert.equal(row.status, status)
      assert.equal(row.tone, 'success')
      assert.equal(row.canOpen, false)
      assert.ok(!row.expires)
    }
  }
  // A code alone cannot turn an unrelated or unsuccessful operation into a successful import.
  assert.equal(operationView({ ...report, status: 'expired' }, 'en').status, 'Expired')
  assert.equal(operationView({ ...report, status: 'failed', code: 'applied_report_unavailable' }, 'en').status, 'Failed')
  assert.equal(operationView({ ...operation, status: 'expired', code: 'applied_report_expired' }, 'en').status, 'Expired')
})

test('background preview sends the file once per attempt, retries with the same key and discards it on success', async t => {
  const file = new File(['Name\nLamp'], 'products.CSV')
  let closed = false
  const controller = createImportPreview({ url: '/sync', queueUrl: '/queue', formats: ['csv'], queued: () => { closed = true } })
  const calls: { url: string, key: string, body: FormData }[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    calls.push({ url, key: new Headers(init.headers).get('Idempotency-Key')!, body: init.body as FormData })
    return calls.length === 1 ? new Response(null, { status: 503 }) : accepted(preview)
  })
  await controller.select(file, true)
  assert.equal(closed, false)
  await controller.preview()
  assert.equal(closed, true)
  assert.equal(calls[0].key, calls[1].key)
  assert.ok(calls[0].key)
  assert.equal(calls[1].url, '/queue')
  assert.equal(calls[1].body.get('file'), file)
  assert.equal(calls[1].body.get('format'), 'csv')
  await controller.preview()
  assert.equal(calls.length, 2)
})

test('remapping invalidates queued approval and sends only the new mapping', async t => {
  const controller = createImportPreview(options, async () => true)
  const requests: [string, RequestInit][] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    requests.push([url, init])
    return init.method === 'GET' ? Response.json(data) : accepted(preview)
  })
  await controller.open()
  assert.equal(importView(controller.getState(), options, 'en').canApply, true)
  controller.assign('name', 2)
  assert.equal(importView(controller.getState(), options, 'en').canApply, false)
  await controller.apply()
  await controller.preview()
  assert.deepEqual(requests.map(([url]) => url), ['/review', '/remap'])
  assert.deepEqual(JSON.parse(requests[1][1].body as string), { mapping: { name: 2 } })
})

test('queued application requires server eligibility, a current preview and explicit user confirmation', async t => {
  let confirmed = false
  const requests: RequestInit[] = []
  const replies = [
    { ...data, canApply: false }, { ...data, confirmBefore: '2000-01-01T00:00:00Z' },
    { ...data, confirmation: 'unexpected' }, { ...data, invalid: 1 }, data,
  ]
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    if (init.method === 'GET') return Response.json(replies.shift())
    requests.push(init)
    return accepted({ ...operation, kind: 'import.apply' })
  })
  const controller = createImportPreview(options, async () => confirmed)
  for (let i = 0; i < 4; i++) {
    await controller.open()
    assert.equal(importView(controller.getState(), options, 'en').canApply, false)
    await controller.apply()
  }
  await controller.open()
  await controller.apply()
  assert.equal(requests.length, 0)
  confirmed = true
  await controller.apply()
  assert.equal(requests.length, 1)
  assert.deepEqual(JSON.parse(requests[0].body as string), { confirmed: true })
  assert.ok(new Headers(requests[0].headers).get('Idempotency-Key'))
})

test('a queued apply 401 discards a private preview even without a document', async t => {
  const controller = createImportPreview(options, async () => true)
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) =>
    init.method === 'GET' ? Response.json(data) : new Response(null, { status: 401 }))
  await controller.open()
  assert.ok(controller.getState().preview)
  await controller.apply()
  assert.equal(controller.getState().preview, undefined)
  assert.equal(controller.getState().columns, undefined)
  assert.match(controller.getState().error!, /session expired/i)
})

test('queued report accepts a committed result and rejects malformed row totals', async t => {
  const report = { ...operation, kind: 'import.apply' as const, status: 'ready' as const, reportUrl: '/report' }
  const controller = createImportPreview({ url: report.reportUrl, operation: report, formats: [] })
  const data = { total: 1, created: 1, updated: 0, unchanged: 0, rows: [{ number: 2, status: 'created' }], errors: [] }
  let response = data
  t.mock.method(globalThis, 'fetch', async () => Response.json(response))
  await controller.open()
  assert.deepEqual(controller.getState().report, data)
  response = { ...data, total: 2 }
  await controller.open()
  assert.equal(controller.getState().report, undefined)
  assert.equal(controller.getState().error, 'Could not load the import report.')
})

test('a lost report requests a list refresh on close while a transient failure remains retryable', async t => {
  const report = { ...operation, kind: 'import.apply' as const, status: 'ready' as const, reportUrl: '/report' }
  let status = 503
  t.mock.method(globalThis, 'fetch', async () => Response.json({}, { status }))
  const refreshes: boolean[] = []
  for (status of [503, 410]) {
    const controller = createImportPreview({ url: report.reportUrl, operation: report, formats: [] })
    await controller.open()
    assert.equal(controller.getState().error, status === 410 ? 'The report is unavailable.' : 'Could not load the import report.')
    controller.close(refresh => refreshes.push(refresh))
    controller.dispose()
  }
  assert.deepEqual(refreshes, [false, true])
})

test('an open preview loses its apply action at the confirmation deadline and offers a new preview', async t => {
  const now = Date.now()
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now })
  const controller = createImportPreview(options, async () => true)
  const calls = t.mock.method(globalThis, 'fetch', async () => Response.json({
    ...data, confirmBefore: new Date(now + 2000).toISOString(),
  }))
  await controller.open()
  const view = () => importView(controller.getState(), options, 'en')
  assert.equal(view().canApply, true)
  assert.ok(view().confirmBefore)
  t.mock.timers.tick(2000)
  assert.equal(view().canApply, false)
  assert.equal(view().showPreview, true)
  await controller.apply()
  assert.equal(calls.mock.callCount(), 1)
})

test('an apply rejection arriving after the deadline lets the owner recheck the same file', async t => {
  const now = Date.now()
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now })
  const controller = createImportPreview(options, async () => true)
  const paths: string[] = []
  t.mock.method(globalThis, 'fetch', async (url: string) => {
    paths.push(url)
    if (url === '/review') return Response.json({ ...data, confirmBefore: new Date(now + 2000).toISOString() })
    if (url === '/apply') {
      t.mock.timers.tick(2000)
      return Response.json({ code: 'import_stale' }, { status: 409 })
    }
    return accepted(preview)
  })
  await controller.open()
  await controller.apply()
  const view = importView(controller.getState(), options, 'en')
  assert.equal(view.canApply, false)
  assert.equal(view.showPreview, true)
  assert.ok(!view.confirmBefore)
  await controller.apply()
  await controller.preview()
  assert.deepEqual(paths, ['/review', '/apply', '/remap'])
})

for (const timing of ['before', 'after']) {
  test(`a lost apply response ${timing} expiry preserves only the previously confirmed retry`, async t => {
    const now = Date.now()
    t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now })
    const requests: RequestInit[] = []
    let confirmations = 0
    const controller = createImportPreview(options, async () => { confirmations++; return true })
    t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
      if (url === '/review') return Response.json({ ...data, confirmBefore: new Date(now + 2000).toISOString() })
      requests.push(init)
      if (requests.length === 1) {
        if (timing === 'after') t.mock.timers.tick(2000)
        throw new Error('lost acceptance')
      }
      return accepted({ ...operation, kind: 'import.apply' })
    })
    await controller.open()
    await controller.apply()
    if (timing === 'before') t.mock.timers.tick(2000)
    const state = controller.getState()
    const view = importView(state, options, 'en')
    assert.equal(state.retry, true)
    assert.equal(view.canApply, true)
    assert.equal(view.showPreview, false)
    assert.ok(!view.confirmBefore)
    controller.assign('name', 2)
    await controller.preview()
    assert.equal(requests.length, 1)
    await controller.apply()
    assert.equal(confirmations, 1)
    assert.equal(requests.length, 2)
    assert.deepEqual(requests[0].headers, requests[1].headers)
    assert.equal(requests[0].body, requests[1].body)
  })
}

test('a lost queue acceptance only retries the same confirmed apply action', async t => {
  let confirmations = 0
  const requests: RequestInit[] = []
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    if (init.method === 'GET') return Response.json(data)
    requests.push(init)
    if (requests.length === 1) throw new Error('lost acceptance')
    return accepted({ ...operation, kind: 'import.apply' })
  })
  const controller = createImportPreview(options, async () => { confirmations++; return true })
  await controller.open()
  await controller.apply()
  assert.equal(controller.getState().retry, true)
  controller.assign('name', 2)
  await controller.preview()
  assert.equal(requests.length, 1)
  await controller.apply()
  assert.equal(confirmations, 1)
  assert.equal(requests.length, 2)
  assert.deepEqual(requests[0].headers, requests[1].headers)
  assert.equal(requests[0].body, requests[1].body)
})

test('a terminal count cannot strand a queued row and an access refusal clears stale actions', async t => {
  const tab = Object.assign(new EventTarget(), { hidden: false, querySelector: () => null })
  Object.defineProperty(globalThis, 'document', { configurable: true, value: tab })
  t.after(() => Reflect.deleteProperty(globalThis, 'document'))
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const controller = createOperations(center, {
    ...center, active: 0, items: [operation, { ...operation, id: 'op2', status: 'ready', downloadUrl: '/download' }],
  })
  const requests = t.mock.method(globalThis, 'fetch', async () => new Response(null, { status: 403 }))
  const stop = controller.subscribe(() => {})
  t.mock.timers.tick(3000)
  await setImmediate()
  assert.deepEqual(controller.getState().page.items, [])
  assert.equal(controller.getState().error, 'Access denied.')
  t.mock.timers.tick(3000)
  assert.equal(requests.mock.callCount(), 1)
  stop()
})

for (const scenario of ['temporary failure', 'clock skew', 'access revoked', 'persistent failure']) {
  test(`expiry refresh handles ${scenario} without polling idle results forever`, async t => {
    const tab = Object.assign(new EventTarget(), { hidden: false, querySelector: () => null })
    Object.defineProperty(globalThis, 'document', { configurable: true, value: tab })
    const now = Date.UTC(2026, 11, 13, 12)
    t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now })
    const skew = scenario === 'clock skew'
    const expires = now + (skew ? -60000 : 2000)
    const ready = { ...operation, status: 'ready' as const, expiresAt: new Date(expires).toISOString(), downloadUrl: '/download' }
    const page = { ...center, active: 0, items: [ready] }
    let calls = 0
    t.mock.method(globalThis, 'fetch', async () => {
      calls++
      if (scenario === 'access revoked') return new Response(null, { status: 403 })
      if (skew && calls === 1) return Response.json(page, { headers: { Date: new Date(expires - 60000).toUTCString() } })
      if (scenario === 'persistent failure' || calls === 1) return new Response(null, { status: 503 })
      return Response.json({ ...page, items: [{ ...ready, status: 'expired', downloadUrl: undefined }] })
    })
    const controller = createOperations(center, page)
    const stop = controller.subscribe(() => {})
    t.after(() => { stop(); Reflect.deleteProperty(globalThis, 'document') })
    async function tick(delay: number) {
      t.mock.timers.tick(delay)
      await setImmediate()
    }
    await tick(2600)
    assert.equal(calls, 1)
    await tick(9000)
    if (skew) {
      assert.equal(calls, 1)
      await tick(52000)
    }
    if (scenario === 'access revoked') {
      assert.deepEqual(controller.getState().page.items, [])
    } else if (scenario === 'persistent failure') {
      for (let i = 0; i < 5; i++) await tick(60000)
      assert.ok(calls > 1 && calls <= 4)
    } else {
      assert.equal(calls, 2)
      assert.equal(controller.getState().page.items[0].status, 'expired')
      assert.equal(controller.getState().page.items[0].downloadUrl, undefined)
      assert.equal(controller.getState().error, undefined)
    }
    const final = calls
    await tick(120000)
    assert.equal(calls, final)
  })
}
