import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'
import type { CollectionAction, ListProps } from '../src/shared/contracts.ts'
import { collectionDialog, createCollectionActionButton, type CollectionActionButtonProps } from '../src/shared/collectionActionButton.ts'
import { listSelectionScope, selectableRows } from '../src/shared/list.ts'
import { createResourceList } from '../src/shared/resourceList.ts'
import { exportChecks } from '../src/shared/listExport.ts'
import { installFeedback, type Notification } from '../src/shared/feedback.ts'
import { currentLocale, ensureLocale } from '../src/shared/locale.ts'

const action: CollectionAction = {
  key: 'archive', label: 'Archive', url: '/admin/orders/archive', context: 'signed',
  selection: ['filtered', 'selected', 'allAccessible'], plan: true,
  form: { fields: [{ key: 'reason', label: 'Reason', kind: 'text', required: true,
    nullable: false, read: true, filter: false, create: true, update: false }] },
}
const plan = { ok: true, canApply: true, summary: '<b>2 orders</b>', confirmation: 'proof', requestId: '4'.repeat(32) }
const selectedRecords = [{ id: '7', revision: 'r' }, { id: '9' }]
const trigger = {} as HTMLElement

function setup(t: TestContext, ...responses: (Response | Promise<Response> | Error)[]) {
  const token = { content: 'old' }
  const location = { href: 'https://app.test/admin/orders?status=open' }
  let downloads = 0
  const document = Object.assign(new EventTarget(), {
    querySelector: (query: string) => query.includes('csrf-token') ? token : query.includes('session-binding') ? { content: 'session' } : null,
    createElement: () => ({ style: {}, click() { downloads++ }, remove() {}, append() {}, setAttribute() {} }),
    body: { append() {} },
  })
  const window = Object.assign(new EventTarget(), { location })
  for (const [key, value] of Object.entries({ window, document })) {
    Object.defineProperty(globalThis, key, { configurable: true, value })
    t.after(() => { Reflect.deleteProperty(globalThis, key) })
  }
  const bodies: Record<string, unknown>[] = []
  const send = t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    assert.equal(url, 'https://app.test' + action.url)
    assert.equal(init.method, 'POST')
    bodies.push(JSON.parse(String(init.body)))
    const result = responses.shift()
    if (result instanceof Error) throw result
    return result
  })
  const button = createCollectionActionButton()
  t.after(button.subscribe(() => {}))
  const props: CollectionActionButtonProps = { action: { ...action }, selectedRecords, onRefresh: async () => {} }
  const view = () => collectionDialog(button.getState(), props, 'en')
  const submit = () => button.submit(props)
  return { button, props, bodies, view, submit, token, send, downloads: () => downloads }
}

function commandPolicy() {
  const manifest = { content: '' }
  Object.assign(document, { head: { querySelector: () => manifest } })
  return (allowed: boolean) => {
    manifest.content = JSON.stringify({ independent: true, routes: [[allowed ? 'panel' : '', 'POST', action.url, '']] })
  }
}

test('loaded rows are eligible independently from exports and selection is scoped to the applied context', () => {
  const rows = selectedRecords.map(row => ({ ...row, values: {} }))
  const props = { resource: { url: '/admin/orders' }, collectionActions: [action], gridScroll: { data: rows }, total: -1 } as ListProps
  assert.deepEqual(selectableRows(props), rows)
  const exported = exportChecks(props, new Set(['9']), rows, [rows[0]])
  assert.deepEqual([...exported.checked], ['9'])
  assert.deepEqual([...exportChecks(props, undefined, rows, [rows[0]]).checked], ['7'])
  assert.equal(listSelectionScope(props), listSelectionScope({ ...props, gridScroll: { ...props.gridScroll!, data: [rows[0]] } }))
  assert.notEqual(listSelectionScope(props), listSelectionScope({ ...props, filters: { q: 'other' } }))
  assert.deepEqual(selectableRows({ ...props, collectionActions: [{ ...action, selection: ['filtered'] }] }), [])
})

