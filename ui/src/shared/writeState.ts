import type { FailureDetails, Localized } from './contracts.ts'
import { notifyServer, readNotification, type Notification } from './feedback.ts'
import { feedbackMessage, type Language, type Parameters } from './locale.ts'
import { classifyRequestOutcome, type RequestOutcome, type RequestOutcomeKind } from './requestOutcome.ts'
import { renderedPageHref } from './renderedPage.ts'

export type WritePhase = 'idle' | 'dirty' | 'previewing' | 'saving' | 'conflict' | 'error' | 'unknown'

export interface PendingWrite {
  href: string
  collectionUrl: string
  ids: Set<string>
}

let pending: PendingWrite[] = []
const pendingSubscribers = new Set<() => void>()

function publishPending(next: PendingWrite[]) {
  pending = next
  for (const publish of pendingSubscribers) publish()
}

export function pendingWritesSnapshot(): PendingWrite[] {
  return pending
}

export function subscribePendingWrites(fn: () => void): () => void {
  pendingSubscribers.add(fn)
  return () => { pendingSubscribers.delete(fn) }
}

export function hasOverlappingWrite(collectionUrl: string, ids: Iterable<string>, writes = pending): boolean {
  const href = renderedPageHref()
  const targets = ids instanceof Set ? ids : new Set(ids)
  return writes.some(write => write.collectionUrl === collectionUrl && write.href === href &&
    (targets.size === 0 || write.ids.size === 0 || [...targets].some(id => write.ids.has(id))))
}

export function claimPendingWrite(collectionUrl: string, ids: Iterable<string>): () => void {
  return claimWrite({ href: renderedPageHref(), collectionUrl, ids: new Set(ids) }).release
}

function claimWrite(entry: PendingWrite) {
  publishPending([...pending, entry])
  let released = false
  function release() {
    if (released) return
    released = true
    publishPending(pending.filter(item => item !== entry))
  }
  return { entry, release }
}

type WriteClaim = ReturnType<typeof claimWrite>

export type FocusTarget = HTMLElement | null | undefined | (() => HTMLElement | null | undefined)

function resolveTarget(target?: FocusTarget): HTMLElement | null {
  const el = typeof target === 'function' ? target() : target
  return el && el.isConnected && !el.hasAttribute('disabled') ? el : null
}

/** Restore focus to primary if still connected and enabled, otherwise fallback. */
export function restoreFocus(primary?: FocusTarget, fallback?: FocusTarget): boolean {
  const target = resolveTarget(primary) ?? resolveTarget(fallback)
  if (!target) return false
  target.focus({ preventScroll: true })
  return typeof document === 'undefined' || document.activeElement === target
}

/** Focus the first invalid control inside container, or fallback to a summary/status target. */
export function focusFirstInvalid(container: HTMLElement | null | undefined, summarySelector = '[data-validation-summary], [role="alert"]'): boolean {
  if (!container) return false
  const invalid = container.querySelector<HTMLElement>('[data-field-invalid]')
  invalid?.closest('details')?.setAttribute('open', '')
  const control = invalid?.querySelector<HTMLLabelElement>('label')?.control
    ?? invalid?.querySelector<HTMLElement>('[aria-invalid="true"], input, select, textarea, [role="textbox"][contenteditable="true"]')
  if (restoreFocus(control)) return true
  const ariaInvalid = container.querySelector<HTMLElement>('[aria-invalid="true"]')
  if (restoreFocus(ariaInvalid)) return true
  return restoreFocus(container.querySelector<HTMLElement>(summarySelector))
}

export interface WritePayload extends FailureDetails {
  code?: string
  message?: string
  params?: Parameters
  errors?: Record<string, string>
  errorCodes?: Record<string, string>
  errorParams?: Record<string, Parameters>
  notification?: unknown
}

export interface WriteReply<TData = WritePayload> {
  status: number
  headers?: Headers
  data?: TData
}

export type ClassifiedWriteOutcome<TData = WritePayload> =
  | { kind: 'ok'; status: number; data: TData }
  | { kind: 'validation'; status: 422; data: TData }
  | { kind: 'conflict'; status: 409; data: TData }
  | { kind: 'denied'; status: 401 | 403 | 404 | 419; data: TData; notice?: Notification }
  | { kind: 'error'; status: number; data: TData; notice?: Notification }
  | { kind: 'unknown'; status: number; data: TData; notice?: Notification }

