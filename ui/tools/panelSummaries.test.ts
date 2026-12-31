import assert from 'node:assert/strict'
import { setImmediate } from 'node:timers/promises'
import test, { type TestContext } from 'node:test'

import { createInbox, refreshNotificationCenter } from '../src/shared/inbox.ts'
import { createOperations, operationSource } from '../src/shared/operations.ts'

const inbox = {
  url: '/office/notifications', itemsUrl: '/office/items?scope=s', summaryUrl: '/office/count?scope=s',
  intervalSeconds: 30, unread: 2,
}
const ops = { url: '/office/operations', scope: 'owner', active: 1, unread: 3 }
const list = ops.url + '?list=1'
const page = { ...ops, items: [], next: list + '&after=cursor' }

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
  const requests: { path: string, scope: string | null, signal: AbortSignal, reply(data: unknown, status?: number): Promise<void> }[] = []
  t.mock.method(globalThis, 'fetch', (input: string, init: RequestInit) => new Promise<Response>(resolve => {
    const url = new URL(input, window.location.href)
    requests.push({
      path: url.pathname + url.search, scope: new Headers(init.headers).get('X-Flint-Operation-Scope'), signal: init.signal!,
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

test('a mounted page with mixed Inertia props also blocks recovery of the previous scope on back navigation', t => {
  const { requests, wake, stops } = mount(t)
  const mixed = createOperations({ ...ops, scope: 'different' }, page)
  assert.equal(mixed.getSummary(), null)
  assert.ok(mixed.getState().denied)
  const stop = mixed.subscribe(() => {})
  stop()
  const back = createOperations(ops, page)
  stops.push(back.subscribe(() => {}))
  assert.equal(back.getSummary(), null)
  assert.ok(back.getState().denied)
  wake()
  assert.equal(requests.length, 0)
})

test('an inconsistent scope never supplies operation rows or counts, even with a successful response', async t => {
  const { requests, wake, stops } = mount(t)
  const other = { ...page, scope: 'different', unread: 42 }
  const controller = createOperations(ops, page)
  stops.push(controller.subscribe(() => {}))
  wake()
  await requests[0].reply(other)
  assert.equal(controller.getSummary(), null)
  assert.ok(controller.getState().denied)
  assert.equal(controller.getState().page.unread, 0)
  assert.equal(operationSource(ops, page)?.getSummary(), null)
  wake()
  assert.equal(requests.length, 1)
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
