import type { Position, Visit } from './widgetVisit.ts'
import type { CollectionAction, ListProps, Localized, ShellProps } from './contracts.ts'
import type { NonTableWidget, Widget } from './dashboard.ts'
import type { PageProps } from './page.ts'
import { requestJSON } from './request.ts'
import { classifyRequestOutcome, type RequestOutcomeKind } from './requestOutcome.ts'
import type { StandaloneGrid } from './standaloneGrid.ts'

export interface WidgetNode {
  key: string
  title: string
  sourceTitle?: string
  titles?: Localized
  kind: NonTableWidget['kind'] | 'resource-list' | 'command' | 'grid' | 'group'
  span: number
  tooltip?: string
  component?: string
  url?: string
  items?: WidgetNode[]
  columns?: number
  workspaceKey?: string
  disabledTools?: string[]
  headerActions?: WidgetNode[]
}

export interface WidgetCommit {
  widgetKey: string
  actionKey: string
}

export interface WidgetPageController {
  refresh(key: string): Promise<void>
}

export interface WidgetPageProps<T = unknown> extends PageProps<T> {
  widgetPage: { id: string, scope: string, widgets: WidgetNode[], headerActions?: WidgetNode[] }
  onCommitted?: (event: WidgetCommit, page: WidgetPageController) => void | Promise<void>
}

interface Snapshot {
  pendingRefresh?: boolean
  loading?: boolean
  error?: boolean
  outcome?: RequestOutcomeKind
  lastSuccessAt?: number
  stale?: boolean
  unavailable?: boolean
  empty?: boolean
  list?: ListProps
  grid?: StandaloneGrid
  widget?: Widget
  action?: CollectionAction
}

function isWidgetEmpty(node: WidgetNode, next: Snapshot) {
  if (node.kind === 'resource-list') return (next.list?.rows?.length ?? 0) === 0
  if (node.kind === 'grid') return (next.grid?.rows?.length ?? 0) === 0
  if (node.kind === 'command') return false
  const widget = next.widget
  if (widget?.value != null && widget.value !== '') return false
  if (widget?.items?.length || widget?.table?.rows?.length) return false
  if (widget?.chart?.series?.some(series => (series.points?.length ?? 0) > 0)) return false
  return widget?.data === undefined || widget.data === null
}

function deferredRead() {
  let resolve!: () => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<void>((success, failure) => { resolve = success; reject = failure })
  return { promise, resolve, reject }
}

const cancelled = () => new DOMException('Widget read cancelled', 'AbortError')

export function createWidgetPage(page: WidgetPageProps['widgetPage'], shell: ShellProps,
  visit: Visit, onCommit: () => WidgetPageProps['onCommitted']) {
  const sources = new Map<string, WidgetSource>()
  const controller: WidgetPageController = {
    async refresh(key) {
      const source = sources.get(key)
      if (!source) throw new Error('Unknown widget: ' + key)
      await source.refresh()
    },
  }
  function register(nodes?: WidgetNode[]) {
    for (const node of nodes ?? []) {
      const position = visit.positions.get(node.key) ?? {}
      visit.positions.set(node.key, position)
      const source = new WidgetSource(node, shell, position, visit, event => {
        // A failing application callback cannot change the confirmed write.
        try { void Promise.resolve(onCommit()?.(event, controller)).catch(() => {}) } catch { /* same for a synchronous hook */ }
      }, () => Promise.all((node.items ?? []).map(item => controller.refresh(item.key))).then(() => {}))
      sources.set(node.key, source)
      register(node.items)
      register(node.headerActions)
    }
  }
  register(page.widgets)
  register(page.headerActions)
  return { controller, sources }
}

export type WidgetRuntime = ReturnType<typeof createWidgetPage>

