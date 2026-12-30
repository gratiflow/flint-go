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
    const hasChanges = Object.keys(changedValues()).length > 0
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

  function applyLoaded(payload: StaffLoadedProfile) {
    readable = [...(payload.readable ?? [])]
    record = { ...payload.record, values: Object.fromEntries(readable.map(key => [key, payload.record.values[key]])) }
    saveUrl = payload.editable?.length && typeof payload.saveUrl === 'string' ? payload.saveUrl.trim() : ''
    editable = saveUrl ? [...(payload.editable ?? [])] : []
    const nextDraft: ProfileValues = {}
    for (const key of editable) {
      nextDraft[key] = normalizeProfileDraftValue(fieldFor(key), payload.record.values[key])
    }
    draft = nextDraft
  }

  async function openProfile(id: string): Promise<boolean> {
    loadController?.abort()
    const controller = new AbortController()
    loadController = controller
    engine.reset()
    open = true
    loading = true
    loadError = ''
    targetId = id
    record = null
    readable = []
    editable = []
    saveUrl = ''
    draft = {}
    emit()

    try {
      const res = await request<StaffLoadedProfile>(`${listUrl}/${encodeURIComponent(id)}`, {
        method: 'GET',
        signal: controller.signal,
      })
      if (controller.signal.aborted) return false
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
      applyLoaded(res.data)
      emit()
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
    engine.reset()
    open = false
    loading = false
    loadError = ''
    targetId = ''
    record = null
    readable = []
    editable = []
    saveUrl = ''
    draft = {}
    emit()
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
        extractConflict: data => data.current,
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

  function resolveConflict(keepDraft: boolean) {
    const fresh = engine.getState().conflict
    if (!fresh) return
    engine.resolveConflict(keepDraft, () => {
      const preserved = { ...draft }
      record = fresh
      if (!keepDraft) {
        const next: ProfileValues = {}
        for (const key of editable) next[key] = normalizeProfileDraftValue(fieldFor(key), fresh.values[key])
        draft = next
      } else {
        draft = preserved
      }
    })
    emit()
  }

  async function reloadAfterUnknown() {
    const id = targetId
    engine.acknowledge()
    if (id) await openProfile(id)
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
    openProfile,
    close,
    setField,
    save: () => save(),
    saveForLeave: () => save(true),
    resolveConflict,
    reloadAfterUnknown,
    dispose,
  }
}
