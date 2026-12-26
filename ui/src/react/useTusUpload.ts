import { useEffect, useRef, useSyncExternalStore } from 'react'
import { createTusUploadController, type TusUploadController, type TusUploadState, type UseTusUploadOptions } from '../shared/tusController.ts'

export type { TusUploadController, TusUploadState, UseTusUploadOptions }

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
    controllerRef.current = createTusUploadController({
      get endpoint() { return optionsRef.current.endpoint },
      get client() { return optionsRef.current.client },
      get target() { return optionsRef.current.target },
      get chunkSize() { return optionsRef.current.chunkSize },
      get metadata() { return optionsRef.current.metadata },
      get headers() { return optionsRef.current.headers },
      get resumable() { return optionsRef.current.resumable },
      onComplete: receipt => optionsRef.current.onComplete?.(receipt),
      onError: err => optionsRef.current.onError?.(err),
    })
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
