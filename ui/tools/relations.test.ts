import assert from 'node:assert/strict'
import test from 'node:test'

import { createRelations, createRelationTable, relationLabel, relationRows } from '../src/shared/relations.ts'
import type { ListProps } from '../src/shared/contracts.ts'

const resource = {
  key: 'products', title: 'Products', url: '/office/products', canCreate: false,
  fields: ['name', 'private', 'internal'].map(key => ({
    key, kind: 'text', label: key, labels: { ru: 'Название' }, read: key !== 'private',
    hideOnIndex: key === 'internal', create: false, update: false, required: false, nullable: false, filter: false,
  })),
}
const url = '/office/sellers/2/relations/products'
const page: ListProps = {
  pageSize: 15, page: 1, total: 1, resource,
  rows: [{ id: '42', values: { name: 'Desk', private: 'secret', internal: 'hidden' }, editUrl: '/edit', detachUrl: '/remove' }],
}
const metadata = {
  relations: [{ key: 'products', title: 'Products', url, count: 1 }],
  values: { 'products.name': 'Desk' },
}
const picker = { ...page, filters: { search: 'Desk' }, rows: [{ id: '42', values: {}, canAttach: true, pivotUrl: '/pivot' }] }
const refusals = [
  [401, 'session_changed'], [403, 'denied'], [404, 'denied'], [419, 'session_changed'], [403, 'session_changed', true],
] as const

test('reading relation metadata stays lazy and refreshes counts and read-only labels after writes', async t => {
  const requests: string[] = []
  t.mock.method(globalThis, 'fetch', async (target: string) => {
    requests.push(target)
    return Response.json({
      relations: [{ key: 'products', title: 'Products', url, count: requests.length - 1 }],
      values: { 'products.name': 'Desk' },
    })
  })
  const tabs = createRelations('/office/sellers/2/relations')
  await createRelations().load()
  await tabs.load()
  assert.equal(relationLabel(tabs.getState().relations[0]!), 'Products (0)')
  await tabs.refresh()
  assert.equal(relationLabel(tabs.getState().relations[0]!), 'Products (1)')
  assert.equal(tabs.getState().values?.['products.name'], 'Desk')
  assert.deepEqual(requests, ['/office/sellers/2/relations', '/office/sellers/2/relations?refresh=1'])
  await tabs.load()
  assert.equal(requests.at(-1), '/office/sellers/2/relations?refresh=1')
  assert.equal(relationLabel({ key: 'products', title: 'Products', url }), 'Products')
})

test('relation counts and labels survive transient refresh failures but a later success replaces both', async t => {
  t.mock.timers.enable({ apis: ['Date'], now: 100 })
  const updated = { relations: [{ ...metadata.relations[0], count: 0 }], values: { 'products.name': null } }
  const replies = [Response.json(metadata), Response.json({ relations: [] }, { status: 503 }),
    new Error('Offline'), Response.json(updated)]
  const send = t.mock.method(globalThis, 'fetch', async () => {
    const reply = replies.shift()!
    if (reply instanceof Error) throw reply
    return reply
  })
  const tabs = createRelations('/office/sellers/2/relations')
  await tabs.load()
  const loaded = { ...metadata, lastSuccessAt: 100, failed: false, outcome: 'ok', stale: false, unavailable: false }
  assert.deepEqual(tabs.getState(), loaded)
  t.mock.timers.tick(50)
  const stale = { ...loaded, failed: true, outcome: 'unknown', stale: true, unavailable: true }
  await tabs.refresh()
  assert.deepEqual(tabs.getState(), stale)
  await tabs.refresh()
  assert.deepEqual(tabs.getState(), stale)
  const head = { querySelector: () => ({ content: 'invalid policy' }) }
  Object.defineProperty(globalThis, 'document', { configurable: true, value: { head } })
  try {
    await tabs.refresh()
    assert.deepEqual(tabs.getState(), { ...stale, outcome: 'local_refusal' })
    assert.equal(send.mock.callCount(), 3)
  } finally {
    Reflect.deleteProperty(globalThis, 'document')
  }
  await tabs.refresh()
  assert.deepEqual(tabs.getState(), { ...loaded, ...updated, lastSuccessAt: 150 })
})

