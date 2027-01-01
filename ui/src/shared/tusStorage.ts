import { defaultOptions, type PreviousUpload, type UrlStorage } from 'tus-js-client'
import { panelBasePath } from './panelPath.ts'

function context() {
  const meta = (name: string) => typeof document === 'undefined' ? undefined :
    document.querySelector?.<HTMLMetaElement>(`meta[name="${name}"]`)?.content
  const base = meta('flint-base-path')
  const mount = base && base === panelBasePath() ? base.replace(/\/$/, '') + '/' : ''
  const binding = meta('flint-session-binding')
  // Host sessions have no independent history binding. An explicit account
  // scope is required as well as the login's rotating CSRF token.
  const credential = binding ?? meta('csrf-token')
  let stored: string | null | undefined
  try {
    if (binding && mount) stored = window.sessionStorage.getItem('flint:history-session:' + mount)
  } catch { /* A blocked tab store cannot prove a durable binding. */ }
  return { mount, binding, credential, stored }
}

async function hash(value: string) {
  const bytes = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(value))
  return Array.from(new Uint8Array(bytes), byte => byte.toString(16).padStart(2, '0')).join('')
}

export type TusOwner = ReturnType<typeof tusOwner>

// One lifetime per selected file, including its pauses and post-transfer reads.
// Only this run can resume in memory when the browser refuses storage.
export function tusOwner(readOwner: () => string | undefined = () => undefined, persist = true) {
  const browser = globalThis.window
  const initial = context()
  const owner = readOwner()
  const lifetime = new AbortController()
  const { signal } = lifetime
  const mount = encodeURIComponent(initial.mount)
  const marker = 'flint:tus-session:' + mount
  const prefix = 'flint-tus:' + mount + ':'
  let identity: string | undefined
  let session: string | undefined
  let login: string | undefined
  let prior: string | null | undefined
  try { prior = browser.localStorage.getItem(marker) } catch { /* Memory only. */ }
  let memory: { fingerprint: string, upload: PreviousUpload, saved?: boolean } | undefined

  function replacedBy(value: string | null) {
    if (login) return value !== login
    // A first transfer in the same login can promote the document marker to
    // an owner-specific one without invalidating in-memory work.
    return !!session && (value ? !value.startsWith(session + ':') : !!prior)
  }

  function current() {
    if (signal.aborted) return false
    const next = context()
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
    if (!mount || prior === undefined || !credential?.trim() || !globalThis.crypto?.subtle) return
    session = await hash((binding ? 'panel:' : 'host:') + credential)
    if (!persist ||
        (binding !== undefined && stored !== binding) || (!binding && !owner) ||
        (owner !== undefined && (!owner || owner.trim() !== owner))) {
      check()
      return
    }
    const scoped = session + ':' + (owner ? await hash(JSON.stringify([mount, session, owner])) : '-')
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
    const key = await hash(JSON.stringify(parts))
    check()
    return prefix + (identity ?? 'memory') + ':' + key
  }

  const store = defaultOptions.urlStorage
  const storage: UrlStorage = {
    async findAllUploads() { return memory && current() ? [memory.upload] : [] },
    async findUploadsByFingerprint(key) {
      check()
      if (identity) {
        try {
          const uploads = await store.findUploadsByFingerprint(key)
          check()
          if (uploads.length || memory?.saved) return uploads.filter(item => !item.parallelUploadUrls)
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
  return { storage, signal, ready, fingerprint, current, check, dispose }
}