function projectList(node: WidgetNode, shell: ShellProps, data: Partial<ListProps>, url: string) {
  if (!data.resource || !Array.isArray(data.resource.fields) || (data.rows != null && !Array.isArray(data.rows))) {
    throw new Error('Invalid list')
  }
  const list: ListProps = {
    ...shell, ...data as ListProps, widgetWorkspaceKey: node.workspaceKey,
    workspace: node.workspaceKey ? shell.workspace : undefined,
    widgetQuery: new URL(url, window.location.href).search,
    filters: data.filters ?? {},
    rows: data.rows ?? [],
  }
  const disabled = new Set(node.disabledTools)
  if (disabled.has('create')) {
    list.resource = { ...list.resource, canCreate: false }
    list.titleAction = undefined
  }
  if (disabled.has('batch')) list.batchEdit = undefined
  if (disabled.has('import')) list.importPreviewUrl = undefined
  if (disabled.has('export')) list.exportUrl = undefined
  if (disabled.has('edit')) {
    list.rows = list.rows?.map(row => ({ ...row, editUrl: undefined, inlineUrl: undefined }))
  }
  return list
}

// Metadata can be omitted when a whole chunk has no eligible rows. Keep
// previous grants only for rows that the incoming chunk did not replace.
function appendList(previous: ListProps, list: ListProps) {
  const rows = new Map(previous.rows?.map(row => [row.id, row]))
  const batch = previous.batchEdit
  const retained = { ...batch?.rows }
  for (const row of list.rows ?? []) {
    rows.set(row.id, row)
    delete retained[row.id]
  }
  list.rows = [...rows.values()]
  list.page = previous.page
  list.widgetQuery = previous.widgetQuery
  const grants = new Set(list.rows.flatMap(row => row.recordActions?.map(action => action.key) ?? []))
  const catalog = new Map(previous.recordActions?.map(action => [action.key, action]))
  for (const action of list.recordActions ?? []) catalog.set(action.key, action)
  list.recordActions = [...catalog.values()].filter(action => grants.has(action.key))
  if (list.rows.some(row => row.canBulkUpdate ?? row.editUrl)) list.bulkUpdates ??= previous.bulkUpdates
  if (batch && Object.keys(retained).length) {
    const current = list.batchEdit
    if (!current) list.batchEdit = { ...batch, rows: retained }
    else if (current.applyUrl === batch.applyUrl && current.previewUrl === batch.previewUrl &&
      JSON.stringify(current.columns) === JSON.stringify(batch.columns)) {
      list.batchEdit = { ...current, rows: { ...retained, ...current.rows } }
    }
  }
  list.inlineChoices = { ...previous.inlineChoices, ...list.inlineChoices }
  return list
}

export class WidgetSource {
  readonly node: WidgetNode
  private shell: ShellProps
  private position: Position
  private visit: Visit
  private notify: (event: WidgetCommit) => void
  private refreshGroup: () => Promise<void>
  private state: Snapshot = {}
  private listeners = new Set<() => void>()
  private active = false
  private request?: AbortController
  private readNumber = 0
  private lastReplacement = 0
  private editing = false
  private deferred?: ReturnType<typeof deferredRead>
  private root?: HTMLElement
  private retryURL?: string
  private retryAppend = false
  private retryInitial = false

  constructor(node: WidgetNode, shell: ShellProps, position: Position, visit: Visit,
    notify: (event: WidgetCommit) => void, refreshGroup: () => Promise<void>) {
    this.node = node
    this.shell = shell
    this.position = position
    this.visit = visit
    this.notify = notify
    this.refreshGroup = refreshGroup
  }

  getSnapshot = () => this.state
  // A render, an appended chunk or a read started before an uncertain
  // command completed cannot establish that the current rows are fresh.
  afterCurrentRead() {
    const barrier = this.readNumber
    return () => this.lastReplacement > barrier && !this.state.loading && !this.state.error
  }
  subscribe = (listener: () => void) => {
    this.listeners.add(listener)
    return () => { this.listeners.delete(listener) }
  }
  private publish(state: Snapshot) {
    this.state = state
    for (const listener of this.listeners) listener()
  }

  mount = (root: HTMLElement) => {
    this.active = true
    this.root = root
    const lifecycle = new AbortController()
    const { signal } = lifecycle
    if (typeof document !== 'undefined') {
      document.addEventListener?.('visibilitychange', () => this.maybeResumeDeferred(), { signal })
    }
    const save = () => {
      if (!this.position.url) return
      const grid = root.querySelector('.datagrid-scroll')
      if (grid) {
        this.position.left = grid.scrollLeft
        this.position.top = grid.scrollTop
      }
      this.visit.scroll = window.scrollY
    }
    root.addEventListener('scroll', save, { capture: true, signal })
    root.addEventListener('click', event => {
      if (!(event.target instanceof Element) || !event.target.closest('a,button,tr')) return
      save()
      this.position.record = event.target.closest<HTMLElement>('[data-flint-form-trigger]')?.dataset.flintFormTrigger
    }, { capture: true, signal })
    // In development StrictMode immediately replays mount effects.
    queueMicrotask(() => {
      if (!signal.aborted && this.node.url) void this.read(this.position.url ?? this.node.url, true).catch(() => {})
    })
    return () => {
      lifecycle.abort()
      this.active = false
      this.root = undefined
      this.request?.abort()
      this.deferred?.reject(cancelled())
      this.deferred = undefined
    }
  }

