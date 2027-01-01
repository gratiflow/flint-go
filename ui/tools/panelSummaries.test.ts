import assert from 'node:assert/strict'
import { setImmediate } from 'node:timers/promises'
import test, { type TestContext } from 'node:test'

import { createInbox, refreshNotificationCenter } from '../src/shared/inbox.ts'
import { createImportPreview } from '../src/shared/importPreview.ts'
import { createOperations, operationIndicator, operationSource, operationSummary } from '../src/shared/operations.ts'
import { ensureLocale } from '../src/shared/locale.ts'

const inbox = {
  url: '/office/notifications', itemsUrl: '/office/items?scope=s', summaryUrl: '/office/count?scope=s',
  intervalSeconds: 30, unread: 2,
}
const ops = { url: '/office/operations', scope: 'owner', active: 1, unread: 3 }
const list = ops.url + '?list=1'
const page = { ...ops, items: [], next: list + '&after=cursor' }
const failed = {
  id: 'one', kind: 'export', status: 'failed', resource: 'orders', format: 'csv', processed: 1,
  rows: 1, skipped: 0, attempt: 1, createdAt: '2026-12-13T12:00:00Z', unread: true,
  readUrl: ops.url + '/one/read', dismissUrl: ops.url + '/one/dismiss',
} as const
const idle = { ...ops, active: 0, unread: 1, items: [failed] }
const preview = {
  ...failed, kind: 'import.preview', status: 'ready', previewUrl: ops.url + '/one/preview',
  applyUrl: ops.url + '/one/apply', remapUrl: ops.url + '/one/remap',
} as const
const sample = {
  ready: true, headers: ['Name'], fields: [{ key: 'name', label: 'Name' }], sample: ['Private'],
  mapping: { name: 1 }, total: 1, create: 1, update: 0, conflicts: 0, invalid: 0, errorCount: 0, errors: [],
  rows: [{ number: 2, status: 'create', values: { name: 'Private' } }], canApply: true,
}

function mount(t: TestContext) {
  const tab = Object.assign(new EventTarget(), {
    hidden: false, querySelector: (key: string) => key.includes('flint-base-path') && { content: '/office' },
  })
  Object.assign(globalThis, { document: tab, window: { location: { href: 'https://test.local/office/demo' } } })
  const stops: Array<() => void> = []
  t.after(() => {
    for (const stop of stops) stop()
    Reflect.deleteProperty(globalThis, 'document')
    Reflect.deleteProperty(globalThis, 'window')
  })
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const requests: {
    path: string, scope: string | null, signal: AbortSignal, reply(data: unknown, status?: number): Promise<void>, fail(): void
  }[] = []
  t.mock.method(globalThis, 'fetch', (input: string, init: RequestInit) => new Promise<Response>((resolve, reject) => {
    const url = new URL(input, window.location.href)
    requests.push({
      path: url.pathname + url.search, scope: new Headers(init.headers).get('X-Flint-Operation-Scope'), signal: init.signal!,
      fail() { reject(new Error('offline')) },
      async reply(data, status = 200) {
        // Intentionally deliver stale responses after cancellation.
        resolve(Response.json(data, { status }))
        await setImmediate()
      },
    })
  }))
  return { stops, requests, wake() { tab.dispatchEvent(new Event('visibilitychange')) } }
}

