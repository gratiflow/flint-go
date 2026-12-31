import { notify } from './feedback.ts'
import { currentLocale, translate } from './locale.ts'
import { requireReload, requiresReload, type NotificationSummary } from './panelSummary.ts'
import { panelTarget } from './panelFetch.ts'
import { requestJSON } from './request.ts'

export interface NotificationCenter {
  url: string
  summaryUrl: string
  itemsUrl: string
  unread: number
  intervalSeconds: number
}

export interface InboxItem {
  id: string
  kind: string
  title: string
  message: string
  createdAt: string
  readAt?: string
  url?: string
  readUrl: string
}

interface Summary { unread: number, code?: string }
interface Page extends Summary {
  items: InboxItem[]
  next?: string
  readAllUrl: string
}

export type InboxView = 'preview' | 'history'
interface Feed {
  page?: Page
  loading?: boolean
  error?: string
}

interface State extends Record<InboxView, Feed> {
  unread: number
  unreadOnly: boolean
  previous: boolean
  saving: boolean
  denied?: string
}

const scopeChanged = 'Your notification inbox changed. Reload the page.'
const refreshers = new Set<() => void>()

/** Invalidate the current bell count after an application event. The server supplies the value. */
export function refreshNotificationCenter() {
  for (const refresh of refreshers) refresh()
}

// Read buttons disappear on success. Keep keyboard focus inside the disclosure
// so Escape still closes it, including after the last unread item is marked.
export function focusInbox(event: { currentTarget: EventTarget | null, target: EventTarget | null }) {
  if (!(event.currentTarget instanceof HTMLElement) || !(event.target instanceof Element) ||
      !event.target.closest('button.flint-inbox-action')) return
  const target = event.currentTarget.closest('details')?.querySelector('summary') ?? event.currentTarget
  target.focus({ preventScroll: true })
}

function validSummary(summary: Partial<Summary>): summary is Summary {
  return typeof summary.unread === 'number' && Number.isSafeInteger(summary.unread) && summary.unread >= 0
}

function validPage(page: Partial<Page> & Summary): page is Page {
  return typeof page.readAllUrl === 'string' &&
    (page.next === undefined || typeof page.next === 'string') && Array.isArray(page.items) &&
    page.items.every(item => item && typeof item.id === 'string' && typeof item.title === 'string' &&
      typeof item.message === 'string' && typeof item.createdAt === 'string' && typeof item.readUrl === 'string')
}

export type InboxController = ReturnType<typeof createInbox>

