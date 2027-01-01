import { ensureLocale } from '../src/shared/locale.ts'
import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'
import { setImmediate } from 'node:timers/promises'
import { effectScope, ref, watch } from 'vue'

import type { FormProps, SectionState, Values } from '../src/shared/contracts.ts'
import { createEditor, editorHasChanges, editorMessage } from '../src/shared/editor.ts'
import { firstInvalidSection, formSections, invalidSection, recordTitle, shownSection } from '../src/shared/presentation.ts'
import {
  createSectionDraftEditor, createSectionEditorState, sectionControls, type SectionRequest, type SectionResponse,
  type StandaloneSectionOptions, wholeFormBlocked,
} from '../src/shared/sectionEditor.ts'
import { sectionView } from '../src/shared/sectionFields.ts'
import { useDraftGuard, useSectionDraftEditor } from '../src/vue/composables.ts'

const path = '/office/orders/42'
const url = (key: string) => path + '/sections/' + key
function baseline(revision = '1', city = 'Paris', account = 'Alice', remainderSnapshot = 'other'): SectionState {
  return {
    revision, remainderSnapshot,
    sections: {
      shipping: { key: 'shipping', values: { city, address: 'Market' }, snapshot: city, saveUrl: url('shipping') },
      billing: { key: 'billing', values: { account }, snapshot: account, saveUrl: url('billing') },
    },
  }
}

function form(sectionState = baseline()): FormProps {
  const { shipping, billing } = sectionState.sections
  const values: Values = { ...shipping.values, ...billing.values, notes: '' }
  return {
    mode: 'edit', sectionState, record: { id: '42', revision: sectionState.revision, snapshot: sectionState.snapshot, values },
    submitUrl: path, deleteUrl: path, resource: {
      key: 'orders', title: 'Orders', url: '/office/orders', canCreate: true,
      fields: Object.keys(values).map(key => ({
        key, label: key, kind: 'text', read: true, create: true, update: true, required: false, nullable: false, filter: false,
      })),
      presentation: { titleField: 'city', editLayout: { tabs: [{
        key: 'details', title: 'Details', fields: ['notes'],
        sections: Object.values(sectionState.sections).map(s => ({
          key: s.key, title: s.key, saveIndependently: true, fields: Object.keys(s.values),
        })),
      }] } },
    },
  }
}

function mock(t: TestContext, ...responses: (Response | Promise<Response>)[]) {
  const window = Object.assign(new EventTarget(), { location: { href: 'https://panel.test' + path + '/edit' } })
  const document = Object.assign(new EventTarget(), { querySelector: (name: string) =>
    name.includes('flint-base-path') ? { content: '/office' } : null })
  for (const [key, value] of Object.entries({ window, document })) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, key)
    Object.defineProperty(globalThis, key, { configurable: true, value })
    t.after(() => {
      if (previous) Object.defineProperty(globalThis, key, previous)
      else Reflect.deleteProperty(globalThis, key)
    })
  }
  const requests: { path: string, method: string, body: unknown, signal?: AbortSignal }[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    requests.push({ path: new URL(url, window.location.href).pathname, method: init.method!,
      body: JSON.parse(String(init.body)), signal: init.signal ?? undefined })
    return responses.shift() ?? Promise.reject(new Error('Unknown write outcome'))
  })
  return { window, requests }
}

const saved = (key: string, sectionState: SectionState) => Response.json({ key, changed: true, sectionState })
const conflict = (sectionState: SectionState) => Response.json({ code: 'section_changed', sectionState }, { status: 409 })

function liveEditor() {
  const props = form()
  for (const field of props.resource.fields) field.precognitive = true
  const editor = createEditor(props, () => {})
  editor.set('city', 'Rome')
  editor.set('account', 'Bob')
  return editor
}

await ensureLocale('ru')

test('a live hint cannot clear a section rejection or interrupt validation of a different draft', async t => {
  const city = Promise.withResolvers<Response>()
  const account = Promise.withResolvers<Response>()
  const { requests } = mock(t, city.promise, account.promise,
    Response.json({ errors: { city: 'Unavailable for this order' } }, { status: 422 }))
  const editor = liveEditor()
  const first = editor.validateField('city')
  const other = editor.validateField('account')
  const saving = editor.saveSection('shipping')
  await saving
  city.resolve(new Response(null, { status: 204, headers: { 'Precognition-Success': 'true' } }))
  account.resolve(Response.json({ errors: { value: ['Unknown account'] } }, { status: 422 }))
  await Promise.all([first, other])
  assert.deepEqual(editor.getState().errors, { city: 'Unavailable for this order', account: 'Unknown account' })
  assert.equal(requests.length, 3)
  assert.equal(requests[0].signal?.aborted, true)
  assert.equal(requests[1].signal?.aborted, false)
})

test('the most recent submitted section takes focus ahead of older errors', async t => {
  mock(t, Response.json({ errors: { city: 'Invalid' } }, { status: 422 }),
    Response.json({ errors: { account: 'Invalid' } }, { status: 422 }))
  const props = form()
  const tabs = props.resource.presentation!.editLayout!.tabs!
  tabs.push({ key: 'billing', title: 'Billing', fields: [], sections: [tabs[0].sections!.pop()!] })
  const editor = createEditor(props, () => {})
  editor.set('city', 'test')
  editor.set('account', 'test')
  await editor.saveSection('shipping')
  await editor.saveSection('billing')
  const state = editor.getState()
  const sections = formSections(props, 'en', {}, state.values, state)
  assert.equal(state.validation, 2)
  assert.equal(firstInvalidSection(sections, state)?.key, 'billing')
  assert.equal(firstInvalidSection(sections, { ...state, validationSection: undefined })?.key, 'details')
})

test('live validation skips the section being saved and unresolved conflicts', async t => {
  const reply = Promise.withResolvers<Response>()
  const { requests } = mock(t, reply.promise)
  const editor = liveEditor()
  const saving = editor.saveSection('shipping')
  await editor.validateField('city')
  reply.resolve(conflict(baseline('2', 'London')))
  await saving
  await editor.validateField('city')
  assert.equal(requests.length, 1)
})

test('adopting a conflicting sibling discards its pending live error', async t => {
  const late = Promise.withResolvers<Response>()
  const { requests } = mock(t, late.promise, saved('shipping', baseline('2', 'Rome', 'Carol')))
  const editor = liveEditor()
  const checking = editor.validateField('account')
  await editor.saveSection('shipping')
  assert.ok(editor.getState().section?.conflicts.has('billing'))
  editor.resolveSection('billing', false)
  late.resolve(Response.json({ errors: { value: ['Invalid Bob'] } }, { status: 422 }))
  await checking
  assert.equal(editor.getState().values.account, 'Carol')
  assert.deepEqual(editor.getState().errors, {})
  assert.equal(requests.length, 2)
  assert.equal(requests[0].signal?.aborted, true)
})

for (const late of [false, true]) {
  test(`accepting a server section replaces ${late ? 'pending' : 'visible'} slug suggestions without rewriting the slug`, async t => {
    t.mock.timers.enable({ apis: ['setTimeout'] })
    const previous = Promise.withResolvers<Response>()
    const preview = (city: string) => Response.json({ slugSuggestions: { slug: { city } } })
    const { requests } = mock(t, conflict(baseline('2', 'Berlin')), previous.promise, preview('berlin'))
    const props = form()
    props.resource.fields.push({ ...props.resource.fields[0], key: 'slug', slug: { sources: ['city'] } })
    props.reactive = { url: path + '/preview', dependencies: ['city'], initial: {} }
    const editor = createEditor(props, () => {})
    const suggestion = () => editor.getState().draft?.slugSuggestions?.slug.city

    editor.set('slug', 'my-address')
    editor.set('city', 'Rome')
    await editor.saveSection('shipping')
    t.mock.timers.tick(1)
    assert.deepEqual(requests[1].body, { revision: '2', values: { city: 'Rome' } })
    if (!late) {
      previous.resolve(preview('rome'))
      await setImmediate()
      assert.equal(suggestion(), 'rome')
    }

    editor.resolveSection('shipping', false)
    assert.equal(suggestion(), undefined)
    assert.equal(editor.getState().values.city, 'Berlin')
    t.mock.timers.tick(1)
    await setImmediate()
    assert.deepEqual(requests[2].body, { revision: '2', values: { city: 'Berlin' } })
    if (late) {
      assert.equal(requests[1].signal?.aborted, true)
      previous.resolve(preview('rome'))
      await setImmediate()
    }
    assert.equal(suggestion(), 'berlin')
    assert.deepEqual(editor.getState().changed, { slug: 'my-address' })
  })
}

