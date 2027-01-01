import { beginProgress, dismissOperationNotice, notify, readNotification } from './feedback.ts'
import type { Localized } from './contracts.ts'
import { currentLocale, translate, type Language } from './locale.ts'
import {
  expireCenterSession, expiredMessage, onCenterSessionExpired, operationSnapshot, reloadReason, requireReload,
  type OperationSummary, type SummarySource,
} from './panelSummary.ts'
import { rejectionNotice, requestJSON, sendJSON } from './request.ts'
import { classifyRequestOutcome } from './requestOutcome.ts'

export interface OperationCenter {
  scope?: string
  url: string
  active: number
  unread: number
  partial?: boolean
}

const nativeKinds = ['mcp.update', 'export', 'import.preview', 'import.apply'] as const
const statuses = ['queued', 'running', 'ready', 'failed', 'expired'] as const

export interface Operation {
  id: string
  kind: typeof nativeKinds[number]
  status: typeof statuses[number]
  resource: string
  title?: string
  titles?: Localized
  format: string
  processed: number
  total?: number
  rows: number
  skipped: number
  attempt: number
  code?: string
  createdAt: string
  expiresAt?: string
  unread: boolean
  readUrl?: string
  dismissUrl?: string
  stopUrl?: string
  downloadUrl?: string
  previewUrl?: string
  remapUrl?: string
  applyUrl?: string
  reportUrl?: string
}

export type OperationRow = Operation | (Omit<Operation, 'kind'> & {
  kind: 'external'
  title: string
  detailUrl?: string
  cancelUrl?: string
  retryUrl?: string
})

export interface OperationPage extends OperationCenter {
  items: OperationRow[]
  next?: string
}

export const operationErrors = new Map([
  ['mcp_stopped', 'Stopped. Completed batches were kept.'],
  ['mcp_stale', 'A record changed. Completed batches were kept.'],
  ['selection_empty', 'No records are available. Refresh your selection.'],
  ['export_stale', 'The selection has changed. Run a new export.'],
  ['import_stale', 'Preview the file again before applying it.'],
  ['forbidden', 'Access denied.'],
  ['export_limit', 'Narrow your filters and run the export again.'],
  ['import_limit', 'The import exceeds the configured limits.'],
  ['invalid_import', 'Check the file and preview it again.'],
  ['failed', 'The operation could not be completed.'],
])

type AcceptedOperation = Pick<Operation, 'id' | 'status'>

function identified(op: Partial<OperationRow>) {
  return typeof op?.id === 'string' && !!op.id && !!op.status && statuses.includes(op.status) &&
    typeof op.resource === 'string' && typeof op.format === 'string'
}

// Only a native operation can acknowledge a queued import, export or MCP command.
function accepted(op: Partial<Operation>): op is AcceptedOperation {
  return identified(op) && !!op.kind && nativeKinds.includes(op.kind)
}

const count = (value: number | undefined): value is number => value !== undefined && Number.isSafeInteger(value) && value >= 0

function listed(op: OperationRow) {
  return typeof op?.createdAt === 'string' && count(op.processed) && (op.kind === 'external'
    ? identified(op) && typeof op.title === 'string' && !!op.title.trim() && typeof op.unread === 'boolean' &&
      (op.total === undefined || count(op.total) && op.processed <= op.total)
    : accepted(op))
}

const queued = new Set<(op: AcceptedOperation) => void>()

// One key per user action. Retain it while the result is uncertain, including
// across a CSRF retry. The dialog resets it on file or mapping changes.
export function queueCommand() {
  let previous: { url: string, signature: string, key: string } | undefined
  return async (url: string, body: URLSearchParams | FormData | object, signal: AbortSignal) => {
    const signature = body instanceof URLSearchParams ? body.toString() : JSON.stringify(body)
    if (!previous || previous.url !== url || previous.signature !== signature) {
      const key = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('')
      previous = { url, signature, key }
    }
    const { response, data } = await requestJSON<Operation>(url, 'POST', body, { 'Idempotency-Key': previous.key }, signal)
    if (signal.aborted) return
    if (response.status === 401) expireCenterSession()
    const { language } = currentLocale.getState()
    if (response.status !== 202 || response.redirected || !accepted(data)) {
      const fallback = response.status === 413 ? 'The import exceeds the configured limits.'
        : rejectionNotice(response.status, response.headers)?.message ?? 'Could not queue the operation. Retry the request.'
      return {
        status: response.status,
        code: data.code,
        message: readNotification(data.notification)?.message ?? translate(language, operationErrors.get(data.code ?? '') ?? fallback),
        uncertain: response.ok || response.redirected || response.status >= 500 || [408, 429].includes(response.status),
      }
    }
    previous = undefined
    // An idempotent replay also returns 202, even after the worker has finished.
    if (data.status === 'queued') {
      notify({ type: 'info', operationId: data.id, message: translate(language, 'Queued. Follow progress in My operations.') })
    } else {
      dismissOperationNotice(data.id)
    }
    for (const refresh of queued) refresh(data)
  }
}