test('two observers share a single poll per center, without requesting a feed or polling after detach', async t => {
  const { stops, requests, wake } = mount(t)
  const notifications = createInbox(inbox)
  const operations = createOperations(ops)
  wake()
  t.mock.timers.tick(60_000)
  assert.equal(requests.length, 0)
  const stopA = notifications.subscribe(() => {})
  const stopB = notifications.subscribe(() => {})
  stops.push(stopA, stopB)
  t.mock.timers.tick(30_000)
  assert.deepEqual(requests.map(r => r.path), [inbox.summaryUrl])
  await requests[0].reply({ unread: 8 })
  assert.deepEqual(notifications.getSummary(), { url: inbox.url, unread: 8 })
  assert.ok(Object.isFrozen(notifications.getSummary()))
  stopA()
  const stopC = operations.subscribe(() => {})
  const stopD = operations.subscribe(() => {})
  stops.push(stopC, stopD)
  wake()
  assert.deepEqual(requests.slice(1).map(r => r.path), [inbox.summaryUrl, list])
  assert.equal(requests[2].scope, 'owner')
  await requests[1].reply({ unread: 0 })
  await requests[2].reply({ ...page, unread: 1, active: 0 })
  assert.deepEqual(notifications.getSummary(), { url: inbox.url, unread: 0 })
  assert.deepEqual(operations.getSummary(), { url: ops.url, unread: 1, active: 0 })
  assert.ok(Object.isFrozen(operations.getSummary()))
  stopB()
  stopC()
  refreshNotificationCenter()
  wake()
  assert.deepEqual(requests.slice(3).map(r => r.path), [list])
  stopD()
  assert.equal(requests[3].signal.aborted, true)
  await requests[3].reply(page)
  assert.equal(operations.getSummary()?.active, 0)
  wake()
  t.mock.timers.tick(90_000)
  assert.equal(requests.length, 4)
})

test('inbox history loads once without a bell and a stale page cannot revive denied counts', async t => {
  const { stops, requests } = mount(t)
  const history = createInbox(inbox, true)
  stops.push(history.subscribe(() => {}))
  stops.push(history.subscribe(() => {}))
  assert.deepEqual(requests.map(r => r.path), [inbox.itemsUrl])
  await requests[0].reply({ code: 'inbox_scope_changed' }, 403)
  assert.equal(history.getSummary(), null)
  const restored = createInbox({ ...inbox })
  stops.push(restored.subscribe(() => {}))
  assert.equal(restored.getSummary(), null)
  refreshNotificationCenter()
  assert.equal(requests.length, 1)
})

test('a 401 from the bell clears idle operations and blocks stale Inertia history', async t => {
  const { requests, stops, wake } = mount(t)
  const jobs = createOperations(idle, idle)
  const notifications = createInbox(inbox)
  const indicator = operationSource(ops, jobs.getSummary()!)!
  const before = createOperations(idle, idle)
  let visible = indicator.getSummary()
  stops.push(jobs.subscribe(() => {}), notifications.subscribe(() => {}),
    indicator.subscribe(() => { visible = indicator.getSummary() }))
  refreshNotificationCenter()
  assert.deepEqual(requests.map(r => r.path), [inbox.summaryUrl])
  await requests[0].reply({}, 401)
  assert.equal(notifications.getSummary(), null)
  assert.equal(jobs.getSummary(), null)
  assert.deepEqual(jobs.getState().page.items, [])
  assert.equal(visible, null)
  stops.push(before.subscribe(() => {}))
  assert.deepEqual(before.getState().page.items, [])
  assert.equal(createOperations(idle, idle).getSummary(), null)
  assert.equal(operationSource(ops, idle)?.getSummary(), null)
  wake()
  t.mock.timers.tick(60_000)
  assert.equal(requests.length, 1)
})

test('a 401 from an operation command cancels inbox reads and clears both feeds', async t => {
  const { requests, stops, wake } = mount(t)
  const history = createInbox(inbox, true)
  const jobs = createOperations(idle, idle)
  stops.push(history.subscribe(() => {}), jobs.subscribe(() => {}))
  const feed = { unread: 2, items: [], readAllUrl: '/office/read' }
  await requests[0].reply(feed)
  history.toggle(true)
  await requests[1].reply(feed)
  assert.ok(history.getState().history.page && history.getState().preview.page)
  refreshNotificationCenter()
  const command = jobs.markRead(failed)
  await requests[3].reply({}, 401)
  await command
  assert.equal(requests[2].signal.aborted, true)
  await requests[2].reply({ unread: 8 })
  assert.equal(history.getState().history.page, undefined)
  assert.equal(history.getState().preview.page, undefined)
  assert.equal(history.getSummary(), null)
  const back = createInbox(inbox, true)
  stops.push(back.subscribe(() => {}))
  assert.equal(back.getSummary(), null)
  wake()
  t.mock.timers.tick(60_000)
  assert.equal(requests.length, 4)
})

