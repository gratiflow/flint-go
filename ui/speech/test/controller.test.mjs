import assert from 'node:assert/strict'
import { test } from 'node:test'
import { createPanel } from '../dist/controller.js'
import { view } from '../dist/view.js'
import { speechExtension, withSpeech } from '@gratiflow/flint-speech/build'

function fixture(options = {}) {
  const calls = { loads: 0, checks: 0, captures: [], stops: 0, releases: 0, revoked: 0, inserts: [] }
  const engine = {
    canRecord: true,
    speech: {
      capabilities: { size: 125, languages: ['ru', 'en', 'uk'] },
      supported: () => true,
      isReady: async () => { calls.checks++; return true },
    },
    async startCapture(_, request) {
      calls.captures.push(request)
      return {
        cancel() { calls.releases++ },
        async stop() { calls.stops++; return { text: 'final', audio: { blob: new Blob() } } },
      }
    },
  }
  const createField = createPanel(options, async () => { calls.loads++; return engine })
  const target = new AbortController()
  function begin() {
    return {
      signal: target.signal,
      cancel() { calls.revoked++; target.abort() },
      insert(text) {
        calls.inserts.push(text)
        if (!text.trim()) return 'empty'
        return text.length > 10 ? 'limit' : 'applied'
      },
    }
  }
  return { calls, engine, first: createField(), second: createField(), target, begin }
}

test('loads on explicit open, shares an in-flight check and discards an abandoned owner', async () => {
  const { calls, engine, first, second } = fixture()
  assert.equal(first.state().stage, 'idle')
  assert.equal(calls.loads, 0)
  const check = Promise.withResolvers()
  engine.speech.isReady = () => { calls.checks++; return check.promise }
  const one = first.open('uk', 'ru')
  const two = second.open('unsupported', 'en-US')
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(calls.checks, 1)
  check.resolve(true)
  await Promise.all([one, two])
  assert.equal(first.state().stage, 'idle')
  assert.equal(second.state().language, 'en')
  assert.equal(calls.loads, 1)
  await first.open('uk-UA', 'ru')
  assert.equal(first.state().language, 'uk')
  assert.equal(calls.checks, 2)
  assert.equal(second.state().stage, 'idle')
})

test('two fields can switch while isReady is pending without repeating verification', async () => {
  const { first, second, engine } = fixture()
  const check = Promise.withResolvers()
  let calls = 0
  engine.speech.isReady = () => { calls++; return check.promise }
  const old = first.open('ru', 'en')
  await new Promise(resolve => setImmediate(resolve))
  const next = second.open('uk', 'en')
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(calls, 1)
  check.resolve(true)
  await Promise.all([old, next])
  assert.equal(second.state().language, 'uk')
  assert.equal(first.state().stage, 'idle')
})

test('checks browser support and recording separately, and enforces the application language list', async () => {
  for (const [support, canRecord, notice] of [[false, true, 'unsupported'], [true, false, 'unavailable']]) {
    const { engine, first, calls } = fixture()
    engine.speech.supported = () => support
    engine.canRecord = canRecord
    await first.open('ru', 'en')
    assert.equal(first.state().notice, notice)
    assert.equal(calls.checks, 0)
  }
  const { first, begin, calls } = fixture({ languages: ['uk'] })
  await first.open('ru', 'en')
  assert.equal(first.state().language, '')
  first.choose('ru')
  await first.start(begin)
  assert.equal(calls.captures.length, 0)
  first.choose('uk')
  await first.start(begin)
  assert.equal(calls.captures[0].language, 'uk')
  first.cancel()
})

test('installation reports progress, supports cancellation, full verification and retry without recording', async () => {
  const { first, second, engine, calls } = fixture()
  let installed = false
  engine.speech.isReady = async () => installed
  const pending = Promise.withResolvers()
  let signal
  engine.speech.install = async (abort, progress) => {
    signal = abort
    progress(50)
    await pending.promise
    progress(125)
  }
  await first.open('ru', 'en')
  assert.equal(first.state().stage, 'missing')
  const attempt = first.install()
  assert.equal(first.state().percent, 40)
  assert.equal(second.state().blocked, true)
  first.cancel()
  assert.ok(signal.aborted)
  await second.open('', 'ru')
  pending.resolve()
  await attempt
  assert.equal(second.state().stage, 'missing')
  await second.install()
  assert.equal(second.state().notice, 'failedInstall')
  engine.speech.install = async () => { throw new DOMException('storage', 'QuotaExceededError') }
  await second.open('', 'ru')
  await second.install()
  assert.equal(second.state().notice, 'quota')
  engine.speech.install = async () => { installed = true }
  await second.open('', 'ru')
  await second.install()
  assert.equal(second.state().stage, 'ready')
  assert.equal(calls.captures.length, 0)
})