test('access and session refusals remove relation counts, values and timestamp together', async t => {
  t.mock.timers.enable({ apis: ['Date'], now: 100 })
  const tabs = createRelations('/office/sellers/2/relations')
  let reply: Response
  t.mock.method(globalThis, 'fetch', async () => reply)
  for (const [status, outcome, csrf] of refusals) {
    reply = Response.json(metadata)
    await tabs.load()
    assert.equal(tabs.getState().lastSuccessAt, 100)
    assert.deepEqual(tabs.getState().values, metadata.values)
    reply = new Response(null, { status, headers: csrf ? { 'X-CSRF-Error': 'token-mismatch' } : {} })
    await tabs.refresh()
    const state = tabs.getState()
    assert.deepEqual(state.relations, [])
    assert.equal(state.values, undefined)
    assert.equal(state.lastSuccessAt, undefined)
    assert.equal(state.failed, true)
    assert.equal(state.stale, false)
    assert.equal(state.unavailable, true)
    assert.equal(state.outcome, outcome)
  }
})

test('a late denied reload after unsubscribe cannot clobber loaded relations', async t => {
  const reload = Promise.withResolvers<Response>()
  const send = t.mock.method(globalThis, 'fetch', async (target: string, _init: RequestInit) =>
    target.endsWith('?refresh=1') ? reload.promise : Response.json(metadata))
  const tabs = createRelations('/office/sellers/2/relations')
  const stop = tabs.subscribe(() => {})
  await tabs.load()
  const loaded = tabs.getState()
  assert.deepEqual(loaded.relations, metadata.relations)
  const pending = tabs.refresh()
  stop()
  assert.equal(send.mock.calls[1].arguments[1]?.signal?.aborted, true)
  reload.resolve(new Response(null, { status: 403 }))
  await pending
  assert.equal(tabs.getState(), loaded)
  assert.deepEqual(tabs.getState().values, metadata.values)
})

test('read-only relation table hides all write controls and uses only list-visible values', () => {
  const view = relationRows(page, 'ru', false)
  assert.deepEqual(view.columns.map(col => col.label), ['Название'])
  assert.deepEqual(view.rows[0]?.values, { name: 'Desk' })
  assert.deepEqual(view.rows[0]?.actions, [])
  assert.deepEqual(relationRows(page, 'ru', true).rows[0]?.actions.map(action => action.key), ['edit', 'detach'])
})

test('related record badges use the same field labels and tones as the list', () => {
  const field = { ...resource.fields[0], badges: { Desk: { label: 'Desk', labels: { ru: 'Стол' }, tone: 'info' as const } } }
  const view = relationRows({ ...page, resource: { ...resource, fields: [field] } }, 'ru', false)
  assert.deepEqual(view.rows[0]?.badges.name, { label: 'Стол', tone: 'info' })
})

test('stale page responses cannot replace search results or a new parent', async t => {
  const read = Promise.withResolvers<Response>()
  const signals: AbortSignal[] = []
  t.mock.method(globalThis, 'fetch', async (target: string, init: RequestInit) => {
    signals.push(init.signal!)
    if (target === url) return read.promise
    return Response.json(page)
  })
  const table = createRelationTable(url, () => {})
  const release = table.subscribe(() => {})
  const first = table.load()
  await table.load(url + '?filter.search=Desk')
  assert.ok(signals[0]!.aborted)
  read.resolve(Response.json({ ...page, rows: [] }))
  await first
  assert.equal(table.getState().page?.rows?.[0]?.id, '42')
  release()
  assert.ok(signals[1]!.aborted)
})

test('candidate picker keeps permitted selections across pages and posts only their exact keys', async t => {
  Object.defineProperty(globalThis, 'document', { configurable: true, value: { querySelector: () => null } })
  t.after(() => { Reflect.deleteProperty(globalThis, 'document') })
  const calls: unknown[] = []
  t.mock.method(globalThis, 'fetch', async (target: string, init: RequestInit) => {
    if (init.method === 'POST') {
      calls.push({ target, payload: JSON.parse(String(init.body)) })
      return Response.json({ saved: true })
    }
    const id = target.endsWith('page=2') ? '002' : '001'
    return Response.json({ ...page, rows: [{ id, values: {}, canAttach: true }, { id: 'denied', values: {} }] })
  })
  let saved = 0
  const table = createRelationTable(url, () => { saved++ })
  const release = table.subscribe(() => {})
  await table.load()
  table.select('denied')
  table.select('001')
  await table.load(url + '?page=2')
  table.select('002')
  await table.attach('/attach')
  assert.deepEqual(calls, [{ target: '/attach', payload: { ids: ['001', '002'] } }])
  assert.equal(saved, 1)
  release()
})

