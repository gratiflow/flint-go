import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'

import { createActionButton } from '../src/shared/actionButton.ts'
import type { ListProps } from '../src/shared/contracts.ts'
import { createListActions } from '../src/shared/list.ts'
import { createOperations } from '../src/shared/operations.ts'
import { queueCommand } from '../src/shared/operationQueue.ts'
import { recordActionControls } from '../src/shared/recordActions.ts'
import { rate } from '../src/shared/rating.ts'
import { beginProgress, confirmAction, confirmDraftAction, dismissOperationNotice, installFeedback, notify, type Notification } from '../src/shared/feedback.ts'

const request = { title: 'Delete the record?', confirmLabel: 'Delete', danger: true }
const notice: Notification = { type: 'success', message: 'Record deleted.' }

function browser(t: TestContext) {
  const events = new Map<string, (event: object) => void>()
  const nodes: { className: string; hidden: boolean }[] = []
  const document = Object.assign(new EventTarget(), {
    querySelector: () => null,
    body: { append() {} },
    activeElement: { isConnected: true },
    createElement() {
      const element = { className: '', hidden: false, append() {}, setAttribute() {}, remove() {} }
      nodes.push(element)
      return element
    },
  })
  const window = Object.assign(new EventTarget(), { location: { href: 'https://app.test/admin/categories' } })
  for (const [name, value] of Object.entries({ document, window })) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, name)
    Object.defineProperty(globalThis, name, { configurable: true, value })
    t.after(() => {
      if (previous) Object.defineProperty(globalThis, name, previous)
      else Reflect.deleteProperty(globalThis, name)
    })
  }
  const router = {
    on(name: string, callback: (event: object) => void) {
      events.set(name, callback)
      return () => events.delete(name)
    },
  } as unknown as Parameters<typeof installFeedback>[0]
  return { router, nodes, events, document }
}

test('a repeated 202 reports the actual operation status without queuing a finished task again', async t => {
  const { router } = browser(t)
  const notices: Notification[] = []
  const dispose = installFeedback(router, text => text, { notify: value => { notices.push(value) } })
  const center = { url: '/panel/operations', unread: 0, active: 0 }
  const controller = createOperations(center)
  const counts: number[] = []
  const unsubscribe = controller.subscribe(() => { counts.push(controller.getState().page.active) })
  let reloads = 0
  let status = 'ready'
  const keys: string[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    if (init.method === 'GET') {
      assert.equal(url, center.url + '?list=1')
      reloads++
      return Response.json({ ...center, items: [] })
    }
    keys.push(new Headers(init.headers).get('Idempotency-Key')!)
    if (keys.length % 2) throw new Error('lost response')
    return Response.json({ id: 'op-' + status, kind: 'export', resource: 'orders', format: 'csv', status }, { status: 202 })
  })
  const enqueue = queueCommand()
  const send = () => enqueue('/panel/orders/export/queue', { format: 'csv' }, new AbortController().signal)
  try {
    for (status of ['ready', 'failed', 'expired', 'running', 'queued']) {
      await assert.rejects(send(), /lost response/)
      await send()
      assert.ok(keys.at(-1))
      assert.equal(keys.at(-1), keys.at(-2))
      if (status !== 'queued' && status !== 'running') assert.equal(counts.some(count => count > 0), false)
    }
    assert.equal(reloads, 5)
    assert.deepEqual(notices.map(n => n.operationId), ['op-queued'])
  } finally {
    unsubscribe()
    dispose()
  }
})

test('a custom provider retires only its own queued notices across replay and repeated operation results', async t => {
  const { router } = browser(t)
  const received: string[] = []
  const dismissed: string[] = []
  const dispose = installFeedback(router, text => text, {
    notify: notice => { if (notice.operationId) received.push(notice.operationId) },
    dismissOperation: id => { dismissed.push(id) },
  })
  const op = { kind: 'export' as const, resource: 'orders', format: 'csv' }
  let status = 'queued'
  t.mock.method(globalThis, 'fetch', async () => Response.json({ ...op, id: 'current', status }, { status: 202 }))
  const send = queueCommand()
  const enqueue = () => send('/panel/orders/export/queue', { format: 'csv' }, new AbortController().signal)
  await enqueue()
  assert.deepEqual(received, ['current'])
  assert.deepEqual(dismissed, [])
  status = 'ready'
  await enqueue()
  await enqueue()
  assert.deepEqual(dismissed, ['current'])

  notify({ ...notice, operationId: 'second' })
  notify({ ...notice, operationId: 'pending' })
  const center = { url: '/panel/operations', unread: 0, active: 0 }
  const items = ['other', 'second'].map(id => ({
    ...op, id, status: 'ready' as const, processed: 1,
    rows: 1, skipped: 0, attempt: 1, createdAt: '2026-01-01T00:00:00Z', unread: false,
  }))
  const controller = createOperations(center, { ...center, items })
  for (let i = 0; i < 2; i++) {
    const stop = controller.subscribe(() => {})
    stop()
  }
  assert.deepEqual(dismissed, ['current', 'second'])
  dispose()
  assert.deepEqual(dismissed, ['current', 'second', 'pending'])
})