test('empty or duplicate selections never expand, filtered and allAccessible omit record IDs', async t => {
  await ensureLocale('ru')
  const { button, props, view, bodies, submit } = setup(t, Response.json(plan), Response.json(plan))
  for (const selection of [[], [selectedRecords[0], selectedRecords[0]]]) {
    props.selectedRecords = selection
    button.begin(props, trigger)
    assert.equal(view().mode, 'selected')
    assert.ok(view().disabled)
    await submit()
    button.cancel()
  }
  props.selectedRecords = selectedRecords
  button.begin(props, trigger)
  button.select('filtered')
  assert.equal(collectionDialog(button.getState(), props, 'ru').choices[0].label, 'Все записи по текущим фильтрам')
  await submit()
  button.select('allAccessible')
  assert.equal(view().summary, undefined)
  await submit()
  assert.deepEqual(bodies, ['filtered', 'allAccessible'].map(mode => ({ phase: 'plan', values: {}, selection: { mode, context: 'signed' } })))
})

test('one calculation, one confirmed write with the server key, one download even when list refresh fails', async t => {
  const { button, props, view, bodies, submit, downloads } = setup(t, Response.json(plan),
    Response.json({ ok: true, effect: { download: { url: '/admin/orders/file' } } }))
  let reads = 0
  props.onRefresh = async () => { if (!reads++) throw new Error('offline') }
  button.begin(props, trigger)
  button.change('reason', 'done')
  await Promise.all([submit(), submit()])
  assert.equal(view().summary, plan.summary)
  assert.equal(view().submitLabel, 'Confirm')
  await Promise.all([submit(), submit()])
  const input = { selection: { mode: 'selected', context: 'signed', records: selectedRecords }, values: { reason: 'done' } }
  assert.deepEqual(bodies, [{ ...input, phase: 'plan' }, { ...input, phase: 'apply', confirmation: 'proof', requestId: plan.requestId }])
  assert.equal(button.getState().phase, 'refreshFailed')
  await button.refresh(props)
  assert.equal(reads, 2)
  assert.equal(downloads(), 1)
  assert.equal(bodies.length, 2)
})

test('changes and cancellation invalidate pending calculations, including a transport that ignores abort', async t => {
  const late = Promise.withResolvers<Response>()
  const { button, props, view, submit } = setup(t, late.promise, Response.json(plan), Response.json(plan))
  button.begin(props, trigger)
  const pending = submit()
  button.change('reason', 'new')
  assert.equal(view().disabled, false)
  late.resolve(Response.json(plan))
  await pending
  assert.equal(view().summary, undefined)
  await submit()
  button.change('reason', 'changed')
  assert.equal(view().submitLabel, 'Calculate')
  const next = submit()
  button.cancel()
  await next
  assert.equal(button.getState().draft, undefined)
})

test('a plan without selection refuses partial confirmations, preserves input on validation and requires a fresh plan after conflict', async t => {
  const { button, props, bodies, view, submit } = setup(t, Response.json({ ...plan, requestId: undefined }),
    Response.json({ ...plan, canApply: false }), Response.json({ errors: { reason: 'Too short' } }, { status: 422 }),
    Response.json(plan), Response.json({}, { status: 409 }), Response.json(plan))
  props.action = { ...action, selection: undefined, context: undefined }
  button.begin(props, trigger)
  button.change('reason', 'a')
  await submit()
  assert.equal(view().summary, undefined)
  await submit()
  assert.equal(view().summary, plan.summary)
  assert.equal(view().submitLabel, 'Calculate')
  await submit()
  assert.deepEqual(button.getState().draft?.errors, { reason: 'Too short' })
  assert.equal(button.getState().draft?.values.reason, 'a')
  await submit()
  await submit()
  assert.equal(view().submitLabel, 'Calculate')
  await submit()
  assert.deepEqual(bodies.map(body => body.phase), ['plan', 'plan', 'plan', 'plan', 'apply', 'plan'])
  assert.ok(bodies.every(body => !('selection' in body)))
})

test('selection-only retries use the original client key, body and confirmation even after a refused retry', async t => {
  const { button, props, bodies, submit, view } = setup(t, new Error('lost'), Response.json({}, { status: 409 }), Response.json({ ok: true }))
  props.action = { ...action, plan: false, confirm: true, idempotent: true }
  button.begin(props, trigger)
  button.change('reason', 'first')
  await submit()
  assert.equal(view().submitLabel, 'Retry')
  button.change('reason', 'second')
  button.select('allAccessible')
  await submit()
  assert.equal(view().unknown, true)
  await submit()
  assert.match(String(bodies[0].requestId), /^[a-f0-9]{32}$/)
  assert.equal(bodies[0].confirmed, true)
  assert.deepEqual(bodies[0].values, { reason: 'first' })
  assert.deepEqual(bodies, Array(3).fill(bodies[0]))
  assert.equal(button.getState().draft, undefined)
})

