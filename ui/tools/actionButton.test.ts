import { currentLocale, ensureLocale } from '../src/shared/locale.ts'
import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'

import {
  actionButtonView, createActionButton, type ActionDescriptor, type RecordActionButtonProps,
} from '../src/shared/actionButton.ts'
import { createChoicePicker, initialChoicePicker, pickerView } from '../src/shared/choiceSearch.ts'
import { actionFields, actionFormBlocked, actionPayload, actionSummary, changeActionValue, newActionDraft, reviewActionDraft } from '../src/shared/recordActions.ts'

const collectionUrl = '/admin/tickets'
const bulkUrl = collectionUrl + '/bulk-actions/move'
const grant = (id: string, revision = '1') => ({ id, revision, url: collectionUrl + '/' + id + '/actions/move' })
const locked = { ...grant('4'), disabled: 'Closed.', disabledLabels: { ru: 'Закрыто.' } }
const descriptor: ActionDescriptor = {
  collectionUrl, bulkUrl,
  action: {
    key: 'move', label: 'Move', labels: { ru: 'Перенести' }, confirm: 'Move tickets?', bulk: true,
    form: {
      fields: [{ key: 'queue', label: 'Queue', kind: 'select', required: true,
        nullable: false, read: true, filter: false, create: true, update: false }],
      choices: { queue: [{ label: 'Support', value: 'support' }, { label: 'Billing', value: 'billing' }] },
    },
  },
  rows: [grant('1'), grant('2'), grant('3'), locked],
}
const selectedIds = ['3', '2', '1', '4', '5']
const action = { action: descriptor, selectedIds }
const trigger = {} as HTMLElement

function setup(t: TestContext, ...responses: (Response | Promise<Response> | Error)[]) {
  const location = { href: 'https://app.test/admin/desk?page=2' }
  const globals = { document: { querySelector: () => null }, window: { location } }
  for (const [name, value] of Object.entries(globals)) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, name)
    Object.defineProperty(globalThis, name, { configurable: true, value })
    t.after(() => {
      if (previous) Object.defineProperty(globalThis, name, previous)
      else Reflect.deleteProperty(globalThis, name)
    })
  }
  const requests: { url: string, body: unknown }[] = []
  const signals: (AbortSignal | null | undefined)[] = []
  const send = t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    signals.push(init.signal)
    requests.push({ url, body: JSON.parse(String(init.body)) })
    const result = responses.shift()
    if (result instanceof Error) throw result
    return result
  })
  const button = createActionButton()
  const unsubscribe = button.subscribe(() => {})
  t.after(unsubscribe)
  return { button, unsubscribe, requests, location, signals, send }
}

await ensureLocale('ru')

test('public controls only use server grants, preserve the selection order and omit protected reasons', () => {
  const control = actionButtonView(action, 'ru')!.control!
  assert.equal(control.label, 'Перенести 3 из 5')
  assert.equal(control.url, bulkUrl)
  assert.deepEqual(control.records.map(row => row.id), ['3', '2', '1'])
  assert.deepEqual(control.skipped, [{ id: '4', reason: 'Закрыто.' }, {}])
  assert.equal(actionSummary(newActionDraft(control)).hidden, 1)
  assert.equal(actionButtonView({ ...action, selectedIds: ['4'] }, 'en')?.control?.disabled, 'Closed.')
  assert.equal(actionButtonView({ action: descriptor, recordId: '5' }, 'en'), undefined)
  assert.equal(actionButtonView({ ...action, action: null }, 'en'), undefined)
  assert.equal(actionButtonView({ ...action, recordId: '1' }, 'en'), undefined)
  assert.equal(actionButtonView({ ...action, action: { ...descriptor, bulkUrl: undefined } }, 'en'), undefined)
  for (const ids of [[], ['1', '1'], Array.from({ length: 101 }, (_, i) => String(i))]) {
    assert.equal(actionButtonView({ ...action, selectedIds: ids }, 'en'), undefined)
  }
  const all = Array.from({ length: 100 }, (_, i) => grant(String(i + 1)))
  const many = actionButtonView({ action: { ...descriptor, rows: all }, selectedIds: all.map(item => item.id) }, 'en')
  assert.equal(actionSummary(newActionDraft(many!.control!)).remaining.length, 94)
})

test('a one-item bulk confirmation still sends records, a single action without a form sends no values', () => {
  const plain = { ...descriptor, action: { ...descriptor.action, form: undefined } }
  const single = actionButtonView({ action: plain, recordId: '1' }, 'en')!.control!
  const bulk = actionButtonView({ action: plain, selectedIds: ['1'] }, 'en')!.control!
  assert.equal(single.url, grant('1').url)
  assert.deepEqual(actionPayload(single, newActionDraft(single)), { revision: '1', confirmed: true })
  assert.equal(bulk.url, bulkUrl)
  assert.deepEqual(actionPayload(bulk, newActionDraft(bulk)), { records: [{ id: '1', revision: '1' }], confirmed: true })
})

test('409 retains input, drops inaccessible records and never admits newly eligible IDs or retries by itself', async t => {
  const { button, requests } = setup(t, Response.json({}, { status: 409 }), Response.json({ location: collectionUrl }))
  const next = { ...descriptor, rows: [grant('1', '3'), grant('3'), grant('4'), grant('5'), grant('6')] }
  const events: string[] = []
  const props: RecordActionButtonProps = { ...action, onRefresh: async reason => { events.push(reason); return next } }
  button.begin(props, trigger)
  button.change('queue', 'billing')
  props.selectedIds = ['4', '6']
  await Promise.all([button.submit(props), button.submit(props)])
  const draft = button.getState().draft!
  assert.equal(draft.previousCount, 3)
  assert.deepEqual(draft.control.records, [{ id: '3', revision: '1' }, { id: '1', revision: '3' }])
  assert.deepEqual(draft.values, { queue: 'billing' })
  assert.deepEqual(requests, [{ url: 'https://app.test' + bulkUrl, body: {
    confirmed: true, records: ['3', '2', '1'].map(id => ({ id, revision: '1' })), values: draft.values,
  } }])
  assert.deepEqual(events, ['conflict'])
  await button.submit({ ...props, action: next })
  assert.deepEqual(requests[1].body, { confirmed: true, records: draft.control.records, values: draft.values })
  assert.deepEqual(events, ['conflict', 'success'])
  assert.equal(button.getState().draft, undefined)
})