  private restore() {
    const root = this.root
    if (!root) return
    const grid = root.querySelector('.datagrid-scroll')
    if (grid) grid.scrollTo(this.position.left ?? 0, this.position.top ?? 0)
    if (this.visit.scroll) window.scrollTo(0, this.visit.scroll)
    if (this.position.record) {
      const target = root.querySelector<HTMLElement>('[data-flint-form-trigger="' + CSS.escape(this.position.record) + '"]')
      const fallback = root.querySelector<HTMLElement>('[data-flint-list-heading]')
      const visible = target?.getClientRects().length ? target : fallback
      visible?.focus({ preventScroll: true })
      this.position.record = undefined
    }
  }

  committed = (actionKey: string) => {
    if (this.active) this.notify({ widgetKey: this.node.key, actionKey })
  }

  private isHidden() {
    return typeof document !== 'undefined' && document.visibilityState === 'hidden'
  }

  private isPaused() {
    return this.editing || this.isHidden()
  }

  private maybeResumeDeferred() {
    if (!this.active || !this.deferred || this.isPaused()) return
    // Closing an import or a form can trigger its own read in this turn.
    queueMicrotask(() => {
      if (this.active && this.deferred && !this.isPaused()) void this.reload().catch(() => {})
    })
  }

  setEditing = (active: boolean) => {
    this.editing = active
    if (!active) this.maybeResumeDeferred()
  }

  refresh = async () => {
    if (!this.active) throw cancelled()
    if (this.isPaused()) {
      this.deferred ??= deferredRead()
      if (!this.state.pendingRefresh) this.publish({ ...this.state, pendingRefresh: true })
      return this.deferred.promise
    }
    await this.reload()
  }

  // Reads that follow a write also satisfy pending SDK refreshes. They
  // always supersede any in-flight read started before the write.
  reload = async () => {
    const pending = this.deferred
    this.deferred = undefined
    try {
      const result = await this.read(this.position.url ?? this.node.url)
      pending?.resolve()
      return result
    } catch (error) {
      pending?.reject(error)
      throw error
    }
  }

  retry = () => {
    if (this.editing) void this.refresh().catch(() => {})
    else void this.read(this.retryURL ?? this.position.url ?? this.node.url, this.retryInitial, this.retryAppend).catch(() => {})
  }
  append = () => {
    const next = this.state.list?.gridPager?.next
    if (!this.editing && !this.state.loading && next) void this.read(next, false, true).catch(() => {})
  }
  observeMore = (button: HTMLElement) => {
    const observer = new IntersectionObserver(entries => {
      if (entries.some(item => item.isIntersecting) && !this.state.error) this.append()
    })
    observer.observe(button)
    return () => observer.disconnect()
  }
  navigate = (url: string) => {
    if (this.editing) return
    const target = this.node.kind === 'resource-list' && !url.includes('?') ? url + '?view=~' : url
    void this.read(target).catch(() => {})
  }

