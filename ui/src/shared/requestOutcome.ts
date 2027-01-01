import { readNotification, type Notification } from './feedback.ts'
import { laravelCSRFRejected } from './csrf.ts'
import { feedbackMessage } from './locale.ts'
import { isPanelFetchError, type PanelFetchError, type PanelFetchErrorCode } from './panelFetch.ts'
import { rejectionNotice } from './request.ts'
import type { WritePayload } from './writeState.ts'

export interface RequestOutcomeInput<TData = WritePayload> {
  response?: Pick<Response, 'status' | 'headers'> & { type?: ResponseType, redirected?: boolean }
  status?: number
  headers?: Headers
  data?: TData
  error?: unknown
  signal?: AbortSignal
}

export type RequestOutcome<TData = WritePayload> =
  | { kind: 'ok'; status: number; data: TData }
  | { kind: 'local_refusal'; status: 0; dispatched: false; code: PanelFetchErrorCode; message: string; error: PanelFetchError; data: TData; notice?: Notification }
  | { kind: 'aborted'; status: 0; data: TData }
  | { kind: 'validation'; status: 422; data: TData }
  | { kind: 'conflict'; status: 409; data: TData }
  | { kind: 'session_changed'; status: 401 | 403 | 419; data: TData; notice?: Notification }
  | { kind: 'denied'; status: 403 | 404; data: TData; notice?: Notification }
  | { kind: 'error'; status: number; data: TData; notice?: Notification }
  | { kind: 'unknown'; status: number; data: TData; notice?: Notification }

export type RequestOutcomeKind = RequestOutcome['kind']

const unconfirmed = 'The result could not be confirmed. Check the record before retrying.'

/** Classify a raw response or a status-only reply without consuming its body. */
export function classifyRequestOutcome<TData extends WritePayload = WritePayload>(input: RequestOutcomeInput<TData>): RequestOutcome<TData> {
  const { response, signal, error } = input
  const data = (input.data ?? {}) as TData
  if (signal?.aborted || (error instanceof Error && error.name === 'AbortError')) {
    return { kind: 'aborted', status: 0, data }
  }
  if (isPanelFetchError(error)) {
    return {
      kind: 'local_refusal', status: 0, dispatched: false, code: error.code,
      message: error.message, error, data, notice: feedbackMessage(error.message),
    }
  }
  const status = response?.status ?? input.status ?? 0
  const headers = response?.headers ?? input.headers
  if (error !== undefined || response?.type === 'opaqueredirect' || status === 0) {
    return { kind: 'unknown', status, data, notice: feedbackMessage(unconfirmed) }
  }
  if (status >= 200 && status < 300) return { kind: 'ok', status, data }
  if (status === 422) return { kind: 'validation', status, data }
  if (status === 409) return { kind: 'conflict', status, data }

  const notice = readNotification(data.notification)
  if (status === 401 || status === 419 || (headers && laravelCSRFRejected(status, name => headers.get(name))) ||
      headers?.get('X-Flint-CSRF-Recovery') === 'session-changed') {
    return {
      kind: 'session_changed', status: status === 403 || status === 419 ? status : 401,
      data, notice: notice ?? rejectionNotice(status, headers),
    }
  }
  if (status === 403 || status === 404) return { kind: 'denied', status, data, notice: notice ?? rejectionNotice(status, headers) }
  if (status >= 400 && status < 500) return { kind: 'error', status, data, notice: notice ?? rejectionNotice(status, headers) }
  return { kind: 'unknown', status, data, notice: notice ?? feedbackMessage(unconfirmed) }
}
