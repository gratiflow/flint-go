import slots from 'virtual:flint-slots'
import { actionTextTool } from '../shared/textTool.ts'
import { useId, useLayoutEffect, useRef } from 'react'

import type { CollectionDialog } from '../shared/collectionActionButton.ts'
import type { CollectionSelectionMode, EditorValue } from '../shared/contracts.ts'
import { focusInvalidEditorField } from '../shared/editor.ts'
import { openActionDialog } from '../shared/presentation.ts'
import { actionError, actionFields, actionFormBlocked, actionSummary, type ActionDraft } from '../shared/recordActions.ts'
import { EditorField } from './EditorField.tsx'
import { useLocale } from './locale.ts'

export function ActionDialog({ draft, busy, cancel, change, submit, focusFallback, collection, select }: {
  draft: ActionDraft
  busy: boolean
  collection?: CollectionDialog
  select?: (mode: CollectionSelectionMode) => void
  cancel: () => void
  change: (key: string, value: EditorValue) => void
  submit: () => void
  focusFallback?: () => HTMLElement | null
}) {
  const { language, t } = useLocale()
  const dialog = useRef<HTMLDialogElement>(null)
  const form = useRef<HTMLFormElement>(null)
  const { control, resolution } = draft
  const formError = resolution && actionError(resolution, language, draft)
  const summary = actionSummary(draft)
  const id = useId()
  useLayoutEffect(() => openActionDialog(dialog.current!, cancel, draft.trigger, focusFallback), [])
  useLayoutEffect(() => {
    if (draft.validation && (!busy || collection) && form.current) focusInvalidEditorField(form.current)
  }, [draft.validation, busy])

  useLayoutEffect(() => {
    if (collection?.summary) form.current?.querySelector<HTMLElement>('[data-collection-summary]')?.focus()
  }, [collection?.summary])
  return <dialog ref={dialog} className="flint-editor-dialog flint-action-dialog" data-surface="modal" data-size="sm"
    aria-labelledby={id}>
    <div className="flint-edit">
      <header className="flint-heading"><h1 id={id}>{control.title}</h1></header>
      <form className="flint-panel flint-form" ref={form} onKeyDown={event => {
        if (collection && event.key === 'Enter' && event.repeat) event.preventDefault()
      }} onSubmit={event => { event.preventDefault(); submit() }}>
        {draft.previousCount !== undefined && <div className="flint-conflict" role="alert" tabIndex={-1} data-validation-summary={draft.message ? undefined : ''}>
          <h2>{t('The selection changed.')}</h2>
          <p>{t('No changes were made. Review the updated selection before confirming.')}</p>
          <div>{t('Previously selected: {count}', { count: draft.previousCount })}</div>
          <strong>{t('Available now: {count}', { count: control.records.length })}</strong>
        </div>}
        {!control.collection && <div className="flint-action-selection">
          {!control.row && draft.previousCount === undefined && <strong>{t('Records to update: {count} of {total}', { count: control.records.length, total: summary.total })}</strong>}
          {!!summary.visible.length && <div className="flint-action-ids">
            {summary.visible.map(row => <span key={row.id}>#{row.id}</span>)}
          </div>}
          {!!summary.remaining.length && <details>
            <summary>{t('Show {count} more', { count: summary.remaining.length })}</summary>
            <div className="flint-action-ids">{summary.remaining.map(row => <span key={row.id}>#{row.id}</span>)}</div>
          </details>}
          {!!control.skipped.length && <details>
            <summary>{t('Skipped {count}', { count: control.skipped.length })}</summary>
            {summary.excluded.map(item => <div key={item.id}>#{item.id} · {item.reason}</div>)}
            {!!summary.hidden && <div>{t('Unavailable: {count}', { count: summary.hidden })}</div>}
          </details>}
        </div>}
        {collection && collection.choices.length > 1 && <label className="flint-field">
          {t('Records')}
          <select className="flint-select" aria-label={t('Records')} disabled={busy} value={collection.mode}
            onChange={event => select?.(event.currentTarget.value as CollectionSelectionMode)}>
            {collection.choices.map(({ value, label }) => <option key={value} value={value}>{label}</option>)}
          </select>
        </label>}
        {collection?.choices.length === 1 && <strong>{collection.choices[0].label}</strong>}
        {collection?.issue && <p role="status">{t(collection.issue)}</p>}
        {resolution?.pending && <p role="status">{t('Loading…')}</p>}
        {resolution?.retry && <div role="alert">
          <p className="flint-field-error">{t('Could not load the form.')}</p>
          <button type="button" className="flint-button flint-button-secondary" onClick={resolution.retry}>{t('Retry')}</button>
        </div>}
        {formError && <p role="alert" className="flint-field-error">{t(formError)}</p>}
        {draft.message && <p role="alert" data-validation-summary="" tabIndex={-1} className="flint-field-error">{t(draft.message)}</p>}
        {actionFields(draft, language).map(({ field, value, error, choices, searchUrl, searchPicker }) =>
          <EditorField key={field.key} prefix={id + '-'} field={field} choices={choices} searchUrl={searchUrl} allowEmptySelection value={value}
            searchPicker={searchPicker}
            textTool={actionTextTool(slots, field, draft, busy || !!collection)}
            previewAside={false} disabled={busy || !!field.inactive} error={error} readOnlyFile={false}
            onChange={value => change(field.key, value)} onFile={() => {}} onAdopt={() => {}} onRetry={() => {}} toggleRemoval={() => {}} />
        )}
        {collection?.summary && <p className="flint-action-selection" role="status" tabIndex={-1} data-collection-summary="">{collection.summary}</p>}
        {collection?.unknown && <p>{t(collection.submitLabel ? 'Retry is available only until you leave or reload this page.' : 'Check the result before continuing.')}</p>}
        <footer className="flint-actions flint-editor-actions">
          <button className="flint-button flint-button-secondary" type="button" disabled={!collection && busy} onClick={cancel}>{t('Close')}</button>
          {(!collection || collection.submitLabel) && <button className={'flint-button' + (control.action.danger ? ' flint-confirm-danger' : '')}
            type="submit" disabled={collection ? collection.disabled : busy || !!control.disabled || actionFormBlocked(draft)}
            onClick={event => { if (collection && event.detail > 1) event.preventDefault() }}>
            {collection?.submitLabel ? t(collection.submitLabel) : control.label}
          </button>}
        </footer>
      </form>
    </div>
  </dialog>
}
