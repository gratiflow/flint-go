import { fetchCommand, fetchResource } from './panelFetch.ts'
import { watchUploadLogin } from './uploadLogin.ts'
import type { GalleryItem, GalleryState, GalleryUploadConfig, StagedGalleryUpload } from './contracts.ts'
import { createWriteState, type WritePayload, type WriteReply, type WriteState } from './writeState.ts'

export interface GallerySavePayload extends WritePayload {
  gallery?: GalleryState
  current?: GalleryState
}

export interface GalleryDraftItem {
  uid: string
  status: 'saved' | 'staged' | 'uploading' | 'failed'
  id?: string
  revision?: string
  uploadReceipt?: string
  label: string
  mime?: string
  kind: 'image' | 'video' | 'file'
  previewUrl?: string
  downloadUrl?: string
  localObjectUrl?: string
  file?: File
  error?: string
  removed?: boolean
}

export interface GalleryEditorState {
  field: string
  revision: string
  items: GalleryDraftItem[]
  coverUid?: string
  upload?: GalleryUploadConfig
  minItems: number
  maxItems: number
  allowCover: boolean
  canUpload: boolean
  canSave: boolean
  canDelete: boolean
  dirty: boolean
  busyUploading: boolean
  announcement: string
  conflictCurrent?: GalleryState
  write: WriteState
}

export interface GalleryEditorOptions {
  uploadFile?: (url: string, file: File, signal: AbortSignal) => Promise<StagedGalleryUpload>
  saveGallery?: (url: string, body: unknown, signal: AbortSignal) => Promise<WriteReply<GallerySavePayload>>
  loadGallery?: (url: string, signal: AbortSignal) => Promise<GalleryState>
  onSaved?: (gallery: GalleryState) => void
}

let uidSeq = 0
function nextUid(prefix: string) {
  uidSeq += 1
  return `${prefix}-${uidSeq}`
}

function defaultKind(file: File): 'image' | 'video' | 'file' {
  if (file.type.startsWith('image/')) return 'image'
  if (file.type.startsWith('video/')) return 'video'
  return 'file'
}

async function defaultUploadFile(url: string, file: File, signal: AbortSignal, config?: GalleryUploadConfig): Promise<StagedGalleryUpload> {
  if (config?.mode === 'tus') {
    if (!config.tus) throw new Error('Resumable uploads are unavailable.')
    const { uploadTusWithStatus } = await import('./tusUpload.ts')
    const { status } = await uploadTusWithStatus(file, url, { ...config.tus, statusUrl: url }, signal, () => {})
    return stagedUpload(status)
  }
  const form = new FormData()
  form.append('file', file)
  const response = await fetchCommand(url, {
    method: 'POST',
    headers: {
      Accept: 'application/json',
    },
    body: form,
    signal,
  })
  let payload: unknown = {}
  try {
    payload = await response.json()
  } catch {
    payload = {}
  }
  if (!response.ok) {
    const obj = payload as { message?: string, errors?: Record<string, string> }
    const firstErr = obj.errors ? Object.values(obj.errors)[0] : undefined
    throw new Error(firstErr || obj.message || 'Upload failed.')
  }
  return stagedUpload(payload)
}

function stagedUpload(payload: unknown) {
  const staged = payload as StagedGalleryUpload
  if (!staged || typeof staged.receipt !== 'string' || !staged.receipt) {
    throw new Error('Invalid upload response.')
  }
  return staged
}

async function defaultSaveGallery(
  url: string,
  body: unknown,
  signal: AbortSignal,
): Promise<WriteReply<GallerySavePayload>> {
  const response = await fetchCommand(url, {
    method: 'PATCH',
    headers: {
      Accept: 'application/json',
      'Content-Type': 'application/json',
    },
    body: JSON.stringify(body),
    signal,
  })
  let data: GallerySavePayload = {}
  try {
    data = await response.json()
  } catch {
    data = {}
  }
  return { status: response.status, headers: response.headers, data }
}

async function defaultLoadGallery(url: string, signal: AbortSignal): Promise<GalleryState> {
  const response = await fetchResource(url, {
    headers: { Accept: 'application/json' },
    cache: 'no-store',
    signal,
  })
  if (!response.ok) throw new Error('Could not reload gallery.')
  return response.json() as Promise<GalleryState>
}

