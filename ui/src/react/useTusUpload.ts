import { useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react'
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
  const [controller] = useState(() => createTusUploadController(() => optionsRef.current))
  useLayoutEffect(() => {
    optionsRef.current = options
    controller.checkOwner()
  })
  const state = useSyncExternalStore(controller.subscribe, controller.getState, controller.getState)
  useLayoutEffect(() => controller.dispose, [controller])
  return {
    ...state,
    start: controller.start,
    pause: controller.pause,
    resume: controller.resume,
    cancel: controller.cancel,
    reset: controller.reset,
  }
}
