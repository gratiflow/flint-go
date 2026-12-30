import { csrfOperation } from './csrf.ts'
import { panelBasePath } from './panelPath.ts'

/** Standard Fetch body and response. The mount owns credentials, redirects and CSRF. */
export interface PanelFetchOptions extends Pick<RequestInit, 'method' | 'body' | 'headers' | 'signal' | 'cache'> {
  /** Retry once only after the panel confirms rejection before dispatch in the same session. */
  retryOnCsrf?: boolean
}

type Scope = 'panel' | 'host' | 'site'
type Rule = [Scope | '', string, string, string]
interface Manifest { independent: boolean, routes: Rule[] }

const manifests = new WeakMap<HTMLMetaElement, Manifest>()

function manifest() {
  const node = typeof document !== 'undefined' && document.head?.querySelector<HTMLMetaElement>('meta[name="flint-fetch"]')
  if (!node) return
  const cached = manifests.get(node)
  if (cached) return cached
  const policy: Manifest = JSON.parse(node.content)
  if (typeof policy.independent !== 'boolean' || !Array.isArray(policy.routes)) throw new TypeError('Invalid panel fetch policy')
  manifests.set(node, policy)
  return policy
}

function inside(path: string, base: string) {
  return base === '/' || path === base || path.startsWith(base + '/')
}

// The old JSON helper is intentionally restricted to URLs under the current panel.
export function panelTarget(input: string | URL, panelOnly = true) {
  const source = new URL(window.location.href)
  const raw = String(input)
  const target = new URL(raw, source)
  const base = panelBasePath()
  if (!raw || !inside(source.pathname, base) || (panelOnly && !inside(target.pathname, base)) ||
      source.origin !== target.origin || !['https:', 'http:'].includes(target.protocol) ||
      target.username || target.password || target.pathname.includes('//') ||
      /[\\\u0000-\u001f]/.test(raw) || /%(?:2f|5c|25|00)/i.test(target.pathname)) {
    throw new TypeError('Expected a URL inside the current Flint panel')
  }
  return target
}

function matches(pattern: string, path: string[]) {
  const segments = pattern.slice(1).split('/')
  for (let i = 0; i < segments.length; i++) {
    const part = segments[i]!
    if (part.startsWith('{') && part.endsWith('}')) {
      if (part.endsWith('...}')) return i < path.length || part === '{fallback...}'
      if (!path[i] && !part.endsWith('?}')) return false
    } else if (decodeURIComponent(part) !== path[i]) return false
  }
  return path.length <= segments.length
}

function matchesDomain(domain: string, host: string) {
  if (!domain) return true
  const labels = host.split('.')
  const parts = domain.toLowerCase().split('.')
  return parts.length === labels.length && parts.every((label, i) => label.startsWith('{') || label === labels[i])
}

// This projection never selects a handler or resolves precedence. Competing
// scopes fail closed. Laravel checks its actual match, including Where, again.
function scopeFor(policy: Manifest, target: URL, method: string) {
  const path = target.pathname.slice(1).split('/').map(decodeURIComponent)
  let result: Scope | undefined
  for (const [scope, methods, pattern, domain] of policy.routes) {
    if (methods && !methods.split(' ').includes(method)) continue
    if (!matchesDomain(domain, target.hostname) || !matches(pattern, path)) continue
    if (!scope || (result && result !== scope)) return null
    result = scope
  }
  return result
}

function siteToken() {
  const cookie = document.cookie?.split(/;\s*/).find(value => value.startsWith('XSRF-TOKEN='))
  return cookie && decodeURIComponent(cookie.slice('XSRF-TOKEN='.length))
}

// Snapshot mutable bodies only when the caller has opted into a repeat.
// Streams must not be cloned or read ahead.
function snapshot(body: BodyInit | null | undefined) {
  if (body instanceof URLSearchParams) return new URLSearchParams(body)
  if (body instanceof FormData) {
    const copy = new FormData()
    body.forEach((value, key) => copy.append(key, value))
    return copy
  }
  if (body instanceof ArrayBuffer) return body.slice(0)
  if (ArrayBuffer.isView(body)) return new Uint8Array(body.buffer, body.byteOffset, body.byteLength).slice()
  return body
}