function importDialog(t: TestContext, report = false) {
  const { requests, stops } = mount(t)
  const operation = report ? { ...failed, kind: 'import.apply' as const, status: 'ready' as const, reportUrl: ops.url + '/one/report' } : preview
  const jobs = createOperations(idle, { ...idle, items: [operation] })
  const notifications = createInbox(inbox)
  const dialog = createImportPreview({
    operation, url: 'reportUrl' in operation ? operation.reportUrl : operation.previewUrl, formats: [],
    applyUrl: 'applyUrl' in operation ? operation.applyUrl : undefined,
  }, async () => true)
  stops.push(jobs.subscribe(() => {}), notifications.subscribe(() => {}), dialog.dispose)
  return { requests, jobs, notifications, dialog }
}

for (const action of ['preview', 'report', 'remap', 'apply']) test(`an active import ${action} 401 clears both centers and private rows`, async t => {
  const { requests, jobs, notifications, dialog } = importDialog(t, action === 'report')
  let pending = dialog.open()
  if (action === 'remap' || action === 'apply') {
    await requests[0].reply(sample)
    await pending
    assert.ok(dialog.getState().preview)
    if (action === 'remap') dialog.assign('name', 1)
    const submit = action === 'remap' ? dialog.preview : dialog.apply
    const first = submit()
    await setImmediate()
    await requests[1].reply({}, 503)
    await first
    assert.ok(dialog.getState().columns)
    pending = submit()
    await setImmediate()
  }
  assert.equal(requests.at(-1)?.path, ops.url + '/one/' + action)
  await requests.at(-1)!.reply({}, 401)
  await pending
  assert.equal(jobs.getSummary(), null)
  assert.deepEqual(jobs.getState().page.items, [])
  assert.equal(notifications.getSummary(), null)
  assert.equal(dialog.getState().columns, undefined)
  assert.equal(dialog.getState().preview, undefined)
  assert.equal(dialog.getState().report, undefined)
  assert.equal(dialog.getState().busy, false)
  assert.match(dialog.getState().error!, /session expired/i)
  const count = requests.length
  await dialog.open()
  assert.equal(requests.length, count)
})

test('an inbox 401 clears the open report even before the dialog unmounts', async t => {
  const { requests, dialog } = importDialog(t, true)
  const pending = dialog.open()
  await requests[0].reply({ total: 1, created: 1, updated: 0, unchanged: 0, rows: [{ number: 2, status: 'created' }], errors: [] })
  await pending
  assert.ok(dialog.getState().report)
  refreshNotificationCenter()
  await requests[1].reply({}, 401)
  assert.equal(dialog.getState().report, undefined)
  assert.match(dialog.getState().error!, /session expired/i)
})

for (const action of ['preview', 'apply']) test(`a late 401 after disposing import ${action} cannot revoke a session`, async t => {
  const { requests, jobs, notifications, dialog } = importDialog(t)
  let pending = dialog.open()
  if (action === 'apply') {
    await requests[0].reply(sample)
    await pending
    pending = dialog.apply()
    await setImmediate()
  }
  dialog.dispose()
  assert.equal(requests.at(-1)?.signal.aborted, true)
  await requests.at(-1)!.reply({}, 401)
  await pending
  assert.equal(jobs.getSummary()?.unread, idle.unread)
  assert.equal(notifications.getSummary()?.unread, inbox.unread)
})

