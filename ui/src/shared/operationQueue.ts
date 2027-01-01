import { dismissOperationNotice, notify, readNotification } from './feedback.ts'
import { currentLocale, translate } from './locale.ts'
import { acceptedNative, announceQueued, type Operation } from './operations.ts'
import { expireCenterSession } from './panelSummary.ts'
import { rejectionNotice, requestJSON } from './request.ts'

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
    if (response.status !== 202 || response.redirected || !acceptedNative(data)) {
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
    announceQueued(data)
  }
}
