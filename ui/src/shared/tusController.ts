import { defaultOptions, type Upload } from 'tus-js-client'
import type { TusClient } from './contracts.ts'
import { csrfOperation } from './csrf.ts'
import { tusPath, tusSessionUploads, uploadFingerprint, uploadTusWithStatus, watchMediaProcessing, type UploadStatus } from './tusUpload.ts'

export interface TusUploadSession {
  readonly kind: 'created' | 'resumed'
  readonly uploadUrl: string
  readonly target: string
}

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
  /** Reports each confirmed URL once per start or resume. Uploads do not wait for this handler. */
  onSession?: (session: TusUploadSession) => void | Promise<void>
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

// URL storage is shared by every controller. A DELETE may still be pending
// when another controller looks up the same file, even after unmount.
const terminatingUploads = new Set<Upload>()

type UploadRun = { file: File, processing: boolean, options: UseTusUploadOptions, base?: URL, confirmedUrl?: string }

// A component may switch drafts while a file is being hashed or paused.
function snapshotOptions(source: UseTusUploadOptions): UseTusUploadOptions {
  const { endpoint, target, chunkSize, resumable, headers, metadata, client } = source
  const live = client?.live
  return {
    endpoint, target, chunkSize, resumable,
    headers: headers && { ...headers },
    metadata: metadata && { ...metadata },
    client: client && {
      endpoint: client.endpoint, statusUrl: client.statusUrl, chunkSize: client.chunkSize,
      metadata: client.metadata && { ...client.metadata },
      processingRequired: client.processingRequired,
      processingMetadata: client.processingMetadata && { ...client.processingMetadata },
      processingResumeMetadata: client.processingResumeMetadata && { ...client.processingResumeMetadata },
      live: live && { key: live.key, channel: live.channel, authUrl: live.authUrl, clientUrl: live.clientUrl },
    },
    onSession: source.onSession?.bind(source),
    onComplete: source.onComplete?.bind(source),
    onError: source.onError?.bind(source),
  }
}

