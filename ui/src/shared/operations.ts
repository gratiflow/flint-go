import { beginProgress, dismissOperationNotice, notify, readNotification } from './feedback.ts'
import type { Localized } from './contracts.ts'
import { currentLocale, localized, translate, type Language } from './locale.ts'
import {
  expireCenterSession, expiredMessage, onCenterSessionExpired, operationSnapshot, reloadReason, requireReload,
  type OperationSummary, type SummarySource,
} from './panelSummary.ts'
import { monitorTime } from './monitor.ts'
import { rejectionNotice, requestJSON } from './request.ts'

export interface OperationCenter {
  scope?: string
  url: string
  active: number
  unread: number
}

export interface Operation {
  id: string
  kind: 'mcp.update' | 'export' | 'import.preview' | 'import.apply'
  status: 'queued' | 'running' | 'ready' | 'failed' | 'expired'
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

export interface OperationPage extends OperationCenter {
  items: Operation[]
  next?: string
}

const names = { 'mcp.update': 'MCP update', export: 'Export', 'import.preview': 'Import preview', 'import.apply': 'Import' }
const status = { queued: 'Queued', running: 'Running', ready: 'Ready', failed: 'Failed', expired: 'Expired' }
const tones = { queued: 'neutral', running: 'info', ready: 'success', failed: 'danger', expired: 'neutral' }
const errors = new Map([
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

// Row counts describe work in progress. Only the server can confirm a commit,
// and a committed import outlives its private report.
function importPhase(op: Operation) {
  if (op.kind !== 'import.apply') return
  if (op.status === 'running') {
    if (op.code === 'reconciling') {
      return { label: 'Checking import result', tone: 'info', detail: 'The status will update automatically.' }
    }
    if (op.total && op.processed >= op.total) return { label: 'Finalizing import', tone: 'info' }
  }
  if (op.status === 'expired' && op.code === 'applied_report_expired') {
    return { label: 'Import applied', tone: 'success', detail: 'The report has expired.' }
  }
  if (op.status === 'ready' && op.code === 'applied_report_unavailable') {
    return { label: 'Import applied', tone: 'success', detail: 'The report is unavailable.' }
  }
}

export function operationView(op: Operation, language: Language) {
  const t = (key: string, args?: Record<string, number | string>) => translate(language, key, args)
  const count = (value: number) => value.toLocaleString(language)
  const phase = importPhase(op)
  const ready = op.status === 'ready' && !phase
  const detail = phase?.detail ?? errors.get(op.code ?? '')
  const progress = op.total == null
    ? t(op.processed === 1 ? 'Processed one row' : 'Processed {count} rows', { count: count(op.processed) })
    : t('{processed} of {total}', { processed: count(op.processed), total: count(op.total) })
  const format = op.format.toUpperCase()
  return {
    title: [t(names[op.kind]), localized(language, op.title || op.resource, op.titles), format].filter(Boolean).join(' · '),
    status: op.code === 'mcp_stopped' ? t('Stopped') : phase ? t(phase.label) : language === 'ru' && ready ? 'Готово' : t(status[op.status]),
    tone: op.code === 'mcp_stopped' ? 'neutral' : phase?.tone ?? tones[op.status],
    progress: phase && !op.processed ? undefined
      : op.skipped ? progress + ' · ' + t('Skipped {count}', { count: count(op.skipped) }) : progress,
    showProgressBar: (op.status === 'running' || op.status === 'queued' && op.kind === 'mcp.update') && !!op.total && !phase,
    canOpen: ready && (op.kind === 'import.preview' ? !!op.previewUrl : op.kind === 'import.apply' && !!op.reportUrl),
    started: monitorTime(op.createdAt, true, language),
    expires: op.expiresAt && ready && t('Available until {time}', { time: monitorTime(op.expiresAt, true, language) }),
    reason: detail && t(detail),
    download: t('Download {format}', { format }),
  }
}

type AcceptedOperation = Pick<Operation, 'id' | 'status'>

function accepted(op: Partial<Operation>): op is AcceptedOperation {
  return typeof op?.id === 'string' && !!op.id && !!op.kind && Object.hasOwn(names, op.kind) &&
    !!op.status && Object.hasOwn(status, op.status) && typeof op.resource === 'string' && typeof op.format === 'string'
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
        message: readNotification(data.notification)?.message ?? translate(language, errors.get(data.code ?? '') ?? fallback),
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
}

// A mounted shell owns one timer. On the operations page the same controller
// also supplies the current rows, so a poll never replaces unrelated form data.
export function createOperations(center: OperationCenter, initial?: OperationPage) {
  const scope = center.scope ?? initial?.scope
  const headers = scope === undefined ? undefined : { 'X-Flint-Operation-Scope': scope }
  const empty = { url: center.url, items: [], unread: 0, active: 0 }
  const mismatch = initial !== undefined && initial.scope !== scope
  const stale = reloadReason(center.url, scopeChanged) ?? (mismatch ? scopeChanged : undefined)
  let state: State = stale
    ? { page: empty, denied: true, previous: false, error: stale }
    : { page: { ...center, ...initial, items: initial?.items ?? [] }, previous: false }
  let summary = state.denied ? null : operationSnapshot(state.page)
  let request: AbortController | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  const listeners = new Set<() => void>()
  const pages = [center.url + '?list=1']
  let index = 0
  let lifetime: AbortController | undefined
  let stopWatching: (() => void) | undefined
  let clockOffset = 0
  let lastDue = -Infinity
  let rechecks = 0

  function reconcile(page: OperationPage) {
    for (const item of page.items) {
      if (initial || (item.status !== 'queued' && item.status !== 'running')) dismissOperationNotice(item.id)
    }
  }

  function update(next: State) {
    reconcile(next.page)
    state = next
    if (state.denied) summary = null
    else if (summary?.active !== state.page.active || summary.unread !== state.page.unread) summary = operationSnapshot(state.page)
    for (const listener of listeners) listener()
  }

  function schedule() {
    clearTimeout(timer)
    if (!lifetime || document.hidden) return
    // A completion can fall between the page read and the aggregate counts.
    if (state.page.active || state.page.items.some(op => op.status === 'queued' || op.status === 'running')) {
      timer = setTimeout(() => void load(), state.error ? 8000 : 2500)
    } else if (initial) {
      // Expiry is server-authoritative even if cleanup has not run yet.
      const now = Date.now() + clockOffset
      const due = state.page.items.flatMap(op => op.status === 'ready' && op.expiresAt ? [Date.parse(op.expiresAt)] : [])
      const elapsed = Math.max(...due.filter(time => time <= now))
      if (elapsed !== lastDue) {
        lastDue = elapsed
        rechecks = 0
      }
      let delay = Math.min(...due.filter(time => time > now)) - now + 500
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

  async function load(target = index, url = pages[target], commandError?: string) {
    if (!url || !lifetime || document.hidden) return
    clearTimeout(timer)
    request?.abort()
    const controller = request = new AbortController()
    try {
      const { response, data } = await requestJSON<OperationPage & { code?: string }>(url, 'GET', undefined, headers, controller.signal)
      if (controller.signal.aborted) return
      const changed = response.status === 403 && data.code === 'operation_scope_changed' ||
        response.ok && scope !== undefined && scope !== data.scope
      if (changed || response.redirected || [401, 403, 404, 419].includes(response.status)) {
        deny(response, changed)
        return
      }
      if (!response.ok || !Array.isArray(data.items) ||
          !data.items.every(op => accepted(op) && typeof op.processed === 'number' && typeof op.createdAt === 'string') ||
          typeof data.active !== 'number' || !Number.isSafeInteger(data.active) || data.active < 0 ||
          typeof data.unread !== 'number' || !Number.isSafeInteger(data.unread) || data.unread < 0) {
        throw new Error('Invalid operations response')
      }
      const serverTime = Date.parse(response.headers.get('Date') ?? '')
      if (Number.isFinite(serverTime)) clockOffset = serverTime - Date.now()
      // On the first page the live status and unread marker already announce
      // the result. A second toast could cover the new download button.
      if ((!initial || target > 0) && data.unread > state.page.unread) {
        notify({ type: 'info', message: translate(currentLocale.getState().language, 'New results in My operations.') })
      }
      index = target
      pages[index] = url
      update({ page: { url: center.url, active: data.active, unread: data.unread, items: data.items, next: data.next },
        previous: index > 0, error: commandError })
    } catch {
      if (!controller.signal.aborted) update({ ...state, error: 'Could not refresh operations.' })
    } finally {
      if (request === controller) {
        request = undefined
        schedule()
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

  async function command(url: string | undefined, error: string, firstPage = false) {
    if (!lifetime || !url) return
    const { signal } = lifetime
    let refused = false
    // Keep progress visible for the user's write, but not the background refresh.
    const finish = beginProgress()
    try {
      const { response, data } = await requestJSON<{ code?: string }>(url, 'POST', {}, undefined, signal)
      if (signal.aborted) return
      const changed = response.status === 403 && data.code === 'operation_scope_changed'
      if (changed || response.redirected || response.status === 401 || response.status === 419) {
        deny(response, changed)
        return
      }
      // The row may have disappeared or lost a permission while the list
      // remains accessible. Recheck the current page with its original scope.
      refused = response.status === 403 || response.status === 404
      if (!response.ok && !refused) throw new Error(error)
    } catch {
      if (!signal.aborted) update({ ...state, error })
      return
    } finally {
      finish()
    }
    if (signal.aborted) return
    if (refused) {
      update({ ...state, error })
      await load(index, pages[index], error)
    } else await load(firstPage ? 0 : index)
  }

  function disconnect() {
    stopWatching?.()
    lifetime?.abort()
    lifetime = undefined
    queued.delete(first)
    document.removeEventListener('visibilitychange', refresh)
    clearTimeout(timer)
    request?.abort()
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
        schedule()
      }
      return () => {
        if (listeners.delete(listener) && !listeners.size) disconnect()
      }
    },
    refresh,
    markRead: (op: Operation) => command(op.unread ? op.readUrl : undefined, 'Could not mark the operation as read.'),
    stop: (op: Operation) => command(op.stopUrl, 'Could not stop the MCP update.'),
    dismiss: (op: Operation) => command(op.dismissUrl, 'Could not remove the operation from history.', true),
    next() { if (state.page.next) void load(index + 1, state.page.next) },
    previous() { if (index) void load(index - 1) },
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

export function operationSummary(center: OperationCenter, language: Language) {
  return [
    translate(language, 'My operations'),
    center.unread && translate(language, 'Unread results · {count}', { count: center.unread }),
    center.active && translate(language, 'Active operations · {count}', { count: center.active }),
  ].filter(Boolean).join(' · ')
}