test('an independent section omits an untouched slug and sends an explicit clear', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  function shipping(revision: string, city: string, slug: string | null) {
    const state = baseline(revision, city)
    state.sections.shipping.values.slug = slug
    return state
  }
  const props = form(shipping('1', 'Paris', 'original'))
  const field = props.resource.fields.find(f => f.key === 'slug')!
  field.slug = { sources: ['city'] }
  field.nullable = true
  props.reactive = { url: path + '/preview', dependencies: ['city'], initial: {} }
  const { requests } = mock(t, Response.json({ slugSuggestions: { slug: { city: 'rome' } } }),
    saved('shipping', shipping('2', 'Rome', 'original')), saved('shipping', shipping('3', 'Rome', null)))
  const editor = createEditor(props, () => {})
  editor.set('city', 'Rome')
  t.mock.timers.tick(200)
  await setImmediate()
  assert.equal(editor.getState().draft?.slugSuggestions?.slug.city, 'rome')
  await editor.saveSection('shipping')
  assert.deepEqual(requests[1].body, { snapshot: 'Paris', values: { city: 'Rome' } })
  assert.equal(editor.getState().values.slug, 'original')
  editor.set('slug', '')
  await editor.saveSection('shipping')
  assert.deepEqual(requests[2].body, { snapshot: 'Rome', values: { slug: '' } })
  assert.equal(editor.getState().values.slug, null)
  assert.deepEqual(editor.getState().changed, {})
})

test('a partial save preserves adjacent errors, selected files and drafts, then releases the navigation guard', async t => {
  const { window, requests } = mock(t,
    Response.json({ errors: { account: 'Invalid' }, code: 'check_fields' }, { status: 422 }),
    saved('shipping', baseline('2', 'Rome')), saved('billing', baseline('3', 'Rome', 'Carol')))
  const props = form()
  const editor = createEditor(props, () => assert.fail('unexpected navigation'), { visit() {}, on: () => () => {} })
  const close = editor.subscribe(() => {})
  const canLeave = () => window.dispatchEvent(new Event('beforeunload', { cancelable: true }))
  const photo = new File(['data'], 'picture.jpg')
  editor.setFile('photo', photo)
  editor.set('city', 'Rome')
  editor.set('account', '')
  await editor.saveSection('billing')
  await editor.saveSection('shipping')
  const state = editor.getState()
  assert.equal(canLeave(), false)
  assert.equal(state.files.photo, photo)
  assert.deepEqual(state.changed, { account: '' })
  assert.equal(state.errors.account, 'Invalid')
  assert.equal(state.section?.notices.get('billing')?.error, true)
  assert.equal(state.section?.base.revision, '2')
  assert.equal(recordTitle(props.resource, props.record, state.section), 'Rome')
  assert.equal(props.record?.values.city, 'Paris')
  assert.equal(requests[1].path, url('shipping'))
  assert.equal(requests[1].method, 'PATCH')
  assert.deepEqual(requests[1].body, { snapshot: 'Paris', values: { city: 'Rome' } })
  editor.setFile('photo')
  editor.set('account', 'Carol')
  await editor.saveSection('billing')
  assert.deepEqual(requests[2].body, { snapshot: 'Alice', values: { account: 'Carol' } })
  assert.deepEqual(editor.getState().errors, {})
  assert.equal(editorHasChanges('edit', editor.getState()), false)
  assert.equal(canLeave(), true)
  close()
})

test('a hidden section draft guards exit without enabling a whole-form save', t => {
  const { window } = mock(t)
  const props = form()
  props.resource.presentation!.rules = { address: { visibleWhen: { field: 'city', equals: 'Rome' } } }
  const editor = createEditor(props, () => assert.fail('unexpected navigation'), { visit() {}, on: () => () => {} })
  t.after(editor.subscribe(() => {}))
  const canLeave = () => window.dispatchEvent(new Event('beforeunload', { cancelable: true }))
  assert.equal(editor.shouldGuardExit(), false)
  editor.set('city', 'Rome')
  editor.set('address', 'New address')
  editor.set('city', 'Paris')
  assert.equal(editor.getState().values.address, 'New address')
  assert.deepEqual(editor.getState().changed, {})
  assert.equal(editorHasChanges('edit', editor.getState()), false)
  assert.equal(editor.shouldGuardExit(), true)
  assert.equal(canLeave(), false)
  editor.cancelSection('shipping')
  assert.equal(editor.getState().values.address, 'Market')
  assert.equal(editor.shouldGuardExit(), false)
  assert.equal(canLeave(), true)
})

test('remote billing changes cannot inherit a fresh full-save revision under a local draft', async t => {
  const { requests } = mock(t,
    saved('shipping', baseline('3', 'Rome', 'Bob')), conflict(baseline('4', 'Rome', 'Dana')),
    Response.json({ location: '/office/orders' }))
  const props = form()
  const editor = createEditor(props, () => {})
  editor.set('city', 'Rome')
  editor.set('account', 'Carol')
  await editor.saveSection('shipping')
  const state = editor.getState()
  assert.equal(state.section?.base.sections.billing.snapshot, 'Alice')
  assert.equal(state.section?.conflicts.get('billing')?.values.account, 'Bob')
  const section = formSections(props, 'en', state.tus, state.values, state)[0]
  assert.ok(invalidSection(section, state))
  assert.deepEqual(section.groups.at(-1)?.controls?.conflict, [
    { key: 'account', label: 'account', original: 'Alice', current: 'Bob', mine: 'Carol' },
  ])
  await editor.submit('save')
  await editor.submit('delete')
  await editor.saveSection('billing')
  assert.equal(requests.length, 1)
  editor.resolveSection('billing', true)
  assert.equal(requests.length, 1)
  assert.equal(wholeFormBlocked(editor.getState()), false)
  assert.equal(editor.getState().values.account, 'Carol')
  await editor.saveSection('billing')
  assert.deepEqual(requests[1].body, { snapshot: 'Bob', values: { account: 'Carol' } })
  assert.equal(editor.getState().section?.conflicts.get('billing')?.values.account, 'Dana')
  const rebased = editor.getState()
  assert.deepEqual(formSections(props, 'en', rebased.tus, rebased.values, rebased)[0].groups.at(-1)?.controls?.conflict, [
    { key: 'account', label: 'account', original: 'Bob', current: 'Dana', mine: 'Carol' },
  ])
  editor.set('notes', 'Keep')
  editor.resolveSection('billing', false)
  assert.equal(editor.getState().values.account, 'Dana')
  await editor.submit('save')
  assert.deepEqual(requests[2].body, { revision: '4', values: { notes: 'Keep' } })
})

test('the section request serializes mutations while allowing input, including undo to an earlier baseline', async t => {
  const delayed = Promise.withResolvers<Response>()
  const { requests } = mock(t, delayed.promise, saved('shipping', baseline('3', 'Paris', 'Bob')))
  const editor = createEditor(form(), () => {})
  editor.set('city', 'Rome')
  const saving = editor.saveSection('shipping')
  assert.equal(editor.getState().busy, false)
  assert.equal(editor.getState().section?.pending, 'shipping')
  editor.set('city', 'Paris')
  editor.set('account', 'Carol')
  await editor.saveSection('billing')
  await editor.submit('save')
  await editor.submit('delete')
  assert.equal(requests.length, 1)
  delayed.resolve(saved('shipping', baseline('2', 'Rome', 'Bob')))
  await saving
  assert.deepEqual(editor.getState().changed, { city: 'Paris', account: 'Carol' })
  assert.ok(editor.getState().section?.conflicts.has('billing'))
  await editor.saveSection('shipping')
  assert.deepEqual(requests[1].body, { snapshot: 'Rome', values: { city: 'Paris' } })
  assert.deepEqual(editor.getState().changed, { account: 'Carol' })
  assert.ok(editor.getState().section?.conflicts.has('billing'))
})