const scopeChanged = 'Your operations changed. Reload the page.'

interface State {
  denied?: boolean
  page: OperationPage
  previous: boolean
  error?: string
  pending?: 'writing' | 'checking'
  uncertain?: boolean
}

function pageCursor(page: Pick<OperationPage, 'next' | 'partial'>, center: string) {
  if (!page.partial && typeof page.next === 'string' && page.next.startsWith(center + '?')) return page.next
}

// A mounted shell owns one timer. On the operations page the same controller
// also supplies the current rows, so a poll never replaces unrelated form data.
export function createOperations(center: OperationCenter, initial?: OperationPage,
  externalURL?: (op: OperationRow) => string | undefined) {
  const scope = center.scope ?? initial?.scope
  const headers = scope === undefined ? undefined : { 'X-Flint-Operation-Scope': scope }
  const empty = { url: center.url, items: [], unread: 0, active: 0 }
  const mismatch = initial !== undefined && (initial.scope !== scope || initial.url !== center.url)
  const stale = reloadReason(center.url, scopeChanged) ?? (mismatch ? scopeChanged : undefined)
  const page = initial ?? { ...center, items: [] }
  let state: State = stale
    ? { page: empty, denied: true, previous: false, error: stale }
    : { page: { ...page, next: pageCursor(page, center.url) }, previous: false }
  let summary = state.denied ? null : operationSnapshot(state.page)
  let request: AbortController | undefined
  let commandError: string | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  const listeners = new Set<() => void>()
  const pages = [center.url + '?list=1']
  let index = 0
  let lifetime: AbortController | undefined
  let stopWatching: (() => void) | undefined
  let clockOffset = 0
  let lastDue = -Infinity
  let rechecks = 0
  let checkedPartial = false

  function reconcile(page: OperationPage) {
    for (const item of page.items) {
      if (item.kind !== 'external' && (initial || (item.status !== 'queued' && item.status !== 'running'))) dismissOperationNotice(item.id)
    }
  }

  function update(next: State) {
    reconcile(next.page)
    state = next
    if (state.denied) summary = null
    else if (summary?.active !== state.page.active || summary.unread !== state.page.unread ||
        !!summary.partial !== !!state.page.partial) summary = operationSnapshot(state.page)
    for (const listener of listeners) listener()
  }

  function schedule() {
    clearTimeout(timer)
    if (!lifetime || document.hidden || state.pending === 'writing') return
    // A completion can fall between the page read and the aggregate counts.
    if (state.page.active || state.page.items.some(op => op.status === 'queued' || op.status === 'running')) {
      timer = setTimeout(() => void load(), state.error ? 8000 : 2500)
    } else if (initial || state.page.partial) {
      // Expiry is server-authoritative even if cleanup has not run yet.
      const now = Date.now() + clockOffset
      const due = state.page.items.flatMap(op => op.status === 'ready' && op.expiresAt ? [Date.parse(op.expiresAt)] : [])
      const elapsed = Math.max(...due.filter(time => time <= now))
      if (elapsed !== lastDue) {
        lastDue = elapsed
        rechecks = 0
      }
      let delay = Math.min(...due.filter(time => time > now)) - now + 500
      // Recheck an idle, incomplete snapshot once. Refresh and tab activation
      // remain available if a source stays offline.
      if (state.page.partial && !checkedPartial) {
        delay = Math.min(delay, 8000)
        checkedPartial = true
      }
      // A failed refresh must not strand the last download. Bound retries
      // even if the server keeps returning ready with a past deadline.
      if (Number.isFinite(elapsed) && rechecks < 3) {
        delay = Math.min(delay, state.error || rechecks ? 8000 : 500)
        rechecks++
      }
      if (Number.isFinite(delay)) timer = setTimeout(() => void load(), Math.min(delay, 2_147_483_647))
    }
  }

  function clear(error: string) {
    disconnect()
    index = 0
    pages.length = 1
    update({ page: empty, previous: false, denied: true, error })
  }

  function deny(response: Response, changed: boolean) {
    if (response.status === 401) {
      expireCenterSession()
      return
    }
    requireReload(center.url)
    const error = changed ? scopeChanged : rejectionNotice(response.status, response.headers)?.message ?? 'Access denied.'
    clear(error)
    if (changed && !initial) notify({ type: 'error', message: translate(currentLocale.getState().language, error) })
  }

  async function load(target = index, url = pages[target]) {
    if (!url || !lifetime || document.hidden || state.pending === 'writing') return
    clearTimeout(timer)
    request?.abort()
    const controller = request = new AbortController()
    try {
      const { response, data } = await requestJSON<OperationPage & { code?: string }>(url, 'GET', undefined, headers, controller.signal)
      if (controller.signal.aborted) return
      const changed = response.status === 403 && data.code === 'operation_scope_changed' ||
        response.ok && (scope !== undefined && scope !== data.scope || data.url !== undefined && data.url !== center.url)
      if (changed || response.redirected || [401, 403, 404, 419].includes(response.status)) {
        deny(response, changed)
        return
      }
      if (response.status !== 200 || !Array.isArray(data.items) || !data.items.every(listed) ||
          !count(data.active) || !count(data.unread) || data.partial !== undefined && typeof data.partial !== 'boolean') {
        throw new Error('Invalid operations response')
      }
      const serverTime = Date.parse(response.headers.get('Date') ?? '')
      if (Number.isFinite(serverTime)) clockOffset = serverTime - Date.now()
      // On the first page the live status and unread marker already announce
      // the result. A second toast could cover the new download button.
      if ((!initial || target > 0) && !data.partial && !state.page.partial && data.unread > state.page.unread) {
        notify({ type: 'info', message: translate(currentLocale.getState().language, 'New results in My operations.') })
      }
      // No cursor from an incomplete merge can safely resume the full list.
      if (data.partial) {
        index = 0
        pages.length = 1
      } else {
        checkedPartial = false
        index = target
        pages[index] = url
      }
      const error = commandError
      commandError = undefined
      update({ page: { url: center.url, scope, active: data.active, unread: data.unread, items: data.items,
        partial: data.partial, next: pageCursor(data, center.url) },
        previous: index > 0, error, uncertain: state.pending && state.uncertain })
    } catch {
      if (!controller.signal.aborted) {
        commandError = undefined
        update({ ...state, error: 'Could not refresh operations.' })
      }
    } finally {
      if (request === controller) {
        request = undefined
        if (!controller.signal.aborted) schedule()
      }
    }
  }

  function refresh() {
    clearTimeout(timer)
    if (document.hidden) request?.abort()
    else void load()
  }

  function first(op: AcceptedOperation) {
    if (!lifetime) return
    if ((op.status === 'queued' || op.status === 'running') && !state.page.items.some(item => item.id === op.id)) {
      update({ ...state, page: { ...state.page, active: state.page.active + 1 } })
    }
    void load(0)
  }

  async function command(op: OperationRow, url: string | undefined, error: string, mode?: 'dismiss' | 'external') {
    const external = mode === 'external'
    if (!lifetime || !url || state.pending || external !== (op.kind === 'external') ||
        (initial ? !state.page.items.includes(op) : external)) return
    const { signal } = lifetime
    clearTimeout(timer)
    request?.abort()
    update({ ...state, pending: 'writing', error: undefined, uncertain: false })
    let refused = false, uncertain = false
    // Keep progress visible for the user's write, but not the background refresh.
    const finish = beginProgress()
    try {
      const { response, payload } = await sendJSON(url, 'POST', {}, headers, signal, external ? 'command' : 'json')
      if (signal.aborted) return
      const data = payload as { code?: string, ok?: boolean } | undefined
      const changed = response.status === 403 && data?.code === 'operation_scope_changed'
      if (changed || !external && response.redirected || response.status === 401 || response.status === 419) {
        deny(response, changed)
        return
      }
      if (external) {
        const { kind } = classifyRequestOutcome({ response })
        uncertain = response.redirected || kind === 'unknown' || response.status === 408 ||
          kind === 'ok' && (response.status !== 200 || data?.ok !== true)
        refused = !uncertain && kind !== 'ok'
      } else {
        refused = response.status === 403 || response.status === 404
        if (!response.ok && !refused) throw new Error(error)
      }
    } catch (cause) {
      if (signal.aborted) return
      if (!external) {
        update({ ...state, pending: undefined, error })
        schedule()
        return
      }
      refused = classifyRequestOutcome({ error: cause }).kind === 'local_refusal'
      uncertain = !refused
    } finally {
      finish()
    }
    if (signal.aborted) return
    // Never replay a command. Keep the last snapshot read-only until a fresh
    // scoped list confirms which rows and actions are still available.
    commandError = refused ? error : undefined
    update({ ...state, pending: 'checking', error: commandError, uncertain })
    if (!signal.aborted) await load(mode === 'dismiss' && !refused ? 0 : index)
  }

  function disconnect() {
    stopWatching?.()
    lifetime?.abort()
    lifetime = undefined
    queued.delete(first)
    document.removeEventListener('visibilitychange', refresh)
    clearTimeout(timer)
    request?.abort()
    checkedPartial = false
    if (state.pending === 'writing') state = { ...state, pending: 'checking', uncertain: true }
  }

  return {
    getState: () => state,
    getSummary: () => summary,
    subscribe(listener: () => void) {
      // Partial Inertia reloads can mix the new center with the previous page.
      // Mark only mounted pages so a discarded render has no side effects.
      if (mismatch) requireReload(center.url)
      listeners.add(listener)
      if (listeners.size === 1 && !state.denied) {
        lifetime = new AbortController()
        reconcile(state.page)
        queued.add(first)
        document.addEventListener('visibilitychange', refresh)
        stopWatching = onCenterSessionExpired(() => clear(expiredMessage))
        if (initial && state.pending) void load()
        else schedule()
      }
      return () => {
        if (listeners.delete(listener) && !listeners.size) disconnect()
      }
    },
    refresh,
    markRead: (op: OperationRow) => command(op, op.unread ? op.readUrl : undefined, 'Could not mark the operation as read.'),
    stop: (op: OperationRow) => command(op, op.stopUrl, 'Could not stop the MCP update.'),
    dismiss: (op: OperationRow) => command(op, op.dismissUrl, 'Could not remove the operation from history.', 'dismiss'),
    runExternal: (op: OperationRow) => command(op, externalURL?.(op), 'The operation could not be completed.', 'external'),
    next() { if (!state.pending && state.page.next) void load(index + 1, state.page.next) },
    previous() { if (!state.pending && index) void load(index - 1) },
  }
}

