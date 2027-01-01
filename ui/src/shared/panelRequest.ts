import { PanelFetchError, panelTarget } from './panelFetch.ts'
import { sendJSON } from './request.ts'
import { classifyRequestOutcome, type RequestOutcomeKind } from './requestOutcome.ts'

export interface PanelRequestOptions {
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE'
  body?: unknown
  signal?: AbortSignal
  /** Request validation alone on a route that explicitly supports it. */
  precognition?: true | readonly string[]
  /** Defer a background GET while the view is hidden or being edited. */
  background?: boolean
  /** Changing the controller's scope discards any previous result. */
  scope?: string
}

/** Send a JSON request to a server-provided panel URL. Check response.ok before using data. */
export async function panelRequest<T = unknown>(url: string, options: PanelRequestOptions = {}) {
  return sendPanelRequest<T>(url, options, true)
}

// Recover session headers for future requests without replaying a command.
export function postPanelCommand<T>(url: string, body: unknown, signal: AbortSignal) {
  return sendPanelRequest<T>(url, { method: 'POST', body, signal }, false)
}

async function sendPanelRequest<T>(url: string, options: PanelRequestOptions, replayAfterCSRF: boolean) {
  const { method = 'GET', body, signal } = options
  let headers: Record<string, string> | undefined
  if (options.precognition) {
    if (!['POST', 'PUT', 'PATCH'].includes(method.toUpperCase())) {
      throw new PanelFetchError('invalid_precognition_method', 'Live validation requires POST, PUT or PATCH')
    }
    headers = { Precognition: 'true' }
    if (options.precognition !== true && options.precognition.length) {
      headers['Precognition-Validate-Only'] = options.precognition.join(',')
    }
  }
  const { response, payload } = await sendJSON(panelTarget(url).href, method, body, headers, signal,
    replayAfterCSRF ? 'panelRequest' : 'command')
  return { response, data: payload as T }
}

export interface PanelRequestResult<T> {
  response: Response
  data: T
  ok: boolean
  status: number
}

export interface PanelRequestState<T> {
  data: T | undefined
  status: number | undefined
  loading: boolean
  error: string
  outcome: RequestOutcomeKind | undefined
  lastSuccessAt: number | undefined
  stale: boolean
  unavailable: boolean
  empty: boolean
}

export interface PanelRequestControllerOptions<T> {
  isEmpty?: (data: T) => boolean
  scope?: string
  now?: () => number
}

export function initialPanelRequestState<T>(): PanelRequestState<T> {
  return {
    data: undefined, status: undefined, loading: false, error: '', outcome: undefined,
    lastSuccessAt: undefined, stale: false, unavailable: false, empty: false,
  }
}

function isEmpty(data: unknown) {
  return data === undefined || data === null || data === '' || (Array.isArray(data) && data.length === 0)
}