for (const status of [403, 404, 419]) {
  test(`a ${status} import rejection does not revoke the personal centers`, async t => {
    const { requests, jobs, notifications, dialog } = importDialog(t)
    const pending = dialog.open()
    await requests[0].reply({}, status)
    await pending
    assert.ok(dialog.getState().error)
    const retry = dialog.open()
    await requests[1].reply(sample)
    await retry
    const applying = dialog.apply()
    await setImmediate()
    await requests[2].reply({}, status)
    await applying
    assert.ok(dialog.getState().error)
    assert.equal(jobs.getSummary()?.unread, idle.unread)
    assert.equal(notifications.getSummary()?.unread, inbox.unread)
  })

  for (const target of ['operations', 'inbox']) test(`a ${status} from ${target} is local to that module`, async t => {
    const { requests, stops } = mount(t)
    const jobs = createOperations(idle, idle)
    const notifications = createInbox(inbox)
    stops.push(jobs.subscribe(() => {}), notifications.subscribe(() => {}))
    if (target === 'operations') jobs.refresh()
    else refreshNotificationCenter()
    await requests[0].reply({}, status)
    if (target === 'operations') {
      assert.equal(jobs.getSummary(), null)
      assert.equal(notifications.getSummary()?.unread, inbox.unread)
      assert.equal(createInbox(inbox).getSummary()?.unread, inbox.unread)
    } else {
      assert.equal(notifications.getSummary(), null)
      assert.deepEqual(jobs.getState().page.items, [failed])
      assert.equal(createOperations(idle, idle).getSummary()?.unread, idle.unread)
    }
  })
}

for (const status of [401, 403, 404, 419]) test(`a ${status} center refusal blocks stale Inertia props on remount`, async t => {
  const { requests, wake, stops } = mount(t)
  const history = createInbox(inbox, true)
  const controller = createOperations(idle, idle)
  const stopInbox = history.subscribe(() => {})
  const stopOps = controller.subscribe(() => {})
  controller.refresh()
  await requests[0].reply({}, status)
  await requests[1].reply({}, status)
  stopInbox()
  stopOps()
  const backInbox = createInbox(inbox, true)
  const backOps = createOperations(idle, idle)
  stops.push(backInbox.subscribe(() => {}), backOps.subscribe(() => {}))
  assert.equal(backInbox.getSummary(), null)
  assert.equal(backOps.getSummary(), null)
  assert.deepEqual(backOps.getState().page.items, [])
  assert.equal(operationSource(ops, idle)?.getSummary(), null)
  wake()
  assert.equal(requests.length, 2)
})

test('operation pagination stays bound and a scope change clears the page, blocks late reads and survives remount', async t => {
  const { stops, requests, wake } = mount(t)
  const operations = createOperations(ops, page)
  const stop = operations.subscribe(() => {})
  stops.push(stop)
  operations.next()
  assert.equal(requests[0].path, page.next)
  wake()
  assert.equal(requests[1].path, list)
  assert.deepEqual(requests.map(r => r.scope), ['owner', 'owner'])
  await requests[1].reply({ code: 'operation_scope_changed' }, 403)
  assert.equal(requests[0].signal.aborted, true)
  await requests[0].reply({ ...page, active: 42 })
  assert.equal(operations.getSummary(), null)
  assert.match(operations.getState().error!, /Reload the page/)
  assert.deepEqual(operations.getState().page.items, [])
  operations.refresh()
  operations.next()
  stop()
  const restored = createOperations({ ...ops }, { ...page, items: [{
    id: 'secret', kind: 'export', status: 'ready', resource: 'orders', format: 'csv', processed: 1,
    rows: 1, skipped: 0, attempt: 1, createdAt: '2026-12-13T12:00:00Z', unread: true,
  }] })
  stops.push(restored.subscribe(() => {}))
  assert.equal(restored.getSummary(), null)
  assert.deepEqual(restored.getState().page.items, [])
  wake()
  t.mock.timers.tick(60_000)
  assert.equal(requests.length, 2)
})