test('an unrelated change outside sections blocks whole-form writes but does not discard drafts', async t => {
  const { requests } = mock(t, saved('shipping', baseline('3', 'Rome', 'Alice', 'different')),
    saved('billing', baseline('4', 'Rome', 'Bob', 'different')))
  const editor = createEditor(form(), () => {})
  editor.set('city', 'Rome')
  editor.set('account', 'Bob')
  editor.set('notes', 'Keep')
  await editor.saveSection('shipping')
  await editor.saveSection('billing')
  assert.deepEqual(editor.getState().changed, { notes: 'Keep' })
  assert.match(editorMessage('en', editor.getState()), /Reopen/)
  await editor.submit('save')
  await editor.submit('delete')
  assert.equal(requests.length, 2)
})

test('SSO rejection keeps sibling drafts and allows a manual retry of just that section', async t => {
  const { requests } = mock(t,
    new Response(null, { status: 503, headers: { 'X-Flint-Auth-Rejected': 'sso-unavailable' } }),
    saved('shipping', baseline('2', 'Rome')))
  const editor = createEditor(form(), () => {})
  editor.set('city', 'Rome')
  editor.set('account', 'Bob')
  await editor.saveSection('shipping')
  assert.equal(requests.length, 1)
  const state = editor.getState()
  assert.match(sectionControls(state, 'shipping', [], 'ru')?.message ?? '', /Проверка SSO/)
  assert.deepEqual(state.changed, { city: 'Rome', account: 'Bob' })
  await editor.saveSection('shipping')
  assert.equal(requests.length, 2)
  assert.deepEqual(editor.getState().changed, { account: 'Bob' })
})

test('a failed or incomplete reply never unlocks a retry or a full save', async t => {
  const { requests } = mock(t,
    Response.json({ key: 'shipping', changed: true }), Response.json({ key: 'shipping', changed: true, sectionState: {} }),
    new Response(null, { status: 500 }))
  for (let count = 1; count <= 4; count++) {
    const editor = createEditor(form(), () => {})
    editor.set('city', 'Rome')
    await editor.saveSection('shipping')
    assert.ok(editor.getState().section?.stopped)
    assert.deepEqual(editor.getState().changed, { city: 'Rome' })
    await editor.saveSection('shipping')
    await editor.submit('save')
    assert.equal(requests.length, count)
  }
})

test('a section and a reactive preview use the new full snapshot after saving, including after stale props', async t => {
  const first = { ...baseline(), revision: undefined, snapshot: 'full-old' }
  const next = { ...baseline('2', 'Rome'), revision: undefined, snapshot: 'full-new' }
  const { requests } = mock(t, saved('shipping', next), Response.json({}), Response.json({ location: '/office/orders' }))
  const props = form(first)
  props.reactive = { url: path + '/preview', dependencies: ['notes'], initial: {} }
  const editor = createEditor(props, () => {})
  editor.set('city', 'Rome')
  await editor.saveSection('shipping')
  assert.deepEqual(editor.getState().changed, {})
  props.record!.snapshot = 'old-redirect'
  const search = editor.search?.('notes')
  assert.ok(typeof search === 'function')
  await search('term', new AbortController().signal)
  assert.equal((requests[1].body as any).snapshot, 'full-new')
  editor.set('account', 'Bob')
  await editor.submit('save')
  assert.deepEqual(requests[2].body, { snapshot: 'full-new', values: { account: 'Bob' } })
})

test('a late reply cannot modify an abandoned editor', async t => {
  const delayed = Promise.withResolvers<Response>()
  const { requests } = mock(t, delayed.promise)
  const editor = createEditor(form(), () => {})
  const close = editor.subscribe(() => {})
  editor.set('city', 'Rome')
  const saving = editor.saveSection('shipping')
  close()
  await Promise.resolve()
  assert.equal(requests[0].signal?.aborted, true)
  delayed.resolve(saved('shipping', baseline('2', 'Rome')))
  await saving
  assert.equal(editor.getState().section?.base.revision, '1')
})

test('create and nested forms cannot use a top-level section route', async t => {
  const { requests } = mock(t)
  const create = createEditor({ ...form(), mode: 'create' }, () => {})
  const nested = createEditor(form(), () => {}, undefined, { dismiss() {}, saved() {} })
  for (const editor of [create, nested]) {
    editor.set('city', 'Rome')
    await editor.saveSection('shipping')
    assert.equal(editor.getState().section, undefined)
  }
  assert.equal(requests.length, 0)
})

test('keeping a conflict retains edits made in flight but does not overwrite untouched fields', async t => {
  const remote = baseline('2', 'Berlin')
  remote.sections.shipping.values.address = 'Park'
  const { requests } = mock(t, conflict(remote), saved('shipping', baseline('3', 'Paris')))
  const editor = createEditor(form(), () => {})
  editor.set('address', 'Reverted')
  editor.set('address', 'Market')
  editor.set('city', 'Rome')
  const operation = editor.saveSection('shipping')
  editor.set('city', 'Paris')
  await operation
  editor.resolveSection('shipping', true)
  assert.deepEqual(editor.getState().changed, { city: 'Paris' })
  assert.equal(editor.getState().values.address, 'Park')
  await editor.saveSection('shipping')
  assert.deepEqual(requests[1].body, { snapshot: 'Berlin', values: { city: 'Paris' } })
})

test('a grouped conflict uses localized select choices but never substitutes them for relation labels', async t => {
  const first = baseline()
  first.sections.shipping.relations = { address: [] }
  const latest = baseline('2', 'London')
  latest.sections.shipping.relations = { address: [] }
  latest.sections.shipping.values.address = 'Bridge'
  mock(t, conflict(latest))
  const props = form(first)
  props.resource.fields.find(field => field.key === 'city')!.kind = 'select'
  props.choices = {
    city: [
      { value: 'Paris', label: 'Paris', labels: { ru: 'Париж' } },
      { value: 'London', label: 'London', labels: { ru: 'Лондон' } },
      { value: 'Rome', label: 'Rome', labels: { ru: 'Рим' } },
    ],
    address: [{ value: 'Market', label: 'Unavailable' }],
  }
  const editor = createEditor(props, () => {})
  editor.set('city', 'Rome')
  await editor.saveSection('shipping')
  const state = editor.getState()
  const tab = formSections(props, 'ru', state.tus, state.values, state)[0]
  const rows = tab.groups.find(group => group.saveKey === 'shipping')?.controls?.conflict
  assert.deepEqual(rows?.map(row => [row.original, row.current, row.mine]), [
    ['Париж', 'Лондон', 'Рим'], ['—', '—', '—'],
  ])
})

test('section comparison distinguishes empty text from null and preserves zero and false', async t => {
  const first = baseline()
  first.sections.shipping.values = { city: 'Rome', address: 'Park', count: '1', active: true }
  const remote = baseline('2', 'Changed')
  remote.sections.shipping.values = { city: null, address: '', count: '0', active: false }
  mock(t, conflict(remote))
  const props = form(first)
  const editor = createEditor(props, () => {})
  editor.set('city', '')
  editor.set('address', null)
  editor.set('count', 0)
  editor.set('active', false)
  await editor.saveSection('shipping')
  const state = editor.getState()
  const tab = formSections(props, 'en', state.tus, state.values, state)[0]
  const rows = tab.groups.find(group => group.saveKey === 'shipping')?.controls?.conflict
  assert.deepEqual(rows?.map(row => [row.original, row.current, row.mine]), [
    ['Rome', '—', '""'], ['Park', '""', '—'], ['1', '0', '0'], ['Yes', 'No', 'No'],
  ])
})