// Keep the six public write results exhaustive for existing SDK consumers.
function writeOutcome<TData>(result: RequestOutcome<TData>): ClassifiedWriteOutcome<TData> {
  if (result.kind === 'session_changed') return { ...result, kind: 'denied' }
  if (result.kind === 'local_refusal') return { kind: 'error', status: 0, data: result.data, notice: result.notice }
  if (result.kind === 'aborted') return { kind: 'unknown', status: 0, data: result.data }
  return result
}

export function classifyWriteReply<TData extends WritePayload>(reply?: WriteReply<TData>): ClassifiedWriteOutcome<TData> {
  return writeOutcome(classifyRequestOutcome<TData>({ status: reply?.status, headers: reply?.headers, data: reply?.data }))
}

export interface WriteState<TConflict = unknown> {
  phase: WritePhase
  outcome?: RequestOutcomeKind
  busy: boolean
  dirty: boolean
  stopped: boolean
  epoch: number
  editEpoch: number
  message: string
  code?: string
  params?: Parameters
  errors: Record<string, string>
  errorCodes: Record<string, string>
  errorParams: Record<string, Parameters>
  conflict?: TConflict
  confirmation?: string
  validation: number
  denied?: number
}

export interface WriteStateOptions {
  collectionUrl?: string
  ids?: () => Iterable<string>
  notifyOnOutcome?: boolean
}

export interface WriteRunOptions<TData extends WritePayload, TConflict> {
  ids?: Iterable<string>
  /** Retry the same idempotent write without unlocking the unconfirmed attempt. */
  retry?: boolean
  /** Return false when a 2xx response lacks required commit confirmation (becomes unknown). */
  verify?: (data: TData) => boolean
  /** A read-only preview may fail locally without requiring a refresh before retrying. */
  previewError?: string
  extractConflict?: (data: TData) => TConflict | undefined
  notifySuccess?: boolean
  onSuccess?: (data: TData, staleEdit: boolean) => void
  onConflict?: (conflict: TConflict | undefined, data: TData) => void
  onDenied?: (status: number, data: TData) => void
  onValidation?: (data: TData, staleEdit: boolean) => void
  onUnknown?: (data: TData) => void
}

export interface WriteEngine<TConflict = unknown> {
  getState: () => WriteState<TConflict>
  subscribe: (fn: () => void) => () => void
  markDirty: (fieldKey?: string) => void
  markClean: () => void
  clearError: (fieldKey?: string) => void
  setConfirmation: (token?: string) => void
  isOverlapping: (ids?: Iterable<string>) => boolean
  runPreview: <TData extends WritePayload>(
    task: (signal: AbortSignal) => Promise<WriteReply<TData>>,
    options?: WriteRunOptions<TData, TConflict>,
  ) => Promise<ClassifiedWriteOutcome<TData> | undefined>
  runWrite: <TData extends WritePayload>(
    task: (signal: AbortSignal) => Promise<WriteReply<TData>>,
    options?: WriteRunOptions<TData, TConflict>,
  ) => Promise<ClassifiedWriteOutcome<TData> | undefined>
  resolveConflict: (keepDraft: boolean, apply?: () => void) => void
  acknowledge: () => void
  reset: () => void
  abort: () => void
}