test('a change in completeness alone updates both summary sources, counts and accessible labels', async t => {
  const { requests, stops } = mount(t)
  await ensureLocale('ru')
  const source = operationSource(ops)!
  stops.push(source.subscribe(() => {}))
  const complete = source.getSummary()
  t.mock.timers.tick(2500)
  await requests[0].reply({ ...page, partial: true })
  const incomplete = source.getSummary()!
  assert.notEqual(incomplete, complete)
  assert.deepEqual(incomplete, { url: ops.url, unread: 3, active: 1, partial: true })
  assert.ok(Object.isFrozen(incomplete))
  const fromPage = operationSource(ops, incomplete)!
  stops.push(fromPage.subscribe(() => {}))
  assert.deepEqual(fromPage.getSummary(), incomplete)
  for (const [language, name, hint] of [
    ['en', 'My operations', 'My operations · Unread results · 3 · Active operations · 1 · Counts are incomplete.'],
    ['ru', 'Мои операции', 'Мои операции · Непрочитанные результаты · 3 · Активные операции · 1 · Счётчики учитывают не все операции.'],
  ] as const) {
    assert.deepEqual(operationIndicator(incomplete, language), { title: name, label: hint, hint, badge: '3+' })
    assert.equal(operationIndicator({ ...incomplete, unread: 0 }, language).badge, '!')
    assert.equal(operationIndicator(complete!, language).label, name)
    assert.equal(operationSummary({ ...ops, unread: 0, active: 0 }, language), name)
  }
  t.mock.timers.tick(2500)
  await requests[1].reply({ ...page, partial: true })
  assert.equal(source.getSummary(), incomplete)
  t.mock.timers.tick(2500)
  await requests[2].reply(page)
  assert.deepEqual(source.getSummary(), complete)
  assert.notEqual(source.getSummary(), incomplete)
  assert.equal(requests.length, 3)
})

test('a page contributes only public counts without an extra poll, missing modules stay idle', t => {
  const { stops, requests, wake } = mount(t)
  assert.equal(operationSource(), null)
  const absent = createInbox()
  assert.equal(absent.getSummary(), null)
  stops.push(absent.subscribe(() => {}))
  const shared = operationSource(ops, page)!
  assert.deepEqual(shared.getSummary(), { url: ops.url, unread: 3, active: 1 })
  stops.push(shared.subscribe(() => {}))
  stops.push(shared.subscribe(() => {}))
  wake()
  t.mock.timers.tick(60_000)
  assert.equal(requests.length, 0)
})

for (const scope of ['different', undefined]) test(`mixed Inertia props with page scope ${scope} block stale history`, t => {
  const { requests, wake, stops } = mount(t)
  const mixed = createOperations(ops, { ...idle, scope })
  assert.equal(mixed.getSummary(), null)
  assert.ok(mixed.getState().denied)
  assert.deepEqual(mixed.getState().page.items, [])
  const stop = mixed.subscribe(() => {})
  stop()
  const back = createOperations(ops, page)
  stops.push(back.subscribe(() => {}))
  assert.equal(back.getSummary(), null)
  assert.ok(back.getState().denied)
  wake()
  assert.equal(requests.length, 0)
})

for (const scope of ['different', undefined]) test(`a successful list with scope ${scope} cannot replace scoped operations`, async t => {
  const { requests, wake, stops } = mount(t)
  const other = { ...page, scope, unread: 42, items: [failed] }
  const controller = createOperations(ops, page)
  stops.push(controller.subscribe(() => {}))
  wake()
  await requests[0].reply(other)
  assert.equal(controller.getSummary(), null)
  assert.ok(controller.getState().denied)
  assert.equal(controller.getState().page.unread, 0)
  assert.deepEqual(controller.getState().page.items, [])
  assert.equal(operationSource(ops, page)?.getSummary(), null)
  wake()
  assert.equal(requests.length, 1)
})