// One shell owns both lists and the timer. Only opening or explicitly updating
// a list replaces its server-issued read-all boundary. Polls only update the count.
export function createInbox(center?: NotificationCenter, history = false) {
  const stale = center && requiresReload(center.url)
  let state: State = {
    unread: stale ? 0 : center?.unread ?? 0, unreadOnly: false, previous: false, saving: false, preview: {}, history: {},
    denied: stale ? scopeChanged : center ? undefined : 'Access denied.',
  }
  let summary: NotificationSummary | null = center && !stale ? Object.freeze({ url: center.url, unread: center.unread }) : null
  const listeners = new Set<() => void>()
  const requests = new Map<InboxView | 'summary' | 'save', AbortController>()
  let timer: ReturnType<typeof setTimeout> | undefined
  let active = false
  let preview = false
  let cursors = ['']
  let sequence = 0
  let latest = 0

  function update(changes: Partial<State>) {
    state = { ...state, ...changes }
    if (state.denied) summary = null
    else if (summary && state.unread !== summary.unread) summary = Object.freeze({ url: summary.url, unread: state.unread })
    for (const listener of listeners) listener()
  }

  function cancelAll() {
    for (const request of requests.values()) request.abort()
    requests.clear()
    clearTimeout(timer)
  }

  function denied(response: Response, code?: string) {
    if (!response.redirected && ![401, 403, 404, 419].includes(response.status)) return false
    cancelAll()
    cursors = ['']
    let message = 'Access denied.'
    if ([401, 419].includes(response.status)) message = 'Your session expired. Sign in again before retrying.'
    if (response.status === 403 && code === 'inbox_scope_changed') message = scopeChanged
    if (center) requireReload(center.url)
    update({ unread: 0, preview: {}, history: {}, previous: false, unreadOnly: false, saving: false, denied: message })
    if (!history && message === scopeChanged) notify({ type: 'error', message: translate(currentLocale.getState().language, message) })
    return true
  }

  function schedule() {
    clearTimeout(timer)
    if (!active || state.denied || document.hidden || requests.size || !center?.intervalSeconds) return
    timer = setTimeout(refresh, center.intervalSeconds * 1000)
  }

  async function load(view: InboxView | 'summary', pages = cursors, unreadOnly = state.unreadOnly) {
    if (!center || !active || state.saving || state.denied || (view === 'summary' && document.hidden)) return
    clearTimeout(timer)
    requests.get(view)?.abort()
    const request = new AbortController()
    const { signal } = request
    requests.set(view, request)
    const order = ++sequence
    try {
      let url = center.summaryUrl
      if (view !== 'summary') {
        update({ [view]: { page: state[view].page, loading: true } })
        const query = new URLSearchParams()
        if (view === 'preview') query.set('limit', '5')
        else {
          if (unreadOnly) query.set('unread', '1')
          if (pages.at(-1)) query.set('after', pages.at(-1)!)
        }
        // The server may bind both URLs to the document's recipient.
        url = center.itemsUrl
        if (query.size) url += (url.includes('?') ? '&' : '?') + query
      }
      // Check access before validating the payload, even on an empty JSON denial.
      const { response, data } = await requestJSON<Page>(panelTarget(url).href, 'GET', undefined, undefined, signal)
      if (signal.aborted || denied(response, data?.code)) return
      if (!response.ok || !validSummary(data)) throw new Error('Invalid notification response')
      const changes: Partial<State> = {}
      if (view !== 'summary') {
        if (!validPage(data)) throw new Error('Invalid notification response')
        changes[view] = { page: data }
      }
      if (order > latest) {
        latest = order
        changes.unread = data.unread
      }
      if (view === 'history') {
        cursors = pages
        changes.previous = pages.length > 1
        changes.unreadOnly = unreadOnly
      }
      update(changes)
    } catch {
      if (!signal.aborted && view !== 'summary') update({ [view]: { error: 'Could not load notifications.' } })
    } finally {
      if (requests.get(view) === request) requests.delete(view)
      schedule()
    }
  }

  function refresh() {
    if (document.hidden) {
      clearTimeout(timer)
      requests.get('summary')?.abort()
    } else void load('summary')
  }

  function toggle(open: boolean) {
    preview = open
    if (open && state.saving) update({ preview: { loading: true } })
    else if (open) void load('preview')
    else {
      requests.get('preview')?.abort()
      requests.delete('preview')
      update({ preview: {} })
      schedule()
    }
  }

  async function mark(view: InboxView, item?: InboxItem) {
    const { page, loading } = state[view]
    if (!active || !page || loading || state.denied || state.saving ||
        (item && (item.readAt || !page.items.includes(item)))) return
    const url = item ? item.readUrl : page.readAllUrl
    if (!url) return
    cancelAll()
    const request = new AbortController()
    requests.set('save', request)
    update({ saving: true })
    try {
      const { response, data } = await requestJSON<Summary>(panelTarget(url).href, 'POST', undefined, undefined, request.signal)
      if (request.signal.aborted) return
      if (response.status === 404 && !response.redirected) {
        // The item or read-all boundary may have disappeared. Recheck the
        // original recipient's feed instead of repeating the write.
        cursors = ['']
        update({ saving: false, previous: false, history: {}, preview: {} })
        if (!preview && !history) void load('summary')
      } else {
        if (denied(response, data?.code)) return
        if (!response.ok || !validSummary(data)) throw new Error('Invalid read acknowledgement')
        update({ unread: data.unread, saving: false })
      }
      if (preview) void load('preview')
      if (history) void load('history', !item || (state.unreadOnly && state.history.page?.items.length === 1) ? [''] : cursors)
    } catch {
      if (!request.signal.aborted) {
        const changes: Partial<State> = { saving: false }
        if (state[view].page === page) changes[view] = { page, error: 'Could not mark notifications as read.' }
        update(changes)
        if (preview && state.preview.loading) void load('preview')
        if (history && state.history.loading) void load('history')
      }
    } finally {
      if (requests.get('save') === request) requests.delete('save')
      schedule()
    }
  }

  return {
    getState: () => state,
    getSummary: () => summary,
    subscribe(listener: () => void) {
      listeners.add(listener)
      if (listeners.size === 1 && !state.denied) {
        active = true
        refreshers.add(refresh)
        document.addEventListener('visibilitychange', refresh)
        if (history) void load('history')
        else schedule()
      }
      return () => {
        if (!listeners.delete(listener) || listeners.size) return
        active = false
        preview = false
        state = { ...state, preview: {}, saving: false }
        refreshers.delete(refresh)
        document.removeEventListener('visibilitychange', refresh)
        cancelAll()
      }
    },
    toggle, mark,
    reload(view: InboxView) { return load(view, ['']) },
    filter(unread: boolean) { return load('history', [''], unread) },
    previous() { if (state.previous) return load('history', cursors.slice(0, -1)) },
    next() { if (state.history.page?.next) return load('history', [...cursors, state.history.page.next]) },
  }
}
