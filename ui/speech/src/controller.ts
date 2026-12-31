import type { SpeechSession } from '@gratiflow/speech'
import { loadEngine, type DictationOptions } from './engine.js'
import type { Message } from './messages.js'
import { rms, voiceActivity } from './voiceActivity.js'

/** Structural counterpart of the Flint text tool slot, shared by both clients. */
export interface TextToolProps {
  readonly label: string
  readonly locale: string
  begin(): {
    readonly signal: AbortSignal
    insert(text: string): 'applied' | 'stale' | 'limit' | 'empty'
    cancel(): void
  } | null
}

type Engine = Awaited<ReturnType<typeof loadEngine>>
type Recorder = InstanceType<Engine['VoiceRecorder']>
type Stage = 'idle' | 'checking' | 'missing' | 'installing' | 'ready' | 'requesting'
  | 'recording' | 'stopping' | 'preview' | 'error'

export interface State {
  stage: Stage
  blocked: boolean
  notice?: Message
  cue?: Message
  languages: readonly string[]
  language: string
  size: number
  percent: number
  text: string
}

const idle: State = {
  stage: 'idle', blocked: false, language: '', languages: [], size: 0, percent: 0, text: '',
}
const blocked: State = { ...idle, blocked: true }

interface Run {
  owner: symbol
  state: State
  lifetime: AbortController
  engine?: Engine
  target?: ReturnType<TextToolProps['begin']>
  recorder?: Recorder
  session?: SpeechSession
  releaseLock?: () => void
  interrupted?: boolean
}

class SpeechBusyError extends Error {
  constructor() {
    super('busy')
    this.name = 'SpeechBusyError'
  }
}

function errorName(cause: unknown): string {
  return cause && typeof cause === 'object' && 'name' in cause && typeof cause.name === 'string'
    ? cause.name : ''
}

function isAbortError(cause: unknown): boolean {
  return errorName(cause) === 'AbortError'
}

function isNotAllowedError(cause: unknown): boolean {
  return errorName(cause) === 'NotAllowedError'
}

function isQuotaError(cause: unknown): boolean {
  return errorName(cause) === 'QuotaExceededError'
}

function isMemoryError(cause: unknown): boolean {
  return cause instanceof RangeError || errorName(cause) === 'OutOfMemoryError'
}

const STORAGE_ACCESS_ERRORS = new Set([
  'SecurityError',
  'InvalidStateError',
  'UnknownError',
  'DataError',
  'NotReadableError',
  'NotFoundError',
])

function isStorageAccessError(cause: unknown): boolean {
  return STORAGE_ACCESS_ERRORS.has(errorName(cause))
}

function isCacheReadError(cause: unknown): boolean {
  return cause instanceof TypeError || isStorageAccessError(cause)
}

function preferred(languages: readonly string[], locale: string) {
  const code = locale.toLowerCase()
  return languages.find(language => language.toLowerCase() === code)
    ?? languages.find(language => language.toLowerCase() === code.split('-')[0])
}