for (const status of [401, 419]) test(`a ${status} command refusal clears idle operations and blocks an older poll`, async t => {
  const { requests, wake, stops } = mount(t)
  const controller = createOperations(idle, idle)
  stops.push(controller.subscribe(() => {}))
  wake()
  const read = controller.markRead(failed)
  await requests[1].reply({}, status)
  await read
  assert.equal(requests[0].signal.aborted, true)
  await requests[0].reply(idle)
  assert.equal(controller.getSummary(), null)
  assert.deepEqual(controller.getState().page.items, [])
  assert.ok(controller.getState().denied)
  wake()
  await controller.dismiss(failed)
  const restored = createOperations(idle, idle)
  stops.push(restored.subscribe(() => {}))
  assert.deepEqual(restored.getState().page.items, [])
  assert.equal(restored.getSummary(), null)
  assert.equal(requests.length, 2)
})

for (const status of [403, 404]) test(`a ${status} row refusal rechecks the list and keeps the action error`, async t => {
  const { requests, stops } = mount(t)
  const controller = createOperations(idle, idle)
  stops.push(controller.subscribe(() => {}))
  const dismissal = controller.dismiss(failed)
  await requests[0].reply({}, status)
  assert.deepEqual(requests.map(r => r.path), [failed.dismissUrl, list])
  assert.equal(requests[1].scope, ops.scope)
  await requests[1].reply({ ...idle, unread: 0, items: [] })
  await dismissal
  assert.deepEqual(controller.getSummary(), { url: ops.url, active: 0, unread: 0 })
  assert.deepEqual(controller.getState().page.items, [])
  assert.equal(controller.getState().error, 'Could not remove the operation from history.')
})

test('a row refusal followed by an owner change clears the page even with no poll scheduled', async t => {
  const { requests, stops } = mount(t)
  const controller = createOperations(idle, idle)
  stops.push(controller.subscribe(() => {}))
  const read = controller.markRead(failed)
  await requests[0].reply({}, 404)
  assert.equal(requests[1]?.scope, ops.scope)
  await requests[1].reply({ code: 'operation_scope_changed' }, 403)
  await read
  assert.equal(controller.getSummary(), null)
  assert.deepEqual(controller.getState().page.items, [])
  assert.match(controller.getState().error!, /Reload the page/)
  assert.equal(createOperations(idle, idle).getSummary(), null)
})

test('a network failure while checking a refused stop remains visible and allows a fresh read', async t => {
  const { requests, stops, wake } = mount(t)
  const running = { ...failed, kind: 'mcp.update', status: 'running', stopUrl: ops.url + '/one/stop' } as const
  const controller = createOperations(ops, { ...ops, items: [running] })
  stops.push(controller.subscribe(() => {}))
  const stop = controller.stop(running)
  await requests[0].reply({}, 403)
  requests[1].fail()
  await stop
  assert.equal(controller.getState().error, 'Could not refresh operations.')
  assert.ok(!controller.getState().denied)
  wake()
  await requests[2].reply(idle)
  assert.deepEqual(controller.getSummary(), { url: ops.url, active: 0, unread: 1 })
  assert.equal(controller.getState().error, undefined)
})

test('old servers need no scope header and temporary errors leave counts available for retry', async t => {
  const { stops, requests } = mount(t)
  const controller = createOperations({ url: ops.url, unread: 0, active: 1 })
  stops.push(controller.subscribe(() => {}))
  t.mock.timers.tick(2500)
  assert.equal(requests[0].scope, null)
  await requests[0].reply({}, 503)
  assert.equal(controller.getSummary()?.active, 1)
  t.mock.timers.tick(8000)
  await requests[1].reply({ unread: 0, active: 0, items: [] })
  assert.deepEqual(controller.getSummary(), { url: ops.url, unread: 0, active: 0 })
})
