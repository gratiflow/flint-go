import { router } from '@inertiajs/vue3'
import {
  onScopeDispose, shallowReactive, shallowRef, toRefs, toValue, triggerRef, watch, watchSyncEffect, type MaybeRefOrGetter,
} from 'vue'

import { guardEditor, type DraftGuard, type DraftGuardOptions } from '../shared/editorGuard.ts'
import { commandEditorIdentity, createBoundCommandEditor, type CommandEditorOptions } from '../shared/commandEditor.ts'
import type { EditorValue, SectionDescriptor, Values } from '../shared/contracts.ts'
import { createOneTimeSecret, type OneTimeSecretOptions } from '../shared/oneTimeSecret.ts'
import { createPanelRequest, initialPanelRequestState, type PanelRequestControllerOptions } from '../shared/panelRequest.ts'
import { createSectionDraftEditor, sectionIdentity, type StandaloneSectionOptions } from '../shared/sectionEditor.ts'
import { createWriteState, type WriteStateOptions } from '../shared/writeState.ts'
export { useLocale } from './locale.ts'
export { formDraftGroup } from './props.ts'

export type { PanelRequestResult } from '../shared/panelRequest.ts'

export interface UsePanelRequestOptions<T = unknown> extends Omit<PanelRequestControllerOptions<T>, 'scope'> {
  scope?: MaybeRefOrGetter<string | undefined>
  editing?: MaybeRefOrGetter<boolean>
}

export function usePanelRequest<T = unknown>(options?: UsePanelRequestOptions<T>) {
  const state = shallowReactive(initialPanelRequestState<T>())
  const request = createPanelRequest<T>(change => Object.assign(state, change), {
    scope: toValue(options?.scope),
    get isEmpty() { return options?.isEmpty },
    get now() { return options?.now },
  })
  watch(() => toValue(options?.scope), request.setScope, { flush: 'sync' })
  watch(() => toValue(options?.editing) ?? false, request.setEditing, { immediate: true, flush: 'sync' })
  onScopeDispose(request.abort)
  return { ...request, ...toRefs(state) }
}

export function useWriteState<TConflict = unknown>(options?: WriteStateOptions) {
  const engine = createWriteState<TConflict>(options)
  const state = shallowRef(engine.getState())
  onScopeDispose(engine.subscribe(() => { state.value = engine.getState() }))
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

export function useOneTimeSecret(options: MaybeRefOrGetter<OneTimeSecretOptions> = {}) {
  const controller = createOneTimeSecret({
    ...toValue(options),
    onClear: reason => toValue(options).onClear?.(reason),
  })
  const state = shallowRef(controller.getState())
  onScopeDispose(controller.subscribe(() => { state.value = controller.getState() }))
  onScopeDispose(controller.start(router))
  watch(() => {
    const current = toValue(options)
    return [current, current.scope, current.target, current.owner, current.authorized,
      current.concealable, current.defaultConcealed, current.expiresInMs] as const
  }, ([current]) => controller.sync(current), { deep: false, flush: 'sync' })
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

export function useSectionEditor(
  initial: MaybeRefOrGetter<SectionDescriptor>, options?: MaybeRefOrGetter<StandaloneSectionOptions>,
) {
  const { saveForLeave: _save, ...editor } = useSectionDraftEditor(initial, options)
  return editor
}

export function useSectionDraftEditor(
  initial: MaybeRefOrGetter<SectionDescriptor>, options: MaybeRefOrGetter<StandaloneSectionOptions> = {},
) {
  const editor = createSectionDraftEditor(toValue(initial), {
    get load() { return toValue(options)?.load },
    get save() { return toValue(options)?.save },
    get isEqual() { return toValue(options)?.isEqual },
    get normalize() { return toValue(options)?.normalize },
    get reloadAfterSave() { return toValue(options)?.reloadAfterSave },
    get stoppedMessage() { return toValue(options)?.stoppedMessage },
    get onSaved() { return toValue(options)?.onSaved },
    get onRebased() { return toValue(options)?.onRebased },
  })
  const state = shallowRef(editor.getState())
  // Re-track conditional reads after edits and recovery transitions. Publish outside
  // the effect so synchronous consumers can make further edits.
  const revision = shallowRef<void>()
  onScopeDispose(editor.subscribe(() => {
    state.value = editor.getState()
    triggerRef(revision)
  }))
  watch(() => sectionIdentity(toValue(initial)), () => editor.sync(toValue(initial)), { flush: 'sync' })
  watchSyncEffect(() => {
    void revision.value
    editor.refresh()
  })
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

export function useDraftGuard(active: MaybeRefOrGetter<boolean>, options: MaybeRefOrGetter<DraftGuardOptions> = {}): DraftGuard {
  const release = guardEditor(router, { active: () => false })
  onScopeDispose(release)
  watch(() => [toValue(active), toValue(options)] as const,
    ([enabled, current]) => release.sync(enabled, current), { immediate: true, flush: 'sync' })
  return { requestLeave: release.requestLeave }
}

export function useCommandEditor(initial: Values, options: MaybeRefOrGetter<CommandEditorOptions>) {
  function createEditor() {
    return createBoundCommandEditor(initial, toValue(options), () => toValue(options))
  }
  let editor = createEditor()
  const state = shallowRef(editor.getState())
  const subscribe = () => editor.subscribe(() => { state.value = editor.getState() })
  let unsubscribe = subscribe()
  watch(() => commandEditorIdentity(toValue(options)), (next, previous) => {
    if (next.every((value, i) => Object.is(value, previous[i]))) return
    unsubscribe()
    editor = createEditor()
    unsubscribe = subscribe()
    state.value = editor.getState()
  }, { flush: 'sync' })
  onScopeDispose(() => unsubscribe())
  return {
    state,
    setValue: (key: string, value: EditorValue) => editor.setValue(key, value),
    preview: () => editor.preview(),
    confirm: () => editor.confirm(),
    lookup: () => editor.lookup(),
    retry: () => editor.retry(),
    reset: (next?: Values) => editor.reset(next),
  }
}