function toSavedItems(items: GalleryItem[]): { list: GalleryDraftItem[], coverUid?: string } {
  let coverUid: string | undefined
  const list: GalleryDraftItem[] = items.map(item => {
    const uid = `saved-${item.id}`
    if (item.cover) coverUid = uid
    return {
      uid,
      status: 'saved',
      id: item.id,
      revision: item.revision,
      label: item.label,
      mime: item.mime,
      kind: item.kind,
      previewUrl: item.previewUrl,
      downloadUrl: item.downloadUrl,
    }
  })
  return { list, coverUid }
}

export function createGalleryEditor(initial: GalleryState, options: GalleryEditorOptions = {}) {
  const { saveForLeave: _save, ...editor } = createGalleryDraftEditor(initial, options)
  return editor
}

export function canSaveGallery(state: GalleryEditorState) {
  const { write } = state
  return state.canSave && state.dirty && !state.busyUploading && !state.conflictCurrent &&
    !write.busy && !write.stopped && !write.denied && write.phase !== 'conflict' && write.phase !== 'unknown' &&
    state.items.every(item => item.status === 'saved' || (item.status === 'staged' && !!item.uploadReceipt))
}

export interface GalleryDraftOwner {
  gallerySaved(previous: GalleryState, saved: GalleryState): void
}