/** One factory per panel. React and Vue only subscribe and dispatch user choices. */
export function createPanel(options: DictationOptions, load = loadEngine) {
  let engine: Promise<Engine> | undefined
  let checking: Promise<boolean | undefined> | undefined
  let active: Run | undefined
  let useHolder: symbol | undefined
  // A valid model cache prefix may start with a hyphen, which Web Locks reserves.
  const lockName = 'flint-speech:use:' + options.cachePrefix
  const listeners = new Set<() => void>()

  function publish() {
    for (const listener of listeners) listener()
  }

  function hasReady(loaded: Engine) {
    // Recheck after each completed probe. A user can clear the cache between opens.
    return checking ??= (loaded.hasReadyMarker ? loaded.hasReadyMarker() : loaded.speech.isReady())
      .finally(() => { checking = undefined })
  }

  // Coordinate model writes and microphone capture inside this tab and across
  // tabs via Web Locks without queuing. The signal cancels only waiting to
  // acquire the lock; an acquired lock stays held until finally so in-flight
  // cache writes and engine teardown cannot race with a new operation.
  async function reserveUse(signal?: AbortSignal): Promise<() => void> {
    signal?.throwIfAborted()
    if (useHolder !== undefined) throw new SpeechBusyError()
    const holder = Symbol('speech-use')
    useHolder = holder
    publish()
    let unlock: (() => void) | undefined
    let released = false
    let acquired = false
    const release = () => {
      if (released) return
      released = true
      if (useHolder === holder) useHolder = undefined
      const done = unlock
      unlock = undefined
      done?.()
      publish()
    }
    let abortWait: (() => void) | undefined
    const onAbort = () => {
      if (acquired) return
      abortWait?.()
      release()
    }
    try {
      signal?.addEventListener('abort', onAbort, { once: true })
      const locks = globalThis.navigator?.locks
      if (locks) {
        await new Promise<void>((resolve, reject) => {
          abortWait = () => reject(signal?.reason ?? new DOMException('Aborted', 'AbortError'))
          locks.request(lockName, { ifAvailable: true }, lock => {
            if (released || signal?.aborted) {
              reject(signal?.aborted ? signal.reason : new DOMException('Aborted', 'AbortError'))
              return
            }
            if (!lock) {
              reject(new SpeechBusyError())
              return
            }
            return new Promise<void>(done => {
              unlock = done
              acquired = true
              resolve()
            })
          }).catch(reject)
        })
      }
      if (released || signal?.aborted) {
        release()
        signal?.throwIfAborted()
        throw new DOMException('Aborted', 'AbortError')
      }
      acquired = true
      return release
    } catch (error) {
      release()
      throw error
    } finally {
      abortWait = undefined
      signal?.removeEventListener('abort', onAbort)
    }
  }

  function update(run: Run, patch: Partial<State>) {
    if (active !== run) return
    run.state = { ...run.state, ...patch }
    publish()
  }

  function release(run: Run, applied = false) {
    if (active !== run) return
    active = undefined
    // Permission and driver promises can remain pending after cancellation.
    // Drop their references to the preview and field before invoking callbacks.
    const { target, recorder, session, releaseLock } = run
    run.state = idle
    run.target = run.recorder = run.session = run.releaseLock = undefined
    run.lifetime.abort()
    if (!applied) target?.cancel()
    recorder?.cancel()
    session?.cancel()
    releaseLock?.()
    publish()
  }

  function fail(run: Run, notice: Message) {
    if (active !== run) return
    // Detach the failed run before cleanup can trigger more callbacks.
    release(run)
    if (!active) {
      active = {
        owner: run.owner,
        lifetime: new AbortController(),
        state: { ...idle, stage: 'error', notice },
      }
      publish()
    }
  }

  function classifyError(error: unknown, fallback: Message): Message {
    if (error instanceof SpeechBusyError) return 'busy'
    if (isNotAllowedError(error)) return 'denied'
    if (isQuotaError(error)) return 'quota'
    if (isMemoryError(error)) return 'memory'
    if (isStorageAccessError(error)) return 'storage'
    return fallback
  }

  function createField() {
    const owner = Symbol()
    function mine() {
      return active?.owner === owner ? active : undefined
    }
    function state() {
      const current = mine()
      if (current) return current.state
      if (useHolder !== undefined) return blocked
      return active && !['checking', 'missing', 'ready', 'error'].includes(active.state.stage)
        ? blocked : idle
    }
    function cancel() {
      const run = mine()
      if (run) release(run)
    }

    async function open(locale: string, ui: string, forceMissing = false) {
      if (state().blocked || (mine() && state().stage !== 'error')) return
      if (active) release(active)
      const lifetime = new AbortController()
      const { signal } = lifetime
      const run: Run = { owner, lifetime, state: { ...idle, stage: 'checking' } }
      active = run
      if (typeof document !== 'undefined') {
        document.addEventListener('visibilitychange', () => {
          if (document.hidden) release(run)
        }, { signal })
        window.addEventListener('pagehide', () => release(run), { signal })
      }
      publish()
      try {
        const loaded = await (engine ??= load(options).catch(error => {
          engine = undefined
          throw error
        }))
        if (active !== run) return
        const { speech, canRecord } = loaded
        const { size, languages } = speech.capabilities
        const allowed = languages.filter(code => !options.languages || options.languages.includes(code))
        // supported() itself reads Cache Storage before we can probe the marker.
        run.engine = loaded
        if (!speech.supported() || !allowed.length) return fail(run, 'unsupported')
        if (!canRecord) return fail(run, 'unavailable')
        const ready = forceMissing ? false : await hasReady(loaded)
        if (active !== run) return
        if (ready === undefined) return fail(run, 'storage')
        update(run, {
          stage: ready ? 'ready' : 'missing', size, languages: allowed,
          language: preferred(allowed, locale) ?? preferred(allowed, ui) ?? '',
        })
      } catch (error) {
        fail(run, run.engine && isStorageAccessError(error) ? 'storage' : 'failedLoad')
      }
    }

    async function install() {
      const run = mine()
      if (!run?.engine || run.state.stage !== 'missing') return
      const { speech } = run.engine
      const { signal } = run.lifetime
      let releaseLock: (() => void) | undefined
      update(run, { stage: 'installing', percent: 0 })
      try {
        releaseLock = await reserveUse(signal)
        if (active !== run || signal.aborted) return
        await speech.install(signal, bytes => {
          const percent = Math.min(100, Math.floor(100 * bytes / Math.max(1, run.state.size)))
          if (active === run && run.state.stage === 'installing' && run.state.percent !== percent) {
            update(run, { percent })
          }
        })
        if (active !== run || signal.aborted) return
        const ready = await hasReady(run.engine)
        if (active !== run || signal.aborted) return
        if (ready === undefined) return fail(run, 'storage')
        if (!ready) return fail(run, 'failedInstall')
        update(run, { stage: 'ready' })
      } catch (error) {
        if (active !== run || signal.aborted) return
        if (isAbortError(error)) return fail(run, 'failedInstall')
        fail(run, classifyError(error, 'failedInstall'))
      } finally {
        releaseLock?.()
      }
    }

    function choose(language: string) {
      const run = mine()
      if (run && ['missing', 'ready'].includes(run.state.stage) && run.state.languages.includes(language)) {
        update(run, { language })
      }
    }

    async function start(begin: TextToolProps['begin']) {
      const run = mine()
      if (!run?.engine || run.state.stage !== 'ready' || !run.state.language) return
      const target = begin()
      if (!target || target.signal.aborted) return release(run)
      run.target = target
      const { signal } = run.lifetime
      target.signal.addEventListener('abort', () => release(run), { once: true, signal })
      update(run, { stage: 'requesting', cue: undefined })
      let releaseLock: (() => void) | undefined
      let handedOff = false
      let modelStarted = false
      let openedSession: SpeechSession | undefined
      let activeRecorder: Recorder | undefined
      try {
        releaseLock = await reserveUse(signal)
        if (active !== run || signal.aborted) return
        const { speech, VoiceRecorder } = run.engine
        const streaming = Boolean(speech.capabilities.streaming)
        const onSessionError = () => {
          if (active !== run || signal.aborted || run.interrupted || run.state.stage === 'preview') return
          if (!streaming) return fail(run, 'failedCapture')
          // Keep the independent recording so Stop can transcribe the whole clip once.
          run.interrupted = true
          const current = run.session
          run.session = undefined
          current?.cancel()
          update(run, { text: '' })
        }
        openedSession = await speech.start({
          language: run.state.language,
          signal,
          onPartial(text) {
            if (active === run && !signal.aborted && !run.interrupted &&
                ['requesting', 'recording'].includes(run.state.stage)) {
              update(run, { text })
            }
          },
          onError: onSessionError,
        })
        if (active !== run || signal.aborted) {
          openedSession.cancel()
          openedSession = undefined
          return
        }
        if (run.interrupted) {
          openedSession.cancel()
          openedSession = undefined
        } else {
          run.session = openedSession
        }
        modelStarted = true
        // Model read/startup is done; hand the lock to the run so cancelling a
        // stalled browser permission prompt immediately unblocks the tool while
        // VoiceRecorder.start still stops any late MediaStream tracks on abort.
        run.releaseLock = releaseLock
        handedOff = true

        activeRecorder = new VoiceRecorder(error => {
          if (active !== run || signal.aborted || run.state.stage === 'preview') return
          fail(run, isNotAllowedError(error) ? 'denied' : 'failedCapture')
        })
        const activity = voiceActivity()
        await activeRecorder.start(streaming ? (mono, rate) => {
          if (active !== run || signal.aborted) return
          if (run.state.stage === 'recording') {
            const cue = activity(rms(mono), mono.length * 1000 / rate)
            if (run.state.cue !== cue) update(run, { cue })
          }
          // VoiceRecorder discards the recording if its frame callback throws.
          try { run.session?.push(mono, rate) } catch { onSessionError() }
        } : undefined, signal)
        if (active !== run || signal.aborted) {
          activeRecorder.cancel()
          activeRecorder = undefined
          return
        }
        run.recorder = activeRecorder
        update(run, { stage: 'recording', cue: streaming ? 'speak' : 'recording' })
      } catch (error) {
        activeRecorder?.cancel()
        if (openedSession && run.session !== openedSession) openedSession.cancel()
        if (active !== run || signal.aborted) return
        if (error instanceof SpeechBusyError) return fail(run, 'busy')
        if (isNotAllowedError(error)) return fail(run, 'denied')
        if (modelStarted) return fail(run, 'failedCapture')
        if (isMemoryError(error)) return fail(run, 'memory')
        if (isQuotaError(error)) return fail(run, 'quota')
        if (isCacheReadError(error)) return fail(run, 'storage')
        // The model may have been evicted or corrupted between opening the tool and pressing Start.
        const ready = await run.engine.speech.isReady().catch(() => true)
        if (active !== run || signal.aborted) return
        if (ready) return fail(run, 'failedCapture')
        const { language } = run.state
        release(run)
        // Release the lock before reopening so the reopened field is not blocked.
        releaseLock?.()
        releaseLock = undefined
        if (!active) await open(language, '', true)
      } finally {
        if (!handedOff) releaseLock?.()
      }
    }

    async function stop() {
      const run = mine()
      if (!run?.recorder || !run.engine || run.state.stage !== 'recording') return
      const { signal } = run.lifetime
      const activeRecorder = run.recorder
      run.recorder = undefined
      const onAbort = () => {
        activeRecorder.cancel()
        const current = run.session
        run.session = undefined
        current?.cancel()
      }
      signal.addEventListener('abort', onAbort, { once: true })
      update(run, { stage: 'stopping', cue: undefined })
      try {
        const audio = await activeRecorder.stop(signal)
        if (active !== run || signal.aborted) return
        let text: string
        if (audio.incompleteStream || run.interrupted || !run.session) {
          const oldSession = run.session
          run.session = undefined
          oldSession?.cancel()
          text = await run.engine.speech.transcribe(audio.blob, {
            language: run.state.language,
            signal,
          })
        } else {
          const activeSession = run.session
          run.session = undefined
          text = await activeSession.finish(audio.blob)
        }
        if (active !== run || signal.aborted) return
        update(run, { stage: 'preview', text })
      } catch (error) {
        if (active !== run || signal.aborted) return
        fail(run, classifyError(error, 'failedCapture'))
      } finally {
        signal.removeEventListener('abort', onAbort)
        const lock = run.releaseLock
        run.releaseLock = undefined
        lock?.()
      }
    }

    function edit(text: string) {
      const run = mine()
      if (run?.state.stage === 'preview') update(run, { text, notice: undefined })
    }

    function insert() {
      const run = mine()
      if (!run?.target || run.state.stage !== 'preview') return
      const result = run.target.insert(run.state.text)
      if (result === 'empty' || result === 'limit') update(run, { notice: result })
      else release(run, result === 'applied')
    }

    function subscribe(listener: () => void) {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    }
    return { state, subscribe, open, install, choose, start, stop, edit, insert, cancel }
  }

  return createField
}

export type DictationField = ReturnType<ReturnType<typeof createPanel>>
