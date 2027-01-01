import { createActionFormState } from './actionFormState.ts'
import type { ActionEffect, EditorValue, FailureDetails, ListRecord, Localized, RecordAction } from './contracts.ts'
import { notifyServer, readNotification } from './feedback.ts'
import { currentLocale, translate, type Language } from './locale.ts'
import { panelRequest } from './panelRequest.ts'
import {
  actionError, actionFormBlocked, actionPayload, applyActionEffect, confirmWithHost, invalidActionDraft, newActionDraft, recordActionControls,
  reviewActionDraft, type ActionDraft, type ActionValidation,
} from './recordActions.ts'
import { rejectionNotice } from './request.ts'
import { classifyRequestOutcome } from './requestOutcome.ts'
import {
  claimPendingWrite, hasOverlappingWrite, pendingWritesSnapshot, subscribePendingWrites, type PendingWrite,
} from './writeState.ts'

/** The server supplies both the action and the grants for this page of records. */
export interface ActionDescriptor {
  action: Omit<RecordAction, 'bulkUrl'>
  collectionUrl: string
  bulkUrl?: string
  rows: {
    id: string
    revision: string
    url?: string
    disabled?: string
    disabledLabels?: Localized
    stale?: boolean
  }[]
}

export type ActionRefreshReason = 'success' | 'conflict' | 'denied' | 'unknown' | 'stale'

export interface RecordActionButtonProps {
  action: ActionDescriptor | null
  /** Supply exactly one of recordId and selectedIds. */
  recordId?: string
  selectedIds?: readonly string[]
  /** Refresh rows and return the matching descriptor. Reject if reading failed. */
  onRefresh: (reason: ActionRefreshReason) => Promise<ActionDescriptor | null>
  focusFallback?: () => HTMLElement | null
}

type ActionTarget = Pick<RecordActionButtonProps, 'action' | 'recordId' | 'selectedIds'>

// A refusal can be specific to the submitted values. Retire only the old
// grants while the host replaces its props, even if fresh grants look identical.
const rejected = new WeakMap<ActionDescriptor, Set<string>>()

function projectAction({ action: descriptor, recordId, selectedIds }: ActionTarget, language: Language) {
  if (!descriptor || (recordId !== undefined) === (selectedIds !== undefined)) return
  const ids = selectedIds ?? [recordId!]
  if (!ids.length || ids.length > 100 || new Set(ids).size !== ids.length || selectedIds && !descriptor.bulkUrl) return
  const { action, bulkUrl } = descriptor
  const grants = new Map(descriptor.rows.map(item => [item.id, item]))
  const denied = rejected.get(descriptor)
  if (ids.some(id => grants.get(id)?.stale || denied?.has(id))) return { stale: true as const }
  const rows: ListRecord[] = ids.map(id => {
    const grant = grants.get(id)
    if (!grant?.url) return { id, values: {} }
    return { id, values: {}, revision: grant.revision, recordActions: [{ ...grant, key: action.key, url: grant.url }] }
  })
  const [control] = recordActionControls([{ ...action, bulkUrl }], selectedIds ? rows : rows[0], language)
  if (control) return { control }
}

// A row can appear in multiple buttons. Hold all overlapping submissions until
// the host has verified the result, including when only the read has failed.
function overlaps(collectionUrl: string, draft: ActionDraft['control'], writes: PendingWrite[]) {
  return hasOverlappingWrite(collectionUrl, draft.records.map(record => record.id), writes)
}

export function actionButtonView(target: ActionTarget, language: Language, writes = pendingWritesSnapshot()) {
  const view = projectAction(target, language)
  const control = view?.control
  if (control && target.action && overlaps(target.action.collectionUrl, control, writes)) {
    control.disabled = translate(language, 'Refresh the list before continuing.')
  }
  return view
}

interface Reload {
  reason: ActionRefreshReason
}

interface ButtonState {
  busy: boolean
  draft?: ActionDraft
  retry?: Reload
  message?: string
}

type ActionReply = FailureDetails & ActionValidation & { location?: string, notification?: unknown, message?: string, effect?: ActionEffect }