test('a throwing dismissal provider cannot interrupt a confirmed operation', t => {
  const { router } = browser(t)
  const errors = t.mock.method(console, 'error', () => {})
  const dispose = installFeedback(router, text => text, {
    notify: () => {},
    dismissOperation: () => { throw new Error('provider unavailable') },
  })
  notify({ ...notice, operationId: 'done' })
  dismissOperationNotice('done')
  dismissOperationNotice('done')
  dispose()
  assert.equal(errors.mock.callCount(), 1)
})

test('feedback providers can be disabled and replaced independently', async t => {
  const { router } = browser(t)
  const received: Notification[] = []
  const confirmDisabled = installFeedback(router, text => text, {
    confirm: false, notify: value => { received.push(value) },
  })
  assert.equal(await confirmAction(request), false)
  notify(notice)
  assert.deepEqual(received, [notice])
  confirmDisabled()

  const notifyDisabled = installFeedback(router, text => text, {
    confirm: value => value.danger === true, notify: false,
  })
  assert.equal(await confirmAction(request), true)
  notify({ type: 'info', message: 'List refreshed.' })
  assert.deepEqual(received, [notice])
  notifyDisabled()
  assert.equal(await confirmAction(request), false)
})

test('editable ratings can be cancelled and retried without the final-rating warning', async t => {
  const { router } = browser(t)
  const trigger = { isConnected: true, disabled: false } as HTMLButtonElement
  const dialogs: [string, string | undefined][] = []
  let accept = false
  const dispose = installFeedback(router, text => text, {
    confirm: request => {
      dialogs.push([request.title, request.message])
      return accept
    },
  })
  try {
    const rating = { label: 'Follow-up', confirm: true }
    assert.equal(await rate(rating, 1, trigger, 'en'), false)
    accept = true
    assert.equal(await rate(rating, 5, trigger, 'en'), true)
    assert.equal(await rate({ ...rating, value: 5 }, 5, trigger, 'en'), false)
    assert.equal(await rate({ ...rating, disabled: true }, 2, trigger, 'en'), false)
    assert.deepEqual(dialogs, [['Rate 1?', undefined], ['Rate 5?', undefined]])
  } finally {
    dispose()
  }
})

test('a pending confirmation rejects reentry, navigation, and a disconnected trigger', async t => {
  const { router, events, document } = browser(t)
  let answer: (value: boolean) => void = () => {}
  let signal: AbortSignal | undefined
  const dispose = installFeedback(router, text => text, {
    notify: false,
    confirm: (_, cancellation) => new Promise(resolve => {
      answer = resolve
      signal = cancellation
    }),
  })
  const pending = confirmAction(request)
  assert.equal(await confirmAction(request), false)
  events.get('navigate')?.({})
  assert.equal(signal?.aborted, true)
  answer(true)
  assert.equal(await pending, false)

  const stale = confirmAction(request)
  await Promise.resolve()
  document.activeElement.isConnected = false
  answer(true)
  assert.equal(await stale, false)
  dispose()
})

test('draft dialogs retain binary provider semantics and release the provider on unmount', async t => {
  const { router } = browser(t)
  let signal: AbortSignal | undefined
  const owner = new AbortController()
  const dispose = installFeedback(router, text => text, {
    confirm: (_, cancellation) => {
      signal = cancellation
      return new Promise<boolean>(() => {})
    },
  })
  const pending = confirmDraftAction(request, 'Save and leave', owner.signal)
  await Promise.resolve()
  owner.abort()
  assert.equal(signal?.aborted, true)
  assert.equal(await pending, false)
  dispose()
  const invalid = installFeedback(router, text => text, { confirm: () => 'save' as unknown as true })
  assert.equal(await confirmDraftAction(request, 'Save and leave'), false)
  assert.equal(await confirmAction(request), false)
  invalid()
  const disabled = installFeedback(router, text => text, { confirm: false })
  assert.equal(await confirmDraftAction(request, 'Save and leave'), false)
  disabled()
})

