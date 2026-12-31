import assert from 'node:assert/strict'
import test from 'node:test'
import type { FormProps } from '../src/shared/contracts.ts'
import type { EditorState } from '../src/shared/editor.ts'
import type { FormField } from '../src/shared/formRules.ts'
import type { ActionDraft } from '../src/shared/recordActions.ts'
import { actionTextTool, createTextTool, formTextTool, type TextInput } from '../src/shared/textTool.ts'

const tool = () => {}
const slots = { 'flint.text-tool.note': tool }
const field: FormField = {
  key: 'name', kind: 'text', label: 'Name', textTool: 'note', read: true, create: true, update: true,
  nullable: false, required: false, filter: false,
}
const props = { mode: 'create', submitUrl: '/save', resource: { url: '/items' } } as FormProps
const state = { values: {} } as EditorState

test('only an explicitly registered own slot can extend an active writable text control', () => {
  const bind = (change: Partial<FormField> = {}, patch: Partial<EditorState> = {}) =>
    formTextTool(slots, { ...field, ...change }, props, { ...state, ...patch }, true, 'en')
  assert.equal(bind()?.component, tool)
  assert.notEqual(bind({ translationInput: { locale: 'en', source: 'title', sourceLocale: 'en' } })?.key, bind()?.key)
  assert.equal(bind({ kind: 'textarea' })?.component, tool)
  for (const kind of ['integer', 'password', 'html', 'richtext', 'select', 'markdown', 'action_file']) assert.equal(bind({ kind }), undefined)
  for (const change of [{ inactive: true }, { concealed: true }, { computed: true }, { component: 'custom' }, { read: false },
    { create: false }, { choiceMode: 'local' as const }, { slug: { sources: [] } }, { upload: {} }, { repeater: {} },
    { translationInput: { locale: 'ru', source: 'title', sourceLocale: 'en' } }]) {
    assert.equal(bind(change as Partial<FormField>), undefined)
  }
  assert.equal(formTextTool({}, field, props, state, true), undefined)
  assert.equal(formTextTool(Object.create(slots), field, props, state, true), undefined)
  for (const textTool of [undefined, '', 'X', 'x.js', 'a/b', 'x:y', '__proto__', 'x'.repeat(65)]) {
    assert.equal(formTextTool({ ['flint.text-tool.' + textTool]: tool }, { ...field, textTool }, props, state, true), undefined)
  }
  for (const patch of [{ busy: true }, { committed: true }, { conflict: {} }, { draft: { pending: true } },
    { section: { pending: 'notes' } }, { wizard: { pending: 'check' } }]) {
    assert.equal(bind({}, patch as Partial<EditorState>), undefined)
  }
  assert.equal(formTextTool(slots, field, props, state, false), undefined)
  assert.equal(formTextTool(slots, field, { ...props, submitUrl: undefined }, state, true), undefined)
  const edit = { ...props, mode: 'edit' as const, record: { id: '1', revision: 'r1', values: {} } }
  assert.equal(formTextTool(slots, { ...field, update: false }, edit, state, true), undefined)
  const key = formTextTool(slots, field, edit, state, true)?.key
  for (const record of [{ ...edit.record, id: '2' }, { ...edit.record, revision: 'r2' }]) {
    assert.notEqual(formTextTool(slots, field, { ...edit, record }, state, true)?.key, key)
  }
  assert.notEqual(bind()?.version, bind({}, { values: {} })?.version)
})

test('a stopped wizard cannot restart a tool when a rejected check is no longer pending', () => {
  const stopped = { ...state, wizard: { step: 'intro', stopped: true } }
  assert.equal(formTextTool(slots, field, props, stopped, true), undefined)
})

test('snapshot concurrency revokes the target even when no revision column is used', () => {
  const binding = (snapshot: string) => formTextTool(slots, field, {
    ...props, mode: 'edit', record: { id: '1', snapshot, values: {} },
  }, state, true)
  assert.notEqual(binding('prior')?.key, binding('new')?.key)
})