test('single action validation retains input and reports the server error on the matching field', async t => {
  const { button, requests } = setup(t, Response.json({ errors: { queue: 'Invalid queue.' } }, { status: 422 }))
  const props = { action: descriptor, recordId: '2', onRefresh: async () => assert.fail() }
  button.begin(props, trigger)
  button.change('queue', 'support')
  await button.submit(props)
  assert.deepEqual(requests[0].body, { confirmed: true, revision: '1', values: { queue: 'support' } })
  assert.equal(requests[0].url, 'https://app.test' + grant('2').url)
  const draft = button.getState().draft!
  assert.equal(draft.validation, 1)
  assert.equal(draft.values.queue, 'support')
  assert.equal(actionFields(draft, 'en')[0].error, 'Invalid queue.')
  button.change('queue', 'billing')
  assert.equal(actionFields(button.getState().draft!, 'en')[0].error, undefined)
  button.cancel()
  assert.equal(button.getState().draft, undefined)
})

for (const status of [400, 429]) {
  test(`${status} shows the server message unless the action supplies a notification`, async t => {
    const router = { reload() {} }
    const fallback = { type: 'error', title: 'Error', message: 'Generic action failure.' } as const
    currentLocale.initialize(router, {
      locale: 'en', localeRevision: '1', feedbackMessages: { 'The operation could not be completed.': fallback },
    })
    t.after(() => currentLocale.initialize(router, { locale: 'en' }))
    const message = 'Queue temporarily unavailable.'
    const notification = { type: 'error', title: 'Move failed', message: 'Choose a different queue.' }
    const { button, requests } = setup(t,
      Response.json({ message }, { status }),
      Response.json({ message, notification }, { status }),
      Response.json({}, { status }),
    )
    const props = { action: descriptor, recordId: '2', onRefresh: async () => assert.fail() }
    button.begin(props, trigger)
    button.change('queue', 'support')
    await button.submit(props)
    assert.equal(button.getState().draft?.message, message)
    await button.submit(props)
    assert.equal(button.getState().draft?.message, notification.message)
    await button.submit(props)
    assert.equal(button.getState().draft?.message, fallback.message)
    assert.equal(requests.length, 3)
  })
}

test('a single-record confirmation cannot submit the previous record after the button is reused', async t => {
  const { button, requests } = setup(t, Response.json({ location: collectionUrl }))
  const plain = { ...descriptor, action: { ...descriptor.action, form: undefined } }
  const props = { action: plain, recordId: '1', onRefresh: async () => plain }
  const next = { ...props, recordId: '2' }
  await button.begin(props, trigger)
  await button.submit(next)
  assert.deepEqual(requests, [])
  assert.equal(button.getState().draft, undefined)
  await button.begin(next, trigger)
  await button.submit(next)
  assert.deepEqual(requests, [{ url: 'https://app.test' + grant('2').url, body: { revision: '1', confirmed: true } }])
})

test('a static single-record form survives equivalent refreshes but retires with its target or grant', async t => {
  const { button, requests } = setup(t)
  const props = { action: descriptor, recordId: '1', onRefresh: async () => assert.fail() }
  for (const next of [
    { ...props, recordId: '2' },
    { ...props, action: { ...descriptor, rows: [grant('2')] } },
    { ...props, action: { ...descriptor, rows: [{ ...grant('1'), disabled: 'Closed.' }] } },
    { ...props, action: { ...descriptor, rows: [grant('1', '2')] } },
  ]) {
    await button.begin(props, trigger)
    button.change('queue', 'billing')
    button.sync({ ...props, action: structuredClone(descriptor) })
    assert.equal(button.getState().draft?.values.queue, 'billing')
    button.sync(next)
    assert.equal(button.getState().draft, undefined)
    await button.submit(next)
  }
  assert.deepEqual(requests, [])
})

test('a static single-record form reopens on the reviewed revision after a conflict', async t => {
  const { button, requests } = setup(t, Response.json({}, { status: 409 }), Response.json({ location: collectionUrl }))
  const fresh = { ...descriptor, rows: [grant('1', '2')] }
  const props = { action: descriptor, recordId: '1', onRefresh: async () => fresh }
  await button.begin(props, trigger)
  button.change('queue', 'billing')
  await button.submit(props)
  assert.equal(requests.length, 1)
  const reviewed = { ...props, action: fresh }
  button.sync(reviewed)
  assert.equal(button.getState().draft?.values.queue, 'billing')
  await button.submit(reviewed)
  assert.deepEqual(requests[1].body, { revision: '2', confirmed: true, values: { queue: 'billing' } })
})

for (const status of [403, 404]) test(status + ' discards the unavailable action even when a refresh fails', async t => {
  const { button, requests } = setup(t, Response.json({}, { status }))
  const props: RecordActionButtonProps = { ...action, action: { ...descriptor }, onRefresh: async () => { throw new Error() } }
  button.begin(props, trigger)
  await button.submit(props)
  assert.equal(button.getState().retry?.reason, 'denied')
  button.begin(props, trigger)
  assert.equal(button.getState().draft, undefined)
  await button.submit(props)
  await button.refresh({ ...props, onRefresh: async () => null })
  assert.equal(button.getState().retry, undefined)
  assert.equal(button.getState().busy, false)
  assert.equal(requests.length, 1)
})

test('a stale descriptor only offers a read and does not replace the observed version', async t => {
  const { button, requests } = setup(t)
  const stale = { ...descriptor, rows: [{ id: '1', revision: '1', stale: true }, grant('2')] }
  const events: string[] = []
  const props: RecordActionButtonProps = {
    ...action, action: stale, onRefresh: async reason => { events.push(reason); return descriptor },
  }
  assert.equal(actionButtonView(props, 'en')?.stale, true)
  button.begin(props, trigger)
  await button.submit(props)
  await button.refresh(props)
  assert.deepEqual(requests, [])
  assert.deepEqual(events, ['stale'])
})

test('a failed refresh after success only retries the read', async t => {
  const { button, requests } = setup(t, Response.json({ location: collectionUrl }))
  const events: string[] = []
  const props: RecordActionButtonProps = { ...action, onRefresh: async reason => {
    events.push(reason)
    if (events.length === 1) throw new Error()
    return descriptor
  } }
  button.begin(props, trigger)
  await button.submit(props)
  assert.equal(button.getState().retry?.reason, 'success')
  assert.equal(button.getState().draft, undefined)
  button.begin(props, trigger)
  await button.submit(props)
  await Promise.all([button.refresh(props), button.refresh(props)])
  assert.deepEqual(events, ['success', 'success'])
  assert.equal(requests.length, 1)
})

test('a failed conflict refresh preserves the draft until a successful read', async t => {
  const { button, requests } = setup(t, Response.json({}, { status: 409 }))
  const props = { ...action, onRefresh: async () => { throw new Error() } }
  button.begin(props, trigger)
  button.change('queue', 'support')
  await button.submit(props)
  assert.equal(button.getState().retry?.reason, 'conflict')
  await button.refresh({ ...props, onRefresh: async () => descriptor })
  assert.equal(button.getState().draft?.values.queue, 'support')
  assert.equal(button.getState().draft?.previousCount, 3)
  assert.equal(requests.length, 1)
})

