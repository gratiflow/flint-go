import { remoteChoices } from './choiceSearch.ts'
import type { EditorValue, Field, FieldChoice, Values } from './contracts.ts'
import { fieldEntry } from './formRules.ts'
import { postPanelCommand } from './panelRequest.ts'
import { actionFormFields, changeActionValue, type ActionControl, type ActionDraft } from './recordActions.ts'

interface FormState {
  values?: Values
  choices?: Record<string, FieldChoice[]>
  errors?: Record<string, string>
  clear?: string[]
}

function safeField(field: Field) {
  return field.kind !== 'password' && field.kind !== 'action_file' && !field.actionFile
}

function requestValues(draft: ActionDraft) {
  const form = draft.control.action.form!
  const keys = new Set([...(form.dependencies ?? []), ...(form.choiceFields ?? [])])
  return Object.fromEntries(actionFormFields(draft)
    .filter(field => safeField(field) && !field.inactive && keys.has(field.key) &&
      (Object.hasOwn(draft.values, field.key) || draft.touched?.has(field.key)))
    .map(({ key }) => [key, fieldEntry(draft.values, key) ?? null]))
}

function currentErrors(errors: FormState['errors'], edited: Set<string>) {
  if (errors === undefined) return {}
  if (!errors || typeof errors !== 'object' || Array.isArray(errors)) return
  const entries = Object.entries(errors)
  if (entries.some(([, error]) => typeof error !== 'string' || !error.trim())) return
  return Object.fromEntries(entries.filter(([key]) => !edited.has(key)))
}

interface FormRead {
  changed?: string
  // Edits made after this event take precedence over its Clear, even if the
  // event waited for another read or the transport needs a retry.
  newer: Set<string>
  rejectedOpen?: boolean
}

function resolveDraft(draft: ActionDraft, data: FormState, event: FormRead, edited: Set<string>) {
  if (!data || typeof data !== 'object' || Array.isArray(data) ||
      data.values !== undefined && (!data.values || typeof data.values !== 'object' || Array.isArray(data.values)) ||
      data.clear !== undefined && (!Array.isArray(data.clear) || !data.clear.every(key => typeof key === 'string'))) {
    throw new Error('Invalid form state')
  }
  const form = draft.control.action.form!
  const targets = form.choiceFields ?? []
  const choices = Object.fromEntries(targets.map(key => [key, remoteChoices(fieldEntry(data.choices, key))]))
  const errors = currentErrors(data.errors, edited)
  if (!errors) throw new Error('Invalid form errors')
  const prefill = !event.changed && draft.previousCount === undefined
  const touched = new Set(draft.touched)
  let next = draft
  for (const field of form.fields) {
    if (!safeField(field) || event.newer.has(field.key)) continue
    const key = field.key
    if (data.clear?.includes(key)) {
      next = changeActionValue(next, key, field.kind === 'multiselect' ? [] : null)
      // The resolver sees an explicit clear via touched. A write must omit non-nullable scalars.
      if (!field.nullable && field.kind !== 'multiselect') delete next.values[key]
      touched.add(key)
    } else if (prefill && !touched.has(key) && data.values && Object.hasOwn(data.values, key)) {
      next = changeActionValue(next, key, data.values[key])
    }
  }
  return { ...next, touched, resolution: { choices, errors } }
}

export function actionIdentity(control: ActionControl) {
  return JSON.stringify([control.action.key, control.url, control.records, control.confirm, control.action.form])
}

// One owner per dialog, shared by built-in pages and public record buttons.
// A resolver is a cancellable read, separate from the write and its retry rules.
export function createActionFormState(
  read: () => ActionDraft | undefined,
  publish: (draft: ActionDraft | undefined) => void,
  denied: (response: Response) => void,
) {
  let active: AbortController | undefined
  let href: string
  let owner: string | undefined
  const pending: FormRead[] = []
  const edited = new Set<string>()

  function abort() {
    active?.abort()
    active = undefined
    pending.length = 0
  }

  function open(draft?: ActionDraft) {
    abort()
    owner = undefined
    if (!draft?.control.row || draft.control.disabled) return publish(draft)
    const form = draft.control.action.form
    if (!form?.resolveUrl && !form?.fields.some(field => field.textTool)) return publish(draft)
    // Host frameworks may reuse or mutate a form descriptor on refresh.
    // Bind asynchronous work to its identity at open, never to a live alias.
    href = window.location.href
    owner = actionIdentity(draft.control)
    if (!form.resolveUrl) return publish(draft)
    pending.push({ newer: new Set() })
    void resolve(draft)
  }

  function matches(control?: ActionControl) {
    return !!control?.row && !control.disabled && href === window.location.href && actionIdentity(control) === owner
  }

  function change(draft: ActionDraft, key: string, value: EditorValue) {
    if (owner && !matches(draft.control)) return open()
    const next = changeActionValue(draft, key, value)
    next.touched = new Set(draft.touched).add(key)
    if (!draft.resolution) return publish(next)
    edited.add(key)
    for (const event of pending) event.newer.add(key)
    if (draft.control.action.form?.dependencies?.includes(key) &&
        actionFormFields(next).some(field => field.key === key && safeField(field) && !field.inactive)) {
      // Opening seeds unrelated values. Each distinct dependency can reset
      // other fields, so only another edit of the same key supersedes it.
      if (pending[0]?.rejectedOpen) pending.shift()
      const previous = pending.findIndex(event => event.changed === key)
      if (previous >= 0) pending.splice(previous, 1)
      if (previous === 0) {
        active?.abort()
        active = undefined
      }
      pending.push({ changed: key, newer: new Set() })
      if (!active) return void resolve(next)
    }
    const errors = { ...draft.resolution.errors }
    delete errors[key]
    publish({ ...next, resolution: { ...draft.resolution, errors } })
  }

  async function resolve(draft: ActionDraft) {
    const event = pending[0]
    event.rejectedOpen = false
    edited.clear()
    active = new AbortController()
    const { signal } = active
    const url = draft.control.action.form!.resolveUrl!
    const body = { ...draft.control.records[0], values: requestValues(draft), changed: event.changed }
    publish({ ...draft, resolution: { pending: true, choices: draft.resolution?.choices } })
    if (signal.aborted) return
    if (!matches(draft.control)) return open()
    const reply = await postPanelCommand<FormState>(url, body, signal).catch(() => undefined)
    const current = read()
    if (signal.aborted || !current) return
    active = undefined
    if (!matches(current.control)) return open()
    if (reply && [401, 403, 404, 409, 419].includes(reply.response.status)) {
      abort()
      return denied(reply.response)
    }
    if (reply?.response.ok) {
      let next
      try {
        next = resolveDraft(current, reply.data, event, edited)
      } catch {
        // Treat incomplete state like a failed read. Never allow submission with stale options.
      }
      if (next) {
        pending.shift()
        return pending.length ? void resolve(next) : publish(next)
      }
    }
    // A 422 may precede the resolver, so its dependency still owes a reset.
    // Retry automatically only for edits made after sending this draft.
    if (reply?.response.status === 422) {
      event.rejectedOpen = !event.changed
      if (pending.slice(1).some(queued => queued.changed && edited.has(queued.changed))) {
        if (event.rejectedOpen) pending.shift()
        return void resolve(current)
      }
    }
    function retry() {
      const latest = read()
      if (latest?.resolution?.retry === retry && pending[0] === event) void resolve(latest)
    }
    const errors = reply?.response.status === 422 ? currentErrors(reply.data?.errors, edited) : undefined
    publish({ ...current, resolution: { retry, errors } })
  }

  return { open, change, abort, matches, tracking: () => owner !== undefined }
}
