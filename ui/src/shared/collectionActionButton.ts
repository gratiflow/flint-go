import type { ActionEffect, CollectionAction, CollectionSelectionMode, EditorValue } from './contracts.ts'
import { draftCopy } from './draftValues.ts'
import { notify, readNotification } from './feedback.ts'
import { currentLocale, translate, type Language } from './locale.ts'
import { postPanelCommand } from './panelRequest.ts'
import {
  actionError, actionPayload, applyActionEffect, changeActionValue, collectionActionControl,
  invalidActionDraft, newActionDraft, type ActionDraft,
} from './recordActions.ts'
import { classifyRequestOutcome } from './requestOutcome.ts'
import type { WritePayload } from './writeState.ts'

export interface CollectionActionButtonProps {
  action: CollectionAction | null
  selectedRecords?: readonly { id: string, revision?: string }[]
  /** Reload the current list after a successful command. Reject if the read failed. */
  onRefresh: () => Promise<void>
  onCommitted?: (key: string) => void
  disabled?: boolean
  focusFallback?: () => HTMLElement | null
}

type Reply = WritePayload & {
  committed?: boolean
  ok?: boolean
  summary?: string
  canApply?: boolean
  confirmation?: string
  effect?: ActionEffect
  location?: string
}

export type State = {
  draft?: ActionDraft
  mode?: CollectionSelectionMode
  plan?: { summary: string, confirmation?: string, requestId?: string }
  phase?: 'calculating' | 'applying' | 'unknown' | 'denied' | 'refreshing' | 'refreshFailed'
  hidden?: boolean
  submittedCount?: number
}

function records(props: CollectionActionButtonProps) {
  return (props.selectedRecords ?? []).map(({ id, revision }) => ({ id, revision }))
}

function scope(props: CollectionActionButtonProps) {
  const item = props.action
  // A refresh may re-encrypt an unchanged list. Only a stable server scope
  // lets us keep an already submitted attempt across that rotation.
  return JSON.stringify([item?.key, item?.url, item?.attemptScope,
    item?.attemptScope ? undefined : [window.location.href, item?.context], item?.selection, item?.plan, item?.idempotent, item?.confirm])
}

function selectionIssue(mode: State['mode'], props: CollectionActionButtonProps) {
  if (!props.action?.selection) return
  if (!mode || !props.action.selection.includes(mode) || !props.action.context?.trim()) return 'Refresh the list before continuing.'
  if (mode !== 'selected') return
  const ids = props.selectedRecords?.map(row => row.id)
  if (!ids?.length) return 'Select at least one record.'
  if (ids.some(id => !id?.trim()) || ids.length !== new Set(ids).size) return 'The selection changed.'
}

export function collectionDialog(state: State, props: CollectionActionButtonProps, language: Language) {
  const { phase, plan, mode } = state
  const unknown = phase === 'unknown'
  const calculate = props.action?.plan && !plan?.confirmation
  const issue = unknown ? undefined : selectionIssue(mode, props)
  const choices = props.action?.selection?.map(value => ({
    value,
    label: value === 'selected' ? translate(language, 'Selected: {count}', { count: state.submittedCount ?? props.selectedRecords?.length ?? 0 })
      : translate(language, value === 'filtered' ? 'All records matching the filters' : 'All accessible records, ignoring filters'),
  })) ?? []
  return {
    choices, mode, issue, summary: plan?.summary, unknown,
    locked: unknown || phase === 'applying' || phase === 'denied',
    submitLabel: unknown ? (props.action?.idempotent ? 'Retry' : undefined)
      : phase === 'denied' ? undefined : phase === 'calculating' ? 'Calculating…'
      : phase === 'applying' ? 'Loading…' : calculate ? 'Calculate' : 'Confirm',
    disabled: props.disabled || !!issue || phase === 'calculating' || phase === 'applying',
  }
}

export type CollectionDialog = ReturnType<typeof collectionDialog>

