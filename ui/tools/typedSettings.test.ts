import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'
import { createTypedSettingsEditor, type TypedSettings } from '../src/shared/typedSettings.ts'

const settings: TypedSettings = {
  id: 'mail', title: 'Mail', url: '/desk/settings/mail', saveUrl: '/desk/settings/mail', revision: '1',
  fields: [{ key: 'secret', label: 'Secret', kind: 'password', read: true, create: true, update: true,
    filter: false, required: false, nullable: true }],
  values: { secret: '' },
}

function installPanel(t: TestContext) {
  Object.defineProperty(globalThis, 'window', { configurable: true, value: { location: { href: 'https://panel.test' + settings.url } } })
  Object.defineProperty(globalThis, 'document', { configurable: true, value: {
    querySelector: (name: string) => name.includes('flint-base-path') ? { content: '/desk' } : null,
  } })
  t.after(() => {
    Reflect.deleteProperty(globalThis, 'window')
    Reflect.deleteProperty(globalThis, 'document')
  })
}

test('typed settings adopt fresh clean values but preserve the draft revision through reload and conflict', async t => {
  installPanel(t)
  const editor = createTypedSettingsEditor(settings)
  const fresh = { ...settings, revision: '2', hasSavedValues: { secret: true } }
  editor.sync(fresh)
  assert.equal(editor.getState().savedSecrets.secret, true)
  editor.change('secret', 'draft')
  const draft = editor.getState()
  editor.sync({ ...settings, revision: '3' })
  assert.equal(editor.getState(), draft)
  assert.equal(draft.values.secret, 'draft')

  const requests: unknown[] = []
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    requests.push(JSON.parse(String(init.body)))
    return Response.json({ message: 'Conflict' }, { status: 409 })
  })
  assert.equal(await editor.save(), false)
  editor.sync({ ...settings, revision: '4' })
  assert.equal(editor.getState().message, 'Conflict')
  assert.equal(editor.getState().values.secret, 'draft')
  assert.equal(editor.getState().disabled, true)
  assert.equal(await editor.save(), false)
  assert.deepEqual(requests, [{ revision: '2', values: { secret: 'draft' } }])
})

test('typed settings keep one pending save through reload and cancel it on replacement or disposal', async t => {
  installPanel(t)
  let signal: AbortSignal | undefined
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    signal = init.signal ?? undefined
    return Response.json({ revision: '2', values: { secret: '' }, hasSavedValues: { secret: true } })
  })
  for (const action of ['reload', 'replace', 'revoke', 'dispose']) {
    const editor = createTypedSettingsEditor(settings)
    const dispose = editor.subscribe(() => {})
    const saving = editor.save()
    editor.sync({ ...settings, revision: '3' })
    assert.equal(editor.getState().busy, true)
    assert.equal(signal?.aborted, false)
    assert.equal(await editor.save(), false)
    if (action === 'replace') editor.sync({ ...settings, id: 'other' })
    if (action === 'revoke') editor.sync({ ...settings, saveUrl: undefined })
    if (action === 'dispose') dispose()
    assert.equal(signal?.aborted, action !== 'reload')
    assert.equal(await saving, action === 'reload')
    assert.equal(editor.getState().busy, false)
    assert.equal(!!editor.getState().savedSecrets.secret, action === 'reload')
    dispose()
  }
})

test('typed settings never transfer a secret draft across targets or changes to field access', () => {
  for (const patch of [
    { id: 'other' }, { url: '/desk/other' }, { saveUrl: '/desk/other' }, { saveUrl: undefined },
    { fields: [] }, { fields: [{ ...settings.fields[0], update: false }] },
    { fields: [{ ...settings.fields[0], kind: 'text' }] },
  ]) {
    const editor = createTypedSettingsEditor(settings)
    editor.change('secret', 'draft')
    editor.sync({ ...settings, ...patch })
    assert.equal(editor.getState().dirty, false)
    assert.equal(editor.getState().values.secret, '')
    assert.equal(editor.getState().disabled, 'saveUrl' in patch && !patch.saveUrl)
  }
})

test('typed settings only approve leave for a redacted and versioned projection', async t => {
  installPanel(t)
  const responses = [
    Response.json({ errors: { secret: 'Too short.' } }, { status: 422 }),
    Response.json({ revision: '2', values: { secret: '' }, hasSavedValues: { secret: true } }),
    Response.json({ message: 'Conflict' }, { status: 409 }),
    Response.json({ revision: '3', values: { secret: 'unexpected' } }),
    Response.json({ values: { secret: '' } }),
    Response.json({ message: 'Denied' }, { status: 403 }),
    new Response(null, { status: 503 }),
  ]
  const requests: unknown[] = []
  t.mock.method(globalThis, 'fetch', async (_url: string, init: RequestInit) => {
    requests.push(JSON.parse(String(init.body)))
    return responses.shift()!
  })
  const editor = createTypedSettingsEditor(settings)
  editor.change('secret', 'a')
  assert.equal(await editor.save(), false)
  assert.equal(editor.getState().errors.secret, 'Too short.')
  assert.equal(editor.getState().dirty, true)
  editor.change('secret', 'corrected')
  assert.equal(await editor.save(), true)
  assert.equal(editor.getState().values.secret, '')
  assert.equal(editor.getState().savedSecrets.secret, true)
  assert.equal(editor.getState().dirty, false)
  editor.change('secret', 'another')
  assert.equal(await editor.save(), false)
  assert.equal(editor.getState().disabled, true)
  assert.deepEqual(requests[2], { revision: '2', values: { secret: 'another' } })
  for (const reason of ['unredacted', 'incomplete', 'denied', 'unknown']) {
    const next = createTypedSettingsEditor(settings)
    next.change('secret', 'draft')
    assert.equal(await next.save(), false, reason)
    assert.equal(next.getState().values.secret, 'draft')
    assert.equal(next.getState().disabled, true)
    assert.equal(await next.save(), false, reason)
  }
  assert.equal(requests.length, 7)
})
