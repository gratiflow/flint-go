import { fetchCommand } from './panelFetch.ts'
import { defaultOptions, DetailedError, Upload } from 'tus-js-client'
import type { TusClient } from './contracts.ts'
import type { TusUploadSession, UseTusUploadOptions } from './tusController.ts'
import { csrfOperation } from './csrf.ts'
import { panelURL } from './panelPath.ts'
import { receiptWake } from './tusWake.ts'
import { watchUploadHints, type UploadUpdates } from './tusRealtime.ts'
import { tusOwner, type TusCandidate, type TusOwner } from './tusStorage.ts'

export type UploadStep = 'uploading' | 'finalizing' | 'ready' | 'failed'
export type MediaProcessingStatus = { state: 'pending' | 'ready' | 'failed', copyUrl?: string, retryable?: boolean, updates?: UploadUpdates }
export type UploadStatus = { name: string, step: UploadStep, percent: number, receipt?: string, processing?: MediaProcessingStatus, updates?: UploadUpdates }

const waits = [0, 500, 1_000, 2_000, 3_000, 4_000]
const statusDelays = [1_000, 1_000, 1_000, 1_000, 2_000, 4_000, 8_000, 10_000]
const prefixHeader = 'X-Flint-Upload-Prefix'

// Only Flint's own messages can leave the transfer. DetailedError includes the
// private URL, response body and request headers, even for validation failures.
export class UploadFailure extends Error {
  static from(error: unknown) {
    const cause = error instanceof DetailedError ? error.causingError : error
    return new UploadFailure(cause instanceof UploadFailure ? cause.message : 'Upload failed.')
  }
}

// Hash every byte without allocating a second copy of a video. Block boundaries
// are fixed and independent of TUS chunk size, which may vary by deployment.
export async function uploadFingerprint(file: Blob, signal: AbortSignal) {
  const crypto = globalThis.crypto?.subtle
  if (!crypto) throw new UploadFailure('Resumable uploads require a secure browser context.')
  const blockSize = 1 << 20
  const blockHashes = new Uint8Array(32 * Math.ceil(file.size / blockSize))
  for (let offset = 0; offset < file.size; offset += blockSize) {
    signal.throwIfAborted()
    const bytes = await file.slice(offset, offset + blockSize).arrayBuffer()
    blockHashes.set(new Uint8Array(await crypto.digest('SHA-256', bytes)), 32 * offset / blockSize)
  }
  signal.throwIfAborted()
  const digest = new Uint8Array(await crypto.digest('SHA-256', blockHashes))
  return Array.from(digest, byte => byte.toString(16).padStart(2, '0')).join('')
}

export function tusPath(base: URL, value: string, collection: string, allowCollection = false) {
  const endpoint = new URL(collection, base)
  const target = new URL(value, base)
  const path = endpoint.pathname.replace(/\/$/, '')
  const isCollection = target.pathname === path || target.pathname === path + '/'
  if (endpoint.origin !== base.origin || target.origin !== base.origin ||
      target.username || target.password || target.search || target.hash ||
      (isCollection ? !allowCollection : !target.pathname.startsWith(path + '/'))) {
    throw new UploadFailure('Invalid upload URL.')
  }
  return target
}

// tus-js-client accepts a numeric prefix and considers offset == length a
// completed upload. Both headers must describe the selected file first.
function validUploadPosition(file: Blob, offset?: string, length?: string) {
  const bytes = Number(offset)
  return offset !== undefined && /^\d+$/.test(offset) && Number.isSafeInteger(bytes) &&
    bytes <= file.size && length === String(file.size)
}

function retryable(status?: number) {
  return !status || status === 409 || status === 423 || status === 429 || status >= 500
}