test('a read command shows progress and cannot refresh a new subscription after detach', async t => {
  const { router, nodes } = browser(t)
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const dispose = installFeedback(router, text => text, { notify: false })
  const progress = nodes.find(node => node.className === 'flint-request-progress')!
  const operations = createOperations({ url: '/admin/operations', active: 0, unread: 1 })
  const detach = operations.subscribe(() => {})
  const pending = Promise.withResolvers<Response>()
  const calls = t.mock.method(globalThis, 'fetch', () => pending.promise)
  const read = operations.markRead({
    id: 'one', kind: 'export', status: 'ready', resource: 'orders', format: 'csv', processed: 1,
    rows: 1, skipped: 0, attempt: 1, createdAt: '2026-12-13T12:00:00Z', unread: true, readUrl: '/admin/operations/one/read',
  })
  t.mock.timers.tick(250)
  assert.equal(progress.hidden, false)
  detach()
  const stop = operations.subscribe(() => {})
  pending.resolve(Response.json({}))
  await read
  stop()
  dispose()
  assert.equal(progress.hidden, true)
  assert.equal(calls.mock.callCount(), 1)
})

test('one delayed progress bar tracks overlapping Inertia and JSON requests', t => {
  const { router, nodes, events } = browser(t)
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const dispose = installFeedback(router, text => text, { notify: false })
  const progress = nodes.find(node => node.className === 'flint-request-progress')!
  const fast = beginProgress()
  fast()
  t.mock.timers.tick(250)
  assert.equal(progress.hidden, true)

  const visit = { detail: { visit: { id: 'slow', showProgress: true, prefetch: false } } }
  events.get('start')?.(visit)
  const endJSON = beginProgress()
  t.mock.timers.tick(249)
  assert.equal(progress.hidden, true)
  t.mock.timers.tick(1)
  assert.equal(progress.hidden, false)
  events.get('finish')?.(visit)
  assert.equal(progress.hidden, false)
  endJSON()
  endJSON()
  assert.equal(progress.hidden, true)
  dispose()
})

test('a pending host confirmation retires when the same button switches records', async t => {
  const { router, document } = browser(t)
  let approval = Promise.withResolvers<boolean>()
  const dispose = installFeedback(router, text => text, { confirm: () => approval.promise, notify: false })
  const button = createActionButton()
  t.after(button.subscribe(() => {}))
  const collectionUrl = '/admin/categories'
  const action = {
    action: { key: 'approve', label: 'Approve', danger: true }, collectionUrl,
    rows: ['1', '2'].map(id => ({ id, revision: '1', url: collectionUrl + '/' + id + '/actions/approve' })),
  }
  const props = { action, recordId: '1', onRefresh: async () => action }
  const trigger = document.activeElement as HTMLElement
  const writes = t.mock.method(globalThis, 'fetch', async () => Response.json({ location: collectionUrl }))
  try {
    const first = button.begin(props, trigger)
    button.sync({ ...props, recordId: '2' })
    button.sync(props)
    approval.resolve(true)
    await first
    assert.equal(writes.mock.callCount(), 0)
    assert.equal(button.getState().busy, false)

    approval = Promise.withResolvers<boolean>()
    const next = button.begin(props, trigger)
    button.sync({ ...props, action: structuredClone(action) })
    approval.resolve(true)
    await next
    assert.equal(writes.mock.callCount(), 1)
  } finally {
    dispose()
  }
})

test('a disabled or rejecting confirmation provider vetoes single and bulk actions without fields in both clients', async t => {
  const { router, document } = browser(t)
  const trigger = document.activeElement as HTMLElement
  const writes = t.mock.method(globalThis, 'fetch', async () => assert.fail('Unexpected POST'))
  const descriptor = {
    action: { key: 'approve', label: 'Approve', danger: true },
    collectionUrl: '/admin/categories', bulkUrl: '/admin/categories/bulk-actions/approve',
    rows: [{ id: '1', revision: '2', url: '/admin/categories/1/actions/approve' }],
  }
  const row = { id: '1', revision: '2', values: {}, recordActions: [{ key: 'approve', url: descriptor.rows[0].url }] }
  const list = createListActions({} as Parameters<typeof createListActions>[0])
  const button = createActionButton()
  t.after(list.subscribe(() => {}))
  t.after(button.subscribe(() => {}))
  const calls: string[] = []
  const refuse = (request: { confirmLabel: string }) => { calls.push(request.confirmLabel); return false }
  for (const confirm of [false, refuse] as const) {
    const dispose = installFeedback(router, text => text, { confirm, notify: false })
    for (const bulk of [false, true]) {
      const [control] = recordActionControls([{ ...descriptor.action, bulkUrl: descriptor.bulkUrl }], bulk ? [row] : row, 'en')
      await list.beginAction({} as ListProps, control, trigger)
      assert.equal(list.getState().actionForm, undefined)
      const props = { action: descriptor, onRefresh: async () => assert.fail(),
        ...(bulk ? { selectedIds: ['1'] } : { recordId: '1' }) }
      await button.begin(props, trigger)
      assert.equal(button.getState().draft, undefined)
      await button.submit(props)
    }
    dispose()
  }
  assert.deepEqual(calls, ['Approve', 'Approve', 'Approve 1', 'Approve 1'])
  assert.equal(writes.mock.callCount(), 0)
})