test('row identity, grants and resolver state govern a single-record action tool', () => {
  const row = { id: '1', revision: 'r1' }
  const control = { action: { key: 'comment' }, row, records: [row], url: '/actions/comment' }
  const draft = { control, values: {} } as ActionDraft
  assert.equal(actionTextTool(slots, field, draft, false)?.component, tool)
  for (const patch of [{ disabled: 'Denied' }, { collection: true }, { url: '' }, { row: undefined }, { records: [] },
    { records: [row, row] }, { records: [{ ...row, revision: 'r2' }] }, { records: [{ ...row, id: '2' }] }]) {
    assert.equal(actionTextTool(slots, field, { ...draft, control: { ...draft.control, ...patch } }, false), undefined)
  }
  for (const resolution of [{ pending: true }, { retry() {} }]) {
    assert.equal(actionTextTool(slots, field, { ...draft, resolution }, false), undefined)
  }
  assert.equal(actionTextTool(slots, field, draft, true), undefined)
})

function fixture(value = 'A', options = {}, tagName = 'INPUT') {
  const view = Object.assign(new EventTarget(), { requestAnimationFrame: (fn: () => void) => fn() })
  const doc = Object.assign(new EventTarget(), { defaultView: view, hidden: false, activeElement: null as EventTarget | null })
  const element = Object.assign(new EventTarget(), {
    value, tagName, form: new EventTarget(), ownerDocument: doc, isConnected: true, focused: false, disabled: false,
    selectionStart: 0, selectionEnd: 0, closest: () => null, matches: () => element.disabled,
    focus() { doc.activeElement = element; element.focused = true; element.dispatchEvent(new Event('focus')) },
    setSelectionRange(start: number, end: number) { this.selectionStart = start; this.selectionEnd = end },
  })
  const edits: string[] = []
  const controller = createTextTool()
  const attach = () => controller.attach(element as unknown as TextInput, options, value => {
    edits.push(value)
    // Applying a different value to a native field places its caret at the end.
    if (element.value !== value) {
      element.value = value
      element.setSelectionRange(value.length, value.length)
    }
  })
  const detach = attach()
  const select = (start: number, end = start) => {
    element.focus()
    element.setSelectionRange(start, end)
    element.focused = false
  }
  return { element, doc, view, edits, controller, attach, detach, select, begin: () => controller.begin()! }
}

test('insert uses the original UTF-16 range and returns focus after the fragment exactly once', () => {
  for (const [start, end, expected, cursor] of [
    [0, 0, '🪶A😀B', 2], [1, 1, 'A🪶😀B', 3], [4, 4, 'A😀B🪶', 6], [1, 3, 'A🪶B', 3],
  ] as const) {
    const { select, begin, element, edits } = fixture('A😀B')
    select(start, end)
    const draft = begin()
    select(0)
    assert.equal(draft.insert('🪶'), 'applied')
    assert.equal(draft.insert('again'), 'stale')
    assert.deepEqual(edits, [expected])
    assert.equal(element.focused, true)
    assert.deepEqual([element.selectionStart, element.selectionEnd], [cursor, cursor])
  }
  for (const [tag, expected] of [['INPUT', 'A a b c d '], ['TEXTAREA', 'A a\nb\nc\nd ']]) {
    const { begin, edits } = fixture('A', {}, tag)
    assert.equal(begin().insert(' a\r\nb\rc\nd '), 'applied')
    assert.deepEqual(edits, [expected])
  }
})

test('a selection or caret moved before the next frame wins over the previous insertion', () => {
  for (const tag of ['INPUT', 'TEXTAREA']) {
    for (const [at, start, end, expected] of [[4, 0, 5, 'A😀C'], [1, 0, 0, 'A😀CAX😀C']] as const) {
      const { view, element, select, begin } = fixture('A😀C', {}, tag)
      const frames: (() => void)[] = []
      view.requestAnimationFrame = callback => { frames.push(callback) }
      select(at)
      assert.equal(begin().insert('X'), 'applied')
      element.setSelectionRange(start, end)
      for (const frame of frames) frame()
      const typed = element.value.slice(0, element.selectionStart) + 'A😀C' + element.value.slice(element.selectionEnd)
      assert.equal(typed, expected, tag)
    }
  }
})

