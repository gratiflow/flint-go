import type { EditorValue, Field, FieldChoice, SectionDescriptor, SectionResult, SectionState, Values } from './contracts.ts'
import { completeValues, draftCopy, sameDraftValue } from './draftValues.ts'
import type { EditorState } from './editor.ts'
import { fieldEntry } from './formRules.ts'
import { display } from './list.ts'
import { localized, localizedError, type Language, type Parameters } from './locale.ts'
import { panelRequest } from './panelRequest.ts'
import { createWriteState, type ClassifiedWriteOutcome, type WritePhase, type WriteReply } from './writeState.ts'

interface Notice {
  message: string
  code?: string
  params?: Parameters
  error?: boolean
}

export interface SectionDraft {
  base: SectionState
  conflicts: Map<string, SectionDescriptor>
  notices: Map<string, Notice>
  pending?: string
  stale?: boolean
  stopped?: string
}

export function sectionDraft(base: SectionState): SectionDraft {
  return { base, conflicts: new Map(), notices: new Map() }
}

export function wholeFormBlocked(state: EditorState) {
  const draft = state.section
  return state.busy || !!(draft?.pending || draft?.stale || draft?.conflicts.size || draft?.stopped)
}

export function sectionChanges(section: SectionDescriptor, changed: Values) {
  return Object.fromEntries(Object.entries(changed).filter(([key]) => Object.hasOwn(section.values, key)))
}

export function comparisonValue(value: EditorValue, language: Language, currency?: string, choices?: readonly FieldChoice[]) {
  const choice = choices?.find(option => option.value === value)
  if (choice) return localized(language, choice.label, choice.labels)
  // A nullable text field can hold both an empty string and null. Quote
  // blank and placeholder-like strings so the two alternatives stay distinct.
  if (typeof value === 'string' && (!value.trim() || value === '—' || value.startsWith('"'))) return JSON.stringify(value)
  return display(value, language, currency)
}

export function relationLabel(section: SectionDescriptor, key: string, value: EditorValue, language: Language) {
  if (!fieldEntry(section.relations, key)) return
  const choice = fieldEntry(section.relationChoices, key)?.find(option => option.value === value)
  return choice ? localized(language, choice.label, choice.labels) : undefined
}

export function sectionControls(
  state: EditorState, key: string, fields: Field[], language: Language, choices?: Record<string, FieldChoice[]>,
) {
  const draft = state.section
  const section = fieldEntry(draft?.base.sections, key)
  if (!draft || !section || draft.stopped) return
  const notice = draft.notices.get(key)
  const conflict = draft.conflicts.get(key)
  function text(source: SectionDescriptor, field: Field, mine = false) {
    const value = (mine ? state.values : source.values)[field.key]
    if (fieldEntry(source.relations, field.key)) {
      const label = relationLabel(source, field.key, value, language)
      if (label !== undefined || !mine) return label ?? '—'
      return relationLabel({ ...source, relationChoices: state.draft?.choices }, field.key, value, language) ?? '—'
    }
    return comparisonValue(value, language, field.currency, fieldEntry(choices, field.key))
  }
  return {
    key,
    section,
    busy: state.busy || !!draft.pending,
    saving: draft.pending === key,
    dirty: Object.keys(sectionChanges(section, state.changed)).length > 0,
    conflict: conflict && fields.map(field => ({
      key: field.key, label: localized(language, field.label, field.labels),
      ...(fieldEntry(conflict.lockedRatings, field.key) && { locked: true }),
      original: text(section, field),
      current: text(conflict, field),
      mine: text(section, field, true),
    })),
    error: notice?.error,
    ssoUnavailable: notice?.code === 'sso_unavailable',
    message: notice && localizedError(language, notice.message, notice.code, notice.params),
  }
}

// A validation problem on a different tab belongs to that draft. A host
// validation error outside this patch is shown as a section-level message.
export function sectionErrors(state: EditorState, section: SectionDescriptor, result?: SectionResult) {
  function replace<T>(before: Record<string, T>, incoming?: Record<string, T>) {
    const next = { ...before }
    for (const key of Object.keys(section.values)) {
      if (incoming && Object.hasOwn(incoming, key)) next[key] = incoming[key]
      else delete next[key]
    }
    return next
  }
  const errors = replace(state.errors, result?.errors)
  const checked = state.code === 'check_fields' && !Object.keys(errors).length && !Object.keys(state.draft?.problems ?? {}).length
  return {
    errors, errorCodes: replace(state.errorCodes, result?.errorCodes),
    errorParams: replace(state.errorParams, result?.errorParams),
    ...(checked && { message: '', code: undefined }),
  }
}