test('a locally refused pivot write reports the policy error without dispatching or closing the editor', async t => {
  const head = { querySelector: () => ({ content: 'invalid policy' }) }
  Object.defineProperty(globalThis, 'document', { configurable: true, value: { head } })
  t.after(() => { Reflect.deleteProperty(globalThis, 'document') })
  const send = t.mock.method(globalThis, 'fetch', async () => Response.json({ saved: true }))
  const saved = t.mock.fn()
  const table = createRelationTable(url, saved)
  t.after(table.subscribe(() => {}))
  const row = picker.rows[0]
  await table.action(row, 'pivot')
  assert.equal(await table.updatePivot(row.pivotUrl, { quantity: 2 }), false)
  const state = table.getState()
  assert.equal(send.mock.callCount(), 0)
  assert.equal(saved.mock.callCount(), 0)
  assert.equal(state.outcome, 'local_refusal')
  assert.equal(state.error, 'Invalid panel fetch policy')
  assert.equal(state.busy, false)
  assert.equal(state.writing, false)
  assert.deepEqual(state.editingPivot, row)
})

test('filter submit and sort stay on the current relation, without changing a sibling', async t => {
  const requests: string[] = []
  t.mock.method(globalThis, 'fetch', async (target: string) => {
    requests.push(target)
    return Response.json(page)
  })
  const table = createRelationTable(url, () => {})
  const other = createRelationTable('/else', () => {})
  await table.load()
  table.filter('search', 'A & B')
  table.apply({ key: 'name', direction: 'descending' })
  assert.equal(requests.at(-1), url + '?sort=-name&filter.search=A+%26+B')
  assert.deepEqual(other.getState().filters, {})
})

test('the picker accepts up to 100 candidate IDs, then allows replacing a selection', async t => {
  const rows = Array.from({ length: 101 }, (_, i) => ({ id: String(i), values: {}, canAttach: true }))
  t.mock.method(globalThis, 'fetch', async () => Response.json({ ...page, rows }))
  const table = createRelationTable(url, () => {})
  await table.load()
  for (const row of rows) table.select(row.id)
  assert.equal(table.getState().selected.length, 100)
  assert.equal(table.getState().selected.includes('100'), false)
  table.select('1')
  table.select('100')
  assert.equal(table.getState().selected.length, 100)
  assert.equal(table.getState().selected.includes('100'), true)
})

test('leaving the parent cancels an outstanding request to open a child form', async t => {
  const pending = Promise.withResolvers<Response>()
  t.mock.method(globalThis, 'fetch', async () => pending.promise)
  const table = createRelationTable(url, () => {})
  const release = table.subscribe(() => {})
  const form = table.open(url + '/create')
  release()
  pending.resolve(Response.json({ mode: 'create', resource, submitUrl: '/create' }))
  await form
  assert.equal(table.getState().form, undefined)
})

test('refresh failures retain the confirmed relation URL, filters, rows and eligible selection', async t => {
  t.mock.timers.enable({ apis: ['Date'], now: 100 })
  const filtered = url + '?filter.search=Desk'
  const replies = [Response.json(picker), Response.json({ rows: [] }, { status: 503 }),
    new Error('Offline'), Response.json(picker)]
  const send = t.mock.method(globalThis, 'fetch', async (_target: string) => {
    const reply = replies.shift()!
    if (reply instanceof Error) throw reply
    return reply
  })
  const table = createRelationTable(url, () => {})
  await table.load(filtered)
  table.select('42')
  assert.equal(table.getState().lastSuccessAt, 100)
  t.mock.timers.tick(50)
  for (const failure of ['503', 'network']) {
    await table.load()
    const state = table.getState()
    assert.deepEqual(state.page, picker, failure)
    assert.deepEqual(state.filters, picker.filters)
    assert.deepEqual(state.selected, ['42'])
    assert.equal(state.lastSuccessAt, 100)
    assert.equal(state.stale, true)
    assert.equal(state.unavailable, true)
    assert.equal(state.busy, false)
    assert.ok(state.error)
  }
  await table.load()
  assert.equal(table.getState().lastSuccessAt, 150)
  assert.equal(table.getState().stale, false)
  assert.equal(table.getState().unavailable, false)
  assert.equal(table.getState().error, undefined)
  assert.deepEqual(send.mock.calls.map(call => call.arguments[0]), [filtered, filtered, filtered, filtered])
})

