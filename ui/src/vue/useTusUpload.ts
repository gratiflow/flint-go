import { onScopeDispose, shallowRef, toValue, watch, type MaybeRefOrGetter, type ShallowRef } from 'vue'
import { createTusUploadController, type TusUploadController, type TusUploadState, type UseTusUploadOptions } from '../shared/tusController.ts'

export type { TusUploadController, TusUploadState, UseTusUploadOptions }
export type { TusUploadSession } from '../shared/tusController.ts'

export interface VueTusUploadResult {
  state: Readonly<ShallowRef<TusUploadState>>
  start: TusUploadController['start']
  pause: TusUploadController['pause']
  resume: TusUploadController['resume']
  cancel: TusUploadController['cancel']
  reset: TusUploadController['reset']
}

export function useTusUpload(options: MaybeRefOrGetter<UseTusUploadOptions>): VueTusUploadResult {
  const controller = createTusUploadController(() => toValue(options))
  watch(() => toValue(options).ownerScope, controller.checkOwner, { flush: 'sync' })
  const state = shallowRef<TusUploadState>(controller.getState())
  const unsubscribe = controller.subscribe(() => {
    state.value = controller.getState()
  })
  onScopeDispose(() => {
    unsubscribe()
    controller.dispose()
  })
  return {
    state,
    start: controller.start,
    pause: controller.pause,
    resume: controller.resume,
    cancel: controller.cancel,
    reset: controller.reset,
  }
}
