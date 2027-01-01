import assert from 'node:assert/strict'
import test from 'node:test'

import {
  canStackMonitorRows, monitorLayoutKey, readMonitorLayout, saveMonitorLayout, type MonitorCell,
} from '../src/shared/monitor.ts'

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