test('a refused action keeps the editable draft, reports the reason and releases its rows without a read', async t => {
  const { button, send } = setup(t, Response.json({ location: collectionUrl }))
  const manifest = { content: JSON.stringify({ independent: true, routes: [['', 'POST', bulkUrl, '']] }) }
  Object.assign(document, { head: { querySelector: () => manifest } })
  const onRefresh = t.mock.fn(async () => descriptor)
  const props = { ...action, onRefresh }
  button.begin(props, trigger)
  button.change('queue', 'billing')
  const pending = button.submit(props)
  assert.equal(button.getState().pending.length, 1)
  await pending
  const state = button.getState()
  assert.equal(send.mock.callCount(), 0)
  assert.equal(onRefresh.mock.callCount(), 0)
  assert.equal(state.busy, false)
  assert.deepEqual(state.pending, [])
  assert.equal(state.retry, undefined)
  assert.equal(state.draft?.message, 'Route scope is ambiguous or denied for panelFetch')
  assert.equal(state.draft?.values.queue, 'billing')
  manifest.content = JSON.stringify({ independent: true, routes: [['panel', 'POST', bulkUrl, '']] })
  await button.submit(props)
  assert.equal(send.mock.callCount(), 1)
  assert.equal(onRefresh.mock.callCount(), 1)
  assert.equal(button.getState().draft, undefined)
})

test('only a successful read releases an unknown action after a failed refresh', async t => {
  const { button, requests } = setup(t, new TypeError('Failed to fetch'))
  const reads: string[] = []
  const fresh = Promise.withResolvers<ActionDescriptor>()
  const props: RecordActionButtonProps = { ...action, onRefresh: async reason => {
    reads.push(reason)
    if (reads.length === 1) throw new Error('offline')
    return fresh.promise
  } }
  button.begin(props, trigger)
  await button.submit(props)
  const claim = button.getState().pending[0]
  assert.ok(claim)
  await button.refresh(props)
  assert.equal(button.getState().retry?.reason, 'unknown')
  assert.equal(button.getState().pending[0], claim)
  assert.equal(actionButtonView(action, 'en', button.getState().pending)?.control?.disabled, 'Refresh the list before continuing.')
  button.begin(props, trigger)
  await button.submit(props)
  const reading = button.refresh(props)
  assert.equal(button.getState().pending[0], claim)
  fresh.resolve(descriptor)
  await reading
  assert.deepEqual(reads, ['unknown', 'unknown'])
  assert.equal(requests.length, 1)
  assert.equal(button.getState().retry, undefined)
  assert.deepEqual(button.getState().pending, [])
  button.begin(props, trigger)
  assert.ok(button.getState().draft)
})

test('an uncertain write blocks another mutation until the current state has been checked', async t => {
  const { button, requests } = setup(t, new Error(), Response.json({}), Response.json({}, { status: 500 }))
  const events: string[] = []
  const props: RecordActionButtonProps = { ...action, onRefresh: async reason => { events.push(reason); return null } }
  for (let count = 1; count <= 3; count++) {
    button.begin(props, trigger)
    await button.submit(props)
    assert.equal(button.getState().retry?.reason, 'unknown')
    button.begin(props, trigger)
    await button.submit(props)
    assert.equal(requests.length, count)
    await button.refresh(props)
  }
  assert.deepEqual(events, ['unknown', 'unknown', 'unknown'])
})

test('an unmounted control ignores late responses', async t => {
  const { button, unsubscribe } = setup(t, Response.json({ location: collectionUrl }))
  const events: string[] = []
  const props: RecordActionButtonProps = { ...action, onRefresh: async reason => { events.push(reason); return null } }
  button.begin(props, trigger)
  const pending = button.submit(props)
  unsubscribe()
  await pending
  assert.deepEqual(events, [])
})

test('a cleared select does not recover its initial value during repeated conflict checks', async t => {
  const { button, requests } = setup(t, Response.json({}, { status: 409 }), Response.json({ location: collectionUrl }))
  const form = { ...descriptor.action.form!, initialValues: { queue: 'support' } }
  const current = { ...descriptor, action: { ...descriptor.action, form } }
  const props = { action: current, recordId: '1', onRefresh: async () => ({
    ...current, rows: [{ id: '1', revision: '2', stale: true }],
  }) }
  button.begin(props, trigger)
  assert.equal(button.getState().draft?.values.queue, 'support')
  button.change('queue', null)
  await button.submit(props)
  assert.equal(button.getState().retry?.reason, 'conflict')
  assert.equal(requests.length, 1)
  const fresh = { ...current, rows: [grant('1', '3')] }
  const refreshed = { ...props, action: fresh, onRefresh: async () => fresh }
  await button.refresh(refreshed)
  assert.deepEqual(button.getState().draft?.values, {})
  await button.submit(refreshed)
  assert.deepEqual(requests[1].body, { confirmed: true, revision: '3', values: {} })
})

for (const bulk of [true, false]) test((bulk ? 'bulk' : 'single') + ' failures block overlapping buttons until a read', async t => {
  const { button, requests } = setup(t, new Error())
  const adjacent = createActionButton()
  t.after(adjacent.subscribe(() => {}))
  const unrelated = { action: descriptor, recordId: '3' }
  const singleTarget = { action: descriptor, recordId: '1', onRefresh: async () => descriptor }
  const bulkTarget = { ...action, selectedIds: ['1', '2'], onRefresh: async () => descriptor }
  const [source, target] = bulk ? [bulkTarget, singleTarget] : [singleTarget, bulkTarget]
  button.begin(source, trigger)
  await button.submit(source)
  assert.equal(button.getState().retry?.reason, 'unknown')
  const pending = adjacent.getState().pending
  assert.equal(actionButtonView(unrelated, 'en', pending)?.control?.disabled, undefined)
  assert.equal(actionButtonView(target, 'en', pending)?.control?.disabled, 'Refresh the list before continuing.')
  adjacent.begin(target, trigger)
  await adjacent.submit(target)
  assert.equal(adjacent.getState().draft, undefined)
  assert.equal(requests.length, 1)
  await button.refresh(source)
  assert.equal(adjacent.getState().pending.length, 0)
  adjacent.begin(target, trigger)
  assert.ok(adjacent.getState().draft)
})