export function sectionProblem(section: SectionDescriptor, result: SectionResult): Notice {
  const key = Object.keys(result.errors ?? {}).find(k => !Object.hasOwn(section.values, k))
  return key
    ? { error: true, message: result.errors![key], code: result.errorCodes?.[key], params: result.errorParams?.[key] }
    : { error: true, message: result.message || 'Check the submitted fields.', code: result.code }
}

// Each reply must describe the same editor. Never adopt a new record revision
// while a field or a whole group is missing from the response.
export function completeSections(previous: SectionState, next: SectionState) {
  if (!next?.remainderSnapshot || !next.sections ||
      Object.keys(previous.sections).length !== Object.keys(next.sections).length ||
      (previous.revision && !next.revision) || (previous.snapshot && !next.snapshot)) return false
  return Object.values(previous.sections).every(section => {
    const fresh = fieldEntry(next.sections, section.key)
    return fresh?.key === section.key && fresh.saveUrl === section.saveUrl && fresh.snapshot && fresh.values &&
      Object.keys(section.values).length === Object.keys(fresh.values).length &&
      Object.keys(section.values).every(field => Object.hasOwn(fresh.values, field))
  })
}

// Compare stored values against the original base, including local edits that
// are inactive under the current form rules. A change made during the request
// counts even if the user typed the original value again.
export function reconcileSections(
  draft: SectionDraft, fresh: SectionState, requested: string, submitted: Values | undefined,
  initial: Values, edited: Values, touched: Set<string>,
) {
  const notices = new Map(draft.notices)
  const conflicts = new Map(draft.conflicts)
  const sections = { ...draft.base.sections }
  for (const section of Object.values(draft.base.sections)) {
    const key = section.key
    const current = fresh.sections[key]
    const target = key === requested
    const fields = Object.keys(section.values)
    if (!conflicts.has(key)) {
      for (const k of fields) {
        // Before a conflict, a previously undone edit is clean. During a
        // request or an open conflict the same input may be intentional.
        if (!touched.has(k) && Object.is(initial[k], edited[k])) delete edited[k]
      }
    }
    const dirty = fields.some(k => Object.hasOwn(edited, k))
    const conflicting = target ? !submitted : conflicts.has(key) || dirty && section.snapshot !== current.snapshot
    if (conflicting) {
      // Keep the old token until the user explicitly resolves this conflict.
      conflicts.set(key, current)
      notices.delete(key)
      continue
    }
    sections[key] = current
    if (section.snapshot !== current.snapshot) notices.delete(key)
    for (const k of fields) {
      if (target && submitted && Object.hasOwn(submitted, k) && !touched.has(k)) delete edited[k]
      initial[k] = current.values[k]
    }
    if (target && !fields.some(k => touched.has(k))) notices.set(key, { message: 'Section saved.' })
  }
  const stale = draft.stale || draft.base.remainderSnapshot !== fresh.remainderSnapshot
  return { base: { ...fresh, sections }, stale, conflicts, notices }
}

export function resolveSectionConflict(draft: SectionDraft, current: SectionDescriptor, keep: boolean, initial: Values, edited: Values) {
  const key = current.key
  const conflicts = new Map(draft.conflicts)
  conflicts.delete(key)
  const notices = new Map(draft.notices)
  for (const [field, value] of Object.entries(current.values)) {
    if (!keep || fieldEntry(current.lockedRatings, field) || Object.is(value, edited[field])) delete edited[field]
    initial[field] = value
  }
  if (Object.keys(current.values).some(field => Object.hasOwn(edited, field))) {
    notices.set(key, { message: 'Your changes are still a draft. Save again to apply them.' })
  }
  const base = { ...draft.base, sections: { ...draft.base.sections, [key]: current } }
  return { base, stale: draft.stale, conflicts, notices }
}

export interface StandaloneSectionState {
  section: SectionDescriptor
  values: Values
  phase: WritePhase
  dirty: boolean
  changedFields?: readonly string[]
  loading: boolean
  saving: boolean
  stopped: boolean
  canSave: boolean
  committed?: boolean
  reloadFailed?: boolean
  canReload?: boolean
  conflict?: SectionDescriptor
  errors: Record<string, string>
  errorCodes: Record<string, string>
  errorParams: Record<string, Parameters>
  message: string
  validation: number
}

export interface SectionRequest {
  readonly key: string
  readonly targetKey?: string
  readonly version: string
  readonly values: Readonly<Values>
  readonly changes: Readonly<Values>
  readonly signal: AbortSignal
}

export interface SectionResponse extends SectionResult {
  targetKey?: string
  values?: Values
  version?: string
  committed?: boolean
}

