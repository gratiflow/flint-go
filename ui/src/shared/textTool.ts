import { acceptText, type TextOptions } from '../form/length.ts'
import type { FormProps } from './contracts.ts'
import type { EditorState } from './editor.ts'
import type { FormField } from './formRules.ts'
import type { ActionDraft } from './recordActions.ts'
import { wholeFormBlocked } from './sectionEditor.ts'

/** One insertion in the current native field. A rejected preview can be corrected and retried. */
export interface TextToolProps {
  readonly label: string
  readonly locale: string
  begin(): {
    readonly signal: AbortSignal
    insert(text: string): 'applied' | 'stale' | 'limit' | 'empty'
    cancel(): void
  } | null
}

type Slots = Record<string, unknown>
export interface TextToolBinding {
  component: unknown
  key: string
  version: object
}

function component(slots: Slots, field: FormField) {
  const name = field.textTool
  if (!field.read || typeof name !== 'string' || !/^[a-z][a-z0-9-]{0,63}$/.test(name) ||
      field.kind !== 'text' && field.kind !== 'textarea' ||
      field.inactive || field.concealed || field.computed || field.repeater || field.component ||
      field.upload || field.actionFile || field.slug || field.rating || field.gallery || field.tree || field.choiceMode) return
  const key = 'flint.text-tool.' + name
  if (Object.hasOwn(slots, key)) return slots[key]
}

// Only the panel editor and single-row action dialog supply a slot registry.
// Writable descriptors have already been narrowed by the server.
export function formTextTool(slots: Slots, field: FormField, props: FormProps, state: EditorState,
  active: boolean, contentLocale?: string): TextToolBinding | undefined {
  if (!field.textTool || !active || !props.submitUrl || !(props.mode === 'create' ? field.create : field.update) ||
      state.deniedTextTools?.has(field.key) || state.deniedTextTools?.has('_form') ||
      field.translationInput && field.translationInput.locale !== contentLocale ||
      wholeFormBlocked(state) || state.committed || state.conflict || state.draft?.pending || state.draft?.failed ||
      state.wizard?.pending || state.wizard?.stopped || state.leaveBlocked) return
  const tool = component(slots, field)
  if (tool) return {
    component: tool, version: state.values,
    key: JSON.stringify([props.resource.key, props.resource.url, props.mode, props.submitUrl, props.record?.id,
      props.record?.revision, props.record?.snapshot,
      field.key, field.textTool, field.kind, field.maxLength, field.strictLimit, contentLocale, field.translationInput?.locale, field.translationInput?.source]),
  }
}

export function actionTextTool(slots: Slots, field: FormField, draft: ActionDraft, busy: boolean): TextToolBinding | undefined {
  if (!field.textTool || !field.create || busy || draft.resolution?.pending || draft.resolution?.retry) return
  const { action, row, url, disabled, records, collection } = draft.control
  if (collection || disabled || !url || !row?.revision || records.length !== 1 ||
      records[0].id !== row.id || records[0].revision !== row.revision) return
  const tool = component(slots, field)
  if (tool) return {
    component: tool, version: draft.values,
    key: JSON.stringify([url, action.key, row.id, row.revision, field.key, field.textTool, field.kind, field.maxLength, field.strictLimit]),
  }
}

export type TextInput = HTMLInputElement | HTMLTextAreaElement

function editable(input: TextInput) {
  return input.isConnected && !input.ownerDocument.hidden && !input.readOnly &&
    !input.matches(':disabled') && !input.closest('[hidden], [inert], details:not([open]), dialog:not([open])')
}

// The native input owns the selection. Never expose it or any values to a slot.
// A tab can temporarily unmount the slot while retaining the same native
// input and its selection. A different record must not inherit that caret.
const focused = new WeakMap<TextInput, string>()

export function createTextTool(key = '') {
  let begin: TextToolProps['begin'] = () => null
  let cancelling = false

  function attach(input: TextInput, field: TextOptions, change: (next: string) => void) {
    const doc = input.ownerDocument
    if (focused.get(input) !== key) focused.delete(input)
    const focus = () => { focused.set(input, key) }
    if (doc.activeElement === input) focus()
    input.addEventListener('focus', focus)
    let active: (() => void) | undefined
    begin = () => {
      if (cancelling) return null
      active?.()
      if (!editable(input)) return null
      const value = input.value
      const start = focused.get(input) === key ? input.selectionStart ?? value.length : value.length
      const end = focused.get(input) === key ? input.selectionEnd ?? start : start
      const session = new AbortController()
      const listeners = new AbortController()
      const options = { signal: listeners.signal }
      function close() {
        active = undefined
        listeners.abort()
      }
      function cancel() {
        if (active !== cancel) return
        close()
        cancelling = true
        try { session.abort() } finally { cancelling = false }
      }
      active = cancel
      input.addEventListener('input', cancel, options)
      input.form?.addEventListener('submit', cancel, options)
      input.form?.addEventListener('reset', cancel, options)
      input.closest('details')?.addEventListener('toggle', () => { if (!editable(input)) cancel() }, options)
      input.closest('dialog')?.addEventListener('close', cancel, options)
      // showModal() makes other forms inert without setting an inert attribute.
      doc.addEventListener('focusin', event => {
        const modal = event.target instanceof Element && event.target.closest('dialog:modal')
        if (modal && !modal.contains(input)) cancel()
      }, options)
      doc.addEventListener('visibilitychange', cancel, options)
      doc.defaultView?.addEventListener('pagehide', cancel, options)

      return {
        signal: session.signal,
        cancel,
        insert(text) {
          if (active !== cancel || !editable(input) || input.value !== value) {
            cancel()
            return 'stale'
          }
          if (!text.trim()) return 'empty'
          const fragment = text.replace(/\r\n?|\n/g, input.tagName === 'INPUT' ? ' ' : '\n')
          const next = value.slice(0, start) + fragment + value.slice(end)
          if (!acceptText(field, value, { value: next })) return 'limit'
          close()
          // Keep the focus transition inside the field while the tool's
          // confirmation button still exists (including Vue's focusout).
          input.focus()
          // Set the value and caret together, as for a native edit. Waiting for
          // a frame after rendering can overwrite the user's next selection.
          input.value = next
          const cursor = start + fragment.length
          input.setSelectionRange(cursor, cursor)
          change(next)
          return 'applied'
        },
      }
    }
    return () => {
      begin = () => null
      input.removeEventListener('focus', focus)
      active?.()
    }
  }
  return { attach, begin: () => begin() }
}