test('the section token detects changed drivers even when the visible values are identical', async t => {
  const remote = baseline('3', 'Rome')
  remote.sections.billing.snapshot = 'Alice+new-driver'
  mock(t, saved('shipping', remote))
  const props = form()
  props.resource.presentation!.rules = { account: { visibleWhen: { field: 'city', equals: 'Paris' } } }
  const tabs = props.resource.presentation!.editLayout!.tabs!
  tabs.push({ key: 'account', title: 'Account', fields: [], sections: [tabs[0].sections!.pop()!] })
  const editor = createEditor(props, () => {})
  editor.set('account', 'Bob')
  editor.set('city', 'Rome')
  assert.deepEqual(editor.getState().changed, { city: 'Rome' })
  await editor.saveSection('shipping')
  assert.equal(editor.getState().values.account, 'Bob')
  assert.equal(editor.getState().section?.conflicts.get('billing')?.snapshot, 'Alice+new-driver')
  assert.equal(wholeFormBlocked(editor.getState()), true)
  const billingTab = () => {
    const state = editor.getState()
    return formSections(props, 'en', state.tus, state.values, state)[1]
  }
  assert.ok(billingTab().fields.every(field => field.concealed))
  assert.equal(shownSection(billingTab()), true)
  editor.resolveSection('billing', true)
  assert.equal(shownSection(billingTab()), false)
  editor.set('city', 'Paris')
  assert.deepEqual(editor.getState().changed, { city: 'Paris', account: 'Bob' })
})

test('stale claims and lost access require reopening before allowing more writes', async t => {
  const { requests } = mock(t, Response.json({ errors: { _form: 'Reopen' }, errorCodes: { _form: 'invalid_snapshot' } }, { status: 422 }),
    Response.json({}, { status: 403 }), Response.json({}, { status: 404 }))
  for (let count = 1; count <= 3; count++) {
    const editor = createEditor(form(), () => {})
    editor.set('city', 'Rome')
    await editor.saveSection('shipping')
    editor.set('account', 'Bob')
    await editor.saveSection('billing')
    await editor.submit('save')
    assert.equal(requests.length, count)
    assert.equal(wholeFormBlocked(editor.getState()), true)
    assert.deepEqual(editor.getState().changed, { city: 'Rome', account: 'Bob' })
  }
})

test('a late search for the prior revision cannot open a stale conflict after the section saves', async t => {
  const delayed = Promise.withResolvers<Response>()
  const { requests } = mock(t, delayed.promise, saved('shipping', baseline('2', 'Rome')), Response.json({}))
  const props = form()
  props.reactive = { url: path + '/preview', dependencies: ['notes'], initial: {} }
  const editor = createEditor(props, () => {})
  const search = editor.search?.('notes')
  assert.ok(typeof search === 'function')
  const pending = search('previous', new AbortController().signal)
  editor.set('city', 'Rome')
  await editor.saveSection('shipping')
  delayed.resolve(Response.json({ record: props.record }, { status: 409 }))
  await assert.rejects(pending, /canceled/)
  assert.equal(editor.getState().conflict, undefined)
  await search('now', new AbortController().signal)
  assert.equal((requests[2].body as {revision: string}).revision, '2')
})

test('a validation reply does not attach an outdated error to newer input', async t => {
  const { requests } = mock(t, Response.json({ errors: { city: 'Required' } }, { status: 422 }),
    saved('shipping', baseline('2', 'Rome')))
  const editor = createEditor(form(), () => assert.fail('the dialog closed during the request'))
  editor.set('city', '')
  const pending = editor.saveSection('shipping')
  editor.dismiss()
  editor.set('city', 'Rome')
  await pending
  assert.deepEqual(editor.getState().errors, {})
  assert.equal(editor.getState().section?.notices.size, 0)
  await editor.saveSection('shipping')
  assert.deepEqual(requests[1].body, { snapshot: 'Paris', values: { city: 'Rome' } })
})

test('field validation follows custom submission while a section keeps its own PATCH route', async t => {
  const { requests } = mock(t,
    new Response(null, { status: 204, headers: { 'Precognition-Success': 'true' } }),
    saved('shipping', baseline('2', 'Rome')))
  const props = form()
  props.submitUrl = path + '/save'
  props.submitMethod = 'POST'
  for (const field of props.resource.fields) field.precognitive = true
  const editor = createEditor(props, () => {})
  editor.set('city', 'Rome')
  await editor.validateField('city')
  await editor.saveSection('shipping')
  assert.deepEqual(requests.map(({ method, path }) => [method, path]), [
    ['POST', '/office/orders/42/save'], ['PATCH', '/office/orders/42/sections/shipping'],
  ])
  assert.deepEqual(requests[0].body, { value: 'Rome' })
})

test('save on leave of an inline-only resource can submit one section but never a sequence', async t => {
  const props = form()
  const layout = props.resource.presentation!.editLayout!.tabs![0]
  layout.fields = []
  props.resource.fields = props.resource.fields.filter(field => field.key !== 'notes')
  for (const section of layout.sections!) section.inline = true
  const { requests } = mock(t, saved('shipping', baseline('2', 'Rome')))
  const editor = createEditor(props, () => assert.fail('editor redirect'))
  const release = editor.subscribe(() => {})
  t.after(release)
  editor.set('city', 'Rome')
  editor.set('account', 'Bob')
  assert.equal(editor.leaveSave(), undefined)
  editor.set('account', 'Alice')
  assert.equal(await editor.leaveSave()?.(), true)
  assert.equal(editor.shouldGuardExit(), false)
  assert.deepEqual(requests.map(request => request.path), [url('shipping')])
})

test('a late section acknowledgement only approves leaving when no newer edit exists', async () => {
  const section = baseline().sections.shipping
  const options = { save: async () => ({ status: 200, data: { version: '2', values: { ...section.values, city: 'Rome' } } }) }
  const editor = createSectionDraftEditor(section, options)
  editor.setValue('city', 'Rome')
  const saving = editor.saveForLeave()
  editor.setValue('city', 'Berlin')
  assert.equal(await saving, false)
  assert.equal(editor.getState().values.city, 'Berlin')
  assert.equal(editor.getState().section.values.city, 'Rome')
  editor.setValue('city', 'Paris')
  assert.equal(await editor.saveForLeave(), true)
  assert.equal(editor.getState().dirty, false)
  const publicEditor = createSectionEditorState(section, options)
  publicEditor.setValue('city', 'Rome')
  assert.equal(await publicEditor.save(), undefined)
  assert.equal(publicEditor.getState().dirty, false)
})

test('resetField clears only its own validation and reset discards the remaining draft', async () => {
  const section = baseline().sections.shipping
  const errors = { city: 'Required', address: 'Too long' }
  const editor = createSectionEditorState(section, {
    save: async () => ({ status: 422, data: {
      errors, errorCodes: { city: 'required', address: 'max' }, errorParams: { city: {}, address: { max: 10 } },
    } }),
  })
  assert.deepEqual(editor.getState().changedFields, [])
  editor.setValue('city', '')
  editor.setValue('address', 'New address')
  await editor.save()
  const rejected = editor.getState()
  assert.deepEqual(rejected.errors, errors)
  assert.deepEqual(rejected.changedFields, ['city', 'address'])
  for (const key of ['absent', 'constructor', '__proto__']) editor.resetField(key)
  assert.equal(editor.getState(), rejected)

  editor.resetField('city')
  const partial = editor.getState()
  assert.deepEqual(partial.values, { city: 'Paris', address: 'New address' })
  assert.deepEqual(partial.errors, { address: 'Too long' })
  assert.deepEqual(partial.errorCodes, { address: 'max' })
  assert.deepEqual(partial.errorParams, { address: { max: 10 } })
  assert.deepEqual(partial.changedFields, ['address'])
  assert.ok(partial.dirty && partial.canSave)
  editor.setValue('city', 'Rome')
  editor.reset()
  const clean = editor.getState()
  assert.deepEqual(clean.values, section.values)
  assert.deepEqual(clean.changedFields, [])
  assert.deepEqual(clean.errors, {})
  assert.deepEqual(clean.errorCodes, {})
  assert.deepEqual(clean.errorParams, {})
  assert.equal(clean.phase, 'idle')
  assert.equal(clean.dirty, false)
  assert.equal(clean.canSave, false)
})

