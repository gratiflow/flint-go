import type { Router } from '@inertiajs/core'

import { rejectionNotice, sendJSON } from './request.ts'

interface ServiceKey {
  id: string
  name: string
  scopes: string[]
  generation: number
  revoked: boolean
  pending?: {
    operationId: string
    versionId: string
    deadline: string
    canConfirm: boolean
    expired?: boolean
  }
}

interface ServiceClient {
  id: string
  name: string
  scopes: string[]
  banned: boolean
  keys: ServiceKey[]
  nextKeysUrl?: string
}

export interface ServiceKeysScreen {
  url: string
  back: string
  backLabel: string
  canManage: boolean
  scopes: string[]
  maxDays: number
  clients: ServiceClient[]
  nextUrl?: string
  backToClientsUrl?: string
}

export const serviceActions = {
  create: 'Create client',
  scopes: 'Edit scopes',
  disable: 'Disable client',
  enable: 'Enable client',
  issue: 'Issue key',
  rotate: 'Rotate key',
  confirm: 'Confirm rotation',
  expire: 'Roll back expired rotation',
  revoke: 'Revoke key',
  revokeAll: 'Revoke all keys',
}

type Action = keyof typeof serviceActions
const explanation: Record<Action, string> = {
  create: 'Choose the scopes available to keys issued for this client.',
  scopes: 'Changing client scopes can affect existing keys.',
  disable: 'All keys for this client will stop working until you enable the client again.',
  enable: 'Valid keys for this client will regain access.',
  issue: 'Choose what this key allows and when it expires.',
  rotate: 'The current key may stop working immediately, depending on the rotation policy.',
  confirm: 'Confirm only after the integration has switched to the new key. The previous key may stop working.',
  expire: 'Discard the unconfirmed version so you can rotate this key again?',
  revoke: 'Revoke this key permanently? The integration will need another key.',
  revokeAll: 'Permanently revoke every key for this client?',
}

function selection(action: Action, client?: ServiceClient, key?: ServiceKey) {
  return {
    action, client, key,
    description: explanation[action],
    danger: ['disable', 'rotate', 'confirm', 'expire', 'revoke', 'revokeAll'].includes(action),
    nameLabel: action === 'create' ? 'Client name' : action === 'issue' ? 'Key name' : '',
    withDays: action === 'issue' || action === 'rotate',
  }
}

interface State {
  form?: ReturnType<typeof selection>
  scopes?: string[]
  busy: boolean
  token: string
  error: string
  copied: boolean
  refresh: boolean
}

function rejection(response: Response) {
  switch (response.status) {
    case 409: return 'This client or key changed. Refresh the list.'
    case 422: return 'Check your details and try again.'
    case 503: return 'The key service is unavailable. Try again later.'
    default: return rejectionNotice(response.status, response.headers)?.message
      ?? (response.status === 403 ? 'Access denied.' : 'The operation could not be completed.')
  }
}

function initial(): State {
  return { busy: false, token: '', error: '', copied: false, refresh: false }
}