// All fallback candidates and transport retries for one start share this set.
// The URL is available only after tus-js-client has accepted the POST or HEAD.
export function tusSessionUploads(
  file: File, base: URL, endpoint: URL, target: string, signal: AbortSignal, onSession: UseTusUploadOptions['onSession'], owner: TusOwner,
) {
  const reported = new Set<string>()
  return (options: Upload['options'], previous?: TusCandidate) => {
    const chunkSize = options.chunkSize ?? defaultOptions.chunkSize ?? Infinity
    if (chunkSize !== Infinity && (!Number.isSafeInteger(chunkSize) || chunkSize <= 0)) {
      throw new UploadFailure('Invalid upload chunk size.')
    }
    let offset = 0
    let kind: TusUploadSession['kind'] | undefined
    function rejectSession(message: string): never {
      // Never retry or terminate an untrusted Location or a different file.
      upload.url = null
      upload.options.retryDelays = null
      throw new UploadFailure(message)
    }
    const upload = new Upload(file, {
      ...options,
      urlStorage: owner.storage,
      endpoint: endpoint.href,
      chunkSize,
      retryDelays: waits,
      onShouldRetry(error, attempt, config) {
        return owner.current() && !signal.aborted && retryable(error.originalResponse?.getStatus()) &&
          (options.onShouldRetry?.(error, attempt, config) ?? true)
      },
      onBeforeRequest(request) {
        owner.check()
        return options.onBeforeRequest?.(request)
      },
      onProgress(bytes, total) {
        if (owner.current() && !signal.aborted) options.onProgress?.(bytes, total)
      },
      async onAfterResponse(request, response) {
        owner.check()
        const method = request.getMethod()
        if (method === 'DELETE') return
        // A late HEAD must not evict a stored candidate after pause or cancel.
        signal.throwIfAborted()
        // Let legacy prefix checks and expired candidates select a fallback first.
        await options.onAfterResponse?.(request, response)
        owner.check()
        signal.throwIfAborted()
        const status = response.getStatus()
        if (status < 200 || status >= 300) {
          // tus-js-client can replace a saved upload on a failed HEAD. Only
          // a missing or expired session may fall back to a new POST.
          if (method !== 'HEAD' || status === 404 || status === 410) return
          if (!retryable(status)) rejectSession('Could not resume the upload.')
          throw new UploadFailure('Could not resume the upload.')
        }
        if (method === 'POST') {
          offset = 0
          kind = 'created'
        } else if (method === 'HEAD') {
          const position = response.getHeader('Upload-Offset')
          if (!validUploadPosition(file, position, response.getHeader('Upload-Length'))) {
            rejectSession('Invalid upload position.')
          }
          offset = Number(position)
          kind = 'resumed'
        } else if (method === 'PATCH') {
          // A successful chunk acknowledges exactly the bytes sent from the
          // last confirmed position. A short final chunk ends at file.size.
          const next = Math.min(file.size, offset + chunkSize)
          if (status !== 204 || next <= offset || request.getHeader('Upload-Offset') !== String(offset) ||
              response.getHeader('Upload-Offset') !== String(next)) {
            // Stop automatic retries. The confirmed URL remains available for cancellation.
            upload.options.retryDelays = null
            throw new UploadFailure('Invalid upload position.')
          }
          offset = next
        }
      },
      onUploadUrlAvailable() {
        owner.check()
        let uploadUrl: string
        try {
          if (!upload.url) throw new Error('Missing upload location.')
          uploadUrl = tusPath(base, upload.url, endpoint.href).href
        } catch {
          rejectSession('Invalid upload URL.')
        }
        signal.throwIfAborted()
        if (!kind) return
        owner.confirm(uploadUrl, kind === 'resumed' && previous?.upload.uploadUrl === upload.url ? previous : undefined)
        if (!onSession || reported.has(uploadUrl)) return
        reported.add(uploadUrl)
        const failed = () => console.error('Flint upload session handler failed.')
        try {
          void Promise.resolve(onSession({ kind, uploadUrl, target }, AbortSignal.any([signal, owner.signal]))).catch(failed)
        } catch { failed() }
      },
    })
    if (previous) upload.resumeFromPreviousUpload(previous.upload)
    return upload
  }
}

function wait(signal: AbortSignal, ms: number) {
  return new Promise<void>((resolve, reject) => {
    signal.throwIfAborted()
    const timer = setTimeout(() => { signal.removeEventListener('abort', abort); resolve() }, ms)
    function abort() { clearTimeout(timer); reject(signal.reason) }
    signal.addEventListener('abort', abort, { once: true })
  })
}