/** One owner per hook. A transport can still finish after cancellation. */
export function createPanelRequest<T>(update: (change: Partial<PanelRequestState<T>>) => void,
  config: PanelRequestControllerOptions<T> = {}) {
  type Result = Promise<PanelRequestResult<T> | undefined>
  interface Pending {
    controller: AbortController
    detach: () => void
    refresh?: { url: string, signal?: AbortSignal, result: Result }
  }
  let currentScope = config.scope
  let editing = false
  let settled = initialPanelRequestState<T>()
  let pending: Pending | undefined
  let deferred: { resume: () => void, cancel: () => void } | undefined

  function settle(state: PanelRequestState<T>) {
    settled = state
    update(state)
  }

  function fail(outcome: RequestOutcomeKind, error: string, status = settled.status, data?: T) {
    if (outcome === 'denied' || outcome === 'session_changed') {
      settle({ ...initialPanelRequestState<T>(), status, error, outcome, unavailable: true })
      return
    }
    const stale = settled.lastSuccessAt !== undefined
    const unavailable = outcome !== 'validation' && outcome !== 'conflict'
    // Error payloads remain available on the result, but never replace a good read.
    settle({
      ...settled, status, error, outcome, stale, unavailable,
      ...(!stale && { data: outcome === 'unknown' || outcome === 'local_refusal' ? undefined : data }),
    })
  }

  function paused() {
    return editing || (typeof document !== 'undefined' && document.visibilityState === 'hidden')
  }

  function resume() {
    if (!paused()) deferred?.resume()
  }

  function setEditing(active: boolean) {
    editing = active
    if (!active) resume()
  }

  function defer(url: string, options: PanelRequestOptions) {
    return new Promise<PanelRequestResult<T> | undefined>(resolve => {
      const { signal } = options
      const owner = typeof document === 'undefined' ? undefined : document
      const detach = () => {
        deferred = undefined
        owner?.removeEventListener?.('visibilitychange', resume)
        signal?.removeEventListener('abort', discard)
      }
      const discard = () => {
        detach()
        resolve(undefined)
      }
      deferred = {
        cancel: discard,
        resume() {
          detach()
          resolve(execute(url, options))
        },
      }
      owner?.addEventListener?.('visibilitychange', resume)
      signal?.addEventListener('abort', discard, { once: true })
    })
  }

  function cancelPending(reason?: unknown) {
    const previous = pending
    pending = undefined
    previous?.detach()
    previous?.controller.abort(reason)
  }

  function stopLoading() {
    update({ loading: false, error: settled.error })
  }

  function abort() {
    deferred?.cancel()
    cancelPending()
    stopLoading()
  }

  function reset() {
    deferred?.cancel()
    cancelPending()
    settle(initialPanelRequestState<T>())
  }

  function setScope(scope: string | undefined) {
    deferred?.cancel()
    if (scope === currentScope) return
    currentScope = scope
    reset()
  }

  function execute(url: string, options: PanelRequestOptions = {}): Result {
    if ('scope' in options && options.scope !== currentScope) setScope(options.scope)
    deferred?.cancel()
    const { signal } = options
    const background = options.background === true && (options.method ?? 'GET').toUpperCase() === 'GET'
    if (background && paused()) return signal?.aborted ? Promise.resolve(undefined) : defer(url, { ...options })
    const refresh = pending?.refresh
    const share = background && options.body === undefined && !options.precognition
    // Sharing a transport must not couple callers with independent cancellation.
    if (share && refresh?.url === url && refresh.signal === signal) return refresh.result
    cancelPending()
    if (signal?.aborted) {
      stopLoading()
      return Promise.resolve(undefined)
    }
    const controller = new AbortController()
    const onAbort = () => {
      cancelPending(signal?.reason)
      stopLoading()
    }
    const detach = () => signal?.removeEventListener('abort', onAbort)
    const current: Pending = { controller, detach }
    pending = current
    signal?.addEventListener('abort', onAbort, { once: true })
    update({ loading: true, error: '' })
    const result = dispatch(url, options, controller)
    if (share) current.refresh = { url, signal, result }
    return result
  }

  async function dispatch(url: string, options: PanelRequestOptions, controller: AbortController): Result {
    try {
      const { response, data } = await panelRequest<T>(url, { ...options, signal: controller.signal })
      // Classify the transport independently of its arbitrary JSON payload.
      const { kind } = classifyRequestOutcome({ response, signal: controller.signal })
      if (kind === 'aborted') return
      const { status, ok } = response
      if (kind === 'ok') {
        const empty = (config.isEmpty ?? isEmpty)(data)
        const lastSuccessAt = (config.now ?? Date.now)()
        if (controller.signal.aborted) return
        settle({ loading: false, data, status, error: '', outcome: kind, lastSuccessAt, stale: false, unavailable: false, empty })
      } else {
        fail(kind, `Request failed with status ${status}`, status, data)
      }
      return { response, data, ok, status }
    } catch (err) {
      const { kind } = classifyRequestOutcome({ error: err, signal: controller.signal })
      if (controller.signal.aborted) return
      if (kind === 'aborted') stopLoading()
      else fail(kind, err instanceof Error && err.message ? err.message : 'Request failed')
    } finally {
      if (pending?.controller === controller) {
        pending.detach()
        pending = undefined
      }
    }
  }

  return { execute, abort, reset, setEditing, setScope }
}