  private async read(url?: string, initial = false, append = false) {
    if (!this.active) throw cancelled()
    if (this.node.kind === 'group') {
      if (this.state.pendingRefresh) this.publish({ pendingRefresh: false })
      await this.refreshGroup()
      return
    }
    if (!url || !this.node.url) throw new Error('Missing widget endpoint')
    this.request?.abort()
    const request = this.request = new AbortController()
    const readNumber = ++this.readNumber
    const { signal } = request
    const previous = this.state
    this.publish({ ...previous, loading: true, error: false, pendingRefresh: !!this.deferred })
    let failure: RequestOutcomeKind | undefined
    const accessChanged = () => {
      failure = 'denied'
      throw new Error('Widget access changed')
    }
    const appendChunk = (current: ListProps, incoming: ListProps) => {
      if (current.widgetScope !== incoming.widgetScope || current.exportContext !== incoming.exportContext) {
        // Drop the old grants and retry the original query, never its cursor.
        accessChanged()
      }
      return appendList(current, incoming)
    }
    const get = async (target: string) => {
      // Only accept query parameters from navigation. The endpoint always
      // belongs to the mounted node, including pager and recovery links.
      const endpoint = this.node.url! + new URL(target, window.location.href).search
      const { response, data } = await requestJSON<ListProps & Widget & { action: CollectionAction, grid: StandaloneGrid }>(
        endpoint, 'GET', undefined, undefined, signal)
      const { kind } = classifyRequestOutcome({ response, signal })
      if (kind !== 'ok' || data.failed) {
        failure = kind === 'ok' ? 'unknown' : kind
        throw new Error('Unable to load widget.')
      }
      return data
    }
    try {
      let data = await get(url)
      const next: Snapshot = {}
      let appends = 0
      if (this.node.kind === 'resource-list') {
        if (!append && data.gridPager?.refresh) {
          url = data.gridPager.refresh
          data = await get(url)
        }
        let list = projectList(this.node, this.shell, data, url)
        const current = previous.list
        // A new filter legitimately changes the export context. A refresh
        // of the same query must retain its scope, including on replacement.
        if (current && !append && (
          (current.widgetScope !== undefined && current.widgetScope !== list.widgetScope) ||
          (current.exportContext !== undefined && current.widgetQuery === list.widgetQuery && current.exportContext !== list.exportContext)
        )) accessChanged()
        if (append && current) {
          list = appendChunk(current, list)
          appends = (this.position.appends ?? 0) + 1
        } else if (initial && this.position.url) {
          // A cursor belongs to the fresh response, never to the saved visit.
          const seen = new Set([url])
          while (appends < (this.position.appends ?? 0) && list.gridAutoLoad !== undefined) {
            const target = list.gridPager?.next
            if (!target || seen.has(target)) break
            seen.add(target)
            const chunk = await get(target)
            if (chunk.gridPager?.refresh) break
            list = appendChunk(list, projectList(this.node, this.shell, chunk, target))
            appends++
          }
        }
        next.list = list
      } else if (this.node.kind === 'grid') {
        if (!Array.isArray(data.grid?.columns) || !Array.isArray(data.grid?.rows)) throw new Error('Invalid grid')
        next.grid = data.grid
      } else if (this.node.kind === 'command') {
        if (!data.action?.url) throw new Error('Invalid command')
        next.action = data.action
      } else {
        if (data.key !== this.node.key) throw new Error('Invalid widget')
        next.widget = data as Widget
      }
      signal.throwIfAborted()
      const empty = isWidgetEmpty(this.node, next)
      const restore = initial && !!this.position.url
      if (next.list) {
        if (appends) this.position.appends = appends
        else delete this.position.appends
      }
      if (!append) {
        this.position.url = url
        this.lastReplacement = readNumber
      }
      this.retryURL = undefined
      this.retryAppend = false
      this.retryInitial = false
      this.publish({
        ...next, loading: false, error: false, outcome: 'ok', pendingRefresh: !!this.deferred,
        lastSuccessAt: Date.now(), stale: false, unavailable: false, empty,
      })
      if (restore) requestAnimationFrame(() => { if (!signal.aborted) this.restore() })
      return next.list
    } catch (error) {
      if (signal.aborted) throw cancelled()
      const outcome = failure ?? classifyRequestOutcome({ error, signal }).kind
      if (outcome === 'aborted') {
        this.publish({ ...previous, loading: false, pendingRefresh: !!this.deferred })
        throw cancelled()
      }
      const denied = outcome === 'denied' || outcome === 'session_changed'
      this.retryURL = denied && append ? this.position.url : url
      this.retryAppend = append && !denied
      this.retryInitial = initial && !denied
      if (denied) {
        this.position.url = undefined
        delete this.position.appends
      }
      this.publish({
        ...(!denied && this.state), loading: false, error: true, outcome, pendingRefresh: !!this.deferred,
        stale: !denied && previous.lastSuccessAt !== undefined, unavailable: true, empty: !denied && !!previous.empty,
      })
      throw error
    }
  }
}
