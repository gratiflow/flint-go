import { defaultOptions, type PreviousUpload, type UrlStorage } from 'tus-js-client'
import { uploadContext, uploadHash } from './uploadLogin.ts'

export type TusOwner = ReturnType<typeof tusOwner>
export type TusCandidate = { fingerprint: string, upload: PreviousUpload }

// One lifetime per selected file, including its pauses and post-transfer reads.
// Only this run can resume in memory when the browser refuses storage.
export function tusOwner(readOwner: () => string | undefined = () => undefined, persist = true) {
  const browser = globalThis.window
  const initial = uploadContext()
  const owner = readOwner()
  const lifetime = new AbortController()
  const { signal } = lifetime
  const mount = encodeURIComponent(initial.mount)
  const marker = 'flint:tus-session:' + mount
  const prefix = 'flint-tus:' + mount + ':'
  let confirmedUrl: string | undefined
  let completed = false
  let identity: string | undefined
  let session: string | undefined
  let login: string | undefined
  let prior: string | null | undefined
  try { prior = browser.localStorage.getItem(marker) } catch { /* Memory only. */ }
  let observed = !!prior
  let memory: (TusCandidate & { saved?: boolean }) | undefined

  function replacedBy(value: string | null) {
    if (login) return value !== login
    // A first transfer in the same login can promote the document marker to
    // an owner-specific one without invalidating in-memory work.
    if (!session) return false
    if (!value) return observed
    observed = true
    return !value.startsWith(session + ':')
  }

  function current() {
    if (signal.aborted) return false
    const next = uploadContext()
    const switched = next.binding !== initial.binding || next.credential !== initial.credential
    const changed = switched || owner !== readOwner()
    let replaced = false
    try {
      if (session) {
        replaced = replacedBy(browser.localStorage.getItem(marker))
        if (login && !replaced && switched && next.mount === initial.mount) browser.localStorage.removeItem(marker)
      }
    } catch { /* A blocked browser store cannot supply another login's URLs. */ }
    if (changed || replaced || next.mount !== initial.mount || next.stored !== initial.stored ||
        (next.stored != null && next.stored !== next.binding)) {
      lifetime.abort()
      if (identity && (changed || replaced) && next.mount === initial.mount) {
        clear(switched ? identity.split(':')[0]! : identity)
      }
    }
    return !signal.aborted
  }

  function clear(previous: string) {
    try {
      const storage = browser.localStorage
      const start = 'tus::' + prefix + previous + ':'
      for (let i = storage.length - 1; i >= 0; i--) {
        const key = storage.key(i)
        if (key?.startsWith(start)) storage.removeItem(key)
      }
    } catch { /* A revoked identity is never eligible for lookup. */ }
  }

  function check() {
    current()
    signal.throwIfAborted()
  }

  function storageChanged(event: StorageEvent) {
    if (event.key === marker && event.newValue !== session + ':' && replacedBy(event.newValue)) lifetime.abort()
    if (!event.key || event.key === marker || event.key === 'flint:history-session:' + initial.mount) current()
  }
  browser?.addEventListener?.('storage', storageChanged)
  browser?.addEventListener?.('flint:history-change', current)
  browser?.addEventListener?.('pagehide', dispose)
  function dispose() {
    browser?.removeEventListener?.('storage', storageChanged)
    browser?.removeEventListener?.('flint:history-change', current)
    browser?.removeEventListener?.('pagehide', dispose)
    lifetime.abort()
  }

  async function prepare() {
    check()
    const { binding, credential, stored } = initial
    if (!mount || !credential?.trim() || !globalThis.crypto?.subtle) return
    // An initially blocked store can become readable during a paused upload.
    // Its login still owns this run even when the URL is only held in memory.
    session = await uploadHash((binding ? 'panel:' : 'host:') + credential)
    if (!persist || prior === undefined ||
        (binding !== undefined && stored !== binding) || (!binding && !owner) ||
        (owner !== undefined && (!owner || owner.trim() !== owner))) {
      check()
      return
    }
    const scoped = session + ':' + (owner ? await uploadHash(JSON.stringify([mount, session, owner])) : '-')
    // Independent login already includes the actor. A custom draft's extra
    // scope must not displace a built-in field sharing the same login.
    const next = binding ? session + ':-' : scoped
    check()
    try {
      const storage = browser.localStorage
      const previous = storage.getItem(marker)
      if (previous !== next) {
        // A stale tab must never reclaim a different login's marker. Only
        // the new server document (session-history.js) rotates login IDs.
        if ((previous && !previous.startsWith(session + ':')) || (previous !== prior && previous !== session + ':')) {
          lifetime.abort()
          return
        }
        // Standalone SDKs can precede the first session-history.js document.
        // Reserve its fixed-width ordering slot before persisting a login.
        const order = marker + ':order'
        if (!storage.getItem(order)) storage.setItem(order, '0'.repeat(21))
        storage.setItem(marker, next)
        if (previous) clear(previous)
      }
      identity = scoped
      login = next
    } catch { /* This run can still pause and resume. */ }
  }

  let prepared: Promise<void> | undefined
  function ready() {
    return prepared ??= prepare()
  }
  async function fingerprint(parts: unknown[]) {
    await ready()
    const key = await uploadHash(JSON.stringify(parts))
    check()
    return prefix + (identity ?? 'memory') + ':' + key
  }

  const store = defaultOptions.urlStorage
  const storage: UrlStorage = {
    async findAllUploads() { return memory && current() ? [memory.upload] : [] },
    async findUploadsByFingerprint(key) {
      check()
      // Identical files can be created concurrently. A paused run owns its
      // confirmed URL, even if a sibling's POST was persisted first.
      if (memory?.fingerprint === key && !memory.saved) return [memory.upload]
      if (identity) {
        try {
          const uploads = await store.findUploadsByFingerprint(key)
          check()
          const candidates = uploads.filter(item => !item.parallelUploadUrls)
          if (confirmedUrl) {
            const own = candidates.filter(item => item.uploadUrl === confirmedUrl)
            if (own.length) return own
            // A replacement under our own key still needs HEAD verification.
            // If that key disappeared, do not adopt a sibling's upload.
            return candidates.filter(item => item.urlStorageKey === memory?.upload.urlStorageKey)
          }
          return candidates
        } catch { check() }
      }
      return memory?.fingerprint === key ? [memory.upload] : []
    },
    async addUpload(key, item) {
      if (!current()) return ''
      // Keep arbitrary application metadata (including credentials) out of
      // storage. tus-js-client needs only the validated URL and storage key.
      const upload = { ...item, metadata: {} }
      if (identity) {
        try {
          const saved = await store.addUpload(key, upload)
          if (saved) {
            if (!current()) await store.removeUpload(saved)
            else memory = { fingerprint: key, upload: { ...upload, urlStorageKey: saved }, saved: true }
            return saved
          }
        } catch { /* Storage can throw synchronously or reject a write. */ }
      }
      memory = { fingerprint: key, upload: { ...upload, urlStorageKey: key } }
      return key
    },
    async removeUpload(key) {
      if (memory?.upload.urlStorageKey === key) {
        const { saved } = memory
        memory = undefined
        if (!saved) return
      }
      if (identity && current()) {
        try { await store.removeUpload(key) } catch { /* Best effort. */ }
      }
    },
  }
  // The server accepted this transfer. Deleting its resume record can
  // yield, but a pause must never turn that cleanup into a second POST.
  async function complete(keys: string[], url: string, transfer: AbortSignal) {
    check()
    transfer.throwIfAborted()
    completed = true
    for (const key of keys) {
      const stored = await storage.findUploadsByFingerprint(key).catch(() => [])
      await Promise.all(stored.filter(item => item.uploadUrl === url)
        .map(item => storage.removeUpload(item.urlStorageKey).catch(() => {})))
    }
    check()
    transfer.throwIfAborted()
  }
  return {
    storage, signal, ready, fingerprint, current, check, dispose, complete,
    get completed() { return completed },
    confirm(url: string, previous?: TusCandidate) {
      confirmedUrl = url
      // tus-js-client skips addUpload after resuming an existing key. Keep
      // the verified candidate for a later pause if storage becomes blocked.
      if (previous && previous.upload !== memory?.upload) memory = { ...previous, saved: true }
    },
    get confirmedUrl() { return confirmedUrl },
  }
}