export interface StandaloneSectionOptions {
  load?: (request: SectionRequest) => Promise<WriteReply<SectionResponse>>
  save?: (request: SectionRequest) => Promise<WriteReply<SectionResponse>>
  isEqual?: (left: EditorValue, right: EditorValue, key: string) => boolean
  normalize?: (key: string, value: EditorValue) => EditorValue
  reloadAfterSave?: boolean
  onSaved?: (section: SectionDescriptor, result: SectionResult) => void
  /** The confirmed server values after resolving a conflict, excluding any retained draft. */
  onRebased?: (section: SectionDescriptor) => void
  stoppedMessage?: string
}

type SectionOperation = 'save' | 'load' | 'reload'
const reloadError = 'Changes were saved, but the latest values could not be reloaded.'

function copySection(section: SectionDescriptor) {
  return Object.freeze({ ...section, values: draftCopy(section.values) })
}

// A new version of this record must not evict an unsaved draft.
export function sectionIdentity({ key, saveUrl, targetKey }: SectionDescriptor) {
  return JSON.stringify([key, saveUrl, targetKey])
}

export function createSectionEditorState(initial: SectionDescriptor, options: StandaloneSectionOptions = {}) {
  const { saveForLeave: _save, refresh: _refresh, buildSnapshot: _build, ...editor } = createSectionDraftEditor(initial, options)
  return editor
}