for (const [label, response] of [
  ['403', Response.json({}, { status: 403 })],
  ['404', Response.json({}, { status: 404 })],
  ['401', Response.json({}, { status: 401 })],
  ['419', Response.json({}, { status: 419 })],
  ['403 CSRF mismatch', Response.json({}, { status: 403, headers: { 'X-CSRF-Error': 'token-mismatch' } })],
  ['403 with malformed JSON', new Response('{bad', { status: 403, headers: { 'Content-Type': 'application/json' } })],
] as const) test(label + ' retires only the rejected grants on the old page', async t => {
  const { button, requests } = setup(t, response)
  const old = { ...descriptor }
  const reads: string[] = []
  const props: RecordActionButtonProps = { action: old, recordId: '1', onRefresh: async reason => {
    reads.push(reason)
    return old
  } }
  button.begin(props, trigger)
  await button.submit(props)
  assert.deepEqual(reads, ['denied'])
  assert.equal(button.getState().retry, undefined)
  assert.equal(button.getState().message, undefined)
  assert.equal(actionButtonView({ ...action, action: old }, 'en')?.stale, true)
  assert.equal(actionButtonView({ action: old, recordId: '2' }, 'en')?.control?.disabled, undefined)
  button.cancel()
  button.begin(props, trigger)
  await button.submit(props)
  assert.equal(requests.length, 1)
  assert.equal(actionButtonView(action, 'en')?.control?.records.length, 3)
})

test('a refused destination does not prevent a new form for an authorized row after a successful read', async t => {
  const { button, requests } = setup(t, Response.json({}, { status: 403 }), Response.json({ location: collectionUrl }))
  const fresh = { ...descriptor, rows: [grant('1')] }
  const props = { action: { ...descriptor }, recordId: '1', onRefresh: async () => fresh }
  button.begin(props, trigger)
  button.change('queue', 'billing')
  await button.submit(props)
  assert.equal(button.getState().retry, undefined)
  assert.equal(button.getState().draft, undefined)
  assert.equal(button.getState().pending.length, 0)
  const current = { ...props, action: fresh }
  await button.submit(current)
  assert.equal(requests.length, 1)
  button.begin(current, trigger)
  assert.deepEqual(button.getState().draft?.values, {})
  button.change('queue', 'support')
  await button.submit(current)
  assert.equal(requests.length, 2)
  assert.deepEqual(requests[1].body, { confirmed: true, revision: '1', values: { queue: 'support' } })
})

test('password input is fresh on open and after a changed selection', () => {
  const control = actionButtonView(action, 'en')!.control!
  control.action = { ...control.action, form: {
    fields: [{ key: 'secret', label: 'New password', kind: 'password', required: true,
      nullable: false, read: false, filter: false, create: true, update: false }],
    initialValues: { secret: 'stale' },
  } }
  const draft = newActionDraft(control)
  assert.deepEqual(draft.values, {})
  const changed = changeActionValue(draft, 'secret', 'fresh')
  assert.deepEqual(actionPayload(control, changed).values, { secret: 'fresh' })
  const review = reviewActionDraft(changed, { ...control, records: control.records.slice(1) })
  assert.deepEqual(review?.values, {})
})

const resolveUrl = collectionUrl + '/action-forms/move'
const queue = descriptor.action.form!.fields[0]
const dynamic: ActionDescriptor = {
  collectionUrl, rows: [grant('1'), grant('2')],
  action: { key: 'move', label: 'Move', form: {
    resolveUrl, dependencies: ['department', 'count', 'flag', 'hidden', 'password', 'file', 'tags'], choiceFields: ['queue', 'tags'],
    fields: [queue, ...Object.entries({
      department: 'text', count: 'integer', flag: 'boolean', hidden: 'text', note: 'text',
      password: 'password', file: 'action_file', tags: 'multiselect',
    }).map(([key, kind]) => ({ ...queue, key, kind, required: false }))],
    initialValues: { department: '', count: 0, hidden: 'excluded', file: { name: 'file.txt' } },
    rules: { hidden: { visibleWhen: { field: 'flag', equals: 'true' } } },
  } },
}
const target = { action: dynamic, recordId: '1', onRefresh: async () => dynamic }
const choices = { queue: [{ value: 'private', label: 'Previously visible' }], tags: [{ value: 'a', label: 'A' }] }
const opening = { choices, values: { queue: 'private', note: 'Default', tags: ['a'] } }
const initial = { flag: false, department: '', count: 0 }
const settled = () => new Promise(resolve => setImmediate(resolve))

test('a search action shows the prefilled ID, prefers picked labels and can clear an optional non-nullable select', async t => {
  const form = {
    resolveUrl, choiceSearch: ['queue'], choicesUrl: collectionUrl + '/actions/move/choices', authorizeTargets: true,
    fields: [{ ...queue, required: false }, { ...queue, key: 'show', kind: 'boolean' as const, required: false }],
    initialValues: { show: true }, rules: { queue: { visibleWhen: { field: 'show', equals: 'true' } } },
  }
  const props = { ...target, action: { ...dynamic, action: { ...dynamic.action, form } } }
  const { button, requests } = setup(t, Response.json({ values: { queue: 'billing' } }), Response.json({ location: collectionUrl }))
  await button.begin(props, trigger)
  await settled()

  const fields = () => actionFields(button.getState().draft!, 'en')
  function mount() {
    let state = initialChoicePicker()
    const picker = createChoicePicker(next => { state = next })
    async function view() {
      const { field, choices, searchUrl, value, searchPicker } = fields()[0]
      assert.equal(searchUrl, form.choicesUrl + '?field=queue&id=1')
      assert.ok(typeof value === 'string' || value == null)
      picker.sync(value, choices, searchPicker?.resolve, searchUrl)
      await settled()
      return pickerView(state, { id: field.key, source: searchUrl, choices, required: field.required, ...searchPicker }, value, 'en')
    }
    return { picker, view }
  }
  const { picker, view } = mount()
  const opened = await view()
  assert.equal(opened.label, 'billing')
  assert.deepEqual(opened.options.map(item => item.value), [''])
  const result = { value: '007', label: 'Customer support' }
  picker.select(result)
  button.change('queue', opened.add(result))
  assert.equal((await view()).label, result.label)
  button.change('show', false)
  assert.equal(fields().some(item => item.field.key === 'queue'), false)
  picker.dispose()
  button.change('show', true)
  const reopened = await mount().view()
  assert.equal(reopened.label, result.value)
  assert.deepEqual(reopened.options, [{ value: '', label: 'No selection' }])
  button.change('queue', reopened.add(reopened.options[0]))
  await button.submit(props)
  assert.equal(requests.length, 2)
  assert.deepEqual(requests[1].body, { revision: '1', values: { show: true } })
})

