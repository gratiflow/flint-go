import type { FailureDetails } from './contracts.ts'
import { laravelCSRFRejected } from './csrf.ts'
import { fetchCommand } from './panelFetch.ts'
import { beginProgress } from './feedback.ts'
import { currentLocale, feedbackMessage } from './locale.ts'

export { csrfToken } from './csrf.ts'

export function rejectionNotice(status: number, headers?: Headers) {
  if (headers && laravelCSRFRejected(status, name => headers.get(name))) {
    return feedbackMessage('This page expired. Reload it before retrying.')
  }
  switch (status) {
    case 401: return feedbackMessage('Sign in to continue.')
    case 403: return feedbackMessage('Access denied.')
    case 404: return feedbackMessage('The record is no longer available.')
    case 419: return feedbackMessage('Your session expired. Sign in again before retrying.')
    default: return feedbackMessage('The operation could not be completed.')
  }
}

export async function sendJSON(url: string, method: string, body: unknown, headers?: Record<string, string>,
  background?: AbortSignal, mode: 'json' | 'panel' | 'panelRequest' | 'command' = 'json') {
  const panelOnly = mode !== 'json'
  const finish = background ? undefined : beginProgress()
  try {
    const form = body instanceof FormData || body instanceof URLSearchParams
    const response = await fetchCommand(url, {
      method, signal: background, retryOnCsrf: mode !== 'command',
      headers: {
        Accept: 'application/json',
        ...(!form && { 'Content-Type': 'application/json' }),
        'X-Flint-Locale': currentLocale.getState().language,
        ...headers,
      },
      body: form ? body : JSON.stringify(body),
    }, mode === 'panelRequest')

    const type = response.headers.get('content-type') ?? ''
    const json = type.includes('application/json') || (panelOnly && type.split(';')[0]?.endsWith('+json'))
    if (panelOnly && response.ok && !json && response.status !== 204 && response.status !== 205) {
      throw new TypeError('Expected a JSON response from the panel')
    }
    const result = json && response.status !== 204 && response.status !== 205
      ? await (panelOnly ? response.json() : response.json().catch(() => undefined))
      : undefined
    return { response, payload: result as unknown }
  } finally {
    finish?.()
  }
}

export async function requestJSON<T>(url: string, method: string, body: unknown, headers?: Record<string, string>, background?: AbortSignal) {
  const { response, payload: dataPayload } = await sendJSON(url, method, body, headers, background)
  const data = (dataPayload && typeof dataPayload === 'object' && !Array.isArray(dataPayload) ? dataPayload : {}) as Partial<T> & FailureDetails & { notification?: unknown }
  if (laravelCSRFRejected(response.status, name => response.headers.get(name))) {
    data.notification = rejectionNotice(response.status, response.headers)
  }
  if (response.status >= 500) data.requestId ??= response.headers.get('X-Request-Id') ?? undefined
  return { response, data }
}
