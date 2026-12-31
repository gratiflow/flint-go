import { bridgeWidgetReturn, currentEntry, restoreWidgetReturn } from './widgetReturn.ts'
import type { Router } from '@inertiajs/core'
import type { WidgetPageProps } from './widgetPage.ts'

export interface Position {
  url?: string
  appends?: number
  left?: number
  top?: number
  record?: string
}
export interface Visit {
  scope: string
  positions: Map<string, Position>
  scroll?: number
}

// Only the random visit identifier enters Inertia history. Neither records
// nor selections nor drafts are remembered, including during Back/Forward.
const visits = new Map<string, Visit>()
const identities = new WeakMap<Visit, { id: string, key: string, pageID: string, entry?: string }>()
const returnKey = 'flint.widgetReturn'
export function widgetVisit(router: Pick<Router, 'restore' | 'remember'>, page: WidgetPageProps['widgetPage']) {
  const key = 'flint.widgets.' + page.id
  const previous = router.restore<string>(key)
  const visit = previous && visits.get(previous)
  if (visit && visit.scope === page.scope) return visit
  if (previous) visits.delete(previous)
  const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, '0')).join('')
  const fresh: Visit = restoreWidgetReturn(page) ?? { scope: page.scope, positions: new Map() }
  if (visits.size >= 32) visits.delete(visits.keys().next().value!)
  visits.set(id, fresh)
  identities.set(fresh, { id, key, pageID: page.id })
  router.remember(id, key)
  return fresh
}

// Browser history restores the original entry. A form redirect or the
// detail's Back link creates a new entry, so forward the same opaque key
// through just the matching widget documents.
export function watchWidgetReturn(router: Pick<Router, 'on' | 'restore'>, origin?: Visit) {
  const visit = origin ?? visits.get(router.restore<string>(returnKey) ?? '')
  const identity = visit && identities.get(visit)
  if (!visit || !identity) return () => {}
  const stop = origin ? undefined : bridgeWidgetReturn(visit, identity.pageID, identity.entry)
  const off = router.on('beforeUpdate', ({ detail: { page } }) => {
    const target = page.props as Partial<WidgetPageProps> & { resource?: { url: string } }
    const card = page.component === 'Flint/Resources/Show' || page.component === 'Flint/Resources/Form'
    if (card && target.resource && [...visit.positions.values()].some(position =>
      position.url?.split('?')[0] === target.resource?.url)) {
      if (origin) {
        visit.scroll = window.scrollY
        identity.entry = currentEntry()
      }
      page.rememberedState = { ...page.rememberedState, [returnKey]: identity.id }
    } else if (!origin && target.widgetPage?.id === identity.pageID && target.widgetPage.scope === visit.scope) {
      page.rememberedState = { ...page.rememberedState, [identity.key]: identity.id }
    }
  })
  return () => { off(); stop?.() }
}