export function createServiceKeys(screen: ServiceKeysScreen, router: Pick<Router, 'on'>) {
  const listeners = new Set<() => void>()
  // A response may be lost after a commit. Reuse the operation for the same
  // normalized request even if the dialog is dismissed and reopened.
  const operations = new Map<string, string>()
  let state = initial()
  let pending: AbortController | undefined

  function update(change: Partial<State>) {
    state = { ...state, ...change }
    listeners.forEach(listener => listener())
  }

  function clear() {
    pending?.abort()
    pending = undefined
    state = initial()
    listeners.forEach(listener => listener())
  }

  function clientActions(client: ServiceClient) {
    const actions: Action[] = []
    if (!screen.canManage) return actions
    if (!client.banned) actions.push('issue')
    actions.push('scopes', client.banned ? 'enable' : 'disable')
    if (client.nextKeysUrl || (screen.backToClientsUrl && client.keys.length) || client.keys.some(key => !key.revoked)) {
      actions.push('revokeAll')
    }
    return actions
  }

  function keyActions(client: ServiceClient, key: ServiceKey) {
    const actions: Action[] = []
    if (!screen.canManage || key.revoked) return actions
    if (key.pending?.expired) actions.push('expire')
    else if (!client.banned) {
      if (!key.pending) actions.push('rotate')
      else if (key.pending.canConfirm) actions.push('confirm')
    }
    actions.push('revoke')
    return actions
  }

  function open(action: Action, client?: ServiceClient, key?: ServiceKey) {
    if (state.busy || state.form || state.token || !screen.canManage) return
    if (action !== 'create') {
      if (!client || !screen.clients.includes(client)) return
      if (key ? !client.keys.includes(key) || !keyActions(client, key).includes(action)
        : !clientActions(client).includes(action)) return
    }
    const scopes = action === 'issue' ? screen.scopes.filter(scope => client?.scopes.includes(scope))
      : action === 'create' || action === 'scopes' ? screen.scopes : undefined
    update({ form: selection(action, client, key), scopes })
  }

  function close() {
    if (state.busy) return
    const reload = state.token || state.refresh
    clear()
    if (reload) window.location.reload()
  }

  async function submit(input: FormData) {
    if (!state.form || state.busy || state.refresh || !screen.canManage) return
    const { action, client, key, nameLabel, withDays } = state.form
    const body: Record<string, string | string[] | number> = { action }
    if (client) body.clientId = client.id
    if (key) body.keyId = key.id
    if (nameLabel) {
      const name = String(input.get('name') ?? '').trim()
      if (!name || new TextEncoder().encode(name).length > 256) {
        return update({ error: 'Enter a name of up to 256 bytes.' })
      }
      body.name = name
    }
    if (state.scopes) {
      const selected = input.getAll('scopes')
      const scopes = state.scopes.filter(scope => selected.includes(scope))
      if (scopes.length !== selected.length) return update({ error: 'Check your details and try again.' })
      body.scopes = scopes
    }
    if ((action === 'confirm' || action === 'expire') && key?.pending) {
      body.operationId = key.pending.operationId
      body.versionId = key.pending.versionId
    }
    if (action === 'rotate' && key) body.generation = key.generation
    if (withDays) {
      const days = Number(input.get('days'))
      if (!Number.isInteger(days) || days < 1 || days > screen.maxDays) {
        return update({ error: 'Check the key lifetime.' })
      }
      body.days = days
      const signature = JSON.stringify(body)
      const id = operations.get(signature) ?? globalThis.crypto?.randomUUID?.()
      if (!id) return update({ error: 'Open this page over HTTPS to issue or rotate keys.' })
      operations.set(signature, id)
      body.operationId = id
    }

    pending = new AbortController()
    const { signal } = pending
    update({ busy: true, error: '' })
    try {
      const { response, payload } = await sendJSON(screen.url, 'POST', body, {}, signal, true)
      if (signal.aborted) return
      if (!response.ok) return update({ error: rejection(response), refresh: response.status === 409 })
      if (response.status !== 200 || response.redirected || !payload || typeof payload !== 'object' || Array.isArray(payload)) {
        throw new Error()
      }
      if (!withDays) return window.location.reload()
      if ('replayed' in payload && payload.replayed === true) {
        return update({ error: 'This operation already completed. The key cannot be shown again.', refresh: true })
      }
      if (!('token' in payload) || typeof payload.token !== 'string' || !payload.token.trim()) throw new Error()
      update({ form: undefined, scopes: undefined, token: payload.token })
    } catch {
      if (!signal.aborted) update({
        error: withDays ? 'No result received. Retry with the same details to check this operation.'
          : 'Could not verify the result. Reload the key list before trying again.',
        refresh: !withDays,
      })
    } finally {
      if (!signal.aborted) {
        pending = undefined
        update({ busy: false })
      }
    }
  }

  return {
    clientActions, keyActions, open, close, submit,
    getState: () => state,
    subscribe(listener: () => void) {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    start() {
      const off = router.on('navigate', clear)
      if (typeof window !== 'undefined') window.addEventListener('pagehide', clear)
      return () => {
        if (typeof window !== 'undefined') window.removeEventListener('pagehide', clear)
        off()
        clear()
      }
    },
    async copy() {
      if (!state.token) return
      const source = state
      try {
        await navigator.clipboard.writeText(state.token)
        if (state === source) update({ copied: true, error: '' })
      } catch {
        if (state === source) update({ copied: false, error: 'Select and copy the key manually.' })
      }
    },
  }
}
