import assert from 'node:assert/strict'
import test from 'node:test'

import { inlineDraft, inlineInput, sameInlineCell, saveInline, type InlineProps } from '../src/shared/inlineEdit.ts'

function product(size: string | null): InlineProps {
  return {
    row: { id: '2', inlineUrl: '/admin/products/2', revision: '4', values: {}, inlineValues: { size } },
    field: {
      key: 'size', label: 'Size', kind: 'select', read: true, create: true, update: true,
      nullable: true, required: false, filter: false,
    },
    choices: [{ value: 'M', label: 'Medium' }],
  }
}

test('inline save retries only the read after the host cancels a refresh', async t => {
  Object.defineProperty(globalThis, 'window', { configurable: true, value: { location: { href: 'https://example.test/admin/products' } } })
  t.after(() => { Reflect.deleteProperty(globalThis, 'window') })
  const send = t.mock.method(globalThis, 'fetch', async () => Response.json({ location: '/admin/products' }))
  const props = product('S')
  const draft = { ...inlineDraft(props), value: 'M' }
  const stale = await saveInline(props, draft, { reload: () => {} })
  assert.deepEqual(stale, { saved: true, message: 'Saved. Reload the list to see the changes.' })
  const result = await saveInline(props, { ...draft, saved: true }, {
    reload(options) {
      options?.onStart?.({} as never)
      options?.onBeforeUpdate?.({} as never)
      options?.onSuccess?.({} as never)
      options?.onFinish?.({} as never)
    },
  })
  assert.equal(result, '')
  assert.equal(send.mock.callCount(), 1)
})

test('a retired select value belongs only to the row that still uses it', () => {
  const props = product('S')
  const other = { ...product('M'), choices: props.choices }
  const input = inlineInput(props)
  assert.equal(input.value, 'S')
  assert.deepEqual(input.options, [{ value: 'M', label: 'Medium' }, { value: 'S', label: 'S' }])
  assert.deepEqual(inlineInput(other).options, [{ value: 'M', label: 'Medium' }])
  assert.deepEqual(inlineInput(product(null)).options, other.choices)
})

test('a refreshed cell retains its draft but cannot silently adopt a newer revision', async () => {
  const draft = inlineDraft(product('S'))
  draft.value = 'M'
  const refreshed = product('S')
  assert.equal(sameInlineCell(refreshed, draft), true)
  assert.equal(sameInlineCell({ ...refreshed, row: { ...refreshed.row, id: '3' } }, draft), false)
  assert.equal(sameInlineCell({ ...refreshed, row: { ...refreshed.row, inlineUrl: '/admin/other/2' } }, draft), false)
  assert.equal(sameInlineCell({ ...refreshed, field: { ...refreshed.field, key: 'title' } }, draft), false)
  refreshed.row.revision = '5'
  const error = await saveInline(refreshed, draft, { reload: () => assert.fail('unexpected reload') })
  assert.equal(error, 'The record changed. Reload the list.')
  assert.equal(draft.revision, '4')
  assert.equal(draft.value, 'M')
})

test('inline writes use the declared method and cannot move an open draft to another method', async t => {
  Object.defineProperty(globalThis, 'window', { configurable: true, value: { location: { href: 'https://example.test/office/tasks' } } })
  t.after(() => { Reflect.deleteProperty(globalThis, 'window') })
  const requests: unknown[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    requests.push([url, init.method, JSON.parse(String(init.body))])
    return Response.json({ errors: { size: 'Invalid' } }, { status: 422 })
  })
  const props = product('S')
  const router = { reload: () => assert.fail('unexpected reload') }
  props.row.inlineUrl = '/office/tasks/42/save'
  for (const method of [undefined, 'POST', 'PUT'] as const) {
    props.row.inlineMethod = method
    const draft = { ...inlineDraft(props), value: 'M' }
    assert.equal(await saveInline(props, draft, router), 'Invalid')
    props.row.inlineMethod = method === 'POST' ? 'PATCH' : 'POST'
    assert.equal(sameInlineCell(props, draft), false)
    await saveInline(props, draft, router)
  }
  assert.deepEqual(requests, ['PATCH', 'POST', 'PUT'].map(method =>
    ['/office/tasks/42/save', method, { revision: '4', values: { size: 'M' } }]))
})

test('inline save on leave confirms the write without refreshing and latches an ambiguous outcome', async t => {
  Object.defineProperty(globalThis, 'window', { configurable: true, value: { location: { href: 'https://example.test/admin/products' } } })
  t.after(() => { Reflect.deleteProperty(globalThis, 'window') })
  const props = product('S')
  const draft = { ...inlineDraft(props), value: 'M' }
  const responses = [Response.json({ location: props.row.inlineUrl }), Response.json({}), new Response(null, { status: 409 })]
  const send = t.mock.method(globalThis, 'fetch', async () => responses.shift()!)
  const confirmed = await saveInline(props, draft)
  assert.equal(typeof confirmed !== 'string' && confirmed.saved, true)
  for (const reason of ['unknown', 'conflict']) {
    const rejected = await saveInline(props, draft)
    assert.equal(typeof rejected === 'string' || rejected.saved, false, reason)
    await saveInline(props, { ...draft, stopped: true })
  }
  assert.equal(send.mock.callCount(), 3)
})
