import type { EditorValue, Values } from './contracts.ts'
import { draftCopy, sameDraftValue } from './draftValues.ts'
import { PanelFetchError } from './panelFetch.ts'
import { panelURL } from './panelPath.ts'
import { classifyRequestOutcome, type RequestOutcomeKind } from './requestOutcome.ts'
import { createWriteState, type WritePayload, type WritePhase, type WriteReply } from './writeState.ts'

export interface CommandPreviewRequest {
  readonly values: Readonly<Values>
  readonly signal: AbortSignal
}

export interface CommandApplyRequest extends CommandPreviewRequest {
  readonly version: string
  readonly requestId: string
}

export interface CommandConfirmation {
  version: string
  summary: string
}

export interface CommandAttemptRef {
  readonly requestId: string
  readonly target: string
  readonly version: string
}

export interface CommandLookupRequest extends CommandAttemptRef {
  readonly signal: AbortSignal
}

export type CommandLookupStatus = 'committed' | 'not_executed' | 'pending' | 'unknown'
export type CommandLookupPayload = WritePayload & { status?: CommandLookupStatus }
export type CommandAttemptStorage = Pick<Storage, 'getItem' | 'setItem' | 'removeItem'>

export interface CommandEditorOptions {
  preview(request: CommandPreviewRequest): Promise<WriteReply<WritePayload & Partial<CommandConfirmation>>>
  apply(request: CommandApplyRequest): Promise<WriteReply<WritePayload & { applied?: boolean }>>
  /** Only enable if the server deduplicates by requestId and checks the original payload. */
  idempotent?: boolean
  /** Reauthorize and check the original attempt without repeating the command. */
  lookup?(request: CommandLookupRequest): Promise<WriteReply<CommandLookupPayload>>
  target?: string
  /** Opaque owner/session identifier, required for browser storage without a Flint session binding. */
  attemptScope?: string
  autoLookup?: boolean
  storage?: CommandAttemptStorage
}

export interface CommandEditorState {
  values: Values
  busy: boolean
  errors: Record<string, string>
  denied: number | undefined
  confirmation: CommandConfirmation | undefined
  applied: boolean
  locked: boolean
  phase: WritePhase
  message: string
  dirty: boolean
  canPreview: boolean
  canRetry: boolean
  attempt?: CommandAttemptRef
  checking?: boolean
  canLookup?: boolean
  reconciliation?: CommandLookupStatus
  outcome?: RequestOutcomeKind
}

export function commandEditorIdentity(options: CommandEditorOptions) {
  return [options.target, options.attemptScope, options.idempotent, options.autoLookup, options.storage, Boolean(options.lookup)] as const
}

const unconfirmed = 'The result could not be confirmed. Check the record before retrying.'

function validKey(value: unknown, limit: number): value is string {
  return typeof value === 'string' && value.length > 0 && value.length <= limit &&
    value.trim() === value && !/[\x00-\x1f\x7f]/.test(value)
}

function parseAttempt(item: string, target: string): CommandAttemptRef | undefined {
  try {
    const raw = JSON.parse(item)
    if (raw && typeof raw === 'object' && !Array.isArray(raw) && Object.keys(raw).length === 3 &&
        Object.hasOwn(raw, 'requestId') && Object.hasOwn(raw, 'target') && Object.hasOwn(raw, 'version') &&
        typeof raw.requestId === 'string' && /^[0-9a-f]{32}$/.test(raw.requestId) &&
        raw.target === target && validKey(raw.version, 512)) return Object.freeze(raw)
  } catch { /* Discard malformed entries. */ }
}

function attemptStore(target: string, { attemptScope, storage }: CommandEditorOptions) {
  if (attemptScope !== undefined && !validKey(attemptScope, 256)) return

  function slot() {
    const mount = panelURL('/')
    const mountScope = mount === '/' ? '/' : mount + '/'
    const prefix = 'flint:command-attempt:' + encodeURIComponent(mountScope) + ':'
    const key = prefix + encodeURIComponent(attemptScope ?? '') + ':' + encodeURIComponent(target)
    if (storage !== undefined) return { storage, key }
    const tab = typeof window !== 'undefined' && window.sessionStorage
    if (!tab) return
    const binding = typeof document !== 'undefined' && document.querySelector<HTMLMetaElement>('meta[name="flint-session-binding"]')
    if (binding) {
      if (!binding.content?.trim() || tab.getItem('flint:history-session:' + mountScope) !== binding.content) return
    } else if (!attemptScope) return
    return { storage: tab, key }
  }

  function read(clearRequestId?: string) {
    try {
      const current = slot()
      if (!current) return
      const item = current.storage.getItem(current.key)
      if (item === null) return
      const ref = parseAttempt(item, target)
      // Another editor may have recorded a newer attempt while this request was in flight.
      if (!ref || ref.requestId === clearRequestId) current.storage.removeItem(current.key)
      return ref
    } catch { /* Tab storage can be disabled. */ }
  }

  function save({ requestId, version }: CommandAttemptRef) {
    // A replay must not overwrite a newer reference and then clear it on success.
    const stored = read()
    if (stored && stored.requestId !== requestId) throw new PanelFetchError('invalid_target', unconfirmed)
    try {
      const current = slot()
      if (current) current.storage.setItem(current.key, JSON.stringify({ requestId, target, version }))
    } catch { /* Keep the immutable in-memory request available. */ }
  }

  return { read, save, clearStoredAttempt: (expectedRequestId: string) => read(expectedRequestId) }
}

