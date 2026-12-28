import type { Router } from '@inertiajs/core'

const keyLabels = {
  title: 'Save your key now',
  copy: 'Copy key',
  copied: 'Key copied.',
  fallback: 'Select and copy the key manually.',
}

export const secretLabels = {
  api: {
    title: 'Save your API token now',
    hint: 'You can only see this token once. Store it securely and send it in the Authorization: Bearer header.',
    copy: 'Copy token',
    copied: 'Token copied.',
    fallback: 'Select and copy the token manually.',
  },
  mcp: {
    ...keyLabels,
    hint: 'You can only see this key once. Store it in your MCP client’s secret manager.',
  },
  service: {
    ...keyLabels,
    hint: 'This key is shown only once. Store it securely before closing.',
  },
}

export interface SecretState {
  token: string
  copyStatus: 'idle' | 'copied' | 'fallback'
}

export interface SecretProps {
  kind: keyof typeof secretLabels
  state: SecretState
  onCopy: () => void
  onClose: () => void
}

// Only merge these fields into a mounted controller snapshot, never page props.
export function secretState(token = ''): SecretState {
  return { token, copyStatus: 'idle' }
}

export function secretCopy(read: () => SecretState, update: (change: Pick<SecretState, 'copyStatus'>) => void) {
  return async () => {
    const source = read()
    if (!source.token) return
    try {
      await navigator.clipboard.writeText(source.token)
      if (read() === source) update({ copyStatus: 'copied' })
    } catch {
      if (read() === source) update({ copyStatus: 'fallback' })
    }
  }
}

export function clearOnExit(router: Pick<Router, 'on'>, clear: () => void) {
  const off = router.on('navigate', clear)
  if (typeof window !== 'undefined') window.addEventListener('pagehide', clear)
  return () => {
    if (typeof window !== 'undefined') window.removeEventListener('pagehide', clear)
    off()
    clear()
  }
}
