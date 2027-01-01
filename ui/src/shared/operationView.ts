import { localized, translate, type Language } from './locale.ts'
import { monitorTime } from './monitor.ts'
import { createOperations, type OperationCenter, type OperationPage, type OperationRow } from './operations.ts'
import { operationErrors } from './operationQueue.ts'
import { panelTarget } from './panelFetch.ts'
import { panelURL } from './panelPath.ts'

const names = { 'mcp.update': 'MCP update', export: 'Export', 'import.preview': 'Import preview', 'import.apply': 'Import' }
const statuses = { queued: 'Queued', running: 'Running', ready: 'Ready', failed: 'Failed', expired: 'Expired' }
const tones = { queued: 'neutral', running: 'info', ready: 'success', failed: 'danger', expired: 'neutral' }

// Row counts describe work in progress. Only the server can confirm a commit,
// and a committed import outlives its private report.
function importPhase(op: OperationRow) {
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

function mountedPath(raw?: string) {
  if (typeof raw !== 'string' || !raw.startsWith('/') || raw.startsWith('//')) return
  try {
    return panelTarget(raw).pathname
  } catch {
    // Keep an otherwise readable job even when its destination is unavailable.
  }
}

// The display ID is stable. A new list response can rotate or revoke the command handle.
function externalAction(op: OperationRow, center: string) {
  if (op.kind !== 'external' || center !== panelURL('/operations')) return
  const action = op.status === 'failed' ? 'retry' : op.status === 'queued' || op.status === 'running' ? 'cancel' : undefined
  if (!action) return
  const url = action === 'cancel' ? op.cancelUrl : op.retryUrl
  if (typeof url !== 'string' || !url.startsWith(center + '/') || mountedPath(url) !== url) return
  const parts = url.slice(center.length + 1).split('/')
  if (parts.length === 2 && parts[0] && parts[1] === action) return { action, url }
}

// Only the mounted page needs to resolve commands. The shell shares the
// same polling controller without loading the action or presentation code.
export function createOperationsPage(page: OperationPage, center: OperationCenter = page) {
  return createOperations(center, page, op => externalAction(op, center.url)?.url)
}

function detailLink(raw?: string) {
  const path = mountedPath(raw)
  if (path && !/\/operations\/[^/]+\/(cancel|retry)$/.test(path)) return raw
}

export function operationView(op: OperationRow, language: Language, center = panelURL('/operations')) {
  const t = (key: string, args?: Record<string, number | string>) => translate(language, key, args)
  const count = (value: number) => value.toLocaleString(language)
  const phase = importPhase(op)
  const external = op.kind === 'external'
  const action = externalAction(op, center)?.action
  const stopped = !external && op.code === 'mcp_stopped'
  const ready = op.status === 'ready' && !phase
  const detail = external ? undefined : phase?.detail ?? operationErrors.get(op.code ?? '')
  const progress = op.total == null
    ? external ? t('Processed · {count}', { count: count(op.processed) })
      : t(op.processed === 1 ? 'Processed one row' : 'Processed {count} rows', { count: count(op.processed) })
    : t('{processed} of {total}', { processed: count(op.processed), total: count(op.total) })
  const format = external ? '' : op.format.toUpperCase()
  const title = localized(language, op.title || op.resource, op.titles)
  return {
    title: external ? title : [t(names[op.kind]), title, format].filter(Boolean).join(' · '),
    status: stopped ? t('Stopped') : phase ? t(phase.label) : language === 'ru' && ready ? 'Готово' : t(statuses[op.status]),
    tone: stopped ? 'neutral' : phase?.tone ?? tones[op.status],
    progress: phase && !op.processed ? undefined
      : !external && op.skipped ? progress + ' · ' + t('Skipped {count}', { count: count(op.skipped) }) : progress,
    showProgressBar: (op.status === 'running' || op.status === 'queued' && (external || op.kind === 'mcp.update')) && !!op.total && !phase,
    detailUrl: external ? detailLink(op.detailUrl) : undefined,
    action: action && t(action === 'cancel' ? 'Cancel operation' : 'Retry operation'),
    canOpen: ready && (op.kind === 'import.preview' ? !!op.previewUrl : op.kind === 'import.apply' && !!op.reportUrl),
    started: monitorTime(op.createdAt, true, language),
    expires: !external && op.expiresAt && ready && t('Available until {time}', { time: monitorTime(op.expiresAt, true, language) }),
    reason: detail && t(detail),
    download: t('Download {format}', { format }),
  }
}
