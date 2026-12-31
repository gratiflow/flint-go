import assert from 'node:assert/strict'
import { test } from 'node:test'
import { createPanel } from '../dist/controller.js'
import { view } from '../dist/view.js'
import { audible, rms, voiceActivity } from '../dist/voiceActivity.js'
import { speechExtension, withSpeech } from '@gratiflow/flint-speech/build'

function fixture(options = {}, { streaming = true } = {}) {
  const calls = {
    loads: 0,
    markerChecks: 0,
    readyChecks: 0,
    starts: [],
    pushes: [],
    finishes: [],
    transcribes: [],
    sessionCancels: 0,
    recorderStarts: 0,
    recorderStops: 0,
    recorderCancels: 0,
    revoked: 0,
    inserts: [],
    recorders: [],
  }
  let ready = true
  let marker = true

  class FakeRecorder {
    constructor(onError) {
      this.onError = onError
      this.onFrame = undefined
      this.cancelled = false
      calls.recorders.push(this)
    }

    async start(onFrame, signal) {
      calls.recorderStarts++
      this.onFrame = onFrame
      this.startSignal = signal
      if (engine.onRecorderStart) return engine.onRecorderStart(this, onFrame, signal)
    }

    async stop(signal) {
      calls.recorderStops++
      this.stopSignal = signal
      if (engine.onRecorderStop) return engine.onRecorderStop(this, signal)
      return { blob: new Blob(['audio']), mimeType: 'audio/webm', durationMs: 1000, incompleteStream: false }
    }

    cancel() {
      this.cancelled = true
      calls.recorderCancels++
    }
  }

  const engine = {
    canRecord: true,
    VoiceRecorder: FakeRecorder,
    hasReadyMarker: async () => { calls.markerChecks++; return marker },
    onRecorderStart: undefined,
    onRecorderStop: undefined,
    speech: {
      capabilities: { size: 125, languages: ['ru', 'en', 'uk'], streaming },
      supported: () => true,
      isReady: async () => { calls.readyChecks++; return ready },
      install: async () => { ready = true; marker = true },
      start: async request => {
        calls.starts.push(request)
        return {
          push(mono, rate) { calls.pushes.push({ mono, rate }) },
          async finish(blob) { calls.finishes.push(blob); return 'final' },
          cancel() { calls.sessionCancels++ },
        }
      },
      transcribe: async (blob, request) => {
        calls.transcribes.push({ blob, request })
        return 'fallback-final'
      },
    },
    setReady(value) { ready = value; marker = value },
    setMarker(value) { marker = value },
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

test('loads on explicit open, checks only the ready marker without hashing, and discards an abandoned owner', async () => {
  const { calls, engine, first, second } = fixture()
  assert.equal(first.state().stage, 'idle')
  assert.equal(calls.loads, 0)
  const check = Promise.withResolvers()
  engine.hasReadyMarker = () => { calls.markerChecks++; return check.promise }
  const one = first.open('uk', 'ru')
  const two = second.open('unsupported', 'en-US')
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(calls.markerChecks, 1)
  assert.equal(calls.readyChecks, 0)
  check.resolve(true)
  await Promise.all([one, two])
  assert.equal(first.state().stage, 'idle')
  assert.equal(second.state().language, 'en')
  assert.equal(calls.loads, 1)
  await first.open('uk-UA', 'ru')
  assert.equal(first.state().language, 'uk')
  assert.equal(calls.markerChecks, 2)
  assert.equal(calls.readyChecks, 0)
  assert.equal(second.state().stage, 'idle')
})

test('storage access failure on open reports storage error instead of missing model', async () => {
  const { engine, first } = fixture()
  engine.hasReadyMarker = async () => undefined
  await first.open('ru', 'en')
  assert.equal(first.state().stage, 'error')
  assert.equal(first.state().notice, 'storage')
})

test('a blocked Cache Storage getter during the support probe can be retried', async () => {
  const { engine, first, calls } = fixture()
  engine.speech.supported = () => { throw new DOMException('blocked', 'SecurityError') }
  await first.open('ru', 'en')
  assert.equal(first.state().stage, 'error')
  assert.equal(first.state().notice, 'storage')
  assert.equal(calls.markerChecks, 0)
  assert.equal(calls.recorderStarts, 0)

  engine.speech.supported = () => true
  await first.open('ru', 'en')
  assert.equal(first.state().stage, 'ready')
  assert.equal(calls.markerChecks, 1)
})

test('checks browser support and recording separately, and enforces the application language list', async () => {
  for (const [support, canRecord, notice] of [[false, true, 'unsupported'], [true, false, 'unavailable']]) {
    const { engine, first, calls } = fixture()
    engine.speech.supported = () => support
    engine.canRecord = canRecord
    await first.open('ru', 'en')
    assert.equal(first.state().notice, notice)
    assert.equal(calls.markerChecks, 0)
  }
  const { first, begin, calls } = fixture({ languages: ['uk'] })
  await first.open('ru', 'en')
  assert.equal(first.state().language, '')
  first.choose('ru')
  await first.start(begin)
  assert.equal(calls.starts.length, 0)
  first.choose('uk')
  await first.start(begin)
  assert.equal(calls.starts[0].language, 'uk')
  first.cancel()
})

test('installation keeps lock held across cancellation until cache writes settle, then allows retry', async () => {
  const { first, second, engine, calls } = fixture()
  engine.setReady(false)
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
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(first.state().percent, 40)
  assert.equal(second.state().blocked, true)
  // Cancelling aborts the signal and hides the panel, but keeps the panel
  // blocked until the in-flight cache write settles in finally.
  first.cancel()
  assert.ok(signal.aborted)
  assert.equal(second.state().blocked, true)
  await second.open('', 'ru')
  assert.equal(second.state().stage, 'idle')
  pending.resolve()
  await attempt
  assert.equal(second.state().blocked, false)

  await second.open('', 'ru')
  assert.equal(second.state().stage, 'missing')
  engine.speech.install = async () => {}
  await second.install()
  assert.equal(second.state().notice, 'failedInstall')

  engine.speech.install = async () => { throw new DOMException('storage', 'QuotaExceededError') }
  await second.open('', 'ru')
  await second.install()
  assert.equal(second.state().notice, 'quota')

  engine.speech.install = async () => { throw new DOMException('oom', 'OutOfMemoryError') }
  await second.open('', 'ru')
  await second.install()
  assert.equal(second.state().notice, 'memory')

  engine.speech.install = async () => { throw new DOMException('denied', 'SecurityError') }
  await second.open('', 'ru')
  await second.install()
  assert.equal(second.state().notice, 'storage')

  engine.speech.install = async () => { engine.setReady(true) }
  await second.open('', 'ru')
  await second.install()
  assert.equal(second.state().stage, 'ready')
  assert.equal(calls.starts.length, 0)
})

test('rechecks when a model disappears or is corrupted with an intact ready marker', async () => {
  const { first, engine, begin, calls } = fixture()
  await first.open('', 'ru')
  engine.speech.start = async () => { throw new Error('corrupted file') }
  engine.speech.isReady = async () => { calls.readyChecks++; return false }
  // Marker is still present, but isReady confirmed corruption -> must reopen in missing.
  engine.setMarker(true)
  await first.start(begin)
  assert.equal(calls.readyChecks, 1)
  assert.equal(first.state().stage, 'missing')
  assert.equal(calls.revoked, 1)
})

test('start classifies memory and storage read errors without claiming the model is corrupted', async () => {
  for (const [error, expected] of [
    [new RangeError('allocation failed'), 'memory'],
    [new TypeError('failed to read cached body'), 'storage'],
    [new DOMException('cache denied', 'SecurityError'), 'storage'],
  ]) {
    const { first, engine, begin, calls } = fixture()
    await first.open('', 'en')
    engine.speech.start = async () => { throw error }
    await first.start(begin)
    assert.equal(first.state().stage, 'error')
    assert.equal(first.state().notice, expected)
    assert.equal(calls.readyChecks, 0)
  }
})

test('permission refusal and recorder failure release target without copying driver errors', async () => {
  const denied = fixture()
  denied.engine.onRecorderStart = async () => { throw new DOMException('private text', 'NotAllowedError') }
  await denied.first.open('', 'en')
  await denied.first.start(denied.begin)
  assert.equal(denied.first.state().notice, 'denied')
  assert.equal(denied.calls.revoked, 1)
  assert.equal(denied.calls.sessionCancels, 1)

  const broken = fixture()
  await broken.first.open('', 'en')
  await broken.first.start(broken.begin)
  broken.calls.starts[0].onPartial('private text')
  broken.calls.recorders[0].onError(new Error('private microphone failure'))
  assert.equal(broken.first.state().notice, 'failedCapture')
  assert.equal(broken.first.state().text, '')
  assert.ok(broken.calls.starts[0].signal.aborted)
  assert.equal(broken.calls.recorderCancels, 1)
  assert.equal(broken.calls.revoked, 1)
})

test('streaming engine onError and incompleteStream fall back to a single local transcribe(blob)', async () => {
  // Case 1: engine background onError keeps recorder running and transcribes on stop.
  const firstRun = fixture({}, { streaming: true })
  await firstRun.first.open('', 'ru')
  await firstRun.first.start(firstRun.begin)
  firstRun.calls.starts[0].onPartial('partial')
  assert.equal(firstRun.first.state().text, 'partial')
  firstRun.calls.starts[0].onError(new Error('worker crashed'))
  assert.equal(firstRun.first.state().stage, 'recording')
  assert.equal(firstRun.first.state().text, '')
  assert.equal(firstRun.calls.sessionCancels, 1)
  await firstRun.first.stop()
  assert.equal(firstRun.first.state().stage, 'preview')
  assert.equal(firstRun.first.state().text, 'fallback-final')
  assert.equal(firstRun.calls.transcribes.length, 1)
  assert.equal(firstRun.calls.finishes.length, 0)
  firstRun.first.cancel()

  // Case 2: recorder reports incompleteStream -> cancel session and transcribe full blob.
  const secondRun = fixture({}, { streaming: true })
  secondRun.engine.onRecorderStop = async () => ({
    blob: new Blob(['full']), mimeType: 'audio/webm', durationMs: 1200, incompleteStream: true,
  })
  await secondRun.first.open('', 'ru')
  await secondRun.first.start(secondRun.begin)
  await secondRun.first.stop()
  assert.equal(secondRun.first.state().stage, 'preview')
  assert.equal(secondRun.first.state().text, 'fallback-final')
  assert.equal(secondRun.calls.sessionCancels, 1)
  assert.equal(secondRun.calls.transcribes.length, 1)
  assert.equal(secondRun.calls.finishes.length, 0)
  secondRun.first.cancel()

  // Case 3: non-streaming driver omits audio worklet callback and treats session onError as fatal.
  const nonStreaming = fixture({}, { streaming: false })
  await nonStreaming.first.open('', 'ru')
  await nonStreaming.first.start(nonStreaming.begin)
  assert.equal(nonStreaming.calls.recorders[0].onFrame, undefined)
  nonStreaming.calls.starts[0].onError(new Error('driver failure'))
  assert.equal(nonStreaming.first.state().notice, 'failedCapture')
})

test('a synchronous streaming push failure preserves the whole recording for one local retry', async t => {
  const { first, begin, engine, calls } = fixture()
  t.after(first.cancel)
  const start = engine.speech.start
  let pushes = 0
  engine.speech.start = async request => ({
    ...await start(request),
    push() { pushes++; throw new Error('driver stopped') },
  })
  const blob = new Blob(['whole clip'])
  engine.onRecorderStop = async () => ({ blob })
  await first.open('ru', 'en')
  await first.start(begin)
  const [request] = calls.starts
  const [recorder] = calls.recorders
  request.onPartial('incomplete')
  // VoiceRecorder treats an exception escaping this callback as a fatal capture error.
  recorder.onFrame(new Float32Array(128), 16000)
  request.onError(new Error('late error'))
  request.onPartial('late text')
  recorder.onFrame(new Float32Array(128), 16000)
  assert.equal(pushes, 1)
  assert.equal(calls.sessionCancels, 1)
  assert.equal(recorder.cancelled, false)
  assert.equal(first.state().stage, 'recording')
  assert.equal(first.state().text, '')
  await Promise.all([first.stop(), first.stop()])
  assert.equal(calls.finishes.length, 0)
  assert.equal(calls.transcribes.length, 1)
  assert.equal(calls.transcribes[0].blob, blob)
  assert.equal(calls.transcribes[0].request.language, 'ru')
  assert.equal(first.state().stage, 'preview')
  assert.equal(first.state().text, 'fallback-final')
})

test('cancelling local transcription ignores its late result after another field starts', async t => {
  const { first, second, begin, engine, calls } = fixture()
  t.after(first.cancel)
  t.after(second.cancel)
  const result = Promise.withResolvers()
  const pending = Promise.withResolvers()
  engine.speech.transcribe = async (_blob, request) => {
    pending.resolve(request.signal)
    return result.promise
  }
  await first.open('ru', 'en')
  await first.start(begin)
  calls.starts[0].onError(new Error('stream interrupted'))
  const stopping = first.stop()
  const signal = await pending.promise
  first.cancel()
  assert.ok(signal.aborted)
  assert.equal(second.state().blocked, false)
  await second.open('en', 'ru')
  await second.start(fixture().begin)
  calls.starts[1].onPartial('new')
  result.resolve('old')
  await stopping
  calls.starts[0].onError(new Error('late error'))
  first.insert()
  assert.equal(first.state().stage, 'idle')
  assert.equal(second.state().stage, 'recording')
  assert.equal(second.state().text, 'new')
  assert.deepEqual(calls.inserts, [])
})

test('voiceActivity and rms drive quiet and pause cues without dropping frames', async () => {
  assert.equal(rms(new Float32Array(0)), 0)
  assert.ok(rms(new Float32Array([0.02, -0.02])) >= audible)
  assert.ok(Math.abs(rms(new Float32Array([audible, -audible])) - audible) < 1e-6)
  const cue = voiceActivity()
  assert.equal(cue(0, 1000), 'speak')
  assert.equal(cue(0, 1999), 'speak')
  assert.equal(cue(0, 1), 'quiet')
  assert.equal(cue(audible, 100), 'recording')
  assert.equal(cue(0, 1499), 'recording')
  assert.equal(cue(0, 1), 'pause')
  assert.equal(cue(audible, 100), 'recording')

  const { first, begin, calls } = fixture({}, { streaming: true })
  await first.open('', 'ru')
  await first.start(begin)
  assert.equal(first.state().cue, 'speak')
  const quietFrame = new Float32Array(16000) // 1s at 16kHz
  const loudFrame = new Float32Array(16000).fill(0.1)
  calls.recorders[0].onFrame(quietFrame, 16000)
  calls.recorders[0].onFrame(quietFrame, 16000)
  calls.recorders[0].onFrame(quietFrame, 16000)
  assert.equal(first.state().cue, 'quiet')
  calls.recorders[0].onFrame(loudFrame, 16000)
  assert.equal(first.state().cue, 'recording')
  calls.recorders[0].onFrame(quietFrame, 16000)
  calls.recorders[0].onFrame(quietFrame, 16000)
  assert.equal(first.state().cue, 'pause')
  // All frames reached session.push regardless of silence.
  assert.equal(calls.pushes.length, 6)
  first.cancel()
})

test('a cache prefix starting with a hyphen works for installation and recording', async t => {
  const { first, begin, engine } = fixture({ cachePrefix: '-shop:' })
  t.after(first.cancel)
  engine.setReady(false)
  await first.open('en', 'en')
  await first.install()
  assert.equal(first.state().stage, 'ready')
  await first.start(begin)
  assert.equal(first.state().stage, 'recording')
})

test('coordinates across tabs via Web Locks and recovers if navigator.locks throws', async () => {
  const originalNavigator = Object.getOwnPropertyDescriptor(globalThis, 'navigator')
  try {
    // Busy lock in another tab -> reports busy without calling speech.start.
    Object.defineProperty(globalThis, 'navigator', {
      configurable: true,
      value: {
        locks: {
          async request(_name, opts, cb) {
            assert.equal(opts.ifAvailable, true)
            return cb(null)
          },
        },
      },
    })
    const busy = fixture({ cachePrefix: 'shop-speech:' })
    await busy.first.open('', 'en')
    await busy.first.start(busy.begin)
    assert.equal(busy.first.state().stage, 'error')
    assert.equal(busy.first.state().notice, 'busy')
    assert.equal(busy.calls.starts.length, 0)

    // Throwing navigator.locks getter must release the local lock instead of stranding the tab.
    Object.defineProperty(globalThis, 'navigator', {
      configurable: true,
      value: {
        get locks() { throw new DOMException('blocked', 'SecurityError') },
      },
    })
    const brokenLocks = fixture({ cachePrefix: 'shop-speech:' })
    await brokenLocks.first.open('', 'en')
    await brokenLocks.first.start(brokenLocks.begin)
    assert.equal(brokenLocks.first.state().stage, 'error')
    assert.equal(brokenLocks.first.state().notice, 'storage')
    assert.equal(brokenLocks.second.state().blocked, false)
  } finally {
    if (originalNavigator) Object.defineProperty(globalThis, 'navigator', originalNavigator)
    else delete globalThis.navigator
  }
})

test('late permission and errors cannot stop a subsequent recording', async () => {
  const { first, second, engine, begin, target, calls } = fixture()
  const waiting = Promise.withResolvers()
  engine.onRecorderStart = async () => waiting.promise
  await first.open('en', 'ru')
  const request = first.start(begin)
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(first.state().stage, 'requesting')
  assert.equal(second.state().blocked, true)
  await second.open('en', 'ru')
  assert.equal(second.state().stage, 'idle')
  target.abort()
  assert.ok(calls.starts[0].signal.aborted)
  // Cancelling a pending permission request immediately unblocks the panel.
  assert.equal(second.state().blocked, false)
  engine.onRecorderStart = undefined
  await second.open('ru', 'en')
  await second.start(fixture().begin)
  waiting.resolve()
  await request
  assert.equal(calls.recorderCancels, 1)
  calls.starts[0].onError(new Error('stale'))
  assert.equal(second.state().stage, 'recording')
  assert.equal(calls.starts[1].signal.aborted, false)
  second.cancel()
})

test('only explicit insertion writes, once, and allows shortening an over-limit preview', async () => {
  const { first, begin, calls } = fixture()
  await first.open('', 'en')
  await Promise.all([first.start(begin), first.start(begin)])
  assert.equal(calls.starts.length, 1)
  const [request] = calls.starts
  request.onPartial('one')
  request.onPartial('two')
  assert.equal(first.state().text, 'two')
  await Promise.all([first.stop(), first.stop()])
  assert.equal(calls.recorderStops, 1)
  assert.equal(calls.finishes.length, 1)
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

test('revocation while stopping cancels recorder, releases lock and drops late callbacks', async () => {
  const { first, second, begin, target, engine, calls } = fixture()
  const finish = Promise.withResolvers()
  const normalStart = engine.speech.start
  engine.speech.start = async request => {
    const session = await normalStart(request)
    return { ...session, finish: () => finish.promise }
  }
  await first.open('en', 'ru')
  await first.start(begin)
  const stopping = first.stop()
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(first.state().stage, 'stopping')
  target.abort()
  assert.equal(calls.recorderCancels, 1)
  assert.equal(first.state().stage, 'idle')
  assert.equal(second.state().blocked, false)

  engine.speech.start = normalStart
  await first.open('en', 'ru')
  await first.start(fixture().begin)
  calls.starts[1].onPartial('new')
  finish.resolve('old')
  await stopping
  calls.starts[0].onError(new Error('late'))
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
  assert.equal(calls.starts.length, 0)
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
    assert.equal(calls.recorderCancels, 1)
    assert.ok(calls.starts[0].signal.aborted)
    doc.hidden = false
    engine.setReady(false)
    let installation
    const waitInstall = Promise.withResolvers()
    engine.speech.install = async signal => { installation = signal; await waitInstall.promise }
    await first.open('uk', 'ru')
    const pending = first.install()
    await new Promise(resolve => setImmediate(resolve))
    window.dispatchEvent(new Event('pagehide'))
    assert.ok(installation.aborted)
    waitInstall.resolve()
    await pending
    assert.equal(first.state().stage, 'idle')
  } finally {
    delete globalThis.window
    delete globalThis.document
  }
})

test('a failed stop releases capture and leaves the panel ready for a new attempt', async () => {
  const { first, second, begin, engine, calls } = fixture()
  engine.onRecorderStop = async () => { throw new Error('driver failure') }
  await first.open('en', 'ru')
  await first.start(begin)
  await first.stop()
  assert.equal(first.state().notice, 'failedCapture')
  assert.ok(calls.starts[0].signal.aborted)
  engine.onRecorderStop = undefined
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
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(first.state().stage, 'recording')
  assert.equal(focused, 1)
  draw().activate({ detail: 1 })
  await new Promise(resolve => setImmediate(resolve))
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
