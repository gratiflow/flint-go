import { router } from '@inertiajs/react'
import { createContext, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react'

import { guardEditor, type DraftGuard, type DraftGuardOptions, type DraftGuardRegistration } from '../shared/editorGuard.ts'
import { commandEditorIdentity, createBoundCommandEditor, type CommandEditorOptions } from '../shared/commandEditor.ts'
import type { GalleryDraftOwner } from '../shared/galleryEditor.ts'
import type { SectionDescriptor, Values } from '../shared/contracts.ts'
import { createOneTimeSecret, type OneTimeSecretOptions } from '../shared/oneTimeSecret.ts'
import { createPanelRequest, initialPanelRequestState, type PanelRequestControllerOptions } from '../shared/panelRequest.ts'
import { createSectionDraftEditor, sectionIdentity, type StandaloneSectionOptions } from '../shared/sectionEditor.ts'
import { createWriteState, type WriteStateOptions } from '../shared/writeState.ts'
export { useLocale } from './locale.ts'

export type { PanelRequestResult } from '../shared/panelRequest.ts'

export interface UsePanelRequestOptions<T = unknown> extends PanelRequestControllerOptions<T> {
  editing?: boolean
}

export function usePanelRequest<T = unknown>(options?: UsePanelRequestOptions<T>) {
  const latest = useRef(options)
  const [state, setState] = useState(initialPanelRequestState<T>)
  const [request] = useState(() => createPanelRequest<T>(change => setState(current => ({ ...current, ...change })), {
    scope: options?.scope,
    get isEmpty() { return latest.current?.isEmpty },
    get now() { return latest.current?.now },
  }))
  useLayoutEffect(() => { latest.current = options })
  useLayoutEffect(() => request.setScope(options?.scope), [request, options?.scope])
  useLayoutEffect(() => request.setEditing(options?.editing ?? false), [request, options?.editing])
  useLayoutEffect(() => request.abort, [request])
  return { ...request, ...state }
}

export function useWriteState<TConflict = unknown>(options?: WriteStateOptions) {
  const latestOptions = useRef(options)
  const [engine] = useState(() => createWriteState<TConflict>({
    get collectionUrl() { return latestOptions.current?.collectionUrl },
    ids: () => latestOptions.current?.ids?.() ?? [],
    get notifyOnOutcome() { return latestOptions.current?.notifyOnOutcome },
  }))
  useLayoutEffect(() => {
    latestOptions.current = options
  })
  const state = useSyncExternalStore(engine.subscribe, engine.getState)
  return {
    state,
    markDirty: engine.markDirty,
    markClean: engine.markClean,
    clearError: engine.clearError,
    setConfirmation: engine.setConfirmation,
    isOverlapping: engine.isOverlapping,
    runPreview: engine.runPreview,
    runWrite: engine.runWrite,
    resolveConflict: engine.resolveConflict,
    acknowledge: engine.acknowledge,
    reset: engine.reset,
    abort: engine.abort,
  }
}

export function useOneTimeSecret(options: OneTimeSecretOptions = {}) {
  const latestOptions = useRef(options)
  const [controller] = useState(() => createOneTimeSecret({
    ...options,
    onClear: reason => latestOptions.current.onClear?.(reason),
  }))
  useLayoutEffect(() => { latestOptions.current = options })
  useLayoutEffect(() => { controller.sync(options) })
  useLayoutEffect(() => controller.start(router), [controller])
  const state = useSyncExternalStore(controller.subscribe, controller.getState)
  return {
    state,
    begin: controller.begin,
    reveal: controller.reveal,
    copy: controller.copy,
    toggleConcealed: controller.toggleConcealed,
    setConcealed: controller.setConcealed,
    close: controller.close,
    clear: controller.clear,
    sync: controller.sync,
  }
}

export function useSectionEditor(initial: SectionDescriptor, options?: StandaloneSectionOptions) {
  const { saveForLeave: _save, ...editor } = useSectionDraftEditor(initial, options)
  return editor
}

export function useSectionDraftEditor(initial: SectionDescriptor, options?: StandaloneSectionOptions) {
  const latestOptions = useRef(options)
  const [editor] = useState(() => createSectionDraftEditor(initial, {
    get load() { return latestOptions.current?.load },
    get save() { return latestOptions.current?.save },
    get isEqual() { return latestOptions.current?.isEqual },
    get normalize() { return latestOptions.current?.normalize },
    get reloadAfterSave() { return latestOptions.current?.reloadAfterSave },
    get stoppedMessage() { return latestOptions.current?.stoppedMessage },
    onSaved: (section, result) => latestOptions.current?.onSaved?.(section, result),
    onRebased: section => latestOptions.current?.onRebased?.(section),
  }))
  const identity = useRef(sectionIdentity(initial))
  useLayoutEffect(() => {
    // Switch the transport and its target together, before any input can be sent.
    latestOptions.current = options
    const nextIdentity = sectionIdentity(initial)
    if (identity.current !== nextIdentity) {
      identity.current = nextIdentity
      editor.sync(initial)
    } else {
      editor.refresh()
    }
  })
  const state = useSyncExternalStore(editor.subscribe, editor.getState)
  return {
    state,
    setValue: editor.setValue,
    resetField: editor.resetField,
    reset: editor.reset,
    load: editor.load,
    save: editor.save,
    saveForLeave: editor.saveForLeave,
    resolveConflict: editor.resolveConflict,
    sync: editor.sync,
  }
}

export const FormDraftGroup = createContext<GalleryDraftOwner | undefined>(undefined)

export function useDraftGuard(active: boolean, options: DraftGuardOptions = {}): DraftGuard {
  const registration = useRef<DraftGuardRegistration | undefined>(undefined)
  const [guard] = useState<DraftGuard>(() => ({
    requestLeave: () => registration.current?.requestLeave() ?? Promise.resolve(false),
  }))
  useLayoutEffect(() => {
    const release = guardEditor(router, { active: () => false })
    registration.current = release
    return () => {
      registration.current = undefined
      release()
    }
  }, [])
  // Only committed renders may replace the callbacks of a pending decision.
  useLayoutEffect(() => { registration.current?.sync(active, options) })
  return guard
}

export function useCommandEditor(initial: Values, options: CommandEditorOptions) {
  const latest = useRef(options)
  const identity = commandEditorIdentity(options)
  const cache = useRef<{
    identity: typeof identity
    editor: ReturnType<typeof createBoundCommandEditor>
  } | undefined>(undefined)
  const previous = cache.current
  const current = previous && identity.every((value, i) => Object.is(value, previous.identity[i]))
    ? previous
    : { identity, editor: createBoundCommandEditor(initial, options, () => latest.current) }
  useLayoutEffect(() => {
    // A discarded render must leave the active editor and its in-memory attempt intact.
    latest.current = options
    cache.current = current
  })
  const { editor } = current
  const state = useSyncExternalStore(editor.subscribe, editor.getState)
  return {
    state,
    setValue: editor.setValue,
    preview: editor.preview,
    confirm: editor.confirm,
    lookup: editor.lookup,
    retry: editor.retry,
    reset: editor.reset,
  }
}