export function createTusUploadController(source: UseTusUploadOptions | (() => UseTusUploadOptions)): TusUploadController {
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
  let currentRun: UploadRun | null = null
  let lastFingerprint: string | null = null
  let activeUpload: Upload | null = null
  let pauseRequested = false

  function emit(patch: Partial<TusUploadState>) {
    state = { ...state, ...patch }
    for (const listener of listeners) listener()
  }

  function isCurrent(controller: AbortController) {
    return activeAbort === controller
  }

  function stopMediaWatch(reason: string) {
    if (!mediaWatchAbort) return
    const current = mediaWatchAbort
    mediaWatchAbort = null
    current.abort(new DOMException(reason, 'AbortError'))
  }

  async function runCustomEndpoint(run: UploadRun, controller: AbortController, base: URL): Promise<string> {
    const { file, options } = run
    const { signal } = controller
    const endpointRaw = options.endpoint ?? options.client?.endpoint
    if (!endpointRaw) throw new Error('TUS upload requires an endpoint or client configuration.')
    const endpoint = tusPath(base, endpointRaw, endpointRaw, true)
    const target = options.target || endpoint.pathname
    const digest = await uploadFingerprint(file, signal)
    signal.throwIfAborted()
    const fp = JSON.stringify(['flint-tus-custom-v1', target, endpoint.href, file.name, file.size, digest])
    if (isCurrent(controller)) lastFingerprint = fp

    const urlStorage = defaultOptions.urlStorage
    let previousUpload: Awaited<ReturnType<typeof urlStorage.findUploadsByFingerprint>>[number] | undefined
    if (options.resumable !== false) {
      // A lookup may return a snapshot taken before DELETE completed.
      const pending = new Set(terminatingUploads)
      const stored = await urlStorage.findUploadsByFingerprint(fp).catch(() => [])
      signal.throwIfAborted()
      for (const other of terminatingUploads) pending.add(other)
      previousUpload = stored.find(item => {
        if (!item.uploadUrl) return false
        try {
          const url = tusPath(base, item.uploadUrl, endpointRaw).href
          for (const other of pending) {
            if (other.url && new URL(other.url, base).href === url) return false
          }
          return true
        } catch { return false }
      })
    }

    const createUpload = tusSessionUploads(file, base, endpoint, target, signal, options.onSession)
    const upload = createUpload({
      chunkSize: options.chunkSize ?? options.client?.chunkSize,
      retryDelays: defaultRetryDelays,
      metadata: { ...options.metadata, filename: file.name, filetype: file.type },
      fingerprint: async () => fp,
      onUploadUrlAvailable() {
        run.confirmedUrl = upload.url ?? undefined
      },
      onProgress(bytesUploaded, bytesTotal) {
        if (!signal.aborted && isCurrent(controller)) {
          const percent = bytesTotal > 0 ? Math.floor((100 * bytesUploaded) / bytesTotal) : 0
          emit({ status: { name: file.name, step: 'uploading', percent } })
        }
      },
      onBeforeRequest(request) {
        if (request.getMethod().toUpperCase() !== 'DELETE' || !terminatingUploads.has(upload)) {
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
        if (!terminatingUploads.has(upload)) {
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

  function start(file: File, runOptions?: { processing?: boolean }): Promise<string | null> {
    const options = snapshotOptions(typeof source === 'function' ? source() : source)
    return run({ file, processing: Boolean(runOptions?.processing), options })
  }

  async function run(request: UploadRun): Promise<string | null> {
    const { file, options, processing } = request
    const previousAbort = activeAbort
    // Only resume() carries the previous session across the fingerprint lookup.
    // A new start can use the same File for a different draft or endpoint.
    const resuming = request === currentRun
    stopMediaWatch('Superseded')
    const controller = new AbortController()
    activeAbort = controller
    if (!resuming) {
      activeUpload = null
      lastFingerprint = null
    }
    currentRun = request
    pauseRequested = false
    if (previousAbort) {
      previousAbort.abort(new DOMException('Superseded', 'AbortError'))
    }
    emit({
      uploading: true,
      paused: false,
      error: null,
      receipt: null,
      status: { name: file.name, step: 'uploading', percent: resuming && state.status ? state.status.percent : 0 },
    })

    try {
      // A relative endpoint must not move to a new draft's route after a pause.
      const base = request.base ??= new URL(window.location.href)
      let receipt: string
      if (options.client?.statusUrl) {
        const client = {
          ...options.client,
          endpoint: new URL(options.client.endpoint, base).href,
          statusUrl: new URL(options.client.statusUrl, base).href,
        }
        const result = await uploadTusWithStatus(
          file,
          options.target || options.client.endpoint,
          client,
          controller.signal,
          nextStatus => {
            if (isCurrent(controller)) emit({ status: nextStatus })
          },
          processing,
          options.onSession,
        )
        if (!isCurrent(controller)) return null
        receipt = result.receipt
        emit({ status: { name: file.name, step: 'ready', percent: 100, receipt }, receipt, uploading: false, paused: false })
        const watchController = new AbortController()
        mediaWatchAbort = watchController
        void watchMediaProcessing(client, watchController.signal, processing => {
          if (mediaWatchAbort !== watchController || watchController.signal.aborted) return
          emit({ status: state.status ? { ...state.status, processing } : { name: file.name, step: 'ready', percent: 100, receipt, processing } })
        }, receipt).finally(() => {
          if (mediaWatchAbort === watchController) mediaWatchAbort = null
        })
      } else {
        receipt = await runCustomEndpoint(request, controller, base)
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
      if (activeAbort === controller) activeAbort = null
    }
  }

  function pause() {
    if (!activeAbort || !state.uploading) return
    pauseRequested = true
    activeAbort.abort(new DOMException('Paused', 'AbortError'))
    emit({ uploading: false, paused: true })
  }

  async function resume(): Promise<string | null> {
    if (!currentRun || !state.paused) return null
    return run(currentRun)
  }

  async function cancel() {
    // resumeFromPreviousUpload sets url before HEAD. Only a verified session
    // from this start (including an explicit pause/resume) can be terminated.
    const uploadToAbort = activeUpload?.url && activeUpload.url === currentRun?.confirmedUrl ? activeUpload : null
    const targetUrl = uploadToAbort?.url
    const abortToCancel = activeAbort
    const fingerprintToClear = lastFingerprint
    if (uploadToAbort) terminatingUploads.add(uploadToAbort)

    // Detach active references and clear UI state synchronously before any await
    // so a newer upload started while abort(true) is in flight can never be
    // aborted or overwritten when this cancellation finishes.
    pauseRequested = false
    activeUpload = null
    activeAbort = null
    lastFingerprint = null
    currentRun = null
    stopMediaWatch('Cancelled')
    try {
      const termination = uploadToAbort?.abort(true).catch(() => {})
      abortToCancel?.abort(new DOMException('Cancelled', 'AbortError'))
      emit({ status: null, uploading: false, paused: false, error: null, receipt: null })
      await termination
      // The fingerprint can have multiple entries. Only remove this upload.
      if (!fingerprintToClear || !targetUrl) return
      const urlStorage = defaultOptions.urlStorage
      const stored = await urlStorage.findUploadsByFingerprint(fingerprintToClear).catch(() => [])
      await Promise.all(stored.filter(item => item.uploadUrl === targetUrl)
        .map(item => urlStorage.removeUpload(item.urlStorageKey).catch(() => {})))
    } finally {
      if (uploadToAbort) terminatingUploads.delete(uploadToAbort)
    }
  }

  function reset() {
    pauseRequested = false
    activeUpload = null
    lastFingerprint = null
    stopMediaWatch('Reset')
    if (activeAbort) {
      activeAbort.abort(new DOMException('Reset', 'AbortError'))
      activeAbort = null
    }
    currentRun = null
    emit({ status: null, uploading: false, paused: false, error: null, receipt: null })
  }

  function dispose() {
    pauseRequested = false
    currentRun = null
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
