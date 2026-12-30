import assert from 'node:assert/strict'
import test from 'node:test'
import { createTypedSettingsEditor, type TypedSettings } from '../src/shared/typedSettings.ts'

const settings: TypedSettings = {
  id: 'mail', title: 'Mail', url: '/desk/settings/mail', saveUrl: '/desk/settings/mail', revision: '1',
  fields: [{ key: 'secret', label: 'Secret', kind: 'password', read: true, create: true, update: true,
    filter: false, required: false, nullable: true }],
  values: { secret: '' },
}

test('typed settings only approve leave for a redacted and versioned projection', async t => {
  Object.defineProperty(globalThis, 'window', { configurable: true, value: { location: { href: 'https://panel.test' + settings.url } } })
  Object.defineProperty(globalThis, 'document', { configurable: true, value: {
    querySelector: (name: string) => name.includes('flint-base-path') ? { content: '/desk' } : null,
  } })
  t.after(() => {
    Reflect.deleteProperty(globalThis, 'window')
    Reflect.deleteProperty(globalThis, 'document')
  })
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
