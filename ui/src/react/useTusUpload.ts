import { useEffect, useRef, useSyncExternalStore } from 'react'
import { createTusUploadController, type TusUploadController, type TusUploadState, type UseTusUploadOptions } from '../shared/tusController.ts'

export type { TusUploadController, TusUploadState, UseTusUploadOptions }
export type { TusUploadSession } from '../shared/tusController.ts'

export interface UseTusUploadResult extends TusUploadState {
  start: TusUploadController['start']
  pause: TusUploadController['pause']
  resume: TusUploadController['resume']
  cancel: TusUploadController['cancel']
  reset: TusUploadController['reset']
}

export function useTusUpload(options: UseTusUploadOptions): UseTusUploadResult {
  const optionsRef = useRef(options)
  optionsRef.current = options
  const controllerRef = useRef<TusUploadController | null>(null)
  if (!controllerRef.current) {
    controllerRef.current = createTusUploadController(() => optionsRef.current)
  }
  const controller = controllerRef.current
  const state = useSyncExternalStore(controller.subscribe, controller.getState, controller.getState)
  useEffect(() => () => controller.dispose(), [controller])
  return {
    ...state,
    start: controller.start,
    pause: controller.pause,
    resume: controller.resume,
    cancel: controller.cancel,
    reset: controller.reset,
  }
}
