import { fetchResource } from './panelFetch.ts'
import type { GridSort } from '../datagrid/contract.ts'
import type { Field, FieldChoice, FieldValue, FormProps, ListProps, ListRecord, Values } from './contracts.ts'
import { confirmAction, notifyServer } from './feedback.ts'
import { currentLocale, localized, translate, type Language } from './locale.ts'
import { display, listFilters, pageURL } from './list.ts'
import { recordMediaSource } from './recordDetail.ts'
import { fieldBadge } from './recordActions.ts'
import { requestJSON, rejectionNotice } from './request.ts'
import { classifyRequestOutcome, type RequestOutcomeKind } from './requestOutcome.ts'

export interface RelationTab {
  key: string
  title: string
  url: string
  count?: number
  createUrl?: string
  attachUrl?: string
  candidatesUrl?: string
  pivotFields?: Field[]
  pivotChoices?: Record<string, FieldChoice[]>
}

export const maxRelationSelection = 100

export interface Relations {
  relations: RelationTab[]
  values?: Values
}

export function relationLabel(tab: RelationTab) {
  return tab.count === undefined ? tab.title : tab.title + ' (' + tab.count + ')'
}

export interface ReadState {
  lastSuccessAt?: number
  stale?: boolean
  unavailable?: boolean
  outcome?: RequestOutcomeKind
}

function denied(kind: RequestOutcomeKind) {
  return kind === 'denied' || kind === 'session_changed'
}

async function read<T>(url: string, signal: AbortSignal, valid: (data: T) => boolean) {
  try {
    const response = await fetchResource(url, {
      headers: { Accept: 'application/json', 'X-Flint-Locale': currentLocale.getState().language },
      cache: 'no-store', signal,
    })
    const { kind } = classifyRequestOutcome({ response, signal })
    if (kind !== 'ok') return { kind }
    const data: T = await response.json()
    if (!data || !valid(data)) return { kind: 'unknown' as const }
    return { kind, data }
  } catch (error) {
    return { kind: classifyRequestOutcome({ error, signal }).kind }
  }
}

// Metadata belongs to the open card. Pages and selection belong to individual tabs.
export function createRelations(url?: string) {
  let request: AbortController | undefined
  let refreshValues = false
  let state: Relations & ReadState & { failed?: boolean } = { relations: [] }
  const listeners = new Set<() => void>()
  async function load(refresh = false) {
    if (!url) return
    // After a write the original record labels are stale. A locale reload
    // may replace even an in-flight refresh, so it must request them too.
    refreshValues ||= refresh
    request?.abort()
    const controller = request = new AbortController()
    const { data, kind } = await read<Relations>(refreshValues ? url + '?refresh=1' : url, controller.signal,
      reply => Array.isArray(reply.relations))
    if (controller.signal.aborted || kind === 'aborted') return
    if (data) {
      state = { ...data, failed: false, lastSuccessAt: Date.now(), stale: false, unavailable: false, outcome: kind }
    } else {
      const stale = !denied(kind) && state.lastSuccessAt !== undefined
      state = { ...(stale ? state : { relations: [] }), failed: true, stale, unavailable: true, outcome: kind }
    }
    listeners.forEach(listener => listener())
  }
  return {
    load,
    refresh: () => load(true),
    getState: () => state,
    subscribe(listener: () => void) {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
        if (!listeners.size) request?.abort()
      }
    },
  }
}

export interface RelationTableState extends ReadState {
  page?: ListProps
  filters: Record<string, string>
  selected: string[]
  busy: boolean
  writing?: boolean
  error?: string
  pivotErrors?: Record<string, string>
  editingPivot?: ListRecord
  form?: FormProps
}