test('resetting a changed driver restores a dependent relation only when all drivers match the baseline', () => {
  const editor = createSectionEditorState({
    ...baseline().sections.shipping,
    values: { country: 'FR', city: 'Paris', depot: '17', address: 'Market' },
    relations: { depot: ['country', 'city'], omitted: ['city'] },
  }, { normalize: (_, value) => typeof value === 'string' ? value.trim() : value })
  editor.setValue('depot', '18')
  editor.setValue('city', ' Paris ')
  assert.deepEqual(editor.getState().changedFields, ['depot'])
  editor.resetField('city')
  assert.equal(editor.getState().values.depot, '18')
  editor.setValue('country', 'IT')
  assert.equal(editor.getState().values.depot, null)
  editor.setValue('city', 'Rome')
  editor.setValue('depot', '20')
  editor.setValue('address', 'Piazza')
  editor.resetField('city')
  assert.deepEqual(editor.getState().values, { country: 'IT', city: 'Paris', depot: null, address: 'Piazza' })
  editor.resetField('country')
  assert.deepEqual(editor.getState().values, { country: 'FR', city: 'Paris', depot: '17', address: 'Piazza' })
  assert.deepEqual(editor.getState().changedFields, ['address'])
  editor.resetField('address')
  assert.equal(editor.getState().dirty, false)
})

function assertResetsBlocked(editor: ReturnType<typeof createSectionEditorState>) {
  const before = editor.getState()
  editor.resetField('city')
  assert.equal(editor.getState(), before)
  editor.reset()
  assert.equal(editor.getState(), before)
}

test('resets leave an active load, save or unresolved conflict intact', async () => {
  const section = baseline().sections.shipping
  const editor = createSectionEditorState(section, {
    load: async () => ({ status: 200, data: { version: '2', values: section.values } }),
    save: async () => ({ status: 409, data: { version: '3', values: { ...section.values, city: 'London' } } }),
  })
  const reading = editor.load()
  editor.setValue('city', 'Rome')
  assert.equal(editor.getState().loading, true)
  assertResetsBlocked(editor)
  await reading
  assert.equal(editor.getState().values.city, 'Rome')
  const writing = editor.save()
  assert.equal(editor.getState().saving, true)
  assertResetsBlocked(editor)
  await writing
  assert.equal(editor.getState().phase, 'conflict')
  assertResetsBlocked(editor)
  editor.resolveConflict(true)
  assert.equal(editor.getState().values.city, 'Rome')
  editor.resetField('city')
  assert.equal(editor.getState().values.city, 'London')
  assert.equal(editor.getState().dirty, false)
})

test('custom equality sees normalized operands while live input stays raw and both transports get frozen copies', async () => {
  const initial = { ...baseline().sections.shipping, values: { city: ' PARIS ', tags: [' A ', 'B'], address: ' Market ' } }
  const compared = new Map<string, unknown[]>()
  const writes: SectionRequest[] = []
  const reads: SectionRequest[] = []
  const next = { city: 'rome', tags: ['b', 'c'], address: 'market' }
  const editor = createSectionEditorState(initial, {
    normalize: (key, value) => key === 'tags' && Array.isArray(value)
      ? value.map(tag => String(tag).trim().toLowerCase()) : String(value).trim().toLowerCase(),
    isEqual: (left, right, key) => {
      compared.set(key, [left, right])
      if (key !== 'tags' || !Array.isArray(left) || !Array.isArray(right)) return left === right
      const a = new Set(left)
      const b = new Set(right)
      return a.size === b.size && [...a].every(value => b.has(value))
    },
    save: async request => {
      writes.push(request)
      return { status: 200, data: { committed: true } }
    },
    load: async request => {
      reads.push(request)
      return { status: 200, data: { version: '2', values: writes.length ? next : initial.values } }
    },
  })
  const tags = [' B ', 'A', 'a']
  editor.setValue('city', ' Paris  ')
  editor.setValue('tags', tags)
  const clean = editor.getState()
  assert.deepEqual(clean.values, { city: ' Paris  ', tags, address: ' Market ' })
  assert.equal(clean.dirty, false)
  assert.deepEqual(clean.changedFields, [])
  await editor.save()
  assert.equal(writes.length, 0)
  await editor.load()
  assert.equal(reads.length, 1)
  assert.deepEqual(reads[0].values, { city: 'paris', tags: ['b', 'a', 'a'], address: 'market' })
  assert.deepEqual(reads[0].changes, {})
  assert.ok(Object.isFrozen(reads[0].values) && Object.isFrozen(reads[0].values.tags) && Object.isFrozen(reads[0].changes))
  editor.setValue('city', ' Rome ')
  assert.deepEqual(editor.getState().changedFields, ['city'])
  editor.setValue('tags', [' B ', 'C '])
  assert.deepEqual(editor.getState().changedFields, ['city', 'tags'])
  assert.ok(Object.isFrozen(editor.getState().changedFields))
  assert.deepEqual(compared.get('city'), ['paris', 'rome'])
  assert.deepEqual(compared.get('tags'), [['a', 'b'], ['b', 'c']])
  const saving = editor.save()
  assert.deepEqual(editor.getState().values, { city: ' Rome ', tags: [' B ', 'C '], address: ' Market ' })
  await saving
  assert.equal(writes.length, 1)
  assert.equal(reads.length, 2)
  for (const { values, changes } of [writes[0], reads[1]]) {
    assert.deepEqual(values, next)
    assert.deepEqual(changes, { city: 'rome', tags: ['b', 'c'] })
    assert.ok(Object.isFrozen(values) && Object.isFrozen(values.tags))
    assert.ok(Object.isFrozen(changes) && Object.isFrozen(changes.tags))
  }
  assert.equal(editor.getState().dirty, false)
  assert.deepEqual(editor.getState().changedFields, [])
})

test('refresh publishes only changes to field comparisons and available transports for the same draft', async t => {
  const options: StandaloneSectionOptions = {}
  const editor = createSectionDraftEditor({ ...baseline().sections.shipping, saveUrl: '' }, options)
  editor.setValue('city', 'PARIS')
  editor.setValue('address', ' Market ')
  const notify = t.mock.fn()
  t.after(editor.subscribe(notify))
  function refresh(change: StandaloneSectionOptions, fields: string[], phase: string, canSave: boolean, canReload = false) {
    const calls = notify.mock.callCount()
    Object.assign(options, change)
    editor.refresh()
    const state = editor.getState()
    assert.deepEqual(state.changedFields, fields)
    assert.equal(state.dirty, fields.length > 0)
    assert.equal(state.phase, phase)
    assert.equal(state.canSave, canSave)
    assert.equal(state.canReload, canReload)
    assert.equal(notify.mock.callCount(), calls + 1)
  }
  function unchanged(change: StandaloneSectionOptions) {
    const before = editor.getState()
    const calls = notify.mock.callCount()
    Object.assign(options, change)
    editor.refresh()
    assert.equal(editor.getState(), before)
    assert.equal(notify.mock.callCount(), calls)
  }

  const ignoreCase = () => (a: unknown, b: unknown) => String(a).toLowerCase() === String(b).toLowerCase()
  const trim = () => (_key: string, value: unknown) => String(value).trim()
  const save = async () => ({ status: 200, data: { committed: true } })
  const load = async () => ({ status: 503 })
  unchanged({})
  refresh({ isEqual: ignoreCase() }, ['address'], 'dirty', false)
  refresh({ isEqual: undefined, normalize: trim() }, ['city'], 'dirty', false)
  refresh({ save }, ['city'], 'dirty', true)
  refresh({ save: undefined }, ['city'], 'dirty', false)
  refresh({ save }, ['city'], 'dirty', true)
  refresh({ isEqual: ignoreCase() }, [], 'idle', false)
  unchanged({ isEqual: ignoreCase(), normalize: trim(), save: () => save() })
  refresh({ normalize: undefined, load }, ['address'], 'dirty', true)
  assert.deepEqual(editor.getState().values, { city: 'PARIS', address: ' Market ' })

  await editor.save()
  assert.partialDeepStrictEqual(editor.getState(), { committed: true, reloadFailed: true, canReload: true })
  refresh({ load: undefined }, ['address'], 'error', false)
  refresh({ load }, ['address'], 'error', false, true)
  unchanged({ load: () => load(), save: () => save(), isEqual: ignoreCase() })
})

