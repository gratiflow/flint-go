import type {
  Localized,
  ProfileField,
  ProfileSection,
  ProfileValue,
  ProfileValues,
  ShellProps,
} from './contracts.ts'
import { panelRequest, type PanelRequestOptions } from './panelRequest.ts'
import { diffProfileValues, normalizeProfileDraftValue } from './profileForm.ts'
import { createWriteState, type WriteEngine, type WritePayload, type WriteReply, type WriteState } from './writeState.ts'

export type StaffProfileField = ProfileField
export type StaffProfileSection = ProfileSection

export interface StaffListItem {
  id: string
  name: string
  subtitle?: string
  values?: ProfileValues
  editable: boolean
}

export interface StaffListPage {
  items: StaffListItem[]
  page: number
  pageSize: number
  total: number
}

export interface StaffRecord {
  id: string
  version: string
  name: string
  subtitle?: string
  values: ProfileValues
}

export interface StaffProfilesPageProps extends ShellProps {
  staff: StaffListPage
  search?: string
  fields: StaffProfileField[]
  sections?: StaffProfileSection[]
  title: string
  titles?: Localized
  listUrl: string
  writable?: boolean
  adminDirectoryUrl?: string
}

export interface StaffLoadedProfile {
  record: StaffRecord
  readable: string[] | null
  editable: string[] | null
  saveUrl?: string
}

// Inertia recreates these descriptors even when a reload only changes row data.
export function staffEditorIdentity({ listUrl, fields, sections, writable }: Pick<StaffProfilesPageProps, 'listUrl' | 'fields' | 'sections' | 'writable'>) {
  return JSON.stringify([listUrl, fields, sections, writable])
}

export function syncStaffAccess(editor: StaffProfileEditor, previous: StaffListPage, next: StaffListPage) {
  const { targetId } = editor.getState()
  if (!targetId) return
  const current = next.items.find(item => item.id === targetId)
  // Filtering and pagination can move an authorized employee off this page.
  // Only an explicit loss of access invalidates a draft on list refresh.
  if (current?.editable === false && previous.items.find(item => item.id === targetId)?.editable !== false) editor.close()
}

export interface StaffRequestFn {
  <T = unknown>(url: string, options?: PanelRequestOptions): Promise<{
    response: { status: number; headers?: Headers; ok: boolean }
    data?: T
  }>
}

export interface StaffProfileEditorState {
  open: boolean
  loading: boolean
  loadError: string
  targetId: string
  record: StaffRecord | null
  readable: string[]
  editable: string[]
  saveUrl: string
  draft: ProfileValues
  write: WriteState<StaffRecord>
  hasChanges: boolean
  canSave: boolean
}

export interface StaffProfileEditor {
  getState: () => StaffProfileEditorState
  subscribe: (fn: () => void) => () => void
  openProfile: (targetId: string) => Promise<boolean>
  close: () => void
  setField: (key: string, value: ProfileValue) => void
  save: () => Promise<boolean>
  saveForLeave: () => Promise<boolean>
  resolveConflict: (keepDraft: boolean) => void
  reloadAfterUnknown: () => Promise<void>
  dispose: () => void
}

interface StaffSaveReply extends WritePayload, Partial<StaffLoadedProfile> {
  changed?: boolean
  current?: StaffRecord
}

function completeProfile(data: Partial<StaffLoadedProfile>, target: string): data is StaffLoadedProfile {
  const { record, readable, editable } = data
  if (!record || record.id !== target || typeof record.version !== 'string' || !record.version.trim() ||
      !record.values || typeof record.values !== 'object' || Array.isArray(record.values)) return false
  // The staff endpoint projects every readable field, including null values.
  // A null list is an explicit revocation, never a request to reuse old grants.
  return (readable === null || Array.isArray(readable) && readable.every(key => {
    if (typeof key !== 'string' || !Object.hasOwn(record.values, key)) return false
    const value = record.values[key]
    return value === null || typeof value === 'string' || typeof value === 'boolean'
  })) &&
    (editable === null || Array.isArray(editable) && editable.every(key => readable?.includes(key)))
}

export async function requestStaffClose(editor: StaffProfileEditor, requestLeave: () => Promise<boolean>, refresh?: () => void) {
  const draft = editor.getState()
  if (!draft.open || draft.write.busy) return
  if (draft.hasChanges && !await requestLeave()) return
  const current = editor.getState()
  if (current === draft) editor.close()
  else if (current.open && current.targetId === draft.targetId && current.record && !current.hasChanges &&
      current.write.epoch === draft.write.epoch + 1 && current.write.editEpoch === draft.write.editEpoch && current.write.phase === 'idle') {
    // A confirmed local save replaces the draft. Refresh only after closing,
    // never when a different destination already owns the navigation.
    editor.close()
    refresh?.()
  }
}