test('editing a dependency during opening keeps untouched defaults and sends the latest input', async t => {
  const first = Promise.withResolvers<Response>()
  const changed = Promise.withResolvers<Response>()
  const { button, requests } = setup(t, first.promise, changed.promise, Response.json({ location: collectionUrl }))
  await button.begin(target, trigger)
  button.change('department', 'one')
  button.change('department', 'two')
  button.change('note', 'Operator')
  assert.equal(button.getState().draft?.values.department, 'two')
  first.resolve(Response.json({ ...opening, values: { ...opening.values, department: 'original' } }))
  await settled()
  await button.submit(target)
  assert.equal(requests.length, 2)
  assert.deepEqual(requests[1].body, { id: '1', revision: '1', changed: 'department',
    values: { ...initial, department: 'two', queue: 'private', tags: ['a'] } })
  changed.resolve(Response.json({ choices }))
  await settled()
  await button.submit(target)
  assert.deepEqual(requests[2].body, { revision: '1', values: {
    ...initial, department: 'two', queue: 'private', note: 'Operator', tags: ['a'], file: { name: 'file.txt' },
  } })
})

for (const retry of [false, true]) test('different dependencies preserve clears and later edits' + (retry ? ' across retry' : ''), async t => {
  const first = Promise.withResolvers<Response>()
  const reset = { choices, clear: ['queue', 'count'] }
  const { button, requests } = setup(t, Response.json(opening), first.promise,
    ...(retry ? [Response.json(reset)] : []), Response.json({ choices, clear: ['note'] }))
  await button.begin(target, trigger)
  await settled()
  button.change('department', 'new')
  button.change('count', 1)
  button.change('count', 2)
  button.change('note', 'Keep')
  first.resolve(retry ? new Response(null, { status: 500 }) : Response.json(reset))
  await settled()
  if (retry) {
    const failed = button.getState().draft!
    assert.equal(actionFormBlocked(failed), true)
    failed.resolution!.retry!()
    await settled()
  }
  assert.deepEqual(requests.slice(1).map(request => (request.body as { changed: string }).changed),
    retry ? ['department', 'department', 'count'] : ['department', 'count'])
  assert.deepEqual(requests.at(-1)?.body, { id: '1', revision: '1', changed: 'count',
    values: { ...initial, department: 'new', count: 2, queue: null, tags: ['a'] } })
  const draft = button.getState().draft!
  assert.equal(actionFormBlocked(draft), false)
  assert.equal(draft.values.note, 'Keep')
  assert.equal(Object.hasOwn(draft.values, 'queue'), false)
})

test('a dependency edited during a rejected read retries the failed event before its own', async t => {
  const first = Promise.withResolvers<Response>()
  const { button, requests } = setup(t, Response.json(opening), first.promise,
    Response.json({ choices, clear: ['tags'] }), Response.json({ choices }))
  await button.begin(target, trigger)
  await settled()
  button.change('department', 'new')
  button.change('count', 2)
  first.resolve(Response.json({ clear: ['queue'], errors: { count: 'Invalid.' } }, { status: 422 }))
  await settled()
  assert.deepEqual(requests.slice(1).map(request => (request.body as { changed: string }).changed),
    ['department', 'department', 'count'])
  assert.equal(actionFormBlocked(button.getState().draft!), false)
  assert.equal(button.getState().draft?.values.queue, 'private')
  assert.deepEqual(button.getState().draft?.values.tags, [])
})

test('a 422 on an already queued value waits for correction and preserves the earlier reset', async t => {
  const first = Promise.withResolvers<Response>()
  const { button, requests } = setup(t, first.promise,
    Response.json({ errors: { count: 'Integer required.' } }, { status: 422 }),
    Response.json({ choices, clear: ['queue'] }), Response.json({ choices }))
  await button.begin(target, trigger)
  button.change('department', 'new')
  button.change('count', '1.5')
  first.resolve(Response.json(opening))
  await settled()
  await button.submit(target)
  assert.equal(requests.length, 2)
  assert.equal(button.getState().draft?.resolution?.errors?.count, 'Integer required.')
  button.change('count', 2)
  await settled()
  const values = { ...initial, department: 'new', count: 2, queue: 'private', tags: ['a'] }
  assert.deepEqual(requests.slice(2).map(request => request.body), [
    { id: '1', revision: '1', changed: 'department', values },
    { id: '1', revision: '1', changed: 'count', values: { ...values, queue: null } },
  ])
  assert.equal(actionFormBlocked(button.getState().draft!), false)
  assert.equal(Object.hasOwn(button.getState().draft!.values, 'queue'), false)
})

test('replacing the active dependency still processes the other pending key first', async t => {
  const old = Promise.withResolvers<Response>()
  const { button, requests, signals } = setup(t, Response.json(opening), old.promise,
    Response.json({ choices, clear: ['department', 'tags'] }), Response.json({ choices }))
  await button.begin(target, trigger)
  await settled()
  button.change('department', 'obsolete')
  button.change('count', 2)
  button.change('department', 'latest')
  old.resolve(Response.json({ choices, clear: ['note'] }))
  await settled()
  assert.equal(signals[1]?.aborted, true)
  assert.deepEqual(requests.slice(2).map(request => request.body), [
    { id: '1', revision: '1', changed: 'count', values: { department: 'latest', count: 2, flag: false, queue: 'private', tags: ['a'] } },
    { id: '1', revision: '1', changed: 'department', values: { department: 'latest', count: 2, flag: false, queue: 'private', tags: [] } },
  ])
  assert.equal(button.getState().draft?.values.note, 'Default')
})

test('resolver reads a narrow projection, protects newer edits and never submits while reading', async t => {
  const request = Promise.withResolvers<Response>()
  const changed = Promise.withResolvers<Response>()
  const { button, requests, signals } = setup(t, request.promise, changed.promise,
    Response.json({ choices, clear: ['tags', 'queue'], values: { note: 'Late default' } }),
    Response.json({ choices }), Response.json({ location: collectionUrl }))
  await button.begin(target, trigger)
  button.change('note', 'Operator')
  button.change('password', 'keep out of reads')
  await button.submit(target)
  assert.deepEqual(requests, [{ url: 'https://app.test' + resolveUrl, body: { id: '1', revision: '1', values: initial } }])
  request.resolve(Response.json(opening))
  await settled()
  const draft = () => button.getState().draft!
  assert.equal(actionFormBlocked(draft()), false)
  assert.equal(draft().values.note, 'Operator')
  assert.equal(draft().values.queue, 'private')
  button.change('department', 'one')
  button.change('department', 'two')
  await settled()
  assert.equal(signals[1]?.aborted, true)
  assert.deepEqual(requests[2].body, { id: '1', revision: '1', changed: 'department',
    values: { ...initial, department: 'two', queue: 'private', tags: ['a'] } })
  changed.resolve(Response.json({ ...opening, errors: { queue: 'Outdated' } }))
  await settled()
  assert.equal(actionFormBlocked(draft()), false)
  assert.equal(draft().values.note, 'Operator')
  assert.equal(Object.hasOwn(draft().values, 'queue'), false)
  assert.deepEqual(draft().values.tags, [])
  button.change('tags', [])
  await settled()
  assert.deepEqual(requests[3].body, { id: '1', revision: '1', changed: 'tags',
    values: { ...initial, department: 'two', queue: null, tags: [] } })
  button.change('queue', 'private')
  await settled()
  assert.equal(requests.length, 4)
  await button.submit(target)
  assert.deepEqual(requests[4], { url: 'https://app.test' + grant('1').url, body: { revision: '1',
    values: { ...initial, department: 'two', note: 'Operator', queue: 'private', password: 'keep out of reads',
      file: { name: 'file.txt' }, tags: [] } } })
})