for (const failure of ['cancel', 'incomplete', 'server']) {
  test(failure + ' after submission locks non-idempotent actions even after reopening', async t => {
    const { button, props, view, bodies, submit } = setup(t, Response.json(plan),
      Response.json({ effect: { notice: 'unverified' } }, { status: failure === 'server' ? 500 : 200 }))
    button.begin(props, trigger)
    await submit()
    const applying = submit()
    if (failure === 'cancel') button.cancel()
    await applying
    assert.equal(view().unknown, true)
    assert.equal(view().submitLabel, undefined)
    button.cancel()
    button.begin(props, trigger)
    await submit()
    assert.equal(bodies.length, 2)
  })
}

test('a local refusal before the first apply leaves the collection draft editable', async t => {
  const { button, props, bodies, view, submit, send } = setup(t, Response.json({ ok: true }))
  props.action = { ...action, plan: false, idempotent: true }
  const allow = commandPolicy()
  allow(false)
  button.begin(props, trigger)
  button.change('reason', 'original')
  await submit()
  assert.equal(send.mock.callCount(), 0)
  assert.equal(button.getState().phase, undefined)
  assert.equal(button.getState().draft?.message, 'Route scope is ambiguous or denied for panelFetch')
  assert.equal(view().locked, false)
  assert.equal(view().unknown, false)
  button.change('reason', 'corrected')
  assert.equal(button.getState().draft?.values.reason, 'corrected')
  allow(true)
  await submit()
  assert.equal(send.mock.callCount(), 1)
  assert.deepEqual(bodies[0].values, { reason: 'corrected' })
  assert.equal(button.getState().draft, undefined)
})

test('a refused idempotent replay keeps the original collection command locked until the same apply succeeds', async t => {
  const { button, props, bodies, view, submit, send } = setup(t, Response.json(plan),
    Response.json({}, { status: 500 }), Response.json({ ok: true }))
  props.action = { ...action, idempotent: true }
  const allow = commandPolicy()
  allow(true)
  button.begin(props, trigger)
  button.change('reason', 'approved')
  await submit()
  await submit()
  assert.equal(button.getState().phase, 'unknown')
  assert.equal(bodies[1].phase, 'apply')
  assert.equal(bodies[1].requestId, plan.requestId)
  allow(false)
  const replay = submit()
  assert.equal(button.getState().phase, 'applying')
  await replay
  assert.equal(send.mock.callCount(), 2)
  assert.equal(button.getState().phase, 'unknown')
  assert.equal(view().locked, true)
  assert.equal(view().submitLabel, 'Retry')
  button.change('reason', 'other')
  button.select('allAccessible')
  assert.equal(button.getState().draft?.values.reason, 'approved')
  assert.equal(view().mode, 'selected')
  allow(true)
  await submit()
  assert.equal(send.mock.callCount(), 3)
  assert.deepEqual(bodies[2], bodies[1])
  assert.equal(button.getState().draft, undefined)
  assert.equal(button.getState().phase, undefined)
})

test('a malformed 403 response denies a collection apply without offering a replay', async t => {
  const { button, props, view, submit, send } = setup(t,
    new Response('{bad', { status: 403, headers: { 'Content-Type': 'application/json' } }))
  props.action = { ...action, plan: false, idempotent: true }
  button.begin(props, trigger)
  await submit()
  assert.equal(button.getState().phase, 'denied')
  assert.equal(view().unknown, false)
  assert.equal(view().submitLabel, undefined)
  await submit()
  assert.equal(send.mock.callCount(), 1)
})

test('CSRF recovery updates the token without replaying Apply', async t => {
  const { button, props, token, bodies, submit } = setup(t, new Response(null, { status: 419, headers: {
    'X-Flint-CSRF-Recovery': 'same-session', 'X-Flint-CSRF-Mismatch': '1', 'X-Flint-CSRF-Token': 'new',
  } }))
  props.action = { ...action, plan: false, idempotent: true }
  button.begin(props, trigger)
  await submit()
  assert.equal(token.content, 'new')
  assert.equal(bodies.length, 1)
  assert.equal(button.getState().phase, 'denied')
})