export function createStaffProfileEditor(
  listUrl: string,
  options: {
    fields?: StaffProfileField[]
    request?: StaffRequestFn
    notifyOnOutcome?: boolean
    onSaved?: () => void
    onAccessChanged?: () => void
  } = {},
): StaffProfileEditor {
  const request: StaffRequestFn = options.request ?? panelRequest
  const engine: WriteEngine<StaffRecord> = createWriteState<StaffRecord>({
    collectionUrl: listUrl,
    notifyOnOutcome: options.notifyOnOutcome ?? true,
  })
  const fieldMap = new Map<string, ProfileField>((options.fields ?? []).map(f => [f.key, f]))

  let open = false
  let loading = false
  let loadError = ''
  let targetId = ''
  let record: StaffRecord | null = null
  let readable: string[] = []
  let editable: string[] = []
  let saveUrl = ''
  let draft: ProfileValues = {}
  let pendingChanges: ProfileValues = {}
  let loadController: AbortController | undefined

  const listeners = new Set<() => void>()
  let snapshot: StaffProfileEditorState = buildSnapshot()

  function fieldFor(key: string): ProfileField {
    return fieldMap.get(key) ?? { key, kind: 'text', label: key }
  }

  function effectiveFieldMap(): Map<string, ProfileField> {
    if (fieldMap.size > 0) return fieldMap
    const dynamic = new Map<string, ProfileField>()
    for (const key of editable) dynamic.set(key, fieldFor(key))
    return dynamic
  }

  function changedValues(): ProfileValues {
    if (!record) return {}
    return diffProfileValues(record.values, draft, editable, effectiveFieldMap())
  }

  function buildSnapshot(): StaffProfileEditorState {
    const write = engine.getState()
    const hasChanges = Object.keys(record ? changedValues() : pendingChanges).length > 0
    return {
      open,
      loading,
      loadError,
      targetId,
      record,
      readable,
      editable,
      saveUrl,
      draft,
      write,
      hasChanges,
      canSave: !!saveUrl && hasChanges && !write.busy && !write.stopped &&
        write.phase !== 'conflict' && write.phase !== 'unknown' && !write.denied,
    }
  }

  function emit() {
    snapshot = buildSnapshot()
    for (const fn of listeners) fn()
  }

  const unsubEngine = engine.subscribe(() => {
    emit()
  })

  function applyLoaded(payload: StaffLoadedProfile, changes: ProfileValues = {}) {
    readable = [...(payload.readable ?? [])]
    record = { ...payload.record, values: Object.fromEntries(readable.map(key => [key, payload.record.values[key]])) }
    saveUrl = payload.editable?.length && typeof payload.saveUrl === 'string' ? payload.saveUrl.trim() : ''
    editable = saveUrl ? [...(payload.editable ?? [])] : []
    const nextDraft: ProfileValues = {}
    for (const key of editable) {
      const value = Object.hasOwn(changes, key) ? changes[key] : payload.record.values[key]
      nextDraft[key] = normalizeProfileDraftValue(fieldFor(key), value)
    }
    draft = nextDraft
    pendingChanges = {}
  }

  function clearRecord() {
    record = null
    readable = []
    editable = []
    saveUrl = ''
    draft = {}
    pendingChanges = {}
  }

  async function loadProfile(id: string, keepConflict?: boolean): Promise<boolean> {
    loadController?.abort()
    const controller = new AbortController()
    loadController = controller
    if (keepConflict === undefined) {
      clearRecord()
      engine.reset()
    }
    open = true
    loading = true
    loadError = ''
    targetId = id
    emit()

    try {
      const res = await request<StaffLoadedProfile>(`${listUrl}/${encodeURIComponent(id)}`, {
        method: 'GET',
        signal: controller.signal,
      })
      if (controller.signal.aborted) return false
      if (keepConflict !== undefined && ([401, 403, 404, 419].includes(res.response.status) ||
          res.response.ok && res.data && completeProfile(res.data, id) && !res.data.readable?.length)) {
        close()
        options.onAccessChanged?.()
        return false
      }
      if (!res.response.ok || !res.data || !completeProfile(res.data, id) || !res.data.readable?.length) {
        loading = false
        loadError = res.response.status === 403 || res.response.status === 404
          ? 'The employee profile is no longer accessible.'
          : 'Could not load the employee profile.'
        emit()
        if (res.response.status === 403 || res.response.status === 404) {
          options.onAccessChanged?.()
        }
        return false
      }
      loading = false
      applyLoaded(res.data, keepConflict ? pendingChanges : {})
      if (keepConflict !== undefined) engine.resolveConflict(Object.keys(changedValues()).length > 0)
      else emit()
      return true
    } catch {
      if (controller.signal.aborted) return false
      loading = false
      loadError = 'Could not load the employee profile.'
      emit()
      return false
    }
  }

  function close() {
    loadController?.abort()
    loadController = undefined
    open = false
    loading = false
    loadError = ''
    targetId = ''
    clearRecord()
    engine.reset()
  }

  function setField(key: string, value: ProfileValue) {
    if (!record || !editable.includes(key)) return
    const write = engine.getState()
    if (write.busy || write.phase === 'unknown') return
    draft = { ...draft, [key]: normalizeProfileDraftValue(fieldFor(key), value) }
    if (Object.keys(changedValues()).length > 0) {
      engine.markDirty(key)
    } else if (write.phase !== 'conflict') {
      engine.markClean()
    } else {
      emit()
    }
  }

  async function save(leaving = false): Promise<boolean> {
    if (!record || !snapshot.canSave) return false
    const values = changedValues()
    if (Object.keys(values).length === 0) return false
    const expectedVersion = record.version
    const currentTarget = record.id

    const outcome = await engine.runWrite<StaffSaveReply>(
      async signal => {
        const res = await request<StaffSaveReply>(saveUrl, {
          method: 'PATCH',
          body: { expectedVersion, values },
          signal,
        })
        return {
          status: res.response.status,
          headers: res.response.headers,
          data: res.data ?? {},
        } as WriteReply<StaffSaveReply>
      },
      {
        ids: [currentTarget],
        verify: data => typeof data.changed === 'boolean' &&
          (Object.hasOwn(data, 'record') ? completeProfile(data, currentTarget)
            : !('readable' in data || 'editable' in data || 'saveUrl' in data)),
        extractConflict: data => {
          const fresh = { ...data, record: data.current }
          if (completeProfile(fresh, currentTarget)) {
            applyLoaded(fresh, values)
            return record ?? undefined
          }
          // Legacy responses have no grants. Keep only the sparse patch privately
          // until a GET confirms current access. Never replay the PATCH.
          clearRecord()
          const current = data.current?.id === currentTarget ? data.current.values : undefined
          pendingChanges = Object.fromEntries(Object.entries(values).filter(([key]) =>
            (!current || Object.hasOwn(current, key)) &&
            (data.editable === undefined || Array.isArray(data.editable) && data.editable.includes(key)) &&
            (data.readable === undefined || Array.isArray(data.readable) && data.readable.includes(key))))
          return undefined
        },
        onConflict: fresh => {
          if (fresh && !readable.length) {
            close()
            options.onAccessChanged?.()
          }
        },
        onSuccess: data => {
          if (!data.record || !data.readable?.length) {
            // A minimal acknowledgement means the record left our scope.
            close()
            options.onAccessChanged?.()
            return
          }
          applyLoaded({ record: data.record, readable: data.readable, editable: data.editable ?? null, saveUrl: data.saveUrl })
          emit()
          if (!leaving) options.onSaved?.()
        },
        onDenied: () => {
          close()
          options.onAccessChanged?.()
        },
      },
    )
    return outcome?.kind === 'ok' && open && targetId === currentTarget && !snapshot.hasChanges
  }

  async function resolveConflict(keepDraft: boolean) {
    if (loading || engine.getState().phase !== 'conflict') return
    if (!record) {
      await loadProfile(targetId, keepDraft)
      return
    }
    if (!keepDraft) applyLoaded({ record, readable, editable, saveUrl })
    engine.resolveConflict(Object.keys(changedValues()).length > 0)
  }

  async function reloadAfterUnknown() {
    const id = targetId
    engine.acknowledge()
    if (id) await loadProfile(id)
  }

  function dispose() {
    loadController?.abort()
    unsubEngine()
    engine.abort()
    listeners.clear()
  }

  return {
    getState: () => snapshot,
    subscribe(fn: () => void) {
      listeners.add(fn)
      return () => { listeners.delete(fn) }
    },
    openProfile: id => loadProfile(id),
    close,
    setField,
    save: () => save(),
    saveForLeave: () => save(true),
    resolveConflict,
    reloadAfterUnknown,
    dispose,
  }
}
