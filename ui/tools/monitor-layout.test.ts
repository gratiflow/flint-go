import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'

import { installFeedback, type Notification } from '../src/shared/feedback.ts'
import {
  canStackMonitorRows, monitorLayoutKey, readMonitorLayout, removeWake, runMonitorAction, saveMonitorLayout, type MonitorCell,
} from '../src/shared/monitor.ts'

function monitor(t: TestContext, url: string) {
  const manifest = { content: JSON.stringify({ independent: true, routes: [] }) }
  const document = {
    activeElement: { isConnected: true }, body: { append() {} },
    createElement: () => ({ append() {}, remove() {}, setAttribute() {} }),
    querySelector: () => null,
    head: { querySelector: () => manifest },
  }
  const window = Object.assign(new EventTarget(), { location: new URL('https://app.test/admin/queue') })
  const notices: Notification[] = []
  t.after(() => dispose())
  for (const [name, value] of Object.entries({ window, document })) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, name)
    Object.defineProperty(globalThis, name, { configurable: true, value })
    t.after(() => previous ? Object.defineProperty(globalThis, name, previous) : Reflect.deleteProperty(globalThis, name))
  }
  const dispose = installFeedback({ on: () => () => {} }, key => key, {
    confirm: () => true, notify: notice => notices.push(notice),
  })
  const enable = () => {
    manifest.content = JSON.stringify({ independent: true, routes: [['panel', 'POST', url, '']] })
  }
  return { notices, enable }
}

for (const [operation, submit, conflict] of [
  ['removeWake', removeWake, 'The task has changed. Nothing was removed.'],
  ['runMonitorAction', runMonitorAction, 'The task has changed.'],
] as const) {
  test(operation + ' only reloads after a non-cancelled dispatch and warns only about uncertain writes', async t => {
    const url = '/admin/queue/7'
    const { notices, enable } = monitor(t, url)
    const remove = operation === 'removeWake'
    const cell = remove ? { remove: { url, confirmation: 'proof' } } : { action: { url, confirmMessage: 'Retry?' } }
    const reload = t.mock.fn()
    const run = () => submit(cell, key => key, reload)
    let reply: Response | Error = new Error('unexpected dispatch')
    const send = t.mock.method(globalThis, 'fetch', async () => {
      if (reply instanceof Error) throw reply
      return reply
    })
    await run()
    assert.deepEqual(notices.splice(0), [{ type: 'error', message: 'Route not enabled for panelFetch' }])
    assert.equal(send.mock.callCount(), 0)
    assert.equal(reload.mock.callCount(), 0)

    enable()
    reply = new DOMException('left page', 'AbortError')
    await run()
    assert.equal(send.mock.callCount(), 1)
    assert.deepEqual(notices, [])
    assert.equal(reload.mock.callCount(), 0)
    const error = { type: 'error', message: 'The operation could not be completed.' }
    const warning = { type: 'warning', message: 'Could not verify the result. Refreshing the queue.' }
    const cases = [
      [409, [{ type: 'error', message: conflict }]],
      [401, [error]], [403, [error]], [419, [error]], [400, [error]],
      [500, [warning]], [new TypeError('Failed to fetch'), [warning]], [200, []],
    ] as const
    for (const [index, [result, expected]] of cases.entries()) {
      reply = typeof result === 'number' ? Response.json({}, { status: result }) : result
      await run()
      assert.deepEqual(notices.splice(0), expected, String(result))
      assert.equal(reload.mock.callCount(), index + 1)
      assert.equal(send.mock.callCount(), index + 2)
    }
    for (const { arguments: [target, init] } of send.mock.calls) {
      assert.equal(target, 'https://app.test' + url)
      assert.equal(init.method, 'POST')
      assert.deepEqual(JSON.parse(init.body), remove ? { confirmation: 'proof' } : {})
    }
  })
}

test('only simple action rows keep their reading order when stacked', () => {
  const task = { text: 'a'.repeat(200), url: '/jobs/1' }
  const status = { key: 'Pending', tone: 'warning' }
  const retry = { key: 'Retry', action: { url: '/jobs/1/retry' } }
  const check = (rows: MonitorCell[][], columns = ['Task', 'Status', 'Actions']) =>
    canStackMonitorRows({ description: 'Tasks', columns, rows })
  const row = [task, status, retry]
  assert.equal(check([row, [task, status, {}]]), true)
  assert.equal(check([[task, status, { remove: { url: '/delete', confirmation: 'Remove?' } }]]), true)
  assert.equal(check([]), false)
  assert.equal(check([row, [task, status]]), false)
  assert.equal(check([row], ['Actions', 'Task', 'Status']), false)
  assert.equal(check([row], ['Actions', 'Task', 'Actions']), false)
  assert.equal(check([row], ['Task', 'Status', 'Details']), false)
  assert.equal(check([[retry, status, {}]]), false)
  assert.equal(check([row, [task, { url: '/jobs/2' }, retry]]), false)
  assert.equal(check([row, [task, { ...status, history: [{ attempt: 1 }] }, retry]]), false)
})

test('monitor layout is local to the panel and workspace and tolerates blocked storage', t => {
  const storage = new Map<string, string>()
  let base = '/staff'
  const browser = { localStorage: {
    getItem: (key: string) => storage.get(key),
    setItem: (key: string, value: string) => storage.set(key, value),
  } }
  for (const [name, value] of Object.entries({ window: browser, document: { querySelector: () => ({ content: base }) } })) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, name)
    Object.defineProperty(globalThis, name, { configurable: true, value })
    t.after(() => previous ? Object.defineProperty(globalThis, name, previous) : Reflect.deleteProperty(globalThis, name))
  }
  const key = monitorLayoutKey('a')
  assert.equal(readMonitorLayout(key), 'adaptive')
  saveMonitorLayout(key, 'table')
  assert.equal(readMonitorLayout(monitorLayoutKey('a')), 'table')
  assert.equal(readMonitorLayout(monitorLayoutKey('b')), 'adaptive')
  base = '/other'
  assert.equal(readMonitorLayout(monitorLayoutKey('a')), 'adaptive')
  storage.set(key, 'obsolete')
  assert.equal(readMonitorLayout(key), 'adaptive')
  Object.defineProperty(browser, 'localStorage', { get() { throw new Error('blocked') } })
  assert.equal(readMonitorLayout(key), 'adaptive')
  assert.doesNotThrow(() => saveMonitorLayout(key, 'table'))
})