// On My operations the page already owns the poll and publishes its snapshot.
export function operationSource(center?: OperationCenter, current?: OperationCenter): SummarySource<OperationSummary> | null {
  if (!current) return center ? createOperations(center) : null
  const snapshot = operationSnapshot(current)
  return {
    getSummary: () => reloadReason(current.url, scopeChanged) ? null : snapshot,
    subscribe: onCenterSessionExpired,
  }
}

export function operationCounts(center: OperationCenter, language: Language, showZero = true) {
  return [
    (showZero || center.unread) && translate(language, 'Unread results · {count}', { count: center.unread }),
    (showZero || center.active) && translate(language, 'Active operations · {count}', { count: center.active }),
  ].filter(Boolean).join(' · ')
}

export function operationSummary(center: OperationCenter, language: Language) {
  return [
    translate(language, 'My operations'),
    operationCounts(center, language, !!center.partial),
    center.partial && translate(language, 'Counts are incomplete.'),
  ].filter(Boolean).join(' · ')
}

export function operationIndicator(center: OperationCenter, language: Language) {
  const title = translate(language, 'My operations')
  const hint = operationSummary(center, language)
  return {
    title, hint, label: center.partial ? hint : title,
    badge: center.partial ? center.unread ? center.unread + '+' : '!' : center.unread || undefined,
  }
}