test('rechecks when a model disappears and retries without capturing automatically', async () => {
  const { first, engine, begin, calls } = fixture()
  await first.open('', 'ru')
  engine.startCapture = async () => { throw new Error('model missing') }
  engine.speech.isReady = async () => false
  await first.start(begin)
  assert.equal(first.state().stage, 'missing')
  assert.equal(calls.revoked, 1)
})

test('permission refusal and background failure release the target without copying driver errors', async () => {
  const denied = fixture()
  denied.engine.startCapture = async () => { throw new DOMException('private text', 'NotAllowedError') }
  await denied.first.open('', 'en')
  await denied.first.start(denied.begin)
  assert.equal(denied.first.state().notice, 'denied')
  assert.equal(denied.calls.revoked, 1)
  const { first, begin, calls } = fixture()
  await first.open('', 'en')
  await first.start(begin)
  calls.captures[0].onPartial('private text')
  calls.captures[0].onError(new Error('private text'))
  assert.equal(first.state().notice, 'failedCapture')
  assert.equal(first.state().text, '')
  assert.ok(calls.captures[0].signal.aborted)
  assert.equal(calls.releases, 1)
  assert.equal(calls.revoked, 1)
})

test('late permission and errors cannot stop a subsequent recording', async () => {
  const { first, second, engine, begin, target, calls } = fixture()
  const waiting = Promise.withResolvers()
  const normal = engine.startCapture
  let old
  engine.startCapture = async (_, request) => { old = request; return waiting.promise }
  await first.open('en', 'ru')
  const request = first.start(begin)
  assert.equal(first.state().stage, 'requesting')
  assert.equal(second.state().blocked, true)
  await second.open('en', 'ru')
  assert.equal(second.state().stage, 'idle')
  target.abort()
  assert.ok(old.signal.aborted)
  assert.equal(second.state().blocked, false)
  engine.startCapture = normal
  await second.open('ru', 'en')
  await second.start(fixture().begin)
  let released = 0
  waiting.resolve({ cancel() { released++ } })
  old.onError(new Error('stale'))
  await request
  assert.equal(released, 1)
  assert.equal(second.state().stage, 'recording')
  assert.equal(calls.captures[0].signal.aborted, false)
  second.cancel()
})

test('only explicit insertion writes, once, and allows shortening an over-limit preview', async () => {
  const { first, begin, calls } = fixture()
  await first.open('', 'en')
  await Promise.all([first.start(begin), first.start(begin)])
  assert.equal(calls.captures.length, 1)
  const [request] = calls.captures
  request.onPartial('one')
  request.onPartial('two')
  assert.equal(first.state().text, 'two')
  await Promise.all([first.stop(), first.stop()])
  assert.equal(calls.stops, 1)
  request.onPartial('stale')
  request.onError(new Error('late recording error'))
  assert.equal(first.state().text, 'final')
  assert.equal('audio' in first.state(), false)
  assert.deepEqual(calls.inserts, [])
  first.edit('   ')
  first.insert()
  assert.equal(first.state().notice, 'empty')
  first.edit('12345678901')
  first.insert()
  assert.equal(first.state().notice, 'limit')
  assert.equal(first.state().text, '12345678901')
  first.edit(' 🌱\nhello ')
  first.insert()
  first.insert()
  assert.deepEqual(calls.inserts, ['   ', '12345678901', ' 🌱\nhello '])
  assert.equal(first.state().stage, 'idle')
  assert.equal(first.state().text, '')
  assert.equal(calls.revoked, 0)
})

test('revocation while stopping drops the result and all late callbacks, even for the same field', async () => {
  const { first, begin, target, engine, calls } = fixture()
  const normal = engine.startCapture
  const finish = Promise.withResolvers()
  engine.startCapture = async (...args) => ({ ...await normal(...args), stop: () => finish.promise })
  await first.open('en', 'ru')
  await first.start(begin)
  const stopping = first.stop()
  assert.equal(first.state().stage, 'stopping')
  target.abort()
  assert.equal(calls.releases, 1)
  assert.equal(first.state().stage, 'idle')
  engine.startCapture = normal
  await first.open('en', 'ru')
  await first.start(fixture().begin)
  calls.captures[1].onPartial('new')
  finish.resolve({ text: 'old' })
  await stopping
  calls.captures[0].onError(new Error('late'))
  first.insert()
  assert.equal(first.state().stage, 'recording')
  assert.equal(first.state().text, 'new')
  assert.deepEqual(calls.inserts, [])
  first.cancel()
})