test('an explicit reversal survives a conflict even when normalized input matches the original', async () => {
  const editor = createSectionEditorState(baseline().sections.shipping, {
    normalize: (_, value) => String(value).trim().toLowerCase(),
    save: async () => ({ status: 409, data: { version: '2', values: { city: 'Berlin', address: 'Park' } } }),
  })
  editor.setValue('address', ' market ')
  editor.setValue('city', 'Rome')
  const saving = editor.save()
  editor.setValue('city', ' PARIS ')
  assert.deepEqual(editor.getState().changedFields, [])
  await saving
  editor.resolveConflict(true)
  assert.deepEqual(editor.getState().values, { city: ' PARIS ', address: 'Park' })
  assert.deepEqual(editor.getState().changedFields, ['city'])
})

test('standalone comparisons use each revision’s authorized relation labels and only differing visible scalars', async () => {
  const initial = {
    ...baseline().sections.shipping, values: {
      city: '1', speed: 'normal', depot: 'hidden-1', address: 'Market', tags: ['private'], note: 'omitted',
    },
    relations: { city: [], depot: [] },
    relationChoices: { city: [{ value: '1', label: 'Paris' }, { value: '2', label: 'Rome' }] },
  }
  const remote = {
    ...initial, snapshot: '2', relationChoices: { city: [{ value: '3', label: 'London' }] },
    values: { city: '3', speed: 'express', depot: 'hidden-2', address: 'Park', tags: ['new'], note: 'private' },
  }
  const editor = createSectionEditorState(initial, {
    save: async () => ({ status: 409, data: { sectionState: { sections: { shipping: remote }, remainderSnapshot: 'r' } } }),
  })
  editor.setValue('city', '2')
  editor.setValue('speed', 'pickup')
  editor.setValue('depot', 'hidden-3')
  editor.setValue('address', 'Park')
  await editor.save()
  const rows = () => sectionView(editor.getState(), 'en', [
    { key: 'city', label: 'City' },
    { key: 'speed', label: 'Speed', kind: 'select', options: [
      { value: 'normal', label: 'Standard' }, { value: 'express', label: 'Express' }, { value: 'pickup', label: 'Pickup' },
    ] },
    { key: 'depot', label: 'Depot' }, { key: 'address', label: 'Address' }, { key: 'tags', label: 'Tags' },
  ]).conflict
  assert.deepEqual(rows(), [
    { key: 'city', label: 'City', original: 'Paris', current: 'London', mine: 'Rome' },
    { key: 'speed', label: 'Speed', original: 'Standard', current: 'Express', mine: 'Pickup' },
    { key: 'depot', label: 'Depot', original: '—', current: '—', mine: '—' },
  ])
  editor.setValue('city', '3')
  assert.deepEqual(rows()?.map(row => row.key), ['speed', 'depot'])
})

const shipping = { ...baseline().sections.shipping, targetKey: '42' }
const freshShipping = { ...shipping, snapshot: '3', values: { city: 'Rome', address: 'Park' } }
const confirmed = { key: 'shipping', targetKey: '42', committed: true, changed: true }
const fullSave = { key: 'shipping', targetKey: '42', version: '2', values: { city: 'Rome', address: 'Market' } }
const freshRead = { status: 200, data: { version: freshShipping.snapshot, values: freshShipping.values } }

const lyon = { ...shipping, snapshot: 'v2', values: { city: 'Lyon', address: 'Market' } }
const lyonState = { revision: '2', remainderSnapshot: 'other', sections: { shipping: lyon } }
const wrongTarget = { ...lyonState, sections: { shipping: { ...lyon, targetKey: '43' } } }
const inconsistentReplies: [string, SectionResponse][] = [
  ['wrong target', { sectionState: wrongTarget }],
  ['wrong save URL', { sectionState: { ...lyonState, sections: { shipping: { ...lyon, saveUrl: url('billing') } } } }],
  ['missing section', { sectionState: { ...lyonState, sections: {} } }],
  ['different version', { sectionState: lyonState, version: 'v9', values: lyon.values }],
  ['different values', { sectionState: lyonState, version: 'v2', values: { ...lyon.values, city: 'Rome' } }],
]
for (const [problem, reply] of inconsistentReplies) {
  test(`a commit flag cannot confirm an inconsistent section reply (${problem})`, async t => {
    const load = t.mock.fn(async () => freshRead)
    const onSaved = t.mock.fn()
    const editor = createSectionDraftEditor(shipping, {
      save: async () => ({ status: 200, data: { committed: true, ...reply } }), load, onSaved,
    })
    editor.setValue('city', 'Lille')
    assert.equal(await editor.saveForLeave(), false)
    const state = editor.getState()
    assert.partialDeepStrictEqual(state, {
      phase: 'unknown', stopped: true, dirty: true, committed: false, canSave: false, reloadFailed: false,
    })
    assert.deepEqual(state.section, shipping)
    assert.deepEqual(state.values, { city: 'Lille', address: 'Market' })
    assert.equal(load.mock.callCount(), 0)
    assert.equal(onSaved.mock.callCount(), 0)
  })
}

function guardedSection(t: TestContext, options: StandaloneSectionOptions) {
  const scope = effectScope()
  t.after(() => scope.stop())
  const { window } = mock(t)
  return scope.run(() => {
    const editor = useSectionDraftEditor(shipping, options)
    const beforeLeave = t.mock.fn(() => false)
    const guard = useDraftGuard(() => editor.state.value.dirty || editor.state.value.saving, { beforeLeave })
    const canUnload = () => window.dispatchEvent(new Event('beforeunload', { cancelable: true }))
    return { ...editor, ...guard, beforeLeave, canUnload }
  })!
}

for (const reply of [
  { status: 200, data: { committed: true, sectionState: wrongTarget } },
  { status: 503 },
]) {
  test(`an unconfirmed ${reply.status} write keeps a reversal guarded on a second leave`, async t => {
    const write = Promise.withResolvers<void>()
    const save = t.mock.fn(async () => {
      await write.promise
      return reply
    })
    const load = t.mock.fn(async () => freshRead)
    const onSaved = t.mock.fn()
    const editor = guardedSection(t, { save, load, onSaved })
    editor.setValue('city', 'Lyon')
    const leaving = editor.saveForLeave()
    editor.setValue('city', 'Paris')
    assert.equal(editor.canUnload(), false)
    write.resolve()
    assert.equal(await leaving, false)
    assert.equal(await editor.requestLeave(), false)
    assert.equal(editor.beforeLeave.mock.callCount(), 1)
    assert.equal(editor.canUnload(), false)
    assert.partialDeepStrictEqual(editor.state.value, {
      phase: 'unknown', stopped: true, saving: false, dirty: true, canSave: false, committed: false,
    })
    assert.deepEqual(editor.state.value.changedFields, [])
    assert.deepEqual(editor.state.value.values, shipping.values)
    await editor.save()
    assert.equal(save.mock.callCount(), 1)
    assert.equal(load.mock.callCount(), 0)
    assert.equal(onSaved.mock.callCount(), 0)
    editor.sync(lyon)
    assert.equal(await editor.requestLeave(), true)
    assert.equal(editor.canUnload(), true)
  })
}

test('a definitive rejection releases a reversal that matches the accepted baseline', async () => {
  for (const status of [403, 422]) {
    const editor = createSectionDraftEditor(shipping, { save: async () => ({ status }) })
    editor.setValue('city', 'Lyon')
    const saving = editor.save()
    editor.setValue('city', 'Paris')
    await saving
    assert.deepEqual(editor.getState().changedFields, [])
    assert.equal(editor.getState().dirty, false)
    assert.equal(editor.getState().canSave, false)
  }
})

