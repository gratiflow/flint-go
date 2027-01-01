import { panelBasePath } from './panelPath.ts'

export function uploadContext() {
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

export async function uploadHash(value: string) {
  const bytes = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(value))
  return Array.from(new Uint8Array(bytes), byte => byte.toString(16).padStart(2, '0')).join('')
}

// The editor keeps a file beyond the lifetime of the transfer, including
// pending receipts from the server. Observe the login without loading TUS.
export function watchUploadLogin(revoke: () => void) {
  const browser = globalThis.window
  const initial = uploadContext()
  const { mount, binding, credential } = initial
  if (!browser || !mount || !credential) return
  const key = 'flint:tus-session:' + encodeURIComponent(mount)
  const marker = () => {
    try { return browser.localStorage.getItem(key)?.split(':')[0] }
    catch { return undefined }
  }
  let observed = !!marker()
  let expected: string | undefined
  const lifetime = new AbortController()
  function stop() {
    lifetime.abort()
    browser.removeEventListener?.('storage', changed)
    browser.removeEventListener?.('flint:history-change', check)
  }
  function check() {
    if (lifetime.signal.aborted) return false
    const next = uploadContext()
    const value = marker()
    if (next.mount !== mount || next.credential !== credential || next.binding !== binding ||
        next.stored !== initial.stored || (next.stored != null && next.stored !== binding) ||
        (value ? expected && value !== expected : observed)) {
      stop()
      revoke()
      return false
    }
    observed ||= !!value
    return true
  }
  function changed(event: StorageEvent) {
    if (event.key === key || !event.key) check()
  }
  browser.addEventListener?.('storage', changed)
  browser.addEventListener?.('flint:history-change', check)
  // The document script may still be initializing the first marker, or a
  // stale document may mount an editor after the other tab has signed in.
  const ready = globalThis.crypto?.subtle && uploadHash((binding ? 'panel:' : 'host:') + credential).then(value => {
    expected = value
    check()
  }, () => {
    if (!lifetime.signal.aborted) {
      stop()
      revoke()
    }
  })
  return { check, ready, stop, signal: lifetime.signal }
}