test('field changes revoke a pending preview and a stale begin never captures', async () => {
  const { first, begin, target, calls } = fixture()
  await first.open('ru', 'en')
  await first.start(() => null)
  assert.equal(calls.captures.length, 0)
  await first.open('ru', 'en')
  await first.start(begin)
  await first.stop()
  target.abort()
  first.insert()
  assert.deepEqual(calls.inserts, [])
  assert.equal(first.state().text, '')
})

test('hidden tabs and page navigation cancel pending work and release the microphone', async () => {
  const doc = new EventTarget()
  globalThis.document = doc
  globalThis.window = new EventTarget()
  try {
    const { first, begin, engine, calls } = fixture()
    await first.open('uk', 'ru')
    await first.start(begin)
    doc.hidden = true
    doc.dispatchEvent(new Event('visibilitychange'))
    assert.equal(first.state().stage, 'idle')
    assert.equal(calls.releases, 1)
    assert.ok(calls.captures[0].signal.aborted)
    doc.hidden = false
    engine.speech.isReady = async () => false
    let installation
    engine.speech.install = async signal => { installation = signal }
    await first.open('uk', 'ru')
    const pending = first.install()
    window.dispatchEvent(new Event('pagehide'))
    await pending
    assert.ok(installation.aborted)
    assert.equal(first.state().stage, 'idle')
  } finally {
    delete globalThis.window
    delete globalThis.document
  }
})

test('a failed stop releases capture and leaves the panel ready for a new attempt', async () => {
  const { first, second, begin, engine, calls } = fixture()
  const normal = engine.startCapture
  engine.startCapture = async (...args) => ({
    ...await normal(...args), async stop() { throw new Error('driver failure') },
  })
  await first.open('en', 'ru')
  await first.start(begin)
  await first.stop()
  assert.equal(first.state().notice, 'failedCapture')
  assert.equal(calls.releases, 1)
  assert.ok(calls.captures[0].signal.aborted)
  engine.startCapture = normal
  await second.open('uk', 'ru')
  await second.start(fixture().begin)
  await second.stop()
  assert.equal(second.state().text, 'final')
  second.cancel()
})

test('focus stays on the trigger during waits and Escape, and belongs to Flint on Insert', async () => {
  const { first, begin, calls } = fixture()
  let focused = 0
  const draw = () => view(first, first.state(), { label: 'Title', locale: 'ru', begin }, 'en', key => key, () => { focused++ })
  await draw().toggle.click()
  draw().activate({ detail: 1 })
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(first.state().stage, 'recording')
  assert.equal(focused, 1)
  draw().activate({ detail: 1 })
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(first.state().stage, 'preview')
  assert.equal(focused, 2)
  draw().activate({ detail: 1 })
  assert.deepEqual(calls.inserts, ['final'])
  assert.equal(focused, 2)
  await draw().toggle.click()
  let prevented = false
  let stopped = false
  draw().keydown({ key: 'Escape', preventDefault() { prevented = true }, stopPropagation() { stopped = true } })
  assert.ok(prevented && stopped)
  assert.equal(focused, 3)
  assert.equal(first.state().stage, 'idle')
})

test('build helper and fallback labels work without loading an engine', () => {
  const extension = speechExtension('/app/Dictation.ts')
  assert.equal(extension.slots['flint.text-tool.dictation'], '/app/Dictation.ts')
  const groups = [{ name: 'vendor', priority: 10 }]
  const config = { build: { rolldownOptions: { output: { codeSplitting: { groups } } } } }
  withSpeech(withSpeech(config))
  assert.equal(groups.length, 2)
  assert.equal(groups[0].name, 'speech-engine')
  assert.match('/app/node_modules/@gratiflow/speech/dist/capture.js', groups[0].test)
  assert.doesNotMatch('/app/node_modules/@gratiflow/flint-speech/dist/react.js', groups[0].test)
  assert.throws(() => withSpeech({}), /flintBuild/)
  const { first, calls } = fixture()
  const props = { label: 'Title' }
  const draw = t => view(first, first.state(), props, 'fr', t, () => {})
  assert.equal(draw(key => key).toggle.label, 'Dictate Title')
  assert.equal(draw((key, values) => extension.messages.ru[key].replace('{label}', values.label)).toggle.label, 'Диктовать в поле «Title»')
  assert.equal(calls.loads, 0)
})