for (const rule of ['normalize', 'isEqual']) {
  test(`Vue tracks reactive reads inside a stable ${rule} for the current draft`, async t => {
    const enabled = ref(true)
    const raw = rule === 'normalize' ? 'Paris ' : 'PARIS'
    const save = t.mock.fn(async ({ values }: SectionRequest) => ({ status: 200, data: { version: '2', values } }))
    const editor = guardedSection(t, rule === 'normalize' ? {
      save, normalize: (_, value) => enabled.value ? String(value).trim() : value,
    } : {
      // The dependency is first read after the user edits a field.
      save, isEqual: (a, b) => a === b || (enabled.value && String(a).toLowerCase() === String(b).toLowerCase()),
    })
    editor.setValue('city', raw)
    for (const dirty of [false, true, false, true]) {
      enabled.value = !dirty
      const state = editor.state.value
      assert.equal(state.values.city, raw)
      assert.equal(state.dirty, dirty)
      assert.equal(state.phase, dirty ? 'dirty' : 'idle')
      assert.equal(state.canSave, dirty)
      assert.deepEqual(state.changedFields, dirty ? ['city'] : [])
      assert.equal(editor.canUnload(), !dirty)
      assert.equal(await editor.requestLeave(), !dirty)
      if (!dirty) await editor.save()
      assert.equal(save.mock.callCount(), 0)
    }
    assert.equal(editor.beforeLeave.mock.callCount(), 2)
    await editor.save()
    assert.equal(save.mock.callCount(), 1)
    assert.deepEqual(save.mock.calls[0].arguments[0].changes, { city: raw })
    assert.equal(editor.canUnload(), true)
  })
}

test('a synchronous Vue subscriber can expose a new comparison dependency during refresh', async t => {
  const ignore = { city: ref(false), address: ref(true) }
  const save = t.mock.fn(async ({ values }: SectionRequest) => ({ status: 200, data: { version: '2', values } }))
  const editor = guardedSection(t, {
    isEqual: (a, b, key) => a === b || (ignore[key as keyof typeof ignore].value &&
      String(a).toLowerCase() === String(b).toLowerCase()),
    save,
  })
  const stop = watch(() => editor.state.value.dirty, dirty => {
    if (!dirty) editor.setValue('address', 'MARKET')
  }, { flush: 'sync' })
  t.after(() => stop())
  editor.setValue('city', 'PARIS')
  ignore.city.value = true
  assert.equal(editor.state.value.values.address, 'MARKET')
  assert.equal(editor.state.value.canSave, false)
  ignore.address.value = false
  assert.deepEqual(editor.state.value.changedFields, ['address'])
  assert.equal(editor.state.value.canSave, true)
  assert.equal(editor.canUnload(), false)
  stop()
  await editor.save()
  assert.deepEqual(save.mock.calls[0].arguments[0].changes, { address: 'MARKET' })
})

test('Vue observes loader availability after a failed reload', async t => {
  const load = ref<StandaloneSectionOptions['load']>(async () => ({ status: 503 }))
  const editor = guardedSection(t, {
    get load() { return load.value },
    save: async () => ({ status: 200, data: confirmed }),
  })
  editor.setValue('city', 'Lyon')
  await editor.save()
  assert.equal(editor.state.value.canReload, true)
  load.value = undefined
  assert.equal(editor.state.value.canReload, false)
  load.value = async () => freshRead
  assert.equal(editor.state.value.canReload, true)
})

for (const mode of ['load', 'save', 'reload', 'retry', 'normalized write', 'custom equality']) {
  test(`a comparison change during ${mode} keeps newly significant input against the accepted baseline`, async t => {
    const ignoreSpace = ref(true)
    const raw = mode === 'normalized write' ? 'Lyon ' : 'Paris '
    const values = { city: raw.trim(), address: 'New' }
    const latest = { status: 200, data: { version: '2', values } }
    const pending = Promise.withResolvers<typeof latest>()
    const save = t.mock.fn<NonNullable<StandaloneSectionOptions['save']>>(async ({ values }) => ({
      status: 200, data: { version: '3', values },
    }))
    const load = t.mock.fn<NonNullable<StandaloneSectionOptions['load']>>(() => pending.promise)
    if (mode === 'reload' || mode === 'retry') save.mock.mockImplementationOnce(async () => ({ status: 200, data: confirmed }))
    else if (mode !== 'load') save.mock.mockImplementationOnce(() => pending.promise)
    if (mode === 'retry') load.mock.mockImplementationOnce(async () => ({ status: 503 }))
    const editor = guardedSection(t, mode === 'custom equality' ? {
      save, load, isEqual: (a, b) => a === b || (ignoreSpace.value && String(a).trim() === String(b).trim()),
    } : {
      save, load, normalize: (_, value) => ignoreSpace.value ? String(value).trim() : value,
    })
    editor.setValue('city', raw)
    if (mode !== 'load') editor.setValue('address', 'New')
    const first = mode === 'load' ? editor.load() : editor.saveForLeave()
    await setImmediate()
    if (mode === 'retry') assert.equal(await first, false)
    if (mode !== 'load') {
      assert.deepEqual(save.mock.calls[0].arguments[0].changes, mode === 'normalized write' ? values : { address: 'New' })
    }
    ignoreSpace.value = false
    assert.ok(editor.state.value.changedFields?.includes('city'))
    pending.resolve(latest)
    if (mode === 'retry') await editor.load()
    else if (mode === 'load') await first
    else assert.equal(await first, false)
    assert.deepEqual(editor.state.value.section.values, values)
    assert.deepEqual(editor.state.value.values, { city: raw, address: 'New' })
    assert.deepEqual(editor.state.value.changedFields, ['city'])
    assert.equal(editor.canUnload(), false)
    assert.equal(save.mock.callCount(), mode === 'load' ? 0 : 1)
    await editor.save()
    assert.deepEqual(save.mock.calls.at(-1)!.arguments[0].changes, { city: raw })
    assert.equal(editor.canUnload(), true)
  })
}

for (const edit of ['save', 'reload', 'reload failure', 'none']) {
  const scenario = edit === 'none' ? 'disables retry during reads' : `guards a reversal during ${edit}`
  test(`commit-only recovery ${scenario} until the committed baseline arrives`, async t => {
    const write = Promise.withResolvers<void>()
    const read = Promise.withResolvers<void>()
    const save = t.mock.fn(async () => {
      await write.promise
      return { status: 200, data: { committed: true } }
    })
    const load = t.mock.fn<NonNullable<StandaloneSectionOptions['load']>>(async () => ({
      status: 200, data: { version: lyon.snapshot, values: lyon.values },
    }))
    load.mock.mockImplementationOnce(async () => {
      await read.promise
      return { status: 503 }
    })
    const onSaved = t.mock.fn()
    const editor = createSectionDraftEditor(shipping, { save, load, onSaved })
    const guarded = { dirty: true, canSave: false, committed: true }
    editor.setValue('city', 'Lyon')
    const saving = editor.save()
    assert.equal(editor.getState().saving, true)
    if (edit === 'save') {
      editor.setValue('city', 'Paris')
      assert.partialDeepStrictEqual(editor.getState(), { dirty: true, saving: true, canSave: false })
      assert.deepEqual(editor.getState().changedFields, [])
    }
    write.resolve()
    await setImmediate()
    if (edit === 'reload') editor.setValue('city', 'Paris')
    assert.partialDeepStrictEqual(editor.getState(), { ...guarded, loading: true, canReload: false })
    read.resolve()
    await saving
    if (edit === 'reload failure') editor.setValue('city', 'Paris')
    const failed = { ...guarded, loading: false, reloadFailed: true, canReload: true }
    assert.partialDeepStrictEqual(editor.getState(), failed)
    if (edit !== 'none') assert.equal(editor.getState().values.city, 'Paris')

    load.mock.mockImplementationOnce(async () => ({ status: 503 }))
    const retry = editor.load()
    assert.partialDeepStrictEqual(editor.getState(), { ...guarded, loading: true, canReload: false })
    await retry
    assert.partialDeepStrictEqual(editor.getState(), failed)
    assert.equal(onSaved.mock.callCount(), 0)
    const recovery = editor.load()
    assert.partialDeepStrictEqual(editor.getState(), { ...guarded, loading: true, canReload: false })
    await recovery
    const state = editor.getState()
    const reversed = edit !== 'none'
    assert.deepEqual(state.section, lyon)
    assert.equal(state.values.city, reversed ? 'Paris' : 'Lyon')
    assert.deepEqual(state.changedFields, reversed ? ['city'] : [])
    assert.partialDeepStrictEqual(state, {
      phase: reversed ? 'dirty' : 'idle', dirty: reversed, canSave: reversed, committed: false, reloadFailed: false, canReload: false,
    })
    assert.equal(save.mock.callCount(), 1)
    assert.equal(load.mock.callCount(), 3)
    assert.equal(onSaved.mock.callCount(), 1)
  })
}