test('resolver clear reports null on the next read but omits non-nullable scalars on submit', async t => {
  const form = dynamic.action.form!
  const action = { ...dynamic, action: { ...dynamic.action, form: {
    ...form, dependencies: ['count', 'flag', 'department', 'note'],
    fields: form.fields.map(field => field.key === 'note' ? { ...field, nullable: true } : field),
    initialValues: { department: 'original', flag: true, note: 'Default', tags: ['a'], queue: 'private' },
  } } }
  const props = { ...target, action }
  const { button, requests } = setup(t, Response.json({ choices, clear: ['department', 'flag', 'note', 'tags'] }),
    Response.json({ choices }), Response.json({ location: collectionUrl }))
  await button.begin(props, trigger)
  await settled()
  button.change('count', 1)
  await settled()
  assert.deepEqual(requests[1].body, { id: '1', revision: '1', changed: 'count',
    values: { department: null, flag: null, note: null, tags: [], count: 1, queue: 'private' } })
  await button.submit(props)
  assert.deepEqual(requests[2].body, { revision: '1', values: { note: null, tags: [], count: 1, queue: 'private' } })
})

test('incomplete options fail closed, retry preserves edits, stale choices lose their old labels', async t => {
  const restricted = { ...choices, queue: [{ value: 'closed', label: 'Archive', disabled: true, reason: 'Read only' }] }
  const { button, requests } = setup(t, new Error('offline'), Response.json({ choices: { queue: [] } }),
    Response.json(opening), Response.json({ choices: restricted }), Response.json({ choices, errors: { queue: 'Check queue.' } }),
    Response.json({ choices }))
  await button.begin(target, trigger)
  await settled()
  const draft = () => button.getState().draft!
  const retry = draft().resolution!.retry!
  button.change('note', 'Edited')
  await button.submit(target)
  assert.equal(requests.length, 1)
  retry()
  await settled()
  assert.equal(actionFormBlocked(draft()), true)
  draft().resolution!.retry!()
  await settled()
  retry()
  assert.equal(requests.length, 3)
  assert.equal(draft().values.note, 'Edited')
  button.change('department', 'other')
  await settled()
  const field = actionFields(draft(), 'en')[0]
  assert.equal(field.value, 'private')
  assert.deepEqual(field.choices, [...restricted.queue, { value: 'private', label: 'Unavailable', disabled: true }])
  assert.equal(field.error, 'Select an available option.')
  await button.submit(target)
  assert.equal(requests.length, 4)
  button.change('queue', 'closed')
  assert.equal(actionFormBlocked(draft()), true)
  button.change('department', 'original')
  await settled()
  assert.equal(actionFields(draft(), 'en')[0].error, 'Check queue.')
  await button.submit(target)
  assert.equal(requests.length, 5)
  button.change('queue', 'private')
  assert.equal(actionFormBlocked(draft()), false)
  assert.equal(requests.length, 5)
})

test('closing or changing grant, revision or resolver cancels reads, even if the transport finishes late', async t => {
  const delayed = Promise.withResolvers<Response>()
  const { button, signals, unsubscribe } = setup(t, ...Array(5).fill(delayed.promise))
  for (const change of [
    () => button.cancel(),
    () => button.sync({ ...target, recordId: '2' }),
    () => button.sync({ ...target, action: { ...dynamic, rows: [grant('1', '2')] } }),
    () => button.sync({ ...target, action: { ...dynamic, action: { ...dynamic.action,
      form: { ...dynamic.action.form!, resolveUrl: resolveUrl + '-new' } } } }),
  ]) {
    await button.begin(target, trigger)
    assert.equal(button.getState().draft?.resolution?.pending, true)
    button.change('count', 2)
    change()
    assert.equal(button.getState().draft, undefined)
  }
  await button.begin(target, trigger)
  unsubscribe()
  delayed.resolve(Response.json(opening))
  await settled()
  assert.deepEqual(signals.map(signal => signal?.aborted), [true, true, true, true, true])
  assert.equal(button.getState().draft?.values.note, undefined)
})

for (const stage of ['write', 'refresh', 'retry', 'prop mutation', 'same row']) test('a conflict only reopens the current row during ' + stage, async t => {
  const write = Promise.withResolvers<Response>()
  const read = Promise.withResolvers<ActionDescriptor>()
  const { button, requests } = setup(t, Response.json(opening), write.promise, Response.json(opening))
  const fresh = { ...dynamic, rows: [grant('1', '2'), grant('2')] }
  const props = { ...target, onRefresh: () => read.promise }
  const next = { ...props, recordId: '2' }
  await button.begin(props, trigger)
  await settled()
  button.change('queue', 'private')
  const pending = button.submit(props)
  if (stage === 'write') button.sync(next)
  write.resolve(Response.json({}, { status: 409 }))
  await settled()
  if (stage === 'refresh') button.sync(next)
  if (stage === 'prop mutation') props.recordId = '2'
  if (stage === 'same row') button.sync({ ...props, action: fresh })
  if (stage === 'retry') {
    read.reject(new Error('offline'))
    await pending
    assert.equal(button.getState().retry?.reason, 'conflict')
    await button.refresh({ ...next, onRefresh: async () => fresh })
  } else {
    read.resolve(fresh)
    await pending
  }
  await settled()
  assert.equal(button.getState().pending.length, 0)
  assert.equal(requests.length, stage === 'same row' ? 3 : 2)
  if (stage === 'same row') {
    assert.equal(button.getState().draft?.control.row?.revision, '2')
    assert.deepEqual(requests[2].body, { id: '1', revision: '2', values: { ...initial, queue: 'private', tags: ['a'] } })
  } else assert.equal(button.getState().draft, undefined)
})

