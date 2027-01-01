export interface NotificationSummary {
  readonly url: string
  readonly unread: number
}

export interface OperationSummary {
  readonly url: string
  readonly active: number
  readonly unread: number
  /** One or more sources could not contribute to these counts. */
  readonly partial?: boolean
}

// Inertia can restore old props. Scope rejections affect one center, but a
// 401 ends access to both personal centers for the lifetime of the document.
const access = new WeakMap<Document, { stale: Set<string>, session: AbortController }>()
export const expiredMessage = 'Your session expired. Sign in again before retrying.'

function documentAccess() {
  let state = access.get(document)
  if (!state) {
    state = { stale: new Set(), session: new AbortController() }
    access.set(document, state)
  }
  return state
}

export function reloadReason(url: string, scopeChanged: string) {
  const state = typeof document === 'undefined' ? undefined : access.get(document)
  if (state?.session.signal.aborted) return expiredMessage
  if (state?.stale.has(url)) return scopeChanged
}

export function requireReload(url: string) {
  documentAccess().stale.add(url)
}

export function expireCenterSession() {
  if (typeof document !== 'undefined') documentAccess().session.abort()
}

export function onCenterSessionExpired(listener: () => void) {
  const { signal } = documentAccess().session
  if (signal.aborted) listener()
  else signal.addEventListener('abort', listener, { once: true })
  return () => signal.removeEventListener('abort', listener)
}

export interface SummarySource<T> {
  getSummary(): T | null
  subscribe(listener: () => void): () => void
}

export function operationSnapshot({ url, active, unread, partial }: OperationSummary): OperationSummary {
  return Object.freeze({ url, active, unread, ...(partial && { partial: true }) })
}
