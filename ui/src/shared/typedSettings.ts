import type { EditorValue, Field, FieldChoice, Localized, Values } from './contracts.ts'
import { panelRequest } from './panelRequest.ts'
import { createWriteState, type WritePayload } from './writeState.ts'

export interface TypedSettings {
  id: string
  title: string
  titles?: Localized
  description?: string
  url: string
  saveUrl?: string
  revision: string
  fields: Field[]
  values: Values
  choices?: Record<string, FieldChoice[]>
  hasSavedValues?: Record<string, boolean>
}

type Reply = WritePayload & Pick<TypedSettings, 'revision' | 'values' | 'hasSavedValues'>

function sameTarget(a: TypedSettings, b: TypedSettings) {
  return a.id === b.id && a.url === b.url && a.saveUrl === b.saveUrl &&
    a.fields.length === b.fields.length && a.fields.every(field => {
      const next = b.fields.find(item => item.key === field.key)
      return next && field.kind === next.kind && field.read === next.read &&
        field.create === next.create && field.update === next.update
    })
}

export function createTypedSettingsEditor(settings: TypedSettings) {
  const write = createWriteState()
  let { revision, values, hasSavedValues: savedSecrets = {} } = settings
  const listeners = new Set<() => void>()
  let snapshot = read()
  write.subscribe(publish)

  function read() {
    const { busy, dirty, phase, stopped, denied, errors, message, validation } = write.getState()
    const disabled = !settings.saveUrl || busy || stopped || !!denied || phase === 'conflict'
    return { values, savedSecrets, errors, message, validation, disabled, busy, dirty }
  }

  function publish() {
    snapshot = read()
    for (const listener of listeners) listener()
  }

  function sync(next: TypedSettings) {
    if (next === settings) return
    const keep = (snapshot.dirty || snapshot.busy) && sameTarget(settings, next)
    settings = next
    // A background reload must not rebase pending edits onto an unseen revision.
    if (keep) return
    revision = next.revision
    values = next.values
    savedSecrets = next.hasSavedValues ?? {}
    write.reset()
  }

  function change(key: string, value: EditorValue) {
    if (snapshot.disabled) return
    values = { ...values, [key]: value }
    write.markDirty(key)
  }

  async function save() {
    const url = settings.saveUrl
    if (!url || snapshot.disabled) return false
    const outcome = await write.runWrite<Reply>(async signal => {
      const { response, data } = await panelRequest<Reply>(url, { method: 'POST', body: { revision, values }, signal })
      return { status: response.status, headers: response.headers, data }
    }, {
      // Only a complete, redacted projection can become the next baseline.
      verify: data => typeof data.revision === 'string' && !!data.revision.trim() &&
        !!data.values && typeof data.values === 'object' && !Array.isArray(data.values) &&
        settings.fields.every(field => Object.hasOwn(data.values, field.key) &&
          (field.kind !== 'password' || data.values[field.key] === '')),
      onSuccess: data => {
        revision = data.revision
        values = data.values
        savedSecrets = data.hasSavedValues ?? {}
        publish()
      },
    })
    return outcome?.kind === 'ok' && !snapshot.dirty
  }

  return {
    change, save, sync,
    getState: () => snapshot,
    subscribe(listener: () => void) {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
        if (!listeners.size) write.abort()
      }
    },
  }
}
