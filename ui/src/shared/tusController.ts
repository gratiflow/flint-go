import { defaultOptions, Upload } from 'tus-js-client'
import type { TusClient } from './contracts.ts'
import { csrfOperation } from './csrf.ts'
import { tusPath, uploadFingerprint, uploadTusWithStatus, watchMediaProcessing, type UploadStatus } from './tusUpload.ts'

export interface UseTusUploadOptions {
  /** Custom TUS endpoint path (same-origin) when uploading outside a built-in CRUD resource field. */
  endpoint?: string
  /** Optional Flint resource TusClient configuration (includes statusUrl & live hints). */
  client?: TusClient
  /** Logical target key used to isolate resume fingerprints (defaults to endpoint). */
  target?: string
  /** Optional TUS chunk size in bytes for custom endpoint uploads. */
  chunkSize?: number
  /** Extra TUS Upload-Metadata key/value pairs for custom endpoint uploads. */
  metadata?: Record<string, string>
  /** Extra HTTP headers for custom endpoint uploads (merged with Flint CSRF headers). */
  headers?: Record<string, string>
  /** When false, skip resuming previous stored TUS URLs on custom endpoints (default: true). */
  resumable?: boolean
  /** Optional callback invoked when the upload succeeds (returns receipt or upload URL). */
  onComplete?: (receipt: string) => void
  /** Optional callback invoked on non-abort upload errors. */
  onError?: (error: Error) => void
}

export interface TusUploadState {
  status: UploadStatus | null
  uploading: boolean
  paused: boolean
  error: string | null
  receipt: string | null
}

export interface TusUploadController {
  getState: () => TusUploadState
  subscribe: (listener: () => void) => () => void
  start: (file: File, options?: { processing?: boolean }) => Promise<string | null>
  pause: () => void
  resume: () => Promise<string | null>
  cancel: () => Promise<void>
  reset: () => void
  dispose: () => void
}

const defaultRetryDelays = [0, 500, 1_000, 2_000, 3_000, 4_000]