export async function waitForTusReceipt(
  status: () => Promise<Response>, signal: AbortSignal, pause = wait,
) {
  let delayIndex = 0
  for (;;) {
    signal.throwIfAborted()
    const response = await status()
    signal.throwIfAborted()
    if (response.status === 200) {
      const payload = await response.json() as { ready?: boolean }
      signal.throwIfAborted()
      if (payload.ready === true) return payload
    }
    if (response.status !== 202) throw new UploadFailure('The upload is not available.')
    await pause(signal, statusDelays[delayIndex]!)
    delayIndex = Math.min(delayIndex + 1, statusDelays.length - 1)
  }
}

async function post(url: string, signal: AbortSignal, body?: unknown, fingerprint?: string) {
  const headers: Record<string, string> = { Accept: 'application/json', 'Tus-Resumable': '1.0.0' }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  if (fingerprint) headers['X-Flint-Upload-Fingerprint'] = fingerprint
  return fetchCommand(url, {
    method: 'POST', retryOnCsrf: true, headers, body: body === undefined ? undefined : JSON.stringify(body), signal,
  })
}

function receiptID(value: unknown) {
  const receipt = typeof value === 'number' && Number.isSafeInteger(value) && value > 0 ? String(value) : value
  if (typeof receipt !== 'string' || !/^[A-Za-z0-9_-]{1,128}$/.test(receipt)) throw new UploadFailure('Invalid upload receipt.')
  return receipt
}

function processingIdentity(options?: Record<string, string>) {
  return options ? Object.entries(options).sort(([a], [b]) => a.localeCompare(b)) : undefined
}

export function tusUploadChoice(config: TusClient, processing: boolean) {
  const options = processing || config.processingRequired ? config.processingMetadata : undefined
  return {
    metadata: { ...config.metadata, ...options },
    // Compression and original-only uploads have distinct resumable sessions.
    identity: processingIdentity(options),
  }
}

export async function matchesUploadPrefix(file: Blob, offset: string | undefined, length: string | undefined, digest: string | undefined, signal: AbortSignal) {
  return validUploadPosition(file, offset, length) && !!digest &&
    await uploadFingerprint(file.slice(0, Number(offset)), signal) === digest
}

function sendTusChunks(client: Upload, signal: AbortSignal) {
  signal.throwIfAborted()
  return new Promise<void>((resolve, reject) => {
    function abort() { void client.abort().catch(() => {}); reject(signal.reason) }
    function done(err?: Error) {
      signal.removeEventListener('abort', abort)
      if (err) reject(err)
      else resolve()
    }
    client.options.onSuccess = () => done()
    client.options.onError = done
    signal.addEventListener('abort', abort, { once: true })
    client.start()
  })
}

export async function uploadTus(...args: Parameters<typeof uploadTusWithStatus>) {
  return (await uploadTusWithStatus(...args)).receipt
}

// A gallery returns its signed staging receipt in the same authorized status
// response. A regular file field only needs the transport receipt.
export async function uploadTusWithStatus(
  file: File, target: string, config: TusClient, signal: AbortSignal, show: (status: UploadStatus) => void, processing = false,
  onSession?: UseTusUploadOptions['onSession'], run?: TusOwner,
) {
  const owner = run ?? tusOwner()
  try {
    return await transferTus(file, target, config, AbortSignal.any([signal, owner.signal]), show, processing, onSession, owner)
  } catch (error) {
    signal.throwIfAborted()
    throw UploadFailure.from(error)
  } finally {
    if (!run) owner.dispose()
  }
}