test('changing the target invalidates a calculation, while an uncertain retry keeps its original records', async t => {
  const { button, props, bodies, submit, view } = setup(t, Response.json(plan), Response.json(plan), new Error('lost'), Response.json({ ok: true }))
  props.action = { ...action, attemptScope: 'owner', idempotent: true }
  button.begin(props, trigger)
  await submit()
  props.action = { ...props.action, context: 'other' }
  button.sync(props)
  assert.equal(button.getState().draft, undefined)
  button.begin(props, trigger)
  await submit()
  await submit()
  assert.equal(view().unknown, true)
  button.cancel()
  props.selectedRecords = []
  button.begin(props, trigger)
  assert.equal(view().choices[1].label, 'Selected: 2')
  await submit()
  assert.deepEqual(bodies[3], bodies[2])
  assert.equal(bodies[3].requestId, plan.requestId)
})

test('a collection descriptor without a selection or plan retains the legacy payload', async t => {
  const { button, props, bodies, submit } = setup(t, Response.json({ ok: true, location: '/admin/orders' }))
  props.action = { ...action, selection: undefined, plan: undefined, confirm: true }
  button.begin(props, trigger)
  button.change('reason', 'legacy')
  await submit()
  assert.deepEqual(bodies, [{ values: { reason: 'legacy' }, confirmed: true }])
  assert.equal(button.getState().draft, undefined)
})

test('a blocked plan can be edited and recalculated, but switching languages invalidates its confirmation', async t => {
  const { button, props, view, bodies, submit } = setup(t, Response.json({ ...plan, canApply: false }), Response.json(plan))
  button.begin(props, trigger)
  await submit()
  assert.equal(view().submitLabel, 'Calculate')
  button.change('reason', 'updated')
  assert.equal(view().summary, undefined)
  await submit()
  assert.equal(view().submitLabel, 'Confirm')
  assert.deepEqual(bodies[1].values, { reason: 'updated' })
  const previous = currentLocale.getState()
  t.mock.method(currentLocale, 'getState', () => ({ ...previous, language: previous.language === 'en' ? 'ru' : 'en' }))
  await submit()
  assert.equal(button.getState().draft, undefined)
  assert.deepEqual(bodies.map(body => body.phase), ['plan', 'plan'])
})

for (const idempotent of [true, false]) {
  test('refresh preserves the original pending and uncertain attempt, idempotent=' + idempotent, async t => {
    const late = Promise.withResolvers<Response>()
    const { button, props, bodies, view, submit } = setup(t, Response.json(plan), late.promise, Response.json({ ok: true }))
    props.action = { ...action, attemptScope: 'operator-1', idempotent }
    button.begin(props, trigger)
    button.change('reason', 'original')
    await submit()
    const applying = submit()
    props.action = { ...props.action, context: 'refreshed' }
    props.selectedRecords = []
    button.sync(props)
    assert.equal(button.getState().phase, 'applying')
    late.reject(new Error('lost'))
    await applying
    button.cancel()
    // Both sorting a preserved list and switching tabs on a host page can
    // change the URL without unmounting the action.
    window.location.href += idempotent ? '&sort=name' : '#details'
    props.action = { ...props.action, context: 'refreshed-again' }
    button.sync(props)
    button.begin(props, trigger)
    assert.equal(view().unknown, true)
    assert.equal(view().submitLabel, idempotent ? 'Retry' : undefined)
    assert.equal(bodies.length, 2)
    await submit()
    assert.equal(bodies.length, idempotent ? 3 : 2)
    if (idempotent) assert.deepEqual(bodies[2], bodies[1])
  })
}

test('changing the owner discards a locked attempt even if the command and context are unchanged', async t => {
  const { button, props, bodies, submit, view } = setup(t, Response.json(plan), new Error('lost'))
  props.action = { ...action, attemptScope: 'operator-1', idempotent: true }
  button.begin(props, trigger)
  button.change('reason', 'private')
  await submit()
  await submit()
  assert.equal(view().unknown, true)
  props.action = { ...props.action, attemptScope: 'operator-2' }
  button.sync(props)
  assert.equal(button.getState().draft, undefined)
  button.begin(props, trigger)
  assert.equal(view().submitLabel, 'Calculate')
  assert.equal(button.getState().draft?.values.reason, undefined)
  assert.equal(bodies.length, 2)
})