export function createWriteState<TConflict = unknown>(options: WriteStateOptions = {}): WriteEngine<TConflict> {
  const listeners = new Set<() => void>()
  let state: WriteState<TConflict> = {
    phase: 'idle',
    busy: false,
    dirty: false,
    stopped: false,
    epoch: 0,
    editEpoch: 0,
    message: '',
    errors: {},
    errorCodes: {},
    errorParams: {},
    validation: 0,
  }
  let controller: AbortController | undefined
  let pendingClaim: WriteClaim | undefined
  let disposed = false

  function emit() {
    for (const fn of listeners) fn()
  }

  function setState(patch: Partial<WriteState<TConflict>>) {
    state = { ...state, ...patch }
    state.busy = state.phase === 'previewing' || state.phase === 'saving'
    emit()
  }

  function release(claim: WriteClaim | undefined) {
    if (pendingClaim === claim) pendingClaim = undefined
    claim?.release()
  }

  function clearFieldError(key: string): Partial<WriteState<TConflict>> {
    if (!Object.hasOwn(state.errors, key) && !Object.hasOwn(state.errorCodes, key)) return {}
    const errors = { ...state.errors }
    const errorCodes = { ...state.errorCodes }
    const errorParams = { ...state.errorParams }
    delete errors[key]
    delete errorCodes[key]
    delete errorParams[key]
    const clearedAll = !state.stopped && Object.keys(errors).length === 0 && state.code === 'check_fields'
    return { errors, errorCodes, errorParams, ...(clearedAll && { message: '', code: undefined, params: undefined }) }
  }

  function markDirty(fieldKey?: string) {
    const patch = fieldKey ? clearFieldError(fieldKey) : {}
    const nextEdit = state.editEpoch + 1
    const unconfirmed = state.stopped || state.phase === 'unknown'
    const nextPhase: WritePhase = state.busy ? state.phase
      : unconfirmed ? 'unknown'
      : state.phase === 'conflict' ? 'conflict'
      : 'dirty'
    const clearGeneralError = !unconfirmed && state.phase === 'error' &&
      (!fieldKey || Object.keys(patch.errors ?? state.errors).length === 0)
    setState({
      ...patch,
      dirty: true,
      editEpoch: nextEdit,
      confirmation: undefined,
      phase: nextPhase,
      ...(!fieldKey && !unconfirmed && state.phase !== 'conflict' && {
        message: '', code: undefined, params: undefined, errors: {}, errorCodes: {}, errorParams: {},
      }),
      ...(clearGeneralError && { message: '', code: undefined, params: undefined }),
    })
  }

  function markClean() {
    if (state.busy || state.stopped) return
    setState({
      dirty: false,
      phase: 'idle',
      outcome: undefined,
      message: '',
      code: undefined,
      params: undefined,
      errors: {},
      errorCodes: {},
      errorParams: {},
      conflict: undefined,
      denied: undefined,
    })
  }

  function clearError(fieldKey?: string) {
    if (fieldKey) {
      const patch = clearFieldError(fieldKey)
      if (Object.keys(patch).length) setState(patch)
      return
    }
    setState({
      errors: {},
      errorCodes: {},
      errorParams: {},
      message: '',
      code: undefined,
      params: undefined,
      ...(!state.stopped && state.phase === 'error' && { phase: state.dirty ? 'dirty' : 'idle' }),
    })
  }

  function setConfirmation(token?: string) {
    setState({ confirmation: token })
  }

  function isOverlapping(ids?: Iterable<string>) {
    if (!options.collectionUrl) return false
    return hasOverlappingWrite(options.collectionUrl, ids ?? options.ids?.() ?? [])
  }

  async function execute<TData extends WritePayload>(
    mode: 'previewing' | 'saving',
    task: (signal: AbortSignal) => Promise<WriteReply<TData>>,
    runOptions: WriteRunOptions<TData, TConflict> = {},
  ): Promise<ClassifiedWriteOutcome<TData> | undefined> {
    // A rejected retry can have its own denial or validation details while
    // the original write is still unconfirmed.
    const wasUnknown = state.stopped
    if (disposed || state.busy) return
    if (wasUnknown ? mode !== 'saving' || !runOptions.retry : state.phase === 'unknown') return
    const href = renderedPageHref()
    const priorClaim = pendingClaim
    let target: PendingWrite | undefined
    if (mode === 'saving' && options.collectionUrl) {
      const { collectionUrl } = options
      const prior = priorClaim?.entry
      const ids = new Set(runOptions.ids ?? options.ids?.() ?? prior?.ids ?? [])
      // Only the original target may reuse its claim. A retry must still
      // respect every other button's pending write.
      if (prior && (prior.href !== href || prior.collectionUrl !== collectionUrl ||
          prior.ids.size !== ids.size || [...ids].some(id => !prior.ids.has(id)))) return
      if (hasOverlappingWrite(collectionUrl, ids, prior ? pending.filter(item => item !== prior) : pending)) return
      if (!prior) target = { href, collectionUrl, ids }
    }
    controller?.abort()
    const currentController = new AbortController()
    controller = currentController
    const runEpoch = state.epoch + 1
    const submittedEdit = state.editEpoch
    const ownClaim = target && claimWrite(target)
    if (ownClaim) pendingClaim = ownClaim

    setState({
      phase: mode,
      outcome: undefined,
      epoch: runEpoch,
      errors: {},
      errorCodes: {},
      errorParams: {},
      message: '',
      code: undefined,
      params: undefined,
      denied: undefined,
    })

    let reply: WriteReply<TData> | undefined
    let caught: unknown
    try {
      reply = await task(currentController.signal)
    } catch (error) {
      caught = error
    }
    if (disposed || state.epoch !== runEpoch) {
      release(ownClaim)
      return
    }
    if (controller === currentController) controller = undefined
    const outcome = classifyRequestOutcome<TData>({
      status: reply?.status, headers: reply?.headers, data: reply?.data, error: caught, signal: currentController.signal,
    })
    if (outcome.kind === 'aborted' || renderedPageHref() !== href) {
      release(ownClaim)
      setState({ phase: wasUnknown ? 'unknown' : state.dirty ? 'dirty' : 'idle', outcome: 'aborted' })
      return
    }

    const classified = writeOutcome(outcome)
    const staleEdit = state.editEpoch !== submittedEdit
    const shouldNotify = options.notifyOnOutcome !== false
    const errorPhase = wasUnknown ? 'unknown' : 'error'
    if (outcome.kind === 'local_refusal') {
      release(ownClaim)
      setState({
        phase: errorPhase, stopped: wasUnknown, outcome: outcome.kind,
        confirmation: undefined, code: wasUnknown ? 'unconfirmed_mutation' : outcome.code, message: outcome.message,
      })
      if (shouldNotify) notifyServer(outcome.notice)
      return wasUnknown ? { kind: 'unknown', status: 0, data: outcome.data, notice: outcome.notice } : classified
    }
    const details: FailureDetails = { requestId: classified.data.requestId, diagnostic: classified.data.diagnostic }
    const invalid = classified.kind === 'ok' && runOptions.verify && !runOptions.verify(classified.data)
    if (mode === 'previewing' && runOptions.previewError && (classified.kind === 'unknown' || invalid)) {
      setState({ phase: 'error', outcome: 'unknown', confirmation: undefined, message: runOptions.previewError })
      return { kind: 'error', status: classified.status, data: classified.data }
    }

    if (classified.kind === 'ok') {
      if (invalid) {
        const fallback = 'The result could not be confirmed. Check the record before retrying.'
        const notice = readNotification(classified.data.notification) ?? feedbackMessage(fallback)
        setState({
          phase: 'unknown',
          outcome: 'unknown',
          stopped: mode === 'saving',
          confirmation: undefined,
          message: notice?.message ?? fallback,
          code: 'unconfirmed_mutation',
        })
        if (shouldNotify) notifyServer(notice, details)
        runOptions.onUnknown?.(classified.data)
        return { kind: 'unknown', status: classified.status, data: classified.data, notice }
      }
      if (mode === 'saving') release(ownClaim ?? priorClaim)
      if (runOptions.notifySuccess !== false && shouldNotify) notifyServer(classified.data.notification)
      setState({
        phase: staleEdit ? 'dirty' : 'idle',
        outcome: 'ok',
        stopped: false,
        dirty: staleEdit,
        conflict: undefined,
        ...(mode === 'saving' && { confirmation: undefined }),
        message: '',
        code: undefined,
        params: undefined,
        errors: {},
        errorCodes: {},
        errorParams: {},
      })
      runOptions.onSuccess?.(classified.data, staleEdit)
      return classified
    }

    if (classified.kind !== 'unknown') release(ownClaim)

    if (classified.kind === 'validation') {
      if (!staleEdit) {
        setState({
          phase: errorPhase,
          outcome: 'validation',
          confirmation: undefined,
          errors: classified.data.errors ?? {},
          errorCodes: classified.data.errorCodes ?? {},
          errorParams: classified.data.errorParams ?? {},
          message: classified.data.message ?? 'Check the submitted fields.',
          code: 'check_fields',
          params: classified.data.params,
          validation: state.validation + 1,
        })
      } else {
        setState({ phase: wasUnknown ? 'unknown' : 'dirty', outcome: 'validation', confirmation: undefined })
      }
      runOptions.onValidation?.(classified.data, staleEdit)
      return classified
    }

    if (classified.kind === 'conflict') {
      const conflict = runOptions.extractConflict?.(classified.data)
      setState({
        phase: wasUnknown ? 'unknown' : 'conflict',
        outcome: 'conflict',
        confirmation: undefined,
        conflict,
        message: classified.data.message ?? '',
        code: classified.data.code,
        params: classified.data.params,
      })
      if (shouldNotify) notifyServer(classified.data.notification)
      runOptions.onConflict?.(conflict, classified.data)
      return classified
    }

    if (classified.kind === 'denied') {
      setState({
        phase: errorPhase,
        outcome: outcome.kind,
        confirmation: undefined,
        denied: classified.status,
        message: classified.data.message ?? classified.notice?.message ?? 'Access denied.',
        code: classified.data.code,
        params: classified.data.params,
      })
      if (shouldNotify) notifyServer(classified.notice, details)
      runOptions.onDenied?.(classified.status, classified.data)
      return classified
    }

    if (classified.kind === 'error') {
      setState({
        phase: errorPhase,
        outcome: 'error',
        confirmation: undefined,
        message: classified.data.message ?? classified.notice?.message ?? 'The operation could not be completed.',
        code: classified.data.code,
        params: classified.data.params,
      })
      if (shouldNotify) notifyServer(classified.notice, details)
      return classified
    }

    // 5xx or network error: write outcome is unknown. Do NOT release PendingWrite
    // and do NOT allow auto-retry until the caller refreshes/acknowledges.
    setState({
      phase: 'unknown',
      outcome: 'unknown',
      stopped: mode === 'saving',
      confirmation: undefined,
      message: classified.data.message ?? classified.notice?.message ??
        'The result could not be confirmed. Check the record before retrying.',
      code: 'unconfirmed_mutation',
    })
    if (shouldNotify) notifyServer(classified.notice, details)
    runOptions.onUnknown?.(classified.data)
    return classified
  }

  function resolveConflict(keepDraft: boolean, apply?: () => void) {
    if (state.stopped) return
    if (state.phase !== 'conflict' && !state.conflict) return
    apply?.()
    setState({
      conflict: undefined,
      confirmation: undefined,
      dirty: keepDraft,
      phase: keepDraft ? 'dirty' : 'idle',
      message: '',
      code: undefined,
      params: undefined,
      errors: {},
      errorCodes: {},
      errorParams: {},
    })
  }

  function acknowledge() {
    if (state.busy) return
    release(pendingClaim)
    setState({
      stopped: false,
      outcome: undefined,
      phase: state.dirty ? 'dirty' : 'idle',
      message: '',
      code: undefined,
      params: undefined,
    })
  }

  function reset() {
    controller?.abort()
    controller = undefined
    release(pendingClaim)
    setState({
      phase: 'idle',
      outcome: undefined,
      stopped: false,
      dirty: false,
      epoch: state.epoch + 1,
      editEpoch: state.editEpoch + 1,
      message: '',
      code: undefined,
      params: undefined,
      errors: {},
      errorCodes: {},
      errorParams: {},
      conflict: undefined,
      confirmation: undefined,
      denied: undefined,
    })
  }

  function abort() {
    controller?.abort()
    controller = undefined
    if (!state.stopped) release(pendingClaim)
    if (state.busy) setState({
      phase: state.stopped ? 'unknown' : state.dirty ? 'dirty' : 'idle', outcome: 'aborted', epoch: state.epoch + 1,
    })
  }

  return {
    getState: () => state,
    subscribe(fn: () => void) {
      disposed = false
      listeners.add(fn)
      return () => {
        listeners.delete(fn)
        if (!listeners.size) {
          controller?.abort()
          controller = undefined
          release(pendingClaim)
          if (state.busy) {
            state = { ...state, busy: false, phase: state.dirty ? 'dirty' : 'idle', epoch: state.epoch + 1 }
          }
        }
      }
    },
    markDirty,
    markClean,
    clearError,
    setConfirmation,
    isOverlapping,
    runPreview: (task, opts) => execute('previewing', task, opts),
    runWrite: (task, opts) => execute('saving', task, opts),
    resolveConflict,
    acknowledge,
    reset,
    abort,
  }
}

export function localizedFallback(language: Language, fallback: string, map?: Localized): string {
  return map?.[language] || fallback
}
