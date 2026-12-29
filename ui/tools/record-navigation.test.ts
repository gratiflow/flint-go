import assert from 'node:assert/strict'
import test from 'node:test'
import { setImmediate } from 'node:timers/promises'

import { recordResults, searchMessage, searchOptions, selectedResultIndex, workspaceShortcut } from '../src/shared/recordNavigation.ts'

test('record search reports pending, empty and unavailable results independently of local matches', () => {
  assert.equal(searchMessage('idle', 0), 'No matching pages.')
  assert.equal(searchMessage('loading', 0), 'Searching records…')
  assert.equal(searchMessage('ready', 0), 'No matching pages or records.')
  assert.equal(searchMessage('loading', 1), undefined)
  assert.equal(searchMessage('ready', 1), undefined)
  assert.equal(searchMessage('failed', 1), 'Record search unavailable.')
  assert.equal(searchMessage('failed', 0), 'Record search unavailable.')
})

test('record search debounces edits and ignores late replies after cancellation', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  Object.assign(globalThis, { window: { location: { href: 'https://panel.test/admin' }, setTimeout, clearTimeout } })
  t.after(() => Reflect.deleteProperty(globalThis, 'window'))
  const props = { recordNavigation: { url: '/navigation/records', resources: ['products'], badgeSeconds: 0 } }
  const receive = t.mock.fn()
  const late = Promise.withResolvers<Response>()
  const request = t.mock.method(globalThis, 'fetch', () => late.promise)
  assert.equal(recordResults(props, ' ', receive), undefined)
  const cancel = recordResults(props, 'D', receive)
  t.mock.timers.tick(199)
  cancel!()
  const abort = recordResults(props, ' DEMO-LAMP ', receive)
  t.mock.timers.tick(199)
  assert.equal(request.mock.callCount(), 0)
  t.mock.timers.tick(1)
  assert.equal(request.mock.callCount(), 1)
  const [url, options] = request.mock.calls[0].arguments
  assert.equal(String(url), 'https://panel.test/navigation/records?q=DEMO-LAMP')
  assert.equal(options?.credentials, 'same-origin')
  abort!()
  assert.equal(options?.signal?.aborted, true)

  request.mock.mockImplementationOnce(async () => Response.json({ items: [] }))
  recordResults(props, 'missing-lamp', receive)
  t.mock.timers.tick(200)
  await setImmediate()
  assert.deepEqual(receive.mock.calls.map(call => call.arguments), [[[]]])
  late.resolve(Response.json({ items: [{ title: 'Signal Lamp' }] }))
  await setImmediate()
  assert.equal(receive.mock.callCount(), 1)

  request.mock.mockImplementationOnce(async () => new Response(null, { status: 503 }))
  recordResults(props, 'Demo products', receive)
  t.mock.timers.tick(200)
  await setImmediate()
  assert.deepEqual(receive.mock.calls.map(call => call.arguments), [[[]], [[], true]])
})

test('an explicit selection follows the page when recent records arrive', () => {
  const props = { searchItems: [
    { title: 'Demo products', url: '/products' },
    { title: 'Demo sellers', url: '/sellers' },
  ] }
  const records = [{ title: 'Lamp', group: 'Products', url: '/products/1' }]
  const selected = props.searchItems[1].url
  const recent = searchOptions(props, 'en', '', records)
  assert.equal(selectedResultIndex(recent, selected), 2)
  assert.equal(selectedResultIndex(recent), 0)
  const matches = searchOptions(props, 'en', 'demo', records)
  assert.equal(selectedResultIndex(matches, selected), 1)
  assert.equal(selectedResultIndex(matches, '/gone'), 0)
})

test('save only reaches the dialog containing both focus and the keyboard event', t => {
  let clicks = 0
  class Dialog {
    matches(selector: string) { return selector.includes('dialog') }
    closest() { return this }
    querySelector() { return this === editor ? { closest: () => editor, click: () => { clicks++ } } : null }
  }
  const editor = new Dialog()
  const preview = new Dialog()
  const doc = { querySelector: () => editor, activeElement: preview }
  Object.assign(globalThis, { document: doc, HTMLElement: Dialog })
  t.after(() => {
    Reflect.deleteProperty(globalThis, 'document')
    Reflect.deleteProperty(globalThis, 'HTMLElement')
  })
  function save(dialog: Dialog) {
    workspaceShortcut({
      key: 's', ctrlKey: true, composedPath: () => [dialog], preventDefault() {},
    } as unknown as KeyboardEvent, () => assert.fail('unexpected help'))
  }
  save(preview)
  save(editor)
  assert.equal(clicks, 0)
  doc.activeElement = editor
  save(editor)
  assert.equal(clicks, 1)
})