test('a write conflict rechecks the new revision without applying opening defaults or resubmitting', async t => {
  const { button, requests } = setup(t, Response.json(opening), Response.json({}, { status: 409 }), Response.json(opening))
  const fresh = { ...dynamic, rows: [grant('1', '2')] }
  await button.begin(target, trigger)
  await settled()
  button.change('note', 'Keep this')
  await button.submit({ ...target, onRefresh: async () => fresh })
  await settled()
  assert.equal(requests.length, 3)
  assert.deepEqual(requests[2].body, { id: '1', revision: '2', values: { ...initial, queue: 'private', tags: ['a'] } })
  assert.equal(button.getState().draft?.values.note, 'Keep this')
  assert.equal(button.getState().draft?.previousCount, 1)
})

for (const nullable of [false, true]) test(`an explicit clear survives conflict review with a new resolver and nullable=${nullable}`, async t => {
  const { button, requests } = setup(t, Response.json({}, { status: 409 }), Response.json({}), Response.json({ location: collectionUrl }))
  const field = { ...queue, required: false, nullable: !nullable }
  const form = { fields: [field], initialValues: { queue: 'support' } }
  const source = { ...dynamic, action: { ...dynamic.action, form } }
  const fresh = {
    ...source, rows: [grant('1', '2')],
    action: { ...source.action, form: { ...form, fields: [{ ...field, nullable }], resolveUrl, dependencies: ['queue'] } },
  }
  const props = { ...target, action: source }
  await button.begin(props, trigger)
  button.change('queue', null)
  await button.submit({ ...props, onRefresh: async () => fresh })
  await settled()
  assert.deepEqual(requests[0].body, { revision: '1', values: nullable ? {} : { queue: null } })
  assert.deepEqual(requests[1].body, { id: '1', revision: '2', values: { queue: null } })
  await button.submit({ ...props, action: fresh })
  assert.deepEqual(requests[2].body, { revision: '2', values: nullable ? { queue: null } : {} })
})

test('conflict review retains explicit user and resolver clears for reads only', async t => {
  const { button, requests } = setup(t, Response.json(opening), Response.json({ choices, clear: ['flag'] }),
    Response.json({}, { status: 409 }), Response.json(opening), Response.json({ location: collectionUrl }))
  const fresh = { ...dynamic, rows: [grant('1', '2')] }
  await button.begin(target, trigger)
  await settled()
  button.change('count', null)
  await settled()
  await button.submit({ ...target, onRefresh: async () => fresh })
  await settled()
  const written = { queue: 'private', department: '', note: 'Default', file: { name: 'file.txt' }, tags: ['a'] }
  assert.deepEqual(requests[2].body, { revision: '1', values: written })
  assert.deepEqual(requests[3].body, { id: '1', revision: '2', values: {
    queue: 'private', department: '', count: null, flag: null, tags: ['a'],
  } })
  await button.submit({ ...target, action: fresh })
  assert.deepEqual(requests[4].body, { revision: '2', values: written })
})

for (const mutate of [false, true]) test('a refreshed schema cannot expose old file data or incompatible clears' +
  (mutate ? ' when reused in place' : ''), async t => {
  const { button, requests } = setup(t, Response.json({}), Response.json({}, { status: 409 }), Response.json({}))
  const text = { ...queue, kind: 'text', required: false }
  const fields = [
    { ...text, key: 'file', kind: 'action_file' }, { ...text, key: 'metadata', actionFile: { maxBytes: 1024 } },
    { ...text, key: 'count', kind: 'integer' }, { ...text, key: 'note' }, { ...text, key: 'secret', kind: 'password' },
  ]
  const source = { ...dynamic, action: { ...dynamic.action, form: { resolveUrl, fields } } }
  const props = { ...target, action: source }
  const file = { name: 'draft.txt', contentType: 'text/plain', dataBase64: 'ZmlsZQ==' }
  await button.begin(props, trigger)
  await settled()
  button.change('file', file)
  button.change('metadata', file)
  button.change('count', null)
  button.change('note', 'Keep')
  button.change('secret', 'Private')
  await button.submit({ ...props, onRefresh: async () => {
    const form = { resolveUrl, fields: fields.map(({ key }) => ({ ...text, key })), dependencies: fields.map(f => f.key) }
    if (mutate) Object.assign(source.action.form, form)
    return { ...source, rows: [grant('1', '2')], action: { ...source.action, form } }
  } })
  await settled()
  assert.deepEqual(requests[1].body, { revision: '1', values: { file, metadata: file, note: 'Keep', secret: 'Private' } })
  assert.deepEqual(requests[2].body, { id: '1', revision: '2', values: { note: 'Keep' } })
  assert.deepEqual(button.getState().draft?.values, { note: 'Keep' })
})

for (const status of [403, 404, 409, 419]) test('form resolver ' + status + ' requires fresh grants without issuing a write', async t => {
  const { button, requests } = setup(t, Response.json(opening, { status }))
  await button.begin(target, trigger)
  await settled()
  assert.equal(button.getState().draft, undefined)
  assert.equal(button.getState().retry?.reason, status === 409 ? 'conflict' : 'denied')
  await button.submit(target)
  assert.equal(requests.length, 1)
})

test('late clears and validation cannot override fields edited during a dependency request', async t => {
  const request = Promise.withResolvers<Response>()
  const { button, requests } = setup(t, Response.json(opening), request.promise, Response.json({ choices }))
  await button.begin(target, trigger)
  await settled()
  button.change('department', 'changed')
  button.change('note', 'Newer')
  button.change('queue', null)
  request.resolve(Response.json({ choices, clear: ['note'], errors: { queue: 'No longer current' } }))
  await settled()
  const draft = button.getState().draft!
  assert.equal(draft.values.note, 'Newer')
  assert.equal(actionFormBlocked(draft), false)
  assert.equal(requests.length, 2)
  button.change('department', 'again')
  await settled()
  assert.deepEqual(requests[2].body, { id: '1', revision: '1', changed: 'department',
    values: { ...initial, department: 'again', queue: null, tags: ['a'] } })
})

test('422 displays field errors without applying partial values and recovers when the dependency is corrected', async t => {
  const { button, requests } = setup(t, Response.json({ ...opening, errors: { department: 'Invalid.' } }, { status: 422 }),
    Response.json({ choices }))
  await button.begin(target, trigger)
  await settled()
  const draft = button.getState().draft!
  assert.equal(actionFields(draft, 'en').find(item => item.field.key === 'department')?.error, 'Invalid.')
  assert.equal(draft.values.queue, undefined)
  await button.submit(target)
  assert.equal(requests.length, 1)
  button.change('department', 'valid')
  await settled()
  assert.equal(actionFormBlocked(button.getState().draft!), false)
  assert.equal(requests.length, 2)
})