/** Fetch an authorized panel or explicitly connected application URL without consuming the response. */
export async function panelFetch(input: string | URL, options: PanelFetchOptions = {}): Promise<Response> {
  const policy = manifest()
  if (!policy) throw new TypeError('panelFetch requires a Flint panel document')
  return transport(input, options, policy)
}

// Old server documents and standalone components do not carry a panel
// manifest. Never use that compatibility path after a policy refusal.
export async function fetchResource(input: string | URL, options: PanelFetchOptions = {}, redirect: 'manual' | 'error' = 'error'): Promise<Response> {
  const policy = manifest()
  if (!policy) return fetch(input, { ...options, credentials: 'same-origin', redirect })
  return transport(input, options, policy, redirect)
}

export async function fetchCommand(input: string | URL, options: PanelFetchOptions, legacyJSON = false): Promise<Response> {
  return transport(input, options, manifest(), 'error', legacyJSON)
}

async function transport(input: string | URL, options: PanelFetchOptions, policy?: Manifest,
  redirect: 'manual' | 'error' = 'error', legacyJSON = false) {
  const method = (options.method ?? 'GET').toUpperCase()
  const { signal, cache } = options
  signal?.throwIfAborted()
  const target = policy ? panelTarget(input, legacyJSON) : undefined
  const rule = policy && target ? scopeFor(policy, target, method) : 'panel'
  // RC.4 panelRequest accepts server URLs inside the mount, including
  // endpoints omitted from the visible route list. Preserve HTTP responses
  // without assuming an unknown URL owns an independent panel session.
  // A conflicting or explicitly denied rule (null) is never eligible.
  const legacy = legacyJSON && rule === undefined
  const scope = legacy ? 'host' : rule
  if (!scope || !/^[A-Z]+$/.test(method)) throw new TypeError('Route not enabled for panelFetch')
  const url = target?.href ?? String(input)
  const headers = new Headers(options.headers)
  for (const name of ['X-CSRF-Token', 'X-XSRF-Token', 'X-Flint-Session-Binding', 'X-Flint-Fetch', 'X-Flint-Fetch-Method']) headers.delete(name)
  if (policy && target) {
    if (method === 'POST' && (headers.has('X-HTTP-Method-Override') || target.searchParams.has('_method') ||
        ((options.body instanceof FormData || options.body instanceof URLSearchParams) && options.body.has('_method')))) {
      throw new TypeError('Use the HTTP method declared by the endpoint')
    }
    if (!legacy) {
      headers.set('X-Flint-Fetch', scope)
      headers.set('X-Flint-Fetch-Method', method)
    }
  }
  const unsafe = !['GET', 'HEAD', 'OPTIONS'].includes(method)
  const credentials = scope === 'host' && policy?.independent ? 'omit' : 'same-origin'
  const csrf = scope === 'panel' && unsafe ? csrfOperation(url, method) : undefined
  if (scope !== 'panel' && unsafe && credentials !== 'omit') {
    const token = siteToken()
    if (token) headers.set('X-XSRF-TOKEN', token)
  }
  const stream = typeof ReadableStream !== 'undefined' && options.body instanceof ReadableStream
  const replay = csrf && options.retryOnCsrf === true && !stream
  const body = replay ? snapshot(options.body) : options.body
  function send(tokens?: Record<string, string>) {
    const outgoing = new Headers(headers)
    if (tokens) for (const [key, value] of Object.entries(tokens)) outgoing.set(key, value)
    return fetch(url, {
      method, signal, cache, body, credentials, headers: outgoing, redirect, mode: 'same-origin',
      ...(stream && { duplex: 'half' }),
    })
  }
  const recover = (response: Response) => !response.redirected && !signal?.aborted
    ? csrf?.recover(response.status, name => response.headers.get(name)) : undefined
  let response = await send(csrf?.headers)
  const refreshed = recover(response)
  if (refreshed && replay) {
    response = await send(refreshed)
    recover(response)
  }
  return response
}
