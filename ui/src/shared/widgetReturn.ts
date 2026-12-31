import { panelURL } from './panelPath.ts'
import type { WidgetNode, WidgetPageProps } from './widgetPage.ts'
import type { Visit } from './widgetVisit.ts'

// Independent sessions must revalidate the document on Back. Serialize only
// the accepted public query, load count and scroll coordinates, for that single entry.
// The native history guard clears this slot on every session rotation.
function slot() {
  const binding = document.querySelector<HTMLMetaElement>('meta[name="flint-session-binding"]')?.content
  if (!binding) return
  const mount = panelURL('/')
  const scope = mount === '/' ? mount : mount + '/'
  if (sessionStorage.getItem('flint:history-session:' + scope) === binding) return 'flint:widget-return:' + scope
}

export function currentEntry() {
  const browser = typeof window !== 'undefined' && window as Window & { navigation?: { currentEntry?: { key: string } } }
  return browser ? browser.navigation?.currentEntry?.key : undefined
}

function query(raw: string) {
  const values = new URLSearchParams(raw)
  for (const name of [...values.keys()]) {
    if (!name.startsWith('filter.') && !['sort', 'perPage', 'cursor', 'page', 'view'].includes(name)) values.delete(name)
  }
  return values.toString()
}

type Offset = { key: string, search: string, left?: number, top?: number, appends?: number }
interface Snapshot {
  entry: string
  page: string
  scope: string
  scroll?: number
  positions: Offset[]
}

export function bridgeWidgetReturn(visit: Visit, page: string, entry?: string) {
  if (!entry || typeof window.addEventListener !== 'function') return () => {}
  let returning = false
  function traverse() {
    returning = currentEntry() === entry
  }
  function leaving() {
    // A draft guard may have refused the traversal after it was requested.
    if (!returning || currentEntry() !== entry) return
    try {
      const storage = slot()
      if (!storage) return
      const positions: Offset[] = []
      for (const [key, { url, left, top, appends }] of visit.positions) {
        if (url) positions.push({ key, search: query(new URL(url, window.location.href).search), left, top, appends })
      }
      const snapshot: Snapshot = { entry: entry!, page, scope: visit.scope, scroll: visit.scroll, positions }
      sessionStorage.setItem(storage, JSON.stringify(snapshot))
    } catch { /* Tab storage can be disabled. Revalidation still proceeds. */ }
  }
  window.addEventListener('flint:history-revalidate', traverse)
  window.addEventListener('pagehide', leaving)
  return () => {
    window.removeEventListener('flint:history-revalidate', traverse)
    window.removeEventListener('pagehide', leaving)
  }
}

export function restoreWidgetReturn(page: WidgetPageProps['widgetPage']): Visit | undefined {
  try {
    const storage = slot()
    if (!storage) return
    const saved = sessionStorage.getItem(storage)
    if (!saved) return
    sessionStorage.removeItem(storage)
    const timing = performance.getEntriesByType('navigation')[0] as PerformanceNavigationTiming | undefined
    if (timing?.type !== 'reload') return
    const snapshot: Snapshot = JSON.parse(saved)
    if (!snapshot.entry || snapshot.entry !== currentEntry() || snapshot.page !== page.id || snapshot.scope !== page.scope) return
    const positions = new Map<string, Offset>()
    for (const item of snapshot.positions) positions.set(item.key, item)
    const visit: Visit = { scope: page.scope, positions: new Map(), scroll: coordinate(snapshot.scroll) }
    function restore(nodes?: WidgetNode[]) {
      for (const node of nodes ?? []) {
        const saved = positions.get(node.key)
        if (saved && node.url && (node.kind === 'resource-list' || node.kind === 'grid')) {
          const search = query(saved.search)
          visit.positions.set(node.key, {
            url: node.url + (search ? '?' + search : ''),
            ...(saved.appends && Number.isSafeInteger(saved.appends) && saved.appends > 0 && { appends: saved.appends }),
            left: coordinate(saved.left), top: coordinate(saved.top),
          })
        }
        restore(node.items)
      }
    }
    restore(page.widgets)
    return visit
  } catch { return }
}

function coordinate(value?: number) {
  return typeof value === 'number' && Number.isFinite(value) ? value : undefined
}