test('save for leave waits for the read and rejects newer edits even if the latest values match', async () => {
  for (const edit of ['none', 'save', 'reload']) {
    const read = Promise.withResolvers<typeof freshRead>()
    const editor = createSectionDraftEditor(shipping, {
      save: async () => ({ status: 200, data: fullSave }), reloadAfterSave: true, load: () => read.promise,
    })
    editor.setValue('city', 'Rome')
    const leaving = editor.saveForLeave()
    if (edit === 'save') {
      editor.setValue('address', 'New')
      editor.setValue('address', 'Market')
    }
    await setImmediate()
    assert.partialDeepStrictEqual(editor.getState(), { loading: true, committed: true, canSave: false })
    if (edit === 'reload') editor.setValue('address', 'Park')
    read.resolve(freshRead)
    assert.equal(await leaving, edit === 'none')
    const state = editor.getState()
    assert.deepEqual(state.section, freshShipping)
    assert.equal(state.values.address, edit === 'save' ? 'Market' : 'Park')
    assert.equal(state.dirty, edit === 'save')
  }
})

async function failedReply(failure: 503 | 'network' | 'malformed') {
  if (failure === 'network') throw new TypeError('Offline')
  if (failure === 'malformed') return { status: 200, data: { version: 'bad', values: { city: 'Partial' } } }
  return { status: failure }
}

for (const failure of [503, 'network', 'malformed'] as const) {
  for (const reloadAfterSave of [false, true]) {
    const mode = reloadAfterSave ? 'reloadAfterSave' : 'explicit commit'
    test(`${mode} keeps newer edits and retries only the read after a ${failure} failure`, async t => {
      const result = reloadAfterSave ? fullSave : confirmed
      const save = t.mock.fn(async () => ({ status: 200, data: result }))
      const read = Promise.withResolvers<void>()
      const load = t.mock.fn<NonNullable<StandaloneSectionOptions['load']>>(async () => freshRead)
      load.mock.mockImplementationOnce(async () => {
        await read.promise
        return failedReply(failure)
      })
      const onSaved = t.mock.fn()
      const editor = createSectionDraftEditor(shipping, { save, load, onSaved, reloadAfterSave })
      const phases: string[] = []
      t.after(editor.subscribe(() => phases.push(editor.getState().phase)))
      editor.setValue('city', 'Rome')
      const leaving = editor.saveForLeave()
      editor.setValue('city', 'Berlin')
      await setImmediate()
      assert.partialDeepStrictEqual(editor.getState(), { committed: true, loading: true, saving: false, canSave: false })
      assert.equal(editor.getState().section.snapshot, reloadAfterSave ? '2' : shipping.snapshot)
      editor.setValue('address', 'New address')
      assertResetsBlocked(editor)
      await editor.save()
      assert.equal(await editor.saveForLeave(), false)
      read.resolve()
      assert.equal(await leaving, false)
      const failed = editor.getState()
      assert.partialDeepStrictEqual(failed, {
        phase: 'error', committed: true, reloadFailed: true, canReload: true, stopped: false, canSave: false,
        loading: false, saving: false, dirty: true,
      })
      assert.deepEqual(failed.values, { city: 'Berlin', address: 'New address' })
      assert.match(failed.message, /saved.*reload/i)
      assertResetsBlocked(editor)
      await editor.save()
      assert.equal(await editor.saveForLeave(), false)
      assert.equal(save.mock.callCount(), 1)
      assert.equal(load.mock.callCount(), 1)
      assert.equal(onSaved.mock.callCount(), 0)
      const retry = editor.load()
      assert.equal(editor.getState().loading, true)
      await Promise.all([retry, editor.load(), editor.save()])
      assert.equal(save.mock.callCount(), 1)
      assert.equal(load.mock.callCount(), 2)
      assert.equal(phases.includes('unknown'), false)
      const recovered = editor.getState()
      assert.deepEqual(recovered.section, freshShipping)
      assert.deepEqual(recovered.values, { city: 'Berlin', address: 'New address' })
      assert.deepEqual(recovered.changedFields, ['city', 'address'])
      assert.partialDeepStrictEqual(recovered, {
        phase: 'dirty', committed: false, reloadFailed: false, canReload: false, stopped: false, canSave: true, message: '',
      })
      assert.equal(onSaved.mock.callCount(), 1)
      assert.deepEqual(onSaved.mock.calls[0].arguments, [freshShipping, result])
      assert.equal(onSaved.mock.calls[0].arguments[1], result)
      editor.reset()
      assert.deepEqual(editor.getState().values, freshShipping.values)
      await editor.load()
      assert.equal(load.mock.callCount(), 3)
      assert.equal(onSaved.mock.callCount(), 1)
    })
  }
}

for (const status of ['missing', 401, 403, 404, 419] as const) {
  test(`a committed save with a ${status} read requires a fresh descriptor before writing again`, async t => {
    const save = t.mock.fn(async () => ({ status: 200, data: { committed: true } }))
    const load = t.mock.fn(async () => ({ status: Number(status) }))
    const onSaved = t.mock.fn()
    const editor = createSectionDraftEditor(shipping, { save, load: status === 'missing' ? undefined : load, onSaved })
    editor.setValue('city', 'Rome')
    assert.equal(await editor.saveForLeave(), false)
    const stopped = editor.getState()
    assert.partialDeepStrictEqual(stopped, {
      phase: 'error', committed: true, reloadFailed: true, canReload: false, stopped: true, canSave: false,
    })
    assertResetsBlocked(editor)
    editor.setValue('city', 'Berlin')
    await editor.load()
    await editor.save()
    assert.equal(await editor.saveForLeave(), false)
    assert.equal(editor.getState(), stopped)
    assert.equal(load.mock.callCount(), status === 'missing' ? 0 : 1)
    assert.equal(save.mock.callCount(), 1)
    assert.equal(onSaved.mock.callCount(), 0)
    editor.sync(freshShipping)
    assert.partialDeepStrictEqual(editor.getState(), {
      phase: 'idle', committed: false, reloadFailed: false, stopped: false, dirty: false,
    })
    editor.setValue('city', 'Berlin')
    assert.equal(editor.getState().canSave, true)
  })
}

for (const failure of [503, 'network', 'malformed', 'key', 'targetKey'] as const) {
  test(`an unconfirmed save (${failure}) stops without scheduling a read`, async t => {
    const save = t.mock.fn(async () => failure === 'key' || failure === 'targetKey'
      ? { status: 200, data: { ...confirmed, [failure]: 'other' } }
      : failedReply(failure))
    const load = t.mock.fn(async () => freshRead)
    const onSaved = t.mock.fn()
    const editor = createSectionDraftEditor(shipping, { save, load, onSaved, reloadAfterSave: true })
    editor.setValue('city', 'Rome')
    assert.equal(await editor.saveForLeave(), false)
    const state = editor.getState()
    assert.partialDeepStrictEqual(state, { phase: 'unknown', stopped: true, canSave: false })
    assert.ok(!state.committed && !state.reloadFailed && !state.canReload)
    assert.deepEqual(state.section, shipping)
    assert.equal(state.values.city, 'Rome')
    assertResetsBlocked(editor)
    await editor.load()
    await editor.save()
    assert.equal(save.mock.callCount(), 1)
    assert.equal(load.mock.callCount(), 0)
    assert.equal(onSaved.mock.callCount(), 0)
  })
}

test('sync retires a committed read without reporting success for the wrong record', async t => {
  const read = Promise.withResolvers<typeof freshRead>()
  const load = t.mock.fn((_request: SectionRequest) => read.promise)
  const onSaved = t.mock.fn()
  const editor = createSectionDraftEditor(shipping, { save: async () => ({ status: 200, data: confirmed }), load, onSaved })
  editor.setValue('city', 'Rome')
  const leaving = editor.saveForLeave()
  await setImmediate()
  assert.equal(editor.getState().committed, true)
  const other = { ...shipping, targetKey: '43' }
  editor.sync(other)
  assert.equal(load.mock.calls[0].arguments[0].signal.aborted, true)
  read.resolve(freshRead)
  assert.equal(await leaving, false)
  assert.deepEqual(editor.getState().section, other)
  assert.equal(editor.getState().committed, false)
  assert.equal(onSaved.mock.callCount(), 0)
})