export function createTusUploadController(options: UseTusUploadOptions): TusUploadController {
  let state: TusUploadState = {
    status: null,
    uploading: false,
    paused: false,
    error: null,
    receipt: null,
  }
  const listeners = new Set<() => void>()
  let activeAbort: AbortController | null = null
  let mediaWatchAbort: AbortController | null = null
  let currentFile: File | null = null
  let currentProcessing = false
  let lastFingerprint: string | null = null
  let activeUpload: Upload | null = null
  let pauseRequested = false
  let runGeneration = 0
  const terminatedUploads = new WeakSet<Upload>()

  function emit(patch: Partial<TusUploadState>) {
    state = { ...state, ...patch }
    for (const listener of listeners) listener()
  }

  function isCurrent(controller: AbortController) {
    return activeAbort === controller
  }

  function currentUploadUrl(): string | null {
    return activeUpload?.url ?? null
  }

  function currentFingerprint(): string | null {
    return lastFingerprint
  }

  function stopMediaWatch(reason: string) {
    if (!mediaWatchAbort) return
    const current = mediaWatchAbort
    mediaWatchAbort = null
    current.abort(new DOMException(reason, 'AbortError'))
  }

  async function runCustomEndpoint(file: File, controller: AbortController): Promise<string> {
    const { signal } = controller
    const endpointRaw = options.endpoint ?? options.client?.endpoint
    if (!endpointRaw) throw new Error('TUS upload requires an endpoint or client configuration.')
    const base = new URL(window.location.href)
    const endpoint = tusPath(base, endpointRaw, endpointRaw, true)
    const target = options.target || endpoint.pathname
    const digest = await uploadFingerprint(file, signal)
    signal.throwIfAborted()
    const fp = JSON.stringify(['flint-tus-custom-v1', target, endpoint.href, file.name, file.size, digest])
    if (isCurrent(controller)) lastFingerprint = fp

    const urlStorage = defaultOptions.urlStorage
    let previousUpload: Awaited<ReturnType<typeof urlStorage.findUploadsByFingerprint>>[number] | undefined
    if (options.resumable !== false) {
      const stored = await urlStorage.findUploadsByFingerprint(fp).catch(() => [])
      signal.throwIfAborted()
      previousUpload = stored.find(item => {
        if (!item.uploadUrl) return false
        try { tusPath(base, item.uploadUrl, endpointRaw); return true } catch { return false }
      })
    }

    const upload = new Upload(file, {
      endpoint: endpoint.href,
      chunkSize: options.chunkSize ?? options.client?.chunkSize,
      retryDelays: defaultRetryDelays,
      metadata: { ...options.metadata, filename: file.name, filetype: file.type },
      fingerprint: async () => fp,
      onProgress(bytesUploaded, bytesTotal) {
        if (!signal.aborted && isCurrent(controller)) {
          const percent = bytesTotal > 0 ? Math.floor((100 * bytesUploaded) / bytesTotal) : 0
          emit({ status: { name: file.name, step: 'uploading', percent } })
        }
      },
      onBeforeRequest(request) {
        if (request.getMethod().toUpperCase() !== 'DELETE' || !terminatedUploads.has(upload)) {
          signal.throwIfAborted()
        }
        const url = tusPath(base, request.getURL(), endpointRaw, true)
        const csrf = csrfOperation(url.href, request.getMethod())
        for (const [k, v] of Object.entries(csrf.headers)) request.setHeader(k, v)
        if (options.headers) {
          for (const [k, v] of Object.entries(options.headers)) request.setHeader(k, v)
        }
        request.setHeader('X-Flint-Upload-Fingerprint', digest)
      },
      onShouldRetry(err) {
        const code = err.originalResponse?.getStatus()
        return !signal.aborted && (!code || code === 409 || code === 423 || code === 429 || code >= 500)
      },
    })
    if (isCurrent(controller)) activeUpload = upload
    if (previousUpload) upload.resumeFromPreviousUpload(previousUpload)

    await new Promise<void>((resolve, reject) => {
      function onAbort() {
        if (!terminatedUploads.has(upload)) {
          void upload.abort().catch(() => {})
        }
        reject(signal.reason)
      }
      if (signal.aborted) {
        onAbort()
        return
      }
      upload.options.onSuccess = () => {
        signal.removeEventListener('abort', onAbort)
        resolve()
      }
      upload.options.onError = err => {
        signal.removeEventListener('abort', onAbort)
        reject(err)
      }
      signal.addEventListener('abort', onAbort, { once: true })
      upload.start()
    })

    if (activeUpload === upload) activeUpload = null
    if (!upload.url) throw new Error('Missing upload location.')
    const stored = await urlStorage.findUploadsByFingerprint(fp).catch(() => [])
    await Promise.all(stored.filter(item => item.uploadUrl === upload.url)
      .map(item => urlStorage.removeUpload(item.urlStorageKey).catch(() => {})))
    if (isCurrent(controller)) {
      emit({ status: { name: file.name, step: 'ready', percent: 100 } })
    }
    return upload.url
  }

  async function start(file: File, runOptions?: { processing?: boolean }): Promise<string | null> {
    const previousAbort = activeAbort
    const resumingSameFile = state.paused && currentFile === file
    runGeneration++
    stopMediaWatch('Superseded')
    const controller = new AbortController()
    activeAbort = controller
    activeUpload = null
    if (!resumingSameFile) lastFingerprint = null
    currentFile = file
    currentProcessing = Boolean(runOptions?.processing)
    pauseRequested = false
    if (previousAbort) {
      previousAbort.abort(new DOMException('Superseded', 'AbortError'))
    }
    emit({
      uploading: true,
      paused: false,
      error: null,
      receipt: null,
      status: { name: file.name, step: 'uploading', percent: resumingSameFile && state.status ? state.status.percent : 0 },
    })

    try {
      let receipt: string
      if (options.client?.statusUrl) {
        const result = await uploadTusWithStatus(
          file,
          options.target || options.client.endpoint,
          options.client,
          controller.signal,
          nextStatus => {
            if (isCurrent(controller)) emit({ status: nextStatus })
          },
          currentProcessing,
        )
        if (!isCurrent(controller)) return null
        receipt = result.receipt
        emit({ status: { name: file.name, step: 'ready', percent: 100, receipt }, receipt, uploading: false, paused: false })
        const watchController = new AbortController()
        mediaWatchAbort = watchController
        void watchMediaProcessing(options.client, watchController.signal, processing => {
          if (mediaWatchAbort !== watchController || watchController.signal.aborted) return
          emit({ status: state.status ? { ...state.status, processing } : { name: file.name, step: 'ready', percent: 100, receipt, processing } })
        }, receipt).finally(() => {
          if (mediaWatchAbort === watchController) mediaWatchAbort = null
        })
      } else {
        receipt = await runCustomEndpoint(file, controller)
        if (!isCurrent(controller)) return null
        emit({ receipt, uploading: false, paused: false })
      }
      options.onComplete?.(receipt)
      return receipt
    } catch (err) {
      if (!isCurrent(controller)) return null
      if (pauseRequested) {
        emit({ uploading: false, paused: true, error: null })
        return null
      }
      if (controller.signal.aborted) {
        emit({ uploading: false, paused: false })
        return null
      }
      const error = err instanceof Error ? err : new Error('Upload failed.')
      emit({
        uploading: false,
        paused: false,
        error: error.message,
        status: state.status ? { ...state.status, step: 'failed' } : { name: file.name, step: 'failed', percent: 0 },
      })
      options.onError?.(error)
      return null
    } finally {
      if (activeAbort === controller) {
        activeAbort = null
        activeUpload = null
      }
    }
  }

  function pause() {
    if (!activeAbort || !state.uploading) return
    pauseRequested = true
    activeAbort.abort(new DOMException('Paused', 'AbortError'))
    emit({ uploading: false, paused: true })
  }

  async function resume(): Promise<string | null> {
    if (!currentFile || !state.paused) return null
    return start(currentFile, { processing: currentProcessing })
  }

  async function cancel() {
    const cancelGen = ++runGeneration
    const uploadToAbort = activeUpload
    const abortToCancel = activeAbort
    const fingerprintToClear = lastFingerprint
    const uploadUrlToClear = uploadToAbort?.url ?? null

    // Detach active references and clear UI state synchronously before any await
    // so a newer upload started while abort(true) is in flight can never be
    // aborted or overwritten when this cancellation finishes.
    pauseRequested = false
    activeUpload = null
    activeAbort = null
    lastFingerprint = null
    currentFile = null
    stopMediaWatch('Cancelled')
    emit({ status: null, uploading: false, paused: false, error: null, receipt: null })

    let terminatePromise: Promise<void> | null = null
    if (uploadToAbort) {
      terminatedUploads.add(uploadToAbort)
      terminatePromise = uploadToAbort.abort(true).catch(() => {})
    }
    if (abortToCancel) {
      abortToCancel.abort(new DOMException('Cancelled', 'AbortError'))
    }
    if (terminatePromise) {
      await terminatePromise
    }
    if (fingerprintToClear) {
      const targetUrl = uploadUrlToClear ?? uploadToAbort?.url ?? null
      const urlStorage = defaultOptions.urlStorage
      const stored = await urlStorage.findUploadsByFingerprint(fingerprintToClear).catch(() => [])
      const superseded = runGeneration !== cancelGen
      const liveUrl = currentUploadUrl()
      const liveFingerprint = currentFingerprint()
      const toRemove = stored.filter(item => {
        if (liveUrl && item.uploadUrl === liveUrl) return false
        if (superseded && liveFingerprint === fingerprintToClear) {
          return targetUrl !== null && item.uploadUrl === targetUrl
        }
        if (superseded && targetUrl !== null) {
          return item.uploadUrl === targetUrl
        }
        return true
      })
      await Promise.all(toRemove.map(item => urlStorage.removeUpload(item.urlStorageKey).catch(() => {})))
    }
  }

  function reset() {
    runGeneration++
    pauseRequested = false
    activeUpload = null
    lastFingerprint = null
    stopMediaWatch('Reset')
    if (activeAbort) {
      activeAbort.abort(new DOMException('Reset', 'AbortError'))
      activeAbort = null
    }
    currentFile = null
    emit({ status: null, uploading: false, paused: false, error: null, receipt: null })
  }

  function dispose() {
    runGeneration++
    pauseRequested = false
    activeUpload = null
    lastFingerprint = null
    stopMediaWatch('Disposed')
    if (activeAbort) {
      activeAbort.abort(new DOMException('Disposed', 'AbortError'))
      activeAbort = null
    }
    listeners.clear()
  }

  return {
    getState: () => state,
    subscribe(listener) {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    start,
    pause,
    resume,
    cancel,
    reset,
    dispose,
  }
}