export function createCommandEditorState(initial: Values, options: CommandEditorOptions) {
  return createBoundCommandEditor(initial, options)
}

export function createBoundCommandEditor(initial: Values, options: CommandEditorOptions, latest?: () => CommandEditorOptions) {
  const identity = commandEditorIdentity(options)
  const { target, idempotent, autoLookup } = options
  const transport = { preview: options.preview, apply: options.apply, lookup: options.lookup }
  // Check ownership before persisting anything, even for a retained handler or mutated options.
  function currentTransport() {
    if (!latest) return transport
    const next = latest()
    if (commandEditorIdentity(next).some((value, i) => !Object.is(value, identity[i]))) {
      throw new PanelFetchError('invalid_target', 'The data changed. Preview the change again.')
    }
    return next
  }
  const requestLookup = typeof transport.lookup === 'function' && validKey(target, 256)
    ? (request: CommandLookupRequest) => currentTransport().lookup!(request) : undefined
  const store = requestLookup && target ? attemptStore(target, options) : undefined
  const engine = createWriteState({ notifyOnOutcome: false })
  const listeners = new Set<() => void>()
  let base = draftCopy(initial)
  let values = base
  let confirmation: CommandConfirmation | undefined
  let applied = false
  let pending: Omit<CommandApplyRequest, 'signal'> | undefined
  let restored = store?.read()
  let verifiedNotExecuted = false
  let checking = false
  let lookupController: AbortController | undefined
  let lookupEpoch = 0
  let autoChecked = false
  let cancelAutoLookup: (() => void) | undefined
  let reconciliation: CommandLookupStatus | undefined
  let lookupDenied: number | undefined
  let lookupMessage = ''
  let lastOutcome: RequestOutcomeKind | undefined
  let snapshot = read()

  function currentAttempt() {
    if (restored) return restored
    if (pending && requestLookup && target) {
      return Object.freeze({ requestId: pending.requestId, target, version: pending.version })
    }
  }

  function read(): CommandEditorState {
    const write = engine.getState()
    const { phase, errors, message } = write
    const busy = write.busy || checking
    // A failed preview has no side effects. A lost apply or rejected replay
    // must keep the original immutable request locked until it is confirmed.
    const locked = (!!pending && !verifiedNotExecuted) || !!restored
    const uncertain = locked && !write.busy
    const previewFailed = !locked && phase === 'unknown'
    return {
      values, busy, errors, confirmation, applied, locked, checking, reconciliation,
      attempt: currentAttempt(),
      outcome: lastOutcome ?? write.outcome,
      denied: lastOutcome ? lookupDenied : write.denied,
      phase: uncertain ? 'unknown' : previewFailed ? 'error' : phase,
      message: lastOutcome ? lookupMessage : uncertain ? unconfirmed
        : previewFailed ? 'Could not update the preview.'
        : phase === 'conflict' && !message ? 'The data changed. Preview the change again.' : message,
      dirty: locked || !!confirmation || !sameDraftValue(base, values),
      canPreview: !locked && !busy && !confirmation,
      canLookup: locked && !busy && typeof requestLookup === 'function',
      canRetry: !!pending && !busy && (verifiedNotExecuted ||
        (uncertain && idempotent === true && reconciliation !== 'pending' && !lookupDenied)),
    }
  }

  function publish() {
    snapshot = read()
    for (const listener of listeners) listener()
  }

  function clearLookup() {
    verifiedNotExecuted = false
    reconciliation = undefined
    lookupDenied = undefined
    lookupMessage = ''
    lastOutcome = undefined
  }

  function discardApproval() {
    pending = undefined
    confirmation = undefined
    applied = false
    clearLookup()
  }

  function setValue(key: string, value: EditorValue) {
    if (snapshot.locked || checking || !Object.hasOwn(values, key)) return
    discardApproval()
    values = Object.freeze({ ...values, [key]: draftCopy(value) })
    if (engine.getState().phase === 'previewing') engine.abort()
    if (engine.getState().phase === 'unknown') engine.acknowledge()
    engine.markDirty(key)
    publish()
  }

  async function preview() {
    if (!snapshot.canPreview) return
    if (engine.getState().phase === 'unknown') engine.acknowledge()
    discardApproval()
    const submitted = values
    const result = engine.runPreview(signal => {
      snapshot = read()
      return currentTransport().preview({ values: submitted, signal })
    }, {
      verify: data => (requestLookup ? validKey(data.version, 512) : typeof data.version === 'string' && !!data.version.trim()) &&
        typeof data.summary === 'string' && !!data.summary.trim(),
      onSuccess: data => {
        confirmation = Object.freeze({ version: data.version!, summary: data.summary! })
      },
    })
    publish()
    await result
    publish()
  }

  async function apply(body: Omit<CommandApplyRequest, 'signal'>, replay: boolean) {
    pending = body
    confirmation = undefined
    const result = engine.runWrite(signal => {
      // The host can call back into the editor synchronously during dispatch.
      snapshot = read()
      const current = currentTransport()
      if (snapshot.attempt) store?.save(snapshot.attempt)
      return current.apply(Object.freeze({ ...body, signal }))
    }, {
      retry: replay,
      verify: data => data.applied === true,
      onSuccess: () => {
        applied = true
        base = values
      },
    })
    publish()
    const outcome = await result
    // A rejected replay says nothing about the result of the original request.
    if (outcome?.kind === 'ok' || (!replay && outcome && outcome.kind !== 'unknown')) {
      store?.clearStoredAttempt(body.requestId)
      pending = undefined
    }
    publish()
  }

  function confirm() {
    if (!confirmation || pending || snapshot.locked || snapshot.busy) return
    const requestId = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('')
    return apply({ values, version: confirmation.version, requestId }, false)
  }

  function retry() {
    if (!pending || !snapshot.canRetry || snapshot.busy) return
    const fromNotExecuted = verifiedNotExecuted
    clearLookup()
    return apply(pending, !fromNotExecuted)
  }

  function reset(next: Values = base) {
    if (snapshot.locked || snapshot.busy) return
    engine.reset()
    discardApproval()
    base = values = draftCopy(next)
    publish()
  }

  async function lookup() {
    const attempt = currentAttempt()
    if (!requestLookup || snapshot.busy || !snapshot.locked || !attempt) return
    const epoch = ++lookupEpoch
    lookupController = new AbortController()
    const { signal } = lookupController
    checking = true
    publish()
    if (signal.aborted) return
    let reply: WriteReply<CommandLookupPayload> | undefined
    let caught: unknown
    try {
      reply = await requestLookup(Object.freeze({ ...attempt, signal }))
    } catch (error) {
      caught = error
    }
    if (epoch !== lookupEpoch) return
    const outcome = classifyRequestOutcome<CommandLookupPayload>({
      status: reply?.status, headers: reply?.headers, data: reply?.data, error: caught, signal,
    })
    lookupController = undefined
    checking = false
    if (outcome.kind === 'aborted') {
      publish()
      return
    }

    autoChecked = true
    if (outcome.kind === 'ok') lookupDenied = undefined
    lastOutcome = outcome.kind
    const { status, message } = outcome.data
    if (outcome.kind === 'ok' && (status === 'committed' || status === 'not_executed')) {
      store?.clearStoredAttempt(attempt.requestId)
      restored = undefined
      reconciliation = status
      lookupMessage = message ?? ''
      applied = status === 'committed'
      if (applied) {
        if (pending) base = values
        pending = undefined
      }
      verifiedNotExecuted = !!pending && status === 'not_executed'
      engine.reset()
    } else if (outcome.kind === 'ok' && status === 'pending') {
      reconciliation = 'pending'
      lookupMessage = message || 'The command is still in progress. Check again before retrying.'
    } else if (outcome.kind === 'ok') {
      reconciliation = 'unknown'
      lastOutcome = 'unknown'
      lookupMessage = message || unconfirmed
    } else if (outcome.kind === 'denied' || outcome.kind === 'session_changed') {
      lookupDenied = outcome.status
      reconciliation = undefined
      lookupMessage = message ?? outcome.notice?.message ?? 'Access denied.'
    } else {
      // A failed check cannot lift a pending or denied attempt's retry lock.
      if (reconciliation !== 'pending' && !lookupDenied) reconciliation = 'unknown'
      lookupMessage = outcome.kind === 'local_refusal' ? outcome.message
        : message ?? ('notice' in outcome ? outcome.notice?.message : undefined) ?? unconfirmed
    }
    publish()
  }

  return {
    getState: () => snapshot,
    setValue, preview, confirm, lookup, retry, reset,
    subscribe(listener: () => void) {
      listeners.add(listener)
      if (restored && requestLookup && autoLookup !== false && !autoChecked && !checking && !cancelAutoLookup) {
        let cancelled = false
        cancelAutoLookup = () => { cancelled = true }
        queueMicrotask(() => {
          if (cancelled) return
          cancelAutoLookup = undefined
          if (listeners.size && restored && !autoChecked && !snapshot.busy) void lookup()
        })
      }
      return () => {
        listeners.delete(listener)
        if (listeners.size) return
        cancelAutoLookup?.()
        cancelAutoLookup = undefined
        if (lookupController) {
          lookupEpoch++
          lookupController.abort()
          lookupController = undefined
          checking = false
        }
        if (engine.getState().busy) engine.abort()
        if (snapshot.busy) publish()
      }
    },
  }
}
