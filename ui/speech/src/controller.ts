import { loadEngine, type DictationOptions } from './engine.js'
import type { Message } from './messages.js'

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
type Capture = Awaited<ReturnType<Engine['startCapture']>>
type Stage = 'idle' | 'checking' | 'missing' | 'installing' | 'ready' | 'requesting'
  | 'recording' | 'stopping' | 'preview' | 'error'

export interface State {
  stage: Stage
  blocked: boolean
  notice?: Message
  languages: readonly string[]
  language: string
  size: number
  percent: number
  text: string
}

const idle: State = {
  stage: 'idle', blocked: false, language: '', languages: [], size: 0, percent: 0, text: '',
}
const blocked = { ...idle, blocked: true }

interface Run {
  owner: symbol
  state: State
  lifetime: AbortController
  engine?: Engine
  target?: ReturnType<TextToolProps['begin']>
  capture?: Capture
}

function preferred(languages: readonly string[], locale: string) {
  const code = locale.toLowerCase()
  return languages.find(language => language.toLowerCase() === code)
    ?? languages.find(language => language.toLowerCase() === code.split('-')[0])
}

/** One factory per panel. React and Vue only subscribe and dispatch user choices. */
export function createPanel(options: DictationOptions, load = loadEngine) {
  let engine: Promise<Engine> | undefined
  let checking: Promise<boolean> | undefined
  let active: Run | undefined
  const listeners = new Set<() => void>()

  function isReady({ speech }: Engine) {
    // Recheck after each completed probe. A user can clear the cache between opens.
    return checking ??= speech.isReady().finally(() => { checking = undefined })
  }

  function publish() {
    for (const listener of listeners) listener()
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
    const { target, capture } = run
    run.state = idle
    run.target = run.capture = undefined
    run.lifetime.abort()
    if (!applied) target?.cancel()
    capture?.cancel()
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

  function createField() {
    const owner = Symbol()
    function mine() {
      return active?.owner === owner ? active : undefined
    }
    function state() {
      return mine()?.state ?? (active && !['checking', 'missing', 'ready', 'error'].includes(active.state.stage)
        ? blocked : idle)
    }
    function cancel() {
      const run = mine()
      if (run) release(run)
    }

    async function open(locale: string, ui: string) {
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
        if (!speech.supported() || !allowed.length) return fail(run, 'unsupported')
        if (!canRecord) return fail(run, 'unavailable')
        run.engine = loaded
        const ready = await isReady(loaded)
        update(run, {
          stage: ready ? 'ready' : 'missing', size, languages: allowed,
          language: preferred(allowed, locale) ?? preferred(allowed, ui) ?? '',
        })
      } catch {
        fail(run, 'failedLoad')
      }
    }

    async function install() {
      const run = mine()
      if (!run?.engine || run.state.stage !== 'missing') return
      const { speech } = run.engine
      update(run, { stage: 'installing', percent: 0 })
      try {
        await speech.install(run.lifetime.signal, bytes => {
          const percent = Math.min(100, Math.floor(100 * bytes / Math.max(1, run.state.size)))
          if (run.state.stage === 'installing' && run.state.percent !== percent) update(run, { percent })
        })
        if (active !== run) return
        if (!await isReady(run.engine)) return fail(run, 'failedInstall')
        update(run, { stage: 'ready' })
      } catch (error) {
        fail(run, error instanceof Error && error.name === 'QuotaExceededError' ? 'quota' : 'failedInstall')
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
      target.signal.addEventListener('abort', () => release(run), { once: true, signal: run.lifetime.signal })
      update(run, { stage: 'requesting' })
      try {
        const capture = await run.engine.startCapture(run.engine.speech, {
          language: run.state.language,
          signal: run.lifetime.signal,
          onPartial(text) {
            if (['requesting', 'recording'].includes(run.state.stage)) update(run, { text })
          },
          onError() {
            if (run.state.stage !== 'preview') fail(run, 'failedCapture')
          },
        })
        if (active !== run) return capture.cancel()
        run.capture = capture
        update(run, { stage: 'recording' })
      } catch (error) {
        if (active !== run) return
        if (error instanceof Error && error.name === 'NotAllowedError') return fail(run, 'denied')
        // The model may have been evicted between opening the tool and pressing Start.
        if (await isReady(run.engine).catch(() => true)) return fail(run, 'failedCapture')
        if (active !== run) return
        const { language } = run.state
        release(run)
        if (!active) await open(language, '')
      }
    }

    async function stop() {
      const run = mine()
      if (!run?.capture || run.state.stage !== 'recording') return
      update(run, { stage: 'stopping' })
      try {
        const { text } = await run.capture.stop()
        run.capture = undefined
        update(run, { stage: 'preview', text })
      } catch {
        fail(run, 'failedCapture')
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