function commandBody(props: CollectionActionButtonProps, draft: ActionDraft, mode: State['mode'], plan: State['plan']) {
  const item = props.action!
  const payload = actionPayload(draft.control, draft)
  if (!item.plan && !item.selection) return payload
  const input = {
    values: draftCopy(payload.values ?? {}),
    ...(mode && { selection: { mode, context: item.context, ...(mode === 'selected' && { records: records(props) }) } }),
  }
  if (item.plan && !plan?.confirmation) return { ...input, phase: 'plan' }
  const requestId = plan?.requestId ?? Array.from(crypto.getRandomValues(new Uint8Array(16)),
    byte => byte.toString(16).padStart(2, '0')).join('')
  return {
    ...input, phase: 'apply', requestId, ...(item.confirm && { confirmed: true }),
    ...(plan?.confirmation && { confirmation: plan.confirmation }),
  }
}

export function createCollectionActionButton() {
  const listeners = new Set<() => void>()
  let state: State = {}
  let owner = ''
  let originalURL = ''
  let originalContext: string | undefined
  let originalSelection = ''
  let originalLanguage: Language
  let active: AbortController | undefined
  let pending: ReturnType<typeof commandBody> | undefined

  function update(next: State) {
    state = next
    for (const fn of listeners) fn()
  }

  function begin(props: CollectionActionButtonProps, trigger: HTMLElement) {
    const item = props.action
    if (!item?.url || props.disabled || state.phase === 'refreshing' || state.phase === 'refreshFailed') return
    if (state.draft) {
      if (state.hidden) update({ ...state, hidden: false, draft: { ...state.draft, trigger } })
      return
    }
    owner = scope(props)
    originalURL = window.location.href
    originalContext = item.context
    originalSelection = JSON.stringify(records(props))
    originalLanguage = currentLocale.getState().language
    const control = collectionActionControl(item, originalLanguage)
    const mode = item.selection?.includes('selected') ? 'selected' : item.selection?.[0]
    update({ draft: newActionDraft(control, trigger), mode })
  }

  function unknown() {
    update({ ...state, phase: 'unknown', draft: invalidActionDraft(state.draft!, {}, 'Result unknown.') })
  }

  function cancel() {
    if (!state.draft) return
    active?.abort()
    if (state.phase === 'applying') return unknown()
    // Keep an uncertain attempt locked for the lifetime of this button.
    if (pending) return update({ ...state, hidden: true })
    update({})
  }

  function sync(props: CollectionActionButtonProps) {
    if (!state.draft) return
    if (owner !== scope(props)) {
      active?.abort()
      pending = undefined
      update({})
    } else if (!pending && (originalURL !== window.location.href || originalContext !== props.action?.context
        || originalLanguage !== currentLocale.getState().language
        || props.action?.selection?.includes('selected') && originalSelection !== JSON.stringify(records(props)))) {
      cancel()
    }
  }

  function edit(draft: ActionDraft, mode = state.mode) {
    if (pending || state.phase === 'denied') return
    active?.abort()
    update({ draft, mode })
  }

  function change(key: string, value: EditorValue) {
    if (state.draft) edit(changeActionValue(state.draft, key, value))
  }

  function select(mode: CollectionSelectionMode) {
    if (state.draft && state.mode !== mode) edit({ ...state.draft, message: '', errors: {} }, mode)
  }

  async function reload(props: CollectionActionButtonProps) {
    update({ phase: 'refreshing' })
    try {
      await props.onRefresh()
      update({})
    } catch {
      update({ phase: 'refreshFailed' })
    }
  }

  function refresh(props: CollectionActionButtonProps) {
    if (state.phase === 'refreshFailed') return reload(props)
  }

  async function submit(props: CollectionActionButtonProps) {
    sync(props)
    const item = props.action
    const { draft, mode, phase, plan } = state
    if (!draft || !item || state.hidden || props.disabled || phase && phase !== 'unknown') return
    const replay = phase === 'unknown'
    if (replay ? !pending || !item.idempotent : selectionIssue(mode, props)) return
    const calculate = !!item.plan && !plan?.confirmation && !replay
    const body = replay ? pending! : commandBody(props, draft, mode, plan)
    if (!calculate) pending = body

    active = new AbortController()
    const { signal } = active
    update({ ...state, phase: calculate ? 'calculating' : 'applying', draft: { ...draft, errors: {}, message: '' },
      submittedCount: replay ? state.submittedCount : props.selectedRecords?.length })
    let reply
    let error: unknown
    try {
      reply = await postPanelCommand<Reply>(item.url, body, signal)
    } catch (caught) {
      error = caught
    }
    if (signal.aborted) return
    sync(props)
    if (signal.aborted) return
    const result = classifyRequestOutcome<Reply>({ ...reply, error, signal })
    const { data } = result
    const language = currentLocale.getState().language
    if (result.kind !== 'ok') {
      if (replay || !calculate && (result.kind === 'unknown' || result.kind === 'aborted')) return unknown()
      pending = undefined
      if (result.kind === 'aborted') return update({ draft, mode })
      const message = result.kind === 'local_refusal' ? result.message
        : result.kind === 'unknown' ? 'Could not calculate the result.'
        : actionError(data, language, draft) ?? readNotification(data.notification)?.message ?? data.message ??
          (result.kind === 'conflict' && item.plan ? 'The data changed. Calculate again.'
            : 'notice' in result && result.notice?.message || 'The operation could not be completed.')
      const denied = result.kind === 'denied' || result.kind === 'session_changed'
      update({ draft: invalidActionDraft(draft, data, message), mode, phase: denied ? 'denied' : undefined })
      return
    }

    if (calculate) {
      if (data.ok !== true || typeof data.summary !== 'string' || !data.summary.trim() || typeof data.canApply !== 'boolean'
          || data.canApply && (typeof data.confirmation !== 'string' || !data.confirmation.trim()
            || typeof data.requestId !== 'string' || !/^[a-f0-9]{32}$/.test(data.requestId))) {
        update({ draft: invalidActionDraft(draft, {}, 'Could not calculate the result.'), mode })
        return
      }
      update({ draft: { ...draft, errors: {}, message: '' }, mode,
        plan: { summary: data.summary, requestId: data.requestId, confirmation: data.canApply ? data.confirmation : undefined } })
      return
    }

    // A legacy Run also returns the list location. Refresh through the host
    // without navigating away from its applied filters.
    if (data.ok !== true || (item.plan || item.selection) && data.location !== undefined
        || data.canApply !== undefined || data.summary !== undefined
        || data.confirmation !== undefined || data.effect !== undefined && (!data.effect || typeof data.effect !== 'object' || Array.isArray(data.effect))) {
      return unknown()
    }
    pending = undefined
    if (data.committed === true) props.onCommitted?.(item.key)
    update({ phase: 'refreshing' })
    const notice = readNotification(data.notification)
    if (notice) notify({ ...notice, operationId: data.effect?.operationId, diagnostic: data.diagnostic })
    else if (data.effect?.operationId && !data.effect.notice) {
      const operationId = data.effect.operationId
      notify({ type: 'info', operationId, message: translate(language, 'Operation {id} accepted.', { id: operationId }) })
    }
    try {
      if (data.effect && applyActionEffect(data.effect, !!notice).redirected) {
        update({})
        return
      }
    } catch {
      // A refused navigation does not revoke a confirmed write.
    }
    await reload(props)
  }

  return {
    begin, change, select, cancel, submit, sync, refresh,
    getState: () => state,
    subscribe(fn: () => void) {
      listeners.add(fn)
      const offLocale = currentLocale.subscribe(() => {
        if (state.draft && !pending && currentLocale.getState().language !== originalLanguage) cancel()
      })
      return () => {
        offLocale()
        listeners.delete(fn)
        if (!listeners.size) active?.abort()
      }
    },
  }
}
