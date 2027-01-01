import { csrfOperation } from './csrf.ts'
import { panelBasePath } from './panelPath.ts'

export type PanelFetchErrorCode =
  | 'missing_document'
  | 'invalid_policy'
  | 'invalid_target'
  | 'route_not_enabled'
  | 'conflicting_scope'
  | 'invalid_method'
  | 'method_override_forbidden'
  | 'invalid_headers'
  | 'invalid_precognition_method'

/** A local refusal. No request reached fetch. */
export class PanelFetchError extends TypeError {
  readonly dispatched = false as const
  readonly code: PanelFetchErrorCode
  constructor(code: PanelFetchErrorCode, message: string) {
    super(message)
    this.name = 'PanelFetchError'
    this.code = code
    Object.setPrototypeOf(this, new.target.prototype)
  }
}

export function isPanelFetchError(error: unknown): error is PanelFetchError {
  return error instanceof PanelFetchError
}

/** Standard Fetch body and response. The mount owns credentials, redirects and CSRF. */
export interface PanelFetchOptions extends Pick<RequestInit, 'method' | 'body' | 'headers' | 'signal' | 'cache'> {
  /** Retry once only after the panel confirms rejection before dispatch in the same session. */
  retryOnCsrf?: boolean
}

type Scope = 'panel' | 'host' | 'site'
type Rule = [Scope | '', string, string, string]
interface Manifest { independent: boolean, routes: Rule[] }

const manifests = new WeakMap<HTMLMetaElement, { content: string, policy: Manifest }>()

function manifest(required = false) {
  const node = typeof document !== 'undefined' && document.head?.querySelector<HTMLMetaElement>('meta[name="flint-fetch"]')
  if (!node) {
    if (required) throw new PanelFetchError('missing_document', 'panelFetch requires a Flint panel document')
    return
  }
  const { content } = node
  const cached = manifests.get(node)
  if (cached && cached.content === content) return cached.policy
  let policy: Manifest
  try {
    policy = JSON.parse(content)
  } catch {
    throw new PanelFetchError('invalid_policy', 'Invalid panel fetch policy')
  }
  if (typeof policy?.independent !== 'boolean' || !Array.isArray(policy.routes) ||
      !policy.routes.every(rule => Array.isArray(rule) && rule.length === 4 && rule.every(part => typeof part === 'string') &&
        ['', 'panel', 'host', 'site'].includes(rule[0]) && rule[2].startsWith('/'))) {
    throw new PanelFetchError('invalid_policy', 'Invalid panel fetch policy')
  }
  manifests.set(node, { content, policy })
  return policy
}

function inside(path: string, base: string) {
  return base === '/' || path === base || path.startsWith(base + '/')
}

function invalidTarget() {
  return new PanelFetchError('invalid_target', 'Expected a URL inside the current Flint panel')
}