export function relationRows(page: ListProps, language: Language, editing: boolean, tab?: RelationTab, picker = false) {
  const fields = page.resource.fields.filter(field => field.read && !field.hideOnIndex)
  const pivotFields = !picker && tab?.pivotFields?.length ? tab.pivotFields.filter(pf => pf.read) : []
  return {
    columns: [
      ...fields.map(field => ({
        key: field.key, label: localized(language, field.label, field.labels), sortable: field.sortable,
        image: field.display === 'avatar' || field.display === 'image' ? field.display : undefined,
      })),
      ...pivotFields.map(pf => ({
        key: '__pivot:' + pf.key,
        label: localized(language, pf.label, pf.labels),
        sortable: false,
        image: undefined,
      })),
    ],
    rows: (page.rows ?? []).map(row => ({
      ...row,
      badges: Object.fromEntries(fields.filter(field => field.badges).map(field =>
        [field.key, fieldBadge(field, row.values[field.key], language)])),
      downloads: Object.fromEntries(fields.filter(field => field.upload).map(field =>
        [field.key, recordMediaSource(row.values[field.key])])),
      values: {
        ...Object.fromEntries(fields.map(field => [field.key, field.upload || field.display
          ? row.values[field.key] ?? null : display(row.values[field.key], language, field.currency)])),
        ...Object.fromEntries(pivotFields.map(pf => {
          const raw = row.pivot?.[pf.key]
          const choiceLabel = raw != null && tab?.pivotChoices?.[pf.key]?.find(c => c.value === String(raw))?.label
          return ['__pivot:' + pf.key, choiceLabel || display(raw, language)]
        })),
      },
      actions: !editing ? [] : [
        ...(row.editUrl ? [{ key: 'edit', label: translate(language, 'Edit') }] : []),
        ...(row.pivotUrl ? [{ key: 'pivot', label: translate(language, 'Edit pivot') }] : []),
        ...(row.detachUrl ? [{ key: 'detach', label: translate(language, 'Detach') }] : []),
      ],
    })),
    filters: listFilters(page, language),
  }
}