async function transferTus(
  file: File, target: string, config: TusClient, signal: AbortSignal, show: (status: UploadStatus) => void, processing: boolean,
  onSession: UseTusUploadOptions['onSession'], owner: TusOwner,
) {
  signal.throwIfAborted()
  const base = new URL(window.location.href)
  const endpoint = tusPath(base, config.endpoint, config.endpoint, true)
  const statusURL = new URL(config.statusUrl, base)
  if (statusURL.origin !== base.origin || statusURL.username || statusURL.password) throw new UploadFailure('Invalid upload status URL.')
  const choice = tusUploadChoice(config, processing)
  const digest = await uploadFingerprint(file, signal)
  const identities = [choice.identity]
  if (choice.identity && config.processingResumeMetadata) {
    identities.push(processingIdentity(config.processingResumeMetadata))
  }
  // Changing policy must not force an already-admitted original to start over.
  if (config.processingRequired && choice.identity) identities.push(undefined)
  const keys = await Promise.all(identities.map(identity =>
    owner.fingerprint(['resource', target, endpoint.href, file.name, file.size, identity])))
  const fingerprints = keys.map(key => key + ':' + digest)
  // Only an already scoped legacy candidate can be checked with HEAD. A
  // prefix match proves bytes, never the owner of an old global fingerprint.
  const legacyFingerprints = keys.map(key => key + ':legacy-' + file.lastModified)
  const urlStorage = owner.storage
  async function findPrevious(keys: string[]) {
    const stored = await Promise.all(keys.map(key => urlStorage.findUploadsByFingerprint(key)))
    return stored.flatMap((uploads, index) => {
      const found = uploads.find(upload => {
        if (!upload.uploadUrl) return false
        try { tusPath(base, upload.uploadUrl, config.endpoint); return true } catch { return false }
      })
      return found ? [{ fingerprint: keys[index]!, upload: found }] : []
    })
  }
  const previous = await findPrevious(fingerprints)
  const [legacy] = previous.length ? [] : await findPrevious(legacyFingerprints)
  const legacyURL = legacy?.upload.uploadUrl ? tusPath(base, legacy.upload.uploadUrl, config.endpoint).href : undefined
  let tryNext = false
  const createUpload = tusSessionUploads(file, base, endpoint, target, signal, onSession, owner)
  const createClient = (candidate?: TusCandidate, hasNext = false) => createUpload({
    metadata: { ...choice.metadata, filename: file.name, filetype: file.type },
    chunkSize: config.chunkSize,
    fingerprint: async () => fingerprints[0]!,
    onProgress(bytes, total) {
      if (!signal.aborted) show({ name: file.name, step: 'uploading', percent: Math.floor(100 * bytes / total) })
    },
    onBeforeRequest(request) {
      signal.throwIfAborted()
      const url = tusPath(base, request.getURL(), config.endpoint, true)
      const credentials = csrfOperation(url.href, request.getMethod())
      for (const [key, value] of Object.entries(credentials.headers)) request.setHeader(key, value)
      request.setHeader('X-Flint-Upload-Fingerprint', digest)
      if (request.getMethod() === 'HEAD' && url.href === legacyURL) request.setHeader(prefixHeader, '1')
    },
    async onAfterResponse(request, response) {
      const status = response.getStatus()
      if (candidate && hasNext && request.getMethod() === 'HEAD' && (status === 404 || status === 410)) {
        // tus-js-client otherwise creates a fresh upload after this HEAD.
        // Try the other stored strategy before starting from byte zero.
        await urlStorage.removeUpload(candidate.upload.urlStorageKey).catch(() => {})
        tryNext = true
        throw new Error('The saved upload is no longer available.')
      }
      if (request.getHeader(prefixHeader) !== '1' || Math.floor(status / 100) !== 2) return
      // Check the offset in the HEAD used by tus-js-client before it sends
      // any PATCH. If another tab advances it, TUS rejects the stale offset.
      if (await matchesUploadPrefix(file, response.getHeader('Upload-Offset'), response.getHeader('Upload-Length'),
        response.getHeader(prefixHeader), signal)) return
      tryNext = true
      throw new Error('The selected file does not match the saved upload.')
    },
    onShouldRetry: () => !tryNext,
  }, candidate)

  async function send() {
    const candidates = previous.length ? previous : [legacy]
    for (const [index, candidate] of candidates.entries()) {
      const client = createClient(candidate, index < candidates.length - 1)
      try {
        await sendTusChunks(client, signal)
        return client
      } catch (err) {
        if (!tryNext) throw err
        tryNext = false
      }
    }
    const client = createClient()
    await sendTusChunks(client, signal)
    return client
  }

  const client = await send()
  owner.check()
  signal.throwIfAborted()
  if (!client.url) throw new UploadFailure('Missing upload location.')
  show({ name: file.name, step: 'finalizing', percent: 100 })
  owner.check()
  const completeURL = tusPath(base, client.url, config.endpoint).pathname.replace(/\/$/, '') + '/complete'
  const result = await post(completeURL, signal, undefined, digest)
  owner.check()
  if (!result.ok) throw new UploadFailure('The upload could not be finalized.')
  const data = await result.json() as { file?: { id?: unknown } }
  owner.check()
  signal.throwIfAborted()
  const receipt = receiptID(data.file?.id)
  const wake = receiptWake(wait)
  const live = config.live
  const stopWatching = live ? watchUploadHints(base, live, panelURL('/broadcasting/auth'), signal, wake.notify,
    updates => { if (owner.current()) show({ name: file.name, step: 'finalizing', percent: 100, updates }) }) : undefined
  try {
    const status = await waitForTusReceipt(() => {
      owner.check()
      return post(statusURL.href, signal, { receipt })
    }, signal, live ? wake.pause : wait)
    owner.check()
    for (const key of [...fingerprints, ...legacyFingerprints]) {
      await urlStorage.findUploadsByFingerprint(key).then(uploads => Promise.all(uploads.filter(upload => upload.uploadUrl === client.url)
        .map(upload => urlStorage.removeUpload(upload.urlStorageKey)))).catch(() => {})
    }
    owner.check()
    signal.throwIfAborted()
    return { receipt, status }
  } finally {
    stopWatching?.()
  }
}