// The old JSON helper is intentionally restricted to URLs under the current panel.
export function panelTarget(input: string | URL, panelOnly = true) {
  let source: URL, raw: string, target: URL
  try {
    source = new URL(window.location.href)
    raw = String(input)
    target = new URL(raw, source)
  } catch {
    throw invalidTarget()
  }
  const base = panelBasePath()
  if (!raw || !inside(source.pathname, base) || (panelOnly && !inside(target.pathname, base)) ||
      source.origin !== target.origin || !['https:', 'http:'].includes(target.protocol) ||
      target.username || target.password || target.pathname.includes('//') ||
      /(?:^|\/)(?:\.|%2e){2}(?:\/|$)/i.test(raw.split(/[?#]/, 1)[0]) ||
      /[\\\u0000-\u001f]/.test(raw) || /%(?:2f|5c|25|00)/i.test(target.pathname)) {
    throw invalidTarget()
  }
  return target
}

function decodeSegment(part: string) {
  try {
    return decodeURIComponent(part)
  } catch {
    throw invalidTarget()
  }
}

function matches(pattern: string, path: string[]) {
  const segments = pattern.slice(1).split('/')
  for (let i = 0; i < segments.length; i++) {
    const part = segments[i]!
    if (part.startsWith('{') && part.endsWith('}')) {
      if (part.endsWith('...}')) return i < path.length || part === '{fallback...}'
      if (!path[i] && !part.endsWith('?}')) return false
    } else if (decodeSegment(part) !== path[i]) return false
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
  const path = target.pathname.slice(1).split('/').map(decodeSegment)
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
  return transport(input, options, manifest(true))
}

// Old server documents and standalone components do not carry a panel
// manifest. Never use that compatibility path after a policy refusal.
export async function fetchResource(input: string | URL, options: PanelFetchOptions = {}, redirect: 'manual' | 'error' = 'error'): Promise<Response> {
  const policy = manifest()
  if (!policy) return fetch(input, { ...options, credentials: 'same-origin', redirect })
  return transport(input, options, policy, redirect)
}

export async function fetchCommand(input: string | URL, options: PanelFetchOptions, legacyJSON = false,
  expectedScope?: 'host' | 'site'): Promise<Response> {
  return transport(input, options, manifest(expectedScope !== undefined), 'error', legacyJSON, expectedScope)
}

async function transport(input: string | URL, options: PanelFetchOptions, policy?: Manifest,
  redirect: 'manual' | 'error' = 'error', legacyJSON = false, expectedScope?: 'host' | 'site') {
  const { signal, cache } = options
  signal?.throwIfAborted()
  const requested = options.method ?? 'GET'
  const method = typeof requested === 'string' ? requested.toUpperCase() : ''
  if (!/^[A-Z]+$/.test(method)) throw new PanelFetchError('invalid_method', 'Invalid HTTP method for panelFetch')
  const explicit = expectedScope !== undefined
  const target = policy ? panelTarget(input, legacyJSON && !explicit) : undefined
  const rule = policy && target ? scopeFor(policy, target, method) : 'panel'
  if (rule === null || (explicit && rule && (rule === 'panel' || rule !== expectedScope))) {
    throw new PanelFetchError('conflicting_scope', 'Route scope is ambiguous or denied for panelFetch')
  }
  // RC.4 panelRequest accepts server URLs inside the mount, including
  // endpoints omitted from the visible route list. Preserve HTTP responses
  // without assuming an unknown URL owns an independent panel session.
  // A conflicting or explicitly denied rule (null) is never eligible.
  const legacy = legacyJSON && !explicit && rule === undefined
  const scope = legacy ? 'host' : rule
  if (!scope) throw new PanelFetchError('route_not_enabled', 'Route not enabled for panelFetch')
  const url = target?.href ?? String(input)
  const unsafe = !['GET', 'HEAD', 'OPTIONS'].includes(method)
  const credentials = scope === 'host' && policy?.independent ? 'omit' : 'same-origin'
  let headers: Headers
  let csrf: ReturnType<typeof csrfOperation> | undefined
  try {
    headers = new Headers(options.headers)
    for (const name of ['X-CSRF-Token', 'X-XSRF-Token', 'X-Flint-Session-Binding', 'X-Flint-Fetch', 'X-Flint-Fetch-Method']) headers.delete(name)
    if (target) {
      if (method === 'POST' && (headers.has('X-HTTP-Method-Override') || target.searchParams.has('_method') ||
          ((options.body instanceof FormData || options.body instanceof URLSearchParams) && options.body.has('_method')))) {
        throw new PanelFetchError('method_override_forbidden', 'Use the HTTP method declared by the endpoint')
      }
      if (!legacy) {
        headers.set('X-Flint-Fetch', scope)
        headers.set('X-Flint-Fetch-Method', method)
      }
    }
    if (scope === 'panel' && unsafe) {
      csrf = csrfOperation(url, method)
      for (const [key, value] of Object.entries(csrf.headers)) headers.set(key, value)
    } else if (unsafe && credentials !== 'omit') {
      const token = siteToken()
      if (token) headers.set('X-XSRF-TOKEN', token)
    }
  } catch (error) {
    if (isPanelFetchError(error)) throw error
    throw new PanelFetchError('invalid_headers', 'Invalid headers for panelFetch')
  }
  const stream = typeof ReadableStream !== 'undefined' && options.body instanceof ReadableStream
  const replay = csrf && options.retryOnCsrf === true && !stream
  let body = options.body
  if (replay) {
    try {
      body = snapshot(body)
    } catch {
      throw new PanelFetchError('invalid_target', 'Invalid request body for panelFetch')
    }
  }
  function send(outgoing: Headers) {
    return fetch(url, {
      method, signal, cache, body, credentials, headers: outgoing, redirect, mode: 'same-origin',
      ...(stream && { duplex: 'half' }),
    })
  }
  const recover = (response: Response) => !response.redirected && !signal?.aborted
    ? csrf?.recover(response.status, name => response.headers.get(name)) : undefined
  let response = await send(headers)
  const refreshed = recover(response)
  if (refreshed && replay) {
    const retryHeaders = new Headers(headers)
    for (const [key, value] of Object.entries(refreshed)) retryHeaders.set(key, value)
    response = await send(retryHeaders)
    recover(response)
  }
  return response
}