test('a refused request removes the last visible page and exposes no stale edit controls', async t => {
  t.mock.timers.enable({ apis: ['Date'], now: 100 })
  Object.defineProperty(globalThis, 'document', { configurable: true, value: { querySelector: () => null } })
  t.after(() => { Reflect.deleteProperty(globalThis, 'document') })
  const form = { mode: 'edit', resource, submitUrl: '/edit' }
  const errors = { quantity: 'Too many' }
  let reply: Response
  t.mock.method(globalThis, 'fetch', async (target: string) => {
    if (target === '/edit') return Response.json(form)
    if (target === '/pivot') return Response.json({ errors }, { status: 422 })
    return reply
  })
  const table = createRelationTable(url, () => {})
  t.after(table.subscribe(() => {}))
  for (const [status, outcome, csrf] of refusals) {
    reply = Response.json(picker)
    await table.load()
    table.select('42')
    await table.open('/edit')
    await table.action(picker.rows[0], 'pivot')
    await table.updatePivot('/pivot', { quantity: 500 })
    const loaded = table.getState()
    assert.equal(loaded.page?.rows?.[0]?.id, '42')
    assert.deepEqual(loaded.selected, ['42'])
    assert.deepEqual(loaded.filters, picker.filters)
    assert.deepEqual(loaded.form, form)
    assert.deepEqual(loaded.editingPivot, picker.rows[0])
    assert.deepEqual(loaded.pivotErrors, errors)
    assert.equal(loaded.lastSuccessAt, 100)
    reply = new Response(null, { status, headers: csrf ? { 'X-CSRF-Error': 'token-mismatch' } : {} })
    await table.load()
    const state = table.getState()
    assert.equal(state.page, undefined)
    assert.deepEqual(state.selected, [])
    assert.deepEqual(state.filters, {})
    assert.equal(state.form, undefined)
    assert.equal(state.editingPivot, undefined)
    assert.equal(state.pivotErrors, undefined)
    assert.equal(state.lastSuccessAt, undefined)
    assert.equal(state.stale, false)
    assert.equal(state.unavailable, true)
    assert.equal(state.outcome, outcome)
    assert.ok(state.error)
  }
})

test('reload recovers from a rejected filter without reopening the parent', async t => {
  const requests: string[] = []
  t.mock.method(globalThis, 'fetch', async (target: string) => {
    requests.push(target)
    return target.includes('invalid') ? Response.json({}, { status: 400 }) : Response.json(page)
  })
  const table = createRelationTable(url, () => {})
  await table.load(url + '?page=2')
  assert.equal(table.getState().page?.rows?.[0]?.id, '42')
  table.filter('quantity', 'invalid')
  await table.load(url + '?filter.quantity=invalid')
  assert.ok(table.getState().error)
  assert.equal(table.getState().outcome, 'error')
  assert.equal(table.getState().page, undefined)
  assert.equal(table.getState().lastSuccessAt, undefined)
  assert.deepEqual(table.getState().filters, {})
  await table.load()
  assert.equal(requests.at(-1), url)
  assert.equal(table.getState().page?.rows?.[0]?.id, '42')
  assert.equal(table.getState().error, undefined)
})

test('a reloaded candidate that is no longer eligible leaves the selection', async t => {
  const replies = [
    Response.json({ ...page, rows: ['42', '43'].map(id => ({ id, values: {}, canAttach: true })) }),
    Response.json({ ...page, rows: [{ id: '42', values: {} }] }),
  ]
  t.mock.method(globalThis, 'fetch', async () => replies.shift()!)
  const table = createRelationTable(url, () => {})
  await table.load()
  table.select('42')
  table.select('43')
  await table.load()
  assert.deepEqual(table.getState().selected, ['43'])
})

test('switching away preserves the current table but ignores late responses for a nested editor', async t => {
  const pending = Promise.withResolvers<Response>()
  t.mock.method(globalThis, 'fetch', async (target: string) => target === url ? Response.json(page) : pending.promise)
  const table = createRelationTable(url, () => {})
  await table.load()
  const form = table.open('/edit')
  table.deactivate()
  pending.resolve(Response.json({ mode: 'edit', resource, submitUrl: '/edit' }))
  await form
  assert.equal(table.getState().busy, false)
  assert.equal(table.getState().form, undefined)
  assert.equal(table.getState().page?.rows?.[0]?.id, '42')
})