export function createSectionDraftEditor(initial: SectionDescriptor, options: StandaloneSectionOptions = {}) {
  const engine = createWriteState<SectionDescriptor>({ notifyOnOutcome: false })
  const listeners = new Set<() => void>()
  let section = copySection(initial)
  let values: Values = section.values
  // One set spans the write, its follow-up read and any retries. A deliberate
  // reversal counts as an edit even when it compares equal to the old value.
  const editedDuringRequest = new Set<string>()
  let active: { mode: SectionOperation } | undefined
  let savedResult: { data: SectionResponse, changes: Readonly<Values> } | undefined
  let reloadFailed = false
  let stopped = false
  let stopMessage = ''
  let snapshot = buildSnapshot()

  function normalized(key: string, value: EditorValue) {
    return options.normalize ? options.normalize(key, value) : value
  }

  function equalValue(key: string, left: EditorValue, right: EditorValue) {
    const a = normalized(key, left)
    const b = normalized(key, right)
    return options.isEqual ? options.isEqual(a, b, key) : sameDraftValue(a, b)
  }

  function changedFields() {
    return Object.keys(section.values).filter(key => !equalValue(key, section.values[key], values[key]))
  }

  function isDirty() {
    return changedFields().length > 0
  }

  function ready() {
    const write = engine.getState()
    return !active && !write.busy && !stopped && !write.stopped && !write.conflict
  }

  function buildSnapshot(): StandaloneSectionState {
    const write = engine.getState()
    const changed = Object.freeze(changedFields())
    const committed = !!savedResult
    const recovering = committed || reloadFailed
    const isStopped = stopped || write.stopped
    const pendingEdits = editedDuringRequest.size > 0 && (active?.mode === 'save' || recovering || isStopped)
    const dirty = !!write.conflict || changed.length > 0 || pendingEdits
    let phase: WritePhase = active
      ? active.mode === 'save' ? 'saving' : 'previewing'
      : reloadFailed ? 'error' : isStopped ? 'unknown' : write.phase
    if (phase === 'idle' || phase === 'dirty') phase = dirty ? 'dirty' : 'idle'
    const loading = phase === 'previewing'
    const saving = phase === 'saving'
    return {
      section,
      values,
      phase,
      dirty,
      changedFields: changed,
      loading,
      saving,
      stopped: isStopped,
      canSave: !!(options.save || section.saveUrl) && ready() && !recovering && dirty,
      committed,
      reloadFailed,
      canReload: reloadFailed && !loading && !saving && !isStopped && typeof options.load === 'function',
      conflict: write.conflict,
      errors: write.errors,
      errorCodes: write.errorCodes,
      errorParams: write.errorParams,
      message: stopMessage || write.message,
      validation: write.validation,
    }
  }

  function publish(next = buildSnapshot()) {
    snapshot = next
    for (const fn of listeners) fn()
  }

  // Hosts can recreate equivalent option callbacks on every render.
  function refresh(next = buildSnapshot()) {
    const fields = snapshot.changedFields ?? []
    if (next.dirty === snapshot.dirty && next.canSave === snapshot.canSave && next.canReload === snapshot.canReload &&
        next.changedFields?.length === fields.length && next.changedFields.every((key, i) => key === fields[i])) return
    publish(next)
  }

  function resetValue(key: string, current: Values) {
    const drivers = fieldEntry(section.relations, key)
    if (drivers?.some(driver => !Object.hasOwn(section.values, driver) ||
        !equalValue(driver, section.values[driver], current[driver]))) return null
    return section.values[key]
  }

  function updateField(key: string, value: EditorValue, resetting: boolean) {
    const preserve = !!(active || savedResult || engine.getState().conflict)
    if (preserve) editedDuringRequest.add(key)
    const next = { ...values, [key]: draftCopy(value) }
    if (!equalValue(key, values[key], value)) {
      for (const [dep, drivers] of Object.entries(section.relations ?? {})) {
        if (dep === key || !Object.hasOwn(section.values, dep) || !drivers.includes(key)) continue
        next[dep] = resetting ? draftCopy(resetValue(dep, next)) : null
        if (preserve) editedDuringRequest.add(dep)
        engine.clearError(dep)
      }
    }
    values = Object.freeze(next)
    if (preserve || isDirty()) engine.markDirty(key)
    else engine.markClean()
    publish()
  }

  function setValue(key: string, value: EditorValue) {
    if (stopped || engine.getState().stopped || !Object.hasOwn(section.values, key)) return
    updateField(key, value, false)
  }

  function resetField(key: string) {
    if (!ready() || savedResult || !Object.hasOwn(section.values, key)) return
    updateField(key, resetValue(key, values), true)
  }

  function reset() {
    if (!ready() || savedResult) return
    values = section.values
    editedDuringRequest.clear()
    stopMessage = ''
    engine.markClean()
    publish()
  }

  function failed(mode: SectionOperation, outcome?: ClassifiedWriteOutcome<SectionResponse>) {
    const uncertain = mode === 'save' && (!outcome || outcome.kind === 'unknown')
    if (mode !== 'reload' && !uncertain && !engine.getState().conflict) editedDuringRequest.clear()
    if (mode === 'reload') {
      // A read failure cannot turn a confirmed write into an unknown write,
      // a conflict or a validation error on the current draft.
      engine.markClean()
      reloadFailed = true
      stopped = outcome?.kind === 'denied' || typeof options.load !== 'function'
      stopMessage = stopped ? options.stoppedMessage ?? reloadError : reloadError
    } else if (outcome?.kind === 'validation' && outcome.data.errorCodes?._form === 'invalid_snapshot') {
      stopped = true
      stopMessage = options.stoppedMessage ?? 'Reopen the record before saving.'
    } else if (uncertain || outcome?.kind === 'denied' || (outcome?.kind === 'conflict' && !engine.getState().conflict)) {
      stopped = true
      stopMessage = options.stoppedMessage ?? 'Reopen the record to edit the latest version.'
    }
    publish()
    return false
  }

  async function request(mode: SectionOperation): Promise<boolean> {
    const loading = mode !== 'save'
    const reloading = mode === 'reload'
    if (!ready() || reloading !== !!savedResult) return false
    const transport = loading ? options.load : options.save
    if (loading && typeof transport !== 'function') return reloading ? failed(mode) : false
    const keys = changedFields()
    if (mode === 'load' && keys.length) return false
    if (mode === 'save' && (!keys.length || (!transport && !section.saveUrl))) return false
    if (engine.getState().phase === 'unknown') engine.acknowledge()
    const submitted = section
    const submittedValues = values
    const outgoing = Object.freeze(Object.fromEntries(Object.keys(submitted.values)
      .map(key => [key, draftCopy(normalized(key, submittedValues[key]))])))
    const changed = Object.freeze(Object.fromEntries(keys.map(key => [key, outgoing[key]])))

    function matches(data: SectionResponse) {
      return (data.key === undefined || data.key === submitted.key) &&
        (data.targetKey === undefined || data.targetKey === submitted.targetKey)
    }

    function current(data: SectionResponse) {
      const next = data.sectionState !== undefined
        ? fieldEntry(data.sectionState?.sections, submitted.key)
        : transport && { ...submitted, values: data.values, snapshot: data.version }
      if (!matches(data) || next?.key !== submitted.key || next.saveUrl !== submitted.saveUrl ||
          (next.targetKey !== undefined && next.targetKey !== submitted.targetKey) ||
          typeof next.snapshot !== 'string' || !next.snapshot.trim() ||
          !completeValues(submitted.values, next.values)) return
      // When both response shapes are supplied they must describe the same revision.
      if (data.sectionState && (data.values !== undefined || data.version !== undefined) &&
          (data.version !== next.snapshot || !data.values || !sameDraftValue(data.values, next.values))) return
      const { lockedRatings: _locks, relationChoices: _choices, ...definition } = submitted
      return copySection({ ...definition, snapshot: next.snapshot, values: next.values,
        ...(next.lockedRatings && { lockedRatings: next.lockedRatings }),
        ...(next.relationChoices && { relationChoices: next.relationChoices }) })
    }

    const run = loading ? engine.runPreview : engine.runWrite
    if (!reloading) editedDuringRequest.clear()
    const operation = { mode }
    active = operation
    let latest: SectionDescriptor | undefined
    const outcome = await run<SectionResponse>(
      async signal => {
        // Publish only coherent editor states. The engine becomes idle before
        // we can adopt its result or start a required follow-up read.
        publish()
        if (signal.aborted) return { status: 0 }
        if (transport) return transport({
          key: submitted.key, values: outgoing, changes: changed,
          ...(submitted.targetKey !== undefined && { targetKey: submitted.targetKey }),
          version: submitted.snapshot, signal,
        })
        const { response, data } = await panelRequest<SectionResult>(submitted.saveUrl, {
          method: 'PATCH',
          signal,
          body: { snapshot: submitted.snapshot, values: changed },
        })
        return { status: response.status, headers: response.headers, data }
      },
      {
        notifySuccess: false,
        previewError: reloading ? reloadError : undefined,
        extractConflict: reloading ? undefined : current,
        verify: data => {
          // A commit-only acknowledgement cannot rescue an invalid descriptor.
          if (data.sectionState === undefined && data.values === undefined && data.version === undefined) {
            return !loading && data.committed === true && matches(data)
          }
          latest = current(data)
          return !!latest
        },
      },
    )
    if (active !== operation) return false
    active = undefined
    if (outcome?.kind !== 'ok') return failed(mode, outcome)

    if (latest) {
      const next = { ...latest.values }
      // Re-evaluate the draft against what the write actually sent. Rules may
      // have changed since dispatch, including while a read was being retried.
      const sent = savedResult?.changes ?? changed
      for (const key of Object.keys(next)) {
        const unsent = Object.hasOwn(sent, key)
          ? !sameDraftValue(sent[key], normalized(key, values[key]))
          : !equalValue(key, submitted.values[key], values[key])
        if (unsent || editedDuringRequest.has(key)) next[key] = values[key]
      }
      section = latest
      values = Object.freeze(next)
    }
    if (!loading && (!latest || (options.reloadAfterSave === true && typeof options.load === 'function'))) {
      savedResult = { data: outcome.data, changes: latest ? {} : changed }
      return request('reload')
    }
    const result = savedResult?.data ?? (!loading ? outcome.data : undefined)
    savedResult = undefined
    reloadFailed = false
    stopMessage = ''
    if (isDirty()) engine.markDirty()
    else engine.markClean()
    const untouched = !editedDuringRequest.size
    editedDuringRequest.clear()
    publish()
    if (result && section === latest) options.onSaved?.(latest, result)
    return section === latest && !active && untouched && !snapshot.dirty && !snapshot.stopped && !snapshot.reloadFailed
  }

  function resolveConflict(keepDraft: boolean) {
    const conflict = engine.getState().conflict
    if (!conflict) return
    const rebased = { ...conflict.values }
    if (keepDraft) {
      for (const key of Object.keys(values)) {
        if (fieldEntry(conflict.lockedRatings, key)) continue
        if (editedDuringRequest.has(key) || !equalValue(key, section.values[key], values[key])) rebased[key] = values[key]
      }
    }
    editedDuringRequest.clear()
    section = conflict
    values = Object.freeze(rebased)
    engine.resolveConflict(keepDraft && isDirty(), () => {
      stopMessage = ''
    })
    publish()
    options.onRebased?.(conflict)
  }

  function sync(next: SectionDescriptor) {
    active = undefined
    savedResult = undefined
    reloadFailed = false
    editedDuringRequest.clear()
    section = copySection(next)
    values = section.values
    stopped = false
    stopMessage = ''
    engine.reset()
    publish()
  }

  return {
    getState: () => snapshot,
    buildSnapshot,
    refresh,
    setValue,
    resetField,
    reset,
    save: async () => { await request('save') },
    saveForLeave: () => request('save'),
    load: async () => { await request(reloadFailed ? 'reload' : 'load') },
    resolveConflict,
    sync,
    subscribe(fn: () => void) {
      listeners.add(fn)
      return () => {
        listeners.delete(fn)
        if (!listeners.size && active) {
          const { mode } = active
          active = undefined
          engine.abort()
          failed(mode)
        }
      }
    },
  }
}
