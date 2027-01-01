import type { FailureDetails } from './contracts.ts'
import { laravelCSRFRejected } from './csrf.ts'
import { fetchCommand, panelTarget } from './panelFetch.ts'
import type { PanelRequestOptions } from './panelRequest.ts'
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
  background?: AbortSignal, mode: 'json' | 'panel' | 'panelRequest' | 'command' = 'json', expectedScope?: 'host' | 'site') {
  const panelOnly = mode !== 'json'
  const finish = background ? undefined : beginProgress()
  try {
    const form = body instanceof FormData || body instanceof URLSearchParams
    const response = await fetchCommand(url, {
      method, signal: background, retryOnCsrf: mode !== 'command' && expectedScope === undefined,
      headers: {
        Accept: 'application/json',
        ...(!form && { 'Content-Type': 'application/json' }),
        'X-Flint-Locale': currentLocale.getState().language,
        ...headers,
      },
      body: form ? body : JSON.stringify(body),
    }, mode === 'panelRequest', expectedScope)

    const type = response.headers.get('content-type') ?? ''
    const json = type.includes('application/json') || (panelOnly && type.split(';')[0]?.endsWith('+json'))
    if (panelOnly && response.ok && !json && response.status !== 204 && response.status !== 205) {
      throw new TypeError('Expected a JSON response from the panel')
    }
    let payload: unknown
    if (json && response.status !== 204 && response.status !== 205) {
      // A malformed error body cannot invalidate the HTTP refusal or its recovery headers.
      if (!panelOnly || !response.ok) payload = await response.json().catch(() => undefined)
      else {
        try {
          payload = await response.json()
        } catch (error) {
          if (error instanceof SyntaxError) throw new TypeError('Expected a JSON response from the panel', { cause: error })
          throw error
        }
      }
    }
    return { response, payload }
  } finally {
    finish?.()
  }
}

export async function sendStandaloneJSON<T>(url: string, options: Pick<PanelRequestOptions, 'method' | 'body' | 'signal'>,
  expectedScope?: 'host' | 'site') {
  const target = expectedScope === undefined ? panelTarget(url).href : url
  const { response, payload } = await sendJSON(target, options.method ?? 'GET', options.body, undefined,
    options.signal, 'panelRequest', expectedScope)
  return { response, data: payload as T }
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