test('changing the list URL before confirmation discards the unsent plan', async t => {
  const { button, props, bodies, submit, view } = setup(t, Response.json(plan))
  props.action = { ...action, attemptScope: 'operator-1' }
  button.begin(props, trigger)
  await submit()
  assert.equal(view().submitLabel, 'Confirm')
  window.location.href += '&sort=name'
  await submit()
  assert.equal(button.getState().draft, undefined)
  assert.equal(bodies.length, 1)
})

test('operation effects emit one localized notice with the operation ID, preferring server messages', async t => {
  await ensureLocale('ru')
  const previous = currentLocale.getState()
  t.mock.method(currentLocale, 'getState', () => ({ ...previous, language: 'ru' }))
  const { button, props, submit } = setup(t,
    Response.json({ ok: true, effect: { operationId: 'first' } }),
    Response.json({ ok: true, effect: { operationId: 'second', notice: 'From effect' } }),
    Response.json({ ok: true, effect: { operationId: 'third', notice: 'Ignored' },
      notification: { type: 'success', title: 'Archive', message: 'From server' } }))
  props.action = { ...action, plan: false }
  const notices: Notification[] = []
  const dispose = installFeedback({ on: () => () => {} }, text => text, { notify: notice => notices.push(notice) })
  try {
    for (let i = 0; i < 3; i++) {
      button.begin(props, trigger)
      await submit()
    }
    assert.deepEqual(notices.map(({ operationId, message }) => [operationId, message]), [
      ['first', 'Операция first принята.'],
      ['second', 'From effect'], ['third', 'From server'],
    ])
  } finally {
    dispose()
  }
})

test('rotating a list context cancels both an unsent draft and an in-flight calculation', async t => {
  const late = Promise.withResolvers<Response>()
  const { button, props, bodies, submit } = setup(t, late.promise)
  props.action = { ...action, attemptScope: 'owner' }
  button.begin(props, trigger)
  button.change('reason', 'old')
  props.action = { ...props.action, context: 'new' }
  button.sync(props)
  assert.equal(button.getState().draft, undefined)
  button.begin(props, trigger)
  const calculating = submit()
  props.action = { ...props.action, context: 'newer' }
  button.sync(props)
  late.resolve(Response.json(plan))
  await calculating
  assert.deepEqual(button.getState(), {})
  assert.equal(bodies.length, 1)
})

test('an in-flight result cannot deliver a download to a new owner', async t => {
  const late = Promise.withResolvers<Response>()
  const { button, props, downloads, submit } = setup(t, late.promise)
  props.action = { ...action, plan: false, attemptScope: 'old' }
  button.begin(props, trigger)
  const applying = submit()
  props.action = { ...props.action, attemptScope: 'new' }
  button.sync(props)
  late.resolve(Response.json({ ok: true, effect: { download: { url: '/admin/orders/file' } } }))
  await applying
  assert.deepEqual(button.getState(), {})
  assert.equal(downloads(), 0)
})

test('list refresh recovers a confirmed collection write without replaying it or retaining a lock', async t => {
  const { bodies } = setup(t, Response.json({ ok: true }))
  const props: ListProps = {
    resource: { key: 'orders', title: 'Orders', url: '/admin/orders', fields: [], canCreate: false,
      presentation: { grid: { views: [{ id: 'one', name: 'One' }] } } },
    page: 1, total: 1, pageSize: 10, rows: [{ id: '1', revision: 'r', values: {} }],
    collectionActions: [{ ...action, plan: false, form: undefined }],
  }
  let reads = 0
  const visits: string[] = []
  const router = {
    on: () => () => {},
    get(url: string) { visits.push(url) },
    reload(options: { onStart(): void, onBeforeUpdate(): void, onSuccess(page: { props: ListProps }): void, onFinish(): void }) {
      options.onStart()
      if (++reads === 2) {
        options.onBeforeUpdate()
        store.sync({ ...props }, 'en')
        options.onSuccess({ props })
      }
      options.onFinish()
    },
  } as unknown as Parameters<typeof createResourceList>[1]
  const store = createResourceList(props, router, 'en', () => {})
  t.after(store.mount())
  const list = () => store.getSnapshot().list
  list().selection.selectLoaded()
  list().collectionActions[0].run(trigger)
  const pending = store.submitCollection()
  assert.equal(list().busy, true)
  list().views.select('one')
  assert.deepEqual(visits, [])
  await pending
  assert.equal(list().needsRefresh, true)
  assert.equal(store.collection.getState().phase, 'refreshFailed')
  assert.equal(list().collectionActions[0].disabled, true)
  await list().refresh()
  assert.equal(list().needsRefresh, false)
  assert.equal(store.collection.getState().phase, undefined)
  assert.equal(list().collectionActions[0].disabled, false)
  assert.equal(list().selection.count, 0)
  assert.equal(reads, 2)
  assert.equal(bodies.length, 1)
  list().views.select('one')
  assert.deepEqual(visits, ['/admin/orders?view=one'])
})