test('strict limits count code points, preserve edits and allow retry or shortening a legacy value', () => {
  const strict = { maxLength: 3, strictLimit: true }
  for (const text of ['😀', '😀x']) {
    const { begin, edits } = fixture('A', strict)
    const draft = begin()
    assert.equal(draft.insert(' \n'), 'empty')
    assert.equal(draft.insert('😀xy'), 'limit')
    assert.deepEqual(edits, [])
    assert.equal(draft.insert(text), 'applied')
    assert.deepEqual(edits, ['A' + text])
  }
  const legacy = fixture('123456', strict)
  legacy.select(0, 3)
  assert.equal(legacy.begin().insert('xy'), 'applied')
  assert.deepEqual(legacy.edits, ['xy456'])
  assert.equal(fixture('A', { maxLength: 1 }).begin().insert('ok'), 'applied')
})

test('an edit A → B → A revokes the old result even if the visible text matches', () => {
  const { begin, element, edits } = fixture()
  const draft = begin()
  for (const value of ['B', 'A']) {
    element.value = value
    element.dispatchEvent(new Event('input'))
  }
  draft.insert('late')
  assert.equal(element.value, 'A', 'late insertion replaced a newer edit')
  assert.deepEqual(edits, [])
  assert.equal(draft.signal.aborted, true)
})

test('revoke before cleanup on reset, submit, navigation, replacement and cancellation', () => {
  for (const event of ['reset', 'submit', 'visibilitychange', 'pagehide', 'detach', 'cancel']) {
    const { begin, element, doc, view, edits, attach, detach } = fixture()
    const old = begin()
    let reentrant
    old.signal.addEventListener('abort', () => { reentrant = old.insert('reentrant') })
    if (event === 'detach') {
      detach()
      assert.equal(begin(), null)
      attach()
    } else if (event === 'cancel') old.cancel()
    else (event === 'visibilitychange' ? doc : event === 'pagehide' ? view : element.form).dispatchEvent(new Event(event))
    assert.equal(reentrant, 'stale', event)
    assert.equal(old.insert('late'), 'stale')
    const previous = begin()
    const latest = begin()
    assert.equal(previous.signal.aborted, true)
    old.cancel()
    previous.cancel()
    assert.equal(latest.insert('ok'), 'applied')
    assert.deepEqual(edits, ['Aok'])
  }
})

test('the target is checked again at the actual point of insertion', () => {
  for (const patch of [{ isConnected: false }, { disabled: true }, { closest: () => ({}) }, { readOnly: true }, { value: 'server' }]) {
    const { element, begin, edits } = fixture()
    const draft = begin()
    Object.assign(element, patch)
    assert.equal(draft.insert('late'), 'stale')
    assert.equal(draft.signal.aborted, true)
    assert.deepEqual(edits, [])
    if (!patch.value) assert.equal(begin(), null)
  }
})

test('an abort listener cannot start an orphaned session during replacement', () => {
  const { begin, element } = fixture()
  const first = begin()
  let reentrant
  first.signal.addEventListener('abort', () => { reentrant = begin() })
  const current = begin()
  assert.equal(reentrant, null)
  element.dispatchEvent(new Event('input'))
  assert.equal(current.signal.aborted, true)
})

test('temporary inactivity preserves the selection only for the same native field and record', () => {
  const { element, detach, select, begin } = fixture('abcdef')
  select(2, 4)
  const first = begin()
  detach()
  const apply = (key: string) => {
    const controller = createTextTool(key)
    let result
    const release = controller.attach(element as unknown as TextInput, {}, next => { result = next })
    assert.equal(controller.begin()!.insert('X'), 'applied')
    release()
    return result
  }
  element.ownerDocument.activeElement = null
  assert.equal(first.insert('late'), 'stale')
  assert.equal(apply(''), 'abXef')
  // The host reuses this input for another record with its own original value.
  element.value = 'abcdef'
  element.setSelectionRange(2, 4)
  element.ownerDocument.activeElement = null
  assert.equal(apply('other'), 'abcdefX')
})