for (const operation of ['change', 'retry', 'edit']) test('navigation retires a resolver before ' + operation, async t => {
  const first = operation === 'retry' ? new Error('offline') : Response.json(opening)
  const { button, requests, location } = setup(t, first, Response.json(opening))
  await button.begin(target, trigger)
  await settled()
  location.href = 'https://app.test/admin/other'
  if (operation === 'retry') button.getState().draft!.resolution!.retry!()
  else button.change(operation === 'change' ? 'department' : 'note', 'New page')
  await settled()
  assert.equal(requests.length, 1)
  assert.equal(button.getState().draft, undefined)
})

test('a late 422 reports errors only for inputs unchanged since the read started', async t => {
  const delayed = Promise.withResolvers<Response>()
  const { button, requests } = setup(t, Response.json(opening), delayed.promise, Response.json({ choices }))
  await button.begin(target, trigger)
  await settled()
  button.change('department', 'new')
  button.change('queue', null)
  delayed.resolve(Response.json({ errors: { queue: 'Stale selection.', department: 'Check department.' } }, { status: 422 }))
  await settled()
  const draft = button.getState().draft!
  const fields = actionFields(draft, 'en')
  assert.equal(fields.find(item => item.field.key === 'queue')?.error, undefined)
  assert.equal(fields.find(item => item.field.key === 'department')?.error, 'Check department.')
  assert.equal(actionFormBlocked(draft), true)
  draft.resolution!.retry!()
  await settled()
  assert.deepEqual(requests[2].body, { id: '1', revision: '1', changed: 'department',
    values: { ...initial, department: 'new', queue: null, tags: ['a'] } })
  assert.equal(actionFormBlocked(button.getState().draft!), false)
})

function conditionalTarget(rule: 'visibleWhen' | 'editableWhen') {
  const form = dynamic.action.form!
  const action = { ...dynamic, action: { ...dynamic.action, form: {
    ...form, dependencies: ['department'], initialValues: { flag: true },
    rules: { queue: { [rule]: { field: 'flag', equals: 'true' } } },
  } } }
  return { ...target, action }
}

for (const rule of ['visibleWhen', 'editableWhen'] as const) test('local choice validation follows ' + rule, async t => {
  const props = conditionalTarget(rule)
  const { button, requests } = setup(t,
    Response.json({ choices, values: { queue: 'private' } }),
    Response.json({ choices: { ...choices, queue: [] } }),
    Response.json({ location: collectionUrl }))
  await button.begin(props, trigger)
  await settled()
  const draft = () => button.getState().draft!
  assert.equal(actionFormBlocked(draft()), false)
  button.change('department', 'new')
  await settled()
  assert.equal(actionFormBlocked(draft()), true)
  button.change('flag', false)
  assert.equal(actionFormBlocked(draft()), false)
  assert.equal(actionFields(draft(), 'en').find(item => item.field.key === 'queue')?.error, undefined)
  button.change('flag', true)
  assert.equal(actionFormBlocked(draft()), true)
  assert.equal(actionFields(draft(), 'en')[0].error, 'Select an available option.')
  button.change('flag', false)
  await button.submit(props)
  assert.equal(requests.length, 3)
  assert.deepEqual(requests[2].body, { revision: '1', values: { flag: false, department: 'new' } })
})

test('a visibility toggle cannot discard an explicit resolver refusal', async t => {
  const props = conditionalTarget('visibleWhen')
  const { button, requests } = setup(t, Response.json({ choices, errors: { queue: 'Read only.' } }))
  await button.begin(props, trigger)
  await settled()
  button.change('flag', false)
  assert.equal(actionFormBlocked(button.getState().draft!), true)
  await button.submit(props)
  assert.equal(requests.length, 1)
})

test('a static row form with a text tool releases its target when the host withdraws or changes the grant', async t => {
  const { button, requests } = setup(t)
  const note = { ...descriptor.action.form!.fields[0], kind: 'textarea', key: 'note', textTool: 'note' }
  const action = { ...descriptor, action: { ...descriptor.action, form: { fields: [note] } } }
  const props = { action, recordId: '1', onRefresh: async () => action }
  for (const rows of [[], [grant('1', '2')], [{ ...grant('1'), disabled: 'Closed' }]]) {
    await button.begin(props, trigger)
    button.sync(props)
    assert.ok(button.getState().draft)
    button.sync({ ...props, action: { ...action, rows } })
    assert.equal(button.getState().draft, undefined)
  }
  assert.deepEqual(requests, [])
})

test('a row button cannot revive a withdrawn text tool when validation finishes', async t => {
  const invalid = () => Response.json({ errors: { note: 'Required.' } }, { status: 422 })
  const { button, requests } = setup(t, invalid(), invalid())
  const note = { ...descriptor.action.form!.fields[0], kind: 'text', key: 'note', textTool: 'note' }
  const action = { ...descriptor, action: { ...descriptor.action, form: { fields: [note] } } }
  const props = { action, recordId: '1', onRefresh: async () => action }
  for (const live of [true, false]) {
    await button.begin(props, trigger)
    button.change('note', 'Keep')
    const sending = button.submit(props)
    assert.ok(button.getState().busy)
    button.sync(live ? props : { ...props, action: null })
    await sending
    if (live) assert.equal(button.getState().draft?.values.note, 'Keep')
    else assert.equal(button.getState().draft, undefined)
    button.cancel()
  }
  assert.equal(requests.length, 2)
})

test('mutating a shared form descriptor in place retires the original resolver before a late response', async t => {
  const request = Promise.withResolvers<Response>()
  const { button, signals } = setup(t, request.promise)
  const action = structuredClone(dynamic)
  await button.begin({ ...target, action }, trigger)
  action.action.form!.resolveUrl += '/new'
  button.sync({ ...target, action: { ...action } })
  assert.equal(signals[0]?.aborted, true)
  request.resolve(Response.json(opening))
  await settled()
  assert.equal(button.getState().draft, undefined)
})

test('in-place removal of a text tool during a write cannot revive the old dialog on 422', async t => {
  const { button } = setup(t, Response.json({ errors: { note: 'Required.' } }, { status: 422 }))
  const note = { ...queue, kind: 'text', key: 'note', textTool: 'note' }
  const action = { ...descriptor, action: { ...descriptor.action, form: { fields: [note] } } }
  const props = { action, recordId: '1', onRefresh: async () => action }
  await button.begin(props, trigger)
  const sending = button.submit(props)
  note.textTool = ''
  button.sync({ ...props })
  await sending
  assert.equal(button.getState().draft, undefined)
})