test('a late host confirmation cannot write after the same URL receives a new list', async t => {
  const { bodies } = setup(t, Response.json({ ok: true }))
  let approvals = 0
  const dispose = installFeedback({ on: () => () => {} }, text => text, {
    confirm: () => { approvals++; return true }, notify: false,
  })
  const row = { id: '1', revision: 'r', values: {}, recordActions: [{ key: action.key, url: action.url }] }
  const props: ListProps = {
    resource: { key: 'orders', title: 'Orders', url: '/admin/orders', fields: [], canCreate: false },
    page: 1, total: 1, pageSize: 10, rows: [row],
    recordActions: [{ key: action.key, label: action.label, danger: true, bulkUrl: action.url }],
  }
  const router = { on: () => () => {} } as unknown as Parameters<typeof createResourceList>[1]
  const store = createResourceList(props, router, 'en', () => {})
  t.after(store.mount())
  try {
    store.getSnapshot().list.rowActions(row)[0].run({ isConnected: true } as HTMLElement)
    store.sync({ ...props, recordActions: [] }, 'en')
    await new Promise(resolve => setImmediate(resolve))
    assert.equal(approvals, 1)
    assert.deepEqual(bodies, [])
    store.sync(props, 'en')
    store.getSnapshot().list.selection.selectLoaded()
    store.getSnapshot().list.bulkActions[0].run({ isConnected: true } as HTMLElement)
    store.getSnapshot().list.selection.clear()
    await new Promise(resolve => setImmediate(resolve))
    assert.equal(approvals, 2)
    assert.deepEqual(bodies, [])
  } finally { dispose() }
})

for (const idempotent of [false, true]) {
  test('refresh reads through a hidden uncertain attempt, idempotent=' + idempotent, async t => {
    const { bodies } = setup(t, new Error('lost'), Response.json({ ok: true }))
    const item = { ...action, idempotent, plan: false, form: undefined, attemptScope: 'orders' }
    const props: ListProps = {
      resource: { key: 'orders', title: 'Orders', url: '/admin/orders', fields: [], canCreate: false },
      page: 1, total: 1, pageSize: 10, rows: [{ id: '1', revision: 'r', values: {} }],
      collectionActions: [item, { ...item, key: 'other' }],
    }
    let reads = 0
    const router = {
      on: () => () => {},
      reload(options: { onStart(): void, onBeforeUpdate(): void, onSuccess(page: { props: ListProps }): void, onFinish(): void }) {
        options.onStart()
        reads++
        const fresh = { ...props, collectionActions: props.collectionActions!.map(action => ({ ...action, context: 'signed-' + reads })) }
        options.onBeforeUpdate()
        store.sync(fresh, 'en')
        options.onSuccess({ props: fresh })
        options.onFinish()
      },
    } as unknown as Parameters<typeof createResourceList>[1]
    const store = createResourceList(props, router, 'en', () => {})
    t.after(store.mount())
    const list = () => store.getSnapshot().list
    list().selection.selectLoaded()
    list().collectionActions[0].run(trigger)
    await store.submitCollection()
    store.collection.cancel()
    assert.equal(store.collection.getState().hidden, true)
    await list().refresh()
    assert.equal(reads, 1)
    assert.equal(bodies.length, 1)
    assert.equal(store.collection.getState().phase, 'unknown')
    assert.equal(list().collectionActions[1].disabled, true)
    list().collectionActions[0].run(trigger)
    assert.equal(store.getSnapshot().collectionDialog.submitLabel, idempotent ? 'Retry' : undefined)
    await store.submitCollection()
    assert.equal(bodies.length, idempotent ? 2 : 1)
    if (idempotent) assert.deepEqual(bodies[1], bodies[0])
  })
}
