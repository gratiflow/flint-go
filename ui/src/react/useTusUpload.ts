import { useInsertionEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react'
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
  const inserted = useRef(false)
  const [controller] = useState(() => createTusUploadController(() => optionsRef.current))
  // Publish only committed options, before even a child's layout effect can start a file.
  // No DOM access, notifications or state updates during insertion.
  useInsertionEffect(() => {
    optionsRef.current = options
    inserted.current = true
    // Keep the last owner scope for a DELETE that outlives the component.
    return () => { inserted.current = false }
  })
  useLayoutEffect(() => () => {
    controller.dispose()
    // On layout replay the component is still inserted. Its children reconnect first.
    if (inserted.current) controller.mount()
  }, [controller])
  useLayoutEffect(() => { controller.checkOwner() })
  const state = useSyncExternalStore(controller.subscribe, controller.getState, controller.getState)
  return {
    ...state,
    start: controller.start,
    pause: controller.pause,
    resume: controller.resume,
    cancel: controller.cancel,
    reset: controller.reset,
  }
}