export function createRelationTable(url: string, saved: () => void) {
  let state: RelationTableState = { filters: {}, selected: [], busy: false }
  const listeners = new Set<() => void>()
  let pending: AbortController | undefined
  let opening: AbortController | undefined
  let currentUrl = url
  let timer: ReturnType<typeof setTimeout> | undefined

  function show(patch: Partial<RelationTableState>) {
    state = { ...state, ...patch }
    listeners.forEach(listener => listener())
  }

  function cancel() {
    clearTimeout(timer)
    opening?.abort()
    opening = undefined
    pending?.abort()
  }

  function clearPage(outcome: RequestOutcomeKind, error: string) {
    // Reload from the original endpoint even if the invalid filter controls disappeared.
    currentUrl = url
    show({
      busy: false, writing: false, page: undefined, filters: {}, selected: [], error, outcome,
      lastSuccessAt: undefined, stale: false, unavailable: outcome !== 'validation' && outcome !== 'conflict',
      ...(denied(outcome) && { form: undefined, editingPivot: undefined, pivotErrors: undefined }),
    })
  }

  function readFailed(kind: RequestOutcomeKind, source: 'page' | 'form') {
    if (kind === 'aborted') {
      show({ busy: false })
      return
    }
    const error = 'Could not load related records.'
    const rejected = kind === 'validation' || kind === 'conflict' || kind === 'error'
    if (denied(kind) || (source === 'page' && rejected)) return clearPage(kind, error)
    // A failed navigation never changes the URL of the last confirmed page.
    show({ busy: false, error, outcome: kind, stale: !!state.page, unavailable: true })
  }

  async function load(target = currentUrl) {
    if (state.writing) return
    cancel()
    const controller = pending = new AbortController()
    show({ busy: true, error: undefined })
    const { data: page, kind } = await read<ListProps>(target, controller.signal,
      reply => !!reply.resource && (reply.rows == null || Array.isArray(reply.rows)))
    if (controller.signal.aborted) return
    if (!page) return readFailed(kind, 'page')
    if (page.gridPager?.refresh && page.gridPager.refresh !== target && !page.rows?.length) {
      return void load(page.gridPager.refresh)
    }
    currentUrl = target
    const selected = state.selected.filter(id => !page.rows?.some(row => row.id === id && !row.canAttach))
    show({
      page, filters: page.filters ?? {}, busy: false, selected, outcome: kind,
      lastSuccessAt: Date.now(), stale: false, unavailable: false,
    })
  }

  function apply(sort?: GridSort) {
    const page = state.page
    if (page) void load(pageURL({ ...page, resource: { ...page.resource, url }, filters: state.filters, sort: sort ?? page.sort }))
  }

  function filter(key: string, value: string, search = false) {
    if (state.writing) return
    const filters = { ...state.filters }
    if (value) filters[key] = value
    else delete filters[key]
    cancel()
    show({ filters, busy: false })
    if (search) timer = setTimeout(apply, 300)
  }

  async function open(target: string) {
    if (state.busy) return
    cancel()
    const controller = opening = new AbortController()
    show({ busy: true, error: undefined })
    const { data: form, kind } = await read<FormProps>(target, controller.signal, reply => !!reply.resource && !!reply.submitUrl)
    if (opening === controller) opening = undefined
    if (controller.signal.aborted) return
    if (!form) return readFailed(kind, 'form')
    show({ form, busy: false })
  }

  function refresh() {
    show({ form: undefined, selected: [] })
    saved()
    if (listeners.size) void load()
  }

  async function write(target: string, method: 'DELETE' | 'POST' | 'PATCH', body?: Record<string, unknown>) {
    if (state.busy || !listeners.size) return false
    cancel()
    show({ busy: true, writing: true, error: undefined, pivotErrors: undefined })
    let outcome
    let error: unknown
    try {
      outcome = await requestJSON<{ saved: boolean; errors?: Record<string, string>; notification?: unknown }>(
        target, method, body,
      )
    } catch (caught) {
      error = caught
    }
    if (!listeners.size) return false
    if (!outcome?.response.ok || !outcome.data.saved) {
      const result = classifyRequestOutcome({ response: outcome?.response, error })
      const message = result.kind === 'local_refusal' ? result.message
        : rejectionNotice(outcome?.response.status ?? 0, outcome?.response.headers)?.message ?? 'The operation could not be completed.'
      if (denied(result.kind)) {
        clearPage(result.kind, message)
        return false
      }
      const formErr = outcome?.data?.errors?._form
      show({
        busy: false, writing: false,
        outcome: result.kind === 'ok' ? 'unknown' : result.kind,
        pivotErrors: outcome?.data?.errors,
        error: formErr ?? (outcome?.data?.errors ? undefined : message),
      })
      return false
    }
    notifyServer(outcome.data.notification)
    show({ busy: false, writing: false, outcome: 'ok', editingPivot: undefined, pivotErrors: undefined })
    if (method === 'POST') saved()
    else refresh()
    return true
  }

  return {
    load, apply, filter, open, refresh,
    // Hidden tabs keep their page and filters, but a late form response
    // must not open a modal above a different tab.
    deactivate() {
      if (!opening) return
      cancel()
      show({ busy: false })
    },
    closeForm: () => show({ form: undefined }),
    closePivot: () => show({ editingPivot: undefined, pivotErrors: undefined }),
    reset: () => { show({ filters: {} }); apply() },
    select(id: string) {
      if (!state.page?.rows?.some(row => row.id === id && row.canAttach)) return
      if (state.selected.length >= maxRelationSelection && !state.selected.includes(id)) return
      show({ selected: state.selected.includes(id) ? state.selected.filter(key => key !== id) : [...state.selected, id] })
    },
    attach(target: string, pivot?: Record<string, FieldValue>) {
      if (!state.selected.length) return
      const payload: Record<string, unknown> = { ids: state.selected }
      if (pivot && Object.keys(pivot).length > 0) payload.pivot = pivot
      return write(target, 'POST', payload)
    },
    updatePivot(target: string, pivot: Record<string, FieldValue>) {
      return write(target, 'PATCH', { pivot })
    },
    async action(row: ListRecord, key: string) {
      if (key === 'edit' && row.editUrl) return open(row.editUrl)
      if (key === 'pivot' && row.pivotUrl) {
        show({ editingPivot: row, pivotErrors: undefined })
        return
      }
      if (key !== 'detach' || !row.detachUrl) return
      const { language } = currentLocale.getState()
      if (await confirmAction({
        title: translate(language, 'Detach record {id}?', { id: row.id }),
        message: translate(language, 'The record itself will be kept.'),
        confirmLabel: translate(language, 'Detach'), cancelLabel: translate(language, 'Cancel'),
      })) await write(row.detachUrl, 'DELETE')
    },
    getState: () => state,
    subscribe(listener: () => void) {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
        if (!listeners.size) cancel()
      }
    },
  }
}