export function createActionButton() {
  const listeners = new Set<() => void>()
  let state: ButtonState = { busy: false }
  let active: AbortController | undefined
  let confirming = false
  let awaitingReview: ActionDraft | undefined
  let owner: { key: string, collectionUrl: string, href: string } | undefined
  let releasePending: (() => void) | undefined
  let snapshot = { ...state, pending: pendingWritesSnapshot() }
  function publish() {
    snapshot = { ...state, pending: pendingWritesSnapshot() }
    for (const fn of listeners) fn()
  }

  function release() {
    awaitingReview = undefined
    releasePending?.()
    releasePending = undefined
  }

  function update(next: ButtonState) {
    state = next
    if (!next.busy && !next.retry) release()
    publish()
  }

  const formState = createActionFormState(
    () => state.draft,
    draft => update({ busy: false, draft }),
    ({ status, headers }) => update({
      busy: false, retry: { reason: status === 409 ? 'conflict' : 'denied' },
      message: status === 409 ? 'Refresh the list before continuing.' : rejectionNotice(status, headers)?.message,
    }),
  )

  function sync(props: ActionTarget) {
    if ((!state.draft && !confirming && !awaitingReview) || !formState.tracking()) return
    // Do not mistake this button's own pending write for a revoked grant.
    const view = (state.busy && !confirming) || awaitingReview ? projectAction : actionButtonView
    const control = props.action?.collectionUrl === owner?.collectionUrl
      ? view(props, currentLocale.getState().language)?.control : undefined
    // A conflict refresh can change the revision, but must never send a
    // resolver the old draft after this button moved to a different row.
    if (awaitingReview && (!control?.row || control.disabled || control.row.id !== awaitingReview.control.row?.id ||
      control.url !== awaitingReview.control.url || control.action.key !== awaitingReview.control.action.key)) {
      awaitingReview = undefined
    }
    if (!state.draft && !confirming) return
    if (!formState.matches(control)) {
      if (confirming) confirming = false
      else if (state.busy) update({ ...state, draft: undefined })
      else formState.open()
    }
  }

  function cancel() {
    if (!state.busy && !state.retry) formState.open()
  }

  async function begin(props: RecordActionButtonProps, trigger: HTMLElement) {
    if (state.busy || state.draft || state.retry || !props.action) return
    const control = actionButtonView(props, currentLocale.getState().language)?.control
    if (!control?.records.length || control.disabled) return
    owner = { key: control.action.key, collectionUrl: props.action.collectionUrl, href: window.location.href }
    const draft = newActionDraft(control, trigger)
    const approval = confirmWithHost(control, currentLocale.getState().language, trigger)
    if (!approval) return formState.open(draft)
    formState.track(control)
    confirming = true
    update({ busy: true })
    const approved = await approval
    sync(props)
    const current = confirming
    confirming = false
    update({ busy: false })
    if (approved && current && listeners.size) await submit(props, draft)
  }

  function change(key: string, value: EditorValue) {
    if (state.draft && !state.busy) formState.change(state.draft, key, value)
  }

  async function reload(props: RecordActionButtonProps, task: Reload, signal: AbortSignal) {
    const source = window.location.href
    try {
      const fresh = await props.onRefresh(task.reason)
      if (signal.aborted) return
      if (source !== window.location.href || releasePending && source !== owner?.href) return update({ busy: false })
      if (awaitingReview) sync(props)
      const previous = awaitingReview
      if (fresh && releasePending && (fresh.collectionUrl !== owner?.collectionUrl || fresh.action.key !== owner.key)) {
        throw new Error('Unexpected action descriptor')
      }
      if (previous && fresh) {
        const ids = previous.control.records.map(item => item.id)
        const target = previous.control.row ? { recordId: ids[0] } : { selectedIds: ids }
        const view = projectAction({ action: fresh, ...target }, currentLocale.getState().language)
        if (view?.stale) throw new Error('The refreshed records changed again')
        const draft = reviewActionDraft(previous, view?.control)
        if (draft) {
          formState.open(draft)
          return
        }
      }
      update({ busy: false, message: previous ? 'No records are available. Refresh your selection.' : undefined })
    } catch {
      if (!signal.aborted) update({ busy: false, retry: task, message: task.reason === 'success'
        ? 'Selected records updated. Could not refresh the list.' : 'Could not refresh the list.' })
    }
  }

  async function refresh(props: RecordActionButtonProps) {
    if (state.busy || state.draft) return
    sync(props)
    const task = state.retry ?? { reason: 'stale' }
    active = new AbortController()
    update({ ...state, busy: true })
    await reload(props, task, active.signal)
  }

  async function submit(props: RecordActionButtonProps, approved?: ActionDraft) {
    sync(props)
    const draft = approved ?? state.draft
    if (!draft || actionFormBlocked(draft) || !draft.control.records.length || draft.control.disabled || state.busy || !owner) return
    const source = props.action
    if (window.location.href !== owner.href || source?.action.key !== owner.key ||
        source.collectionUrl !== owner.collectionUrl || overlaps(owner.collectionUrl, draft.control, pendingWritesSnapshot()) ||
        draft.control.records.some(row => rejected.get(source)?.has(row.id))) return cancel()
    active = new AbortController()
    const { signal } = active
    release()
    update({ busy: true, draft: state.draft })
    releasePending = claimPendingWrite(owner.collectionUrl, draft.control.records.map(row => row.id))
    let reply
    let error: unknown
    try {
      reply = await panelRequest<ActionReply>(draft.control.url, {
        method: 'POST', body: actionPayload(draft.control, draft), signal,
      })
    } catch (caught) {
      error = caught
    }
    if (signal.aborted) return
    if (window.location.href !== owner.href) {
      update({ busy: false })
      return
    }
    const outcome = classifyRequestOutcome<ActionReply>({ ...reply, error, signal })
    const { data } = outcome
    if (outcome.kind === 'aborted') return update({ busy: false, draft: state.draft })
    if (outcome.kind === 'validation' || outcome.kind === 'local_refusal' || outcome.kind === 'error') {
      if (!approved && (!state.draft || formState.tracking() && !formState.matches(draft.control))) return update({ busy: false })
      const message = outcome.kind === 'local_refusal' ? outcome.message
        : outcome.kind === 'error' ? readNotification(data.notification)?.message || data.message ||
          outcome.notice?.message || 'The operation could not be completed.'
        : actionError(data, currentLocale.getState().language, draft) || data.message || 'Check the submitted fields.'
      update(approved ? { busy: false, message } : { busy: false, draft: invalidActionDraft(draft, data, message) })
    } else if (outcome.kind === 'conflict') {
      if (approved) notifyServer(data.notification)
      awaitingReview = state.draft
      await reload(props, { reason: 'conflict' }, signal)
    } else if (outcome.kind === 'session_changed' || outcome.kind === 'denied') {
      const ids = rejected.get(source) ?? new Set<string>()
      for (const row of draft.control.records) ids.add(row.id)
      rejected.set(source, ids)
      notifyServer(outcome.notice, data)
      await reload(props, { reason: 'denied' }, signal)
    } else if (outcome.kind === 'ok' && data.effect) {
      const baseNotice = readNotification(data.notification)
      const notice = baseNotice
        ? { ...baseNotice, ...(data.effect.operationId && { operationId: data.effect.operationId }) }
        : undefined
      if (notice) notifyServer(notice, data)
      let redirected = false
      try {
        redirected = applyActionEffect(data.effect, !!notice).redirected
      } catch {
        redirected = false
      }
      if (redirected) {
        update({ busy: false })
        return
      }
      await reload(props, { reason: 'success' }, signal)
    } else if (outcome.kind === 'ok' && data.location === owner.collectionUrl) {
      notifyServer(data.notification)
      await reload(props, { reason: 'success' }, signal)
    } else {
      // A network or server failure may follow a committed write. Only read until confirmed.
      update({ busy: false, retry: { reason: 'unknown' }, message: 'The result could not be confirmed. Check the record before retrying.' })
    }
  }

  return {
    begin, cancel, change, submit: (props: RecordActionButtonProps) => submit(props), refresh, sync,
    getState: () => snapshot,
    subscribe(fn: () => void) {
      listeners.add(fn)
      const unsubscribePending = subscribePendingWrites(publish)
      if (snapshot.pending !== pendingWritesSnapshot()) publish()
      return () => {
        listeners.delete(fn)
        unsubscribePending()
        if (!listeners.size) {
          confirming = false
          formState.abort()
          active?.abort()
          release()
        }
      }
    },
  }
}