// The socket carries only an invalidation hint. The authorized read supplies
// the status, and a quiet socket never disables polling.
export async function watchMediaProcessing(
  config: Pick<TusClient, 'statusUrl' | 'live'>,
  signal: AbortSignal, show: (status: MediaProcessingStatus) => void, receipt?: string, run?: TusOwner,
) {
  if (signal.aborted) return
  const base = new URL(window.location.href)
  const statusURL = new URL(config.statusUrl, base)
  if (statusURL.origin !== base.origin || statusURL.username || statusURL.password) return
  const owner = run ?? tusOwner(undefined, false)
  signal = AbortSignal.any([signal, owner.signal])
  try {
    await owner.ready()
    signal.throwIfAborted()
  } catch {
    if (!run) owner.dispose()
    return
  }
  const wake = receiptWake(wait)
  let updates: UploadUpdates | undefined
  let pending = false
  const stop = config.live ? watchUploadHints(base, config.live, panelURL('/broadcasting/auth'), signal, wake.notify,
    state => {
      updates = state
      if (pending && owner.current()) show({ state: 'pending', updates })
    }) : undefined
  try {
    let delay = 1000
    while (!signal.aborted && owner.current()) {
      const response = await post(statusURL.href, signal, receipt ? { receipt } : {}).catch(() => undefined)
      if (signal.aborted || !owner.current()) return
      if (!response || response.status === 429 || response.status >= 500) {
        await wake.pause(signal, delay)
        delay = Math.min(delay * 2, 10_000)
        continue
      }
      if (!response.ok) return
      const { processing, copyUrl, retryable } = await response.json() as { processing?: unknown, copyUrl?: unknown, retryable?: unknown }
      if (signal.aborted || !owner.current()) return
      if (processing !== 'pending' && processing !== 'ready' && processing !== 'failed') return
      const bundle: MediaProcessingStatus = { state: processing }
      if (!receipt && processing === 'failed' && retryable === true) bundle.retryable = true
      if (!receipt && processing === 'ready' && typeof copyUrl === 'string') {
        const copy = new URL(copyUrl, base)
        if (copy.origin === base.origin && !copy.username && !copy.password && !copy.hash &&
          copy.pathname === statusURL.pathname.replace(/\/(?:tus|processing)-status$/, '') && copy.search === '?variant=processed') {
          bundle.copyUrl = copy.pathname + copy.search
        }
      }
      pending = processing === 'pending'
      show(pending && updates ? { ...bundle, updates } : bundle)
      if (!pending) return
      await wake.pause(signal, delay)
      delay = Math.min(delay * 2, 10_000)
    }
  } catch {
    // Leaving the editor is normal. A failed status read never blocks Save.
  } finally {
    stop?.()
    if (pending && updates && !signal.aborted && owner.current()) show({ state: 'pending' })
    if (!run) owner.dispose()
  }
}
