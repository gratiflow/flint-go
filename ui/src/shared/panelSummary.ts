export interface NotificationSummary {
  readonly url: string
  readonly unread: number
}

export interface OperationSummary {
  readonly url: string
  readonly active: number
  readonly unread: number
}

// An Inertia visit can restore the original props after a scope rejection.
// Remember only which centers require a document reload, never their contents.
const stale = new WeakMap<Document, Set<string>>()

export function requiresReload(url: string) {
  return typeof document !== 'undefined' && !!stale.get(document)?.has(url)
}

export function requireReload(url: string) {
  const paths = stale.get(document) ?? new Set<string>()
  paths.add(url)
  stale.set(document, paths)
}

export interface SummarySource<T> {
  getSummary(): T | null
  subscribe(listener: () => void): () => void
}

export function operationSnapshot({ url, active, unread }: OperationSummary): OperationSummary {
  return Object.freeze({ url, active, unread })
}