export function createGalleryDraftEditor(initial: GalleryState, options: GalleryEditorOptions = {}, owner?: GalleryDraftOwner,
  onSaved?: GalleryEditorOptions['onSaved']) {
  const uploadFn = options.uploadFile ?? ((url: string, file: File, signal: AbortSignal) =>
    defaultUploadFile(url, file, signal, baseline.upload))
  const saveFn = options.saveGallery ?? defaultSaveGallery
  const loadFn = options.loadGallery ?? defaultLoadGallery
  const engine = createWriteState()
  const listeners = new Set<() => void>()
  const uploadAborts = new Map<string, AbortController>()
  let reloadController: AbortController | undefined
  let login: ReturnType<typeof watchUploadLogin>
  const current = () => !login || login.check()

  let baseline: GalleryState = initial
  const converted = toSavedItems(initial.items)
  let state: GalleryEditorState = {
    field: initial.field,
    revision: initial.revision,
    items: converted.list,
    coverUid: converted.coverUid,
    upload: initial.upload,
    minItems: initial.minItems ?? 0,
    maxItems: initial.maxItems ?? 20,
    allowCover: !!initial.allowCover,
    canUpload: !!initial.canUpload && !!initial.uploadUrl,
    canSave: !!initial.canSave && !!initial.saveUrl,
    canDelete: !!initial.canDelete,
    dirty: false,
    busyUploading: false,
    announcement: '',
    write: engine.getState(),
  }

  function revokeLocalUrls(items: GalleryDraftItem[]) {
    if (typeof URL === 'undefined' || typeof URL.revokeObjectURL !== 'function') return
    for (const item of items) {
      if (item.localObjectUrl) URL.revokeObjectURL(item.localObjectUrl)
    }
  }

  function computeDirty(items: GalleryDraftItem[], coverUid: string | undefined): boolean {
    const active = items.filter(item => !item.removed)
    const removed = items.filter(item => item.status === 'saved' && item.removed)
    if (removed.length > 0) return true
    if (active.some(item => item.status !== 'saved')) return true
    if (active.length !== baseline.items.length) return true
    for (let i = 0; i < active.length; i += 1) {
      const a = active[i]
      const b = baseline.items[i]
      if (a.id !== b.id || a.revision !== b.revision) return true
      const isCover = !!baseline.allowCover && coverUid === a.uid
      if (!!b.cover !== isCover) return true
    }
    return false
  }

  function emit(patch?: Partial<GalleryEditorState>) {
    const nextItems = patch?.items ?? state.items
    const nextCover = patch && 'coverUid' in patch ? patch.coverUid : state.coverUid
    const dirty = !!patch?.conflictCurrent || computeDirty(nextItems, nextCover)
    const busyUploading = nextItems.some(item => item.status === 'uploading')
    state = {
      ...state,
      ...patch,
      items: nextItems,
      coverUid: nextCover,
      dirty,
      busyUploading,
      write: engine.getState(),
    }
    if ((dirty && state.write.phase === 'idle') || state.write.busy) engine.markDirty()
    listeners.forEach(fn => fn())
  }

  const stopEngine = engine.subscribe(() => {
    state = { ...state, write: engine.getState() }
    listeners.forEach(fn => fn())
  })

  function applyAuthoritative(next: GalleryState, announcement = '') {
    if (!current()) return false
    revokeLocalUrls(state.items)
    uploadAborts.forEach(ctrl => ctrl.abort())
    uploadAborts.clear()
    baseline = next
    const mapped = toSavedItems(next.items)
    engine.reset()
    if (!current() || baseline !== next) return false
    emit({
      field: next.field,
      revision: next.revision,
      items: mapped.list,
      coverUid: mapped.coverUid,
      upload: next.upload,
      minItems: next.minItems ?? 0,
      maxItems: next.maxItems ?? 20,
      allowCover: !!next.allowCover,
      canUpload: !!next.canUpload && !!next.uploadUrl,
      canSave: !!next.canSave && !!next.saveUrl,
      canDelete: !!next.canDelete,
      conflictCurrent: undefined,
      announcement,
    })
    // Both reset and emit notify subscribers before returning.
    return current() && baseline === next
  }

  function syncProp(next: GalleryState) {
    if (state.dirty || state.busyUploading || state.write.phase === 'conflict') return
    if (next.revision !== baseline.revision || next.saveUrl !== baseline.saveUrl || next.items.length !== baseline.items.length) {
      applyAuthoritative(next)
    }
  }

  async function uploadItem(uid: string) {
    if (!baseline.uploadUrl || !current()) return
    const target = state.items.find(item => item.uid === uid)
    if (!target || !target.file) return
    uploadAborts.get(uid)?.abort()
    const ctrl = new AbortController()
    uploadAborts.set(uid, ctrl)
    emit({
      items: state.items.map(item => item.uid === uid ? { ...item, status: 'uploading', error: undefined } : item),
    })
    try {
      // The first selection may follow a login change in another tab. A host
      // upload callback need not perform the built-in transport's own check.
      if (login) await login.ready
      if (ctrl.signal.aborted || !current()) return
      const staged = await uploadFn(baseline.uploadUrl, target.file, ctrl.signal)
      if (ctrl.signal.aborted || !current()) return
      emit({
        items: state.items.map(item => item.uid === uid ? {
          ...item,
          status: 'staged',
          uploadReceipt: staged.receipt,
          label: staged.label,
          mime: staged.mime,
          kind: staged.kind,
          error: undefined,
        } : item),
        announcement: `Uploaded ${staged.label}`,
      })
    } catch (err) {
      if (ctrl.signal.aborted || !current()) return
      const msg = err instanceof Error && err.message ? err.message : 'Upload failed.'
      emit({
        items: state.items.map(item => item.uid === uid ? { ...item, status: 'failed', error: msg } : item),
      })
    } finally {
      if (uploadAborts.get(uid) === ctrl) uploadAborts.delete(uid)
    }
  }

  function addFiles(files: FileList | File[]) {
    if (!state.canUpload || !baseline.uploadUrl) return
    // Multipart and TUS both produce login-bound staging receipts.
    login ??= watchUploadLogin(() => {
      uploadAborts.forEach(ctrl => ctrl.abort())
      uploadAborts.clear()
      reloadController?.abort()
      engine.abort()
      revokeLocalUrls(state.items)
      const items = state.items.filter(item => item.status === 'saved')
      const coverUid = items.some(item => item.uid === state.coverUid) ? state.coverUid :
        items.find(item => !item.removed && baseline.items.some(saved => saved.id === item.id && saved.cover))?.uid
      emit({ items, coverUid, canUpload: false, canSave: false, canDelete: false, announcement: '' })
    })
    if (!current()) return
    const list = Array.from(files)
    const activeCount = state.items.filter(item => !item.removed).length
    const allowedSlots = Math.max(0, state.maxItems - activeCount)
    const created: GalleryDraftItem[] = []
    for (const file of list.slice(0, allowedSlots)) {
      const uid = nextUid('upload')
      let localUrl: string | undefined
      if (typeof URL !== 'undefined' && typeof URL.createObjectURL === 'function' &&
        (file.type.startsWith('image/') || file.type.startsWith('video/'))) {
        localUrl = URL.createObjectURL(file)
      }
      const item: GalleryDraftItem = {
        uid,
        status: 'uploading',
        label: file.name,
        mime: file.type,
        kind: defaultKind(file),
        previewUrl: localUrl,
        localObjectUrl: localUrl,
        file,
      }
      if (state.upload?.maxBytes && file.size > state.upload.maxBytes) {
        item.status = 'failed'
        item.error = 'File exceeds maximum allowed size.'
      } else if (state.upload?.mediaTypes?.length && file.type && !state.upload.mediaTypes.includes(file.type)) {
        item.status = 'failed'
        item.error = 'Unsupported file type.'
      }
      created.push(item)
    }
    if (created.length === 0) return
    emit({ items: [...state.items, ...created] })
    for (const item of created) {
      if (item.status === 'uploading') void uploadItem(item.uid)
    }
  }

  function retryUpload(uid: string) {
    const item = state.items.find(entry => entry.uid === uid)
    if (!item || item.status !== 'failed' || !item.file) return
    void uploadItem(uid)
  }

  function moveItem(fromIndex: number, toIndex: number) {
    if (!state.canSave) return
    if (fromIndex === toIndex || fromIndex < 0 || toIndex < 0 || fromIndex >= state.items.length || toIndex >= state.items.length) return
    const next = [...state.items]
    const [moved] = next.splice(fromIndex, 1)
    next.splice(toIndex, 0, moved)
    emit({ items: next, announcement: `Moved ${moved.label} to position ${toIndex + 1}` })
  }

  function setCover(uid: string) {
    if (!state.canSave || !state.allowCover) return
    const item = state.items.find(entry => entry.uid === uid && !entry.removed)
    if (!item) return
    emit({ coverUid: uid, announcement: `Set ${item.label} as cover` })
  }

  function toggleRemove(uid: string) {
    if (!state.canSave) return
    const item = state.items.find(entry => entry.uid === uid)
    if (!item) return
    if (item.status !== 'saved') {
      uploadAborts.get(uid)?.abort()
      uploadAborts.delete(uid)
      if (item.localObjectUrl && typeof URL !== 'undefined' && typeof URL.revokeObjectURL === 'function') {
        URL.revokeObjectURL(item.localObjectUrl)
      }
      const nextItems = state.items.filter(entry => entry.uid !== uid)
      const nextCover = state.coverUid === uid ? nextItems.find(entry => !entry.removed)?.uid : state.coverUid
      emit({ items: nextItems, coverUid: nextCover })
      return
    }
    if (!state.canDelete) return
    const nextRemoved = !item.removed
    const nextItems = state.items.map(entry => entry.uid === uid ? { ...entry, removed: nextRemoved } : entry)
    const nextCover = nextRemoved && state.coverUid === uid
      ? nextItems.find(entry => !entry.removed)?.uid
      : state.coverUid
    emit({ items: nextItems, coverUid: nextCover })
  }

  function discard() {
    if (state.write.busy) return
    applyAuthoritative(baseline, 'Discarded unsaved gallery changes.')
  }

  function canSaveForLeave() {
    // Removing a persisted file needs the explicit gallery action.
    return canSaveGallery(state) && !state.items.some(item => item.removed)
  }

  function publishSaved(saved: GalleryState) {
    options.onSaved?.(saved)
    if (current() && baseline === saved) onSaved?.(saved)
  }

  async function save(leaving = false): Promise<boolean> {
    if (login) {
      await login.ready
      if (!login.check()) return false
    }
    if (!baseline.saveUrl || !(leaving ? canSaveForLeave() : canSaveGallery(state))) return false
    const submitted = state
    const active = state.items.filter(item => !item.removed)
    const removed = state.items.filter(item => item.status === 'saved' && item.removed)
    const coverIndex = state.allowCover && state.coverUid
      ? active.findIndex(item => item.uid === state.coverUid)
      : -1
    const body = {
      revision: state.revision,
      items: active.map(item => item.status === 'saved'
        ? { id: item.id, revision: item.revision }
        : { uploadReceipt: item.uploadReceipt, label: item.label }),
      removed: removed.map(item => ({ id: item.id, revision: item.revision })),
      ...(coverIndex >= 0 ? { coverIndex } : {}),
    }

    const result = await engine.runWrite(signal => {
      // Publishing the busy state can synchronously close the editor.
      if (!current() || signal.aborted) throw new DOMException('Aborted', 'AbortError')
      const write = saveFn(baseline.saveUrl!, body, signal)
      // The marker can change before the browser delivers the storage event.
      // Abort before the write engine publishes a result for the old login.
      return login ? write.finally(current) : write
    }, {
      verify: ({ gallery }) => {
        if (!gallery || gallery.field !== submitted.field || typeof gallery.revision !== 'string' ||
            !gallery.revision.trim() || !Array.isArray(gallery.items)) return false
        const ids = new Set<string>()
        for (const item of gallery.items) {
          if (!item || typeof item.id !== 'string' || !item.id.trim() || ids.has(item.id) ||
              typeof item.revision !== 'string' || !item.revision.trim()) return false
          ids.add(item.id)
        }
        // A custom transport may return a different projection after a manual
        // save. Leaving requires confirmation of the entire submitted order.
        return !leaving || (gallery.items.length === active.length && gallery.items.every((item, index) =>
          (!active[index].id || item.id === active[index].id) && !!item.cover === (index === coverIndex)))
      },
    })
    if (!current()) return false
    if (result?.kind === 'ok' && result.data.gallery) {
      const saved = result.data.gallery
      if (state.write.editEpoch !== submitted.write.editEpoch || state.items !== submitted.items || state.coverUid !== submitted.coverUid) {
        // A staged receipt may already have been consumed. Keep newer edits
        // and require an explicit reload instead of submitting it again.
        baseline = saved
        emit({ conflictCurrent: saved })
        return false
      }
      // Only a confirmed write advances the owning form. A reload can
      // include an unrelated edit that must still conflict with its draft.
      const previous = baseline
      if (!applyAuthoritative(saved, 'Gallery saved.')) return false
      owner?.gallerySaved(previous, saved)
      if (!current() || baseline !== saved) return false
      if (!leaving) publishSaved(saved)
      return current() && !state.dirty
    }
    if (result?.kind === 'conflict') {
      emit({ conflictCurrent: result.data.current })
    }
    return false
  }

  async function reload() {
    if (!baseline.loadUrl || state.write.busy || !current()) return
    reloadController?.abort()
    const ctrl = new AbortController()
    reloadController = ctrl
    const requested = state
    try {
      if (login) await login.ready
      if (ctrl.signal.aborted || state !== requested || !current()) return
      const fresh = await loadFn(baseline.loadUrl, ctrl.signal)
      if (ctrl.signal.aborted || state !== requested) return
      if (applyAuthoritative(fresh, 'Reloaded current gallery.')) publishSaved(fresh)
    } catch {
      if (!ctrl.signal.aborted && state === requested && current()) emit({ announcement: 'Could not reload gallery.' })
    }
  }

  function dispose() {
    login?.stop()
    reloadController?.abort()
    stopEngine()
    engine.abort()
    uploadAborts.forEach(ctrl => ctrl.abort())
    uploadAborts.clear()
    revokeLocalUrls(state.items)
  }

  return {
    getState: () => state,
    subscribe: (fn: () => void) => {
      listeners.add(fn)
      return () => { listeners.delete(fn) }
    },
    syncProp,
    addFiles,
    retryUpload,
    moveItem,
    setCover,
    toggleRemove,
    discard,
    save: () => save(),
    get saveForLeave() { return canSaveForLeave() ? () => save(true) : undefined },
    reload,
    dispose,
  }
}

export type GalleryEditorController = ReturnType<typeof createGalleryEditor>
