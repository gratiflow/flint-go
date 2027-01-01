import { useLayoutEffect, useMemo, useState, useSyncExternalStore } from 'react'

import type { ShellProps } from '../shared/contracts.ts'
import { operationCounts, type Operation, type OperationPage } from '../shared/operations.ts'
import { createOperationsPage, operationView } from '../shared/operationView.ts'
import { Icon } from './Icon.tsx'
import { ImportDialog } from './ImportDialog.tsx'
import { useLocale } from './locale.ts'
import { Shell } from './Shell.tsx'

export function OperationsPage({ operations, ...shell }: ShellProps & { operations: OperationPage }) {
  const { language, t } = useLocale()
  const controller = useMemo(() => createOperationsPage(operations, shell.operationCenter), [shell.operationCenter, operations])
  const { page, error, previous, denied, pending, uncertain } = useSyncExternalStore(controller.subscribe, controller.getState)
  const [dialog, setDialog] = useState<{ operation: Operation, trigger: HTMLButtonElement }>()
  useLayoutEffect(() => { setDialog(undefined) }, [controller, denied])
  return <Shell {...shell} operationCenter={denied ? undefined : shell.operationCenter} operationsSummary={controller.getSummary() ?? undefined} title={t('My operations')}>
    <header className="flint-heading">
      <h1>{t('My operations')}</h1>
      {!denied && <button type="button" className="flint-button flint-button-secondary" disabled={pending === 'writing'} onClick={controller.refresh}>
        <Icon name="refresh" />{t('Refresh')}
      </button>}
    </header>
    {page.partial && <p role="status">{t('Some sources are unavailable. The list and counts are incomplete.')}</p>}
    {!denied && (!pending || !!page.items.length) && <p>{operationCounts(page, language)}</p>}
    {uncertain && <p role="alert">{t('Could not confirm the action. Check the operation status.')}</p>}
    {error && <p role="alert" className="flint-field-error">{t(error)}</p>}
    {page.items.length ? <ul className="flint-panel flint-operations">
      {page.items.map(op => {
        const view = operationView(op, language, page.url)
        return <li key={op.id} id={op.id} data-operation-id={op.id} data-status={op.status} data-unread={op.unread}>
          <div>
            <h2 id={op.id + '-title'}>{view.title}</h2>
            <small><time dateTime={op.createdAt}>{view.started}</time></small>
            {view.expires && <small>{view.expires}</small>}
          </div>
          <div>
            <span className="flint-record-badge" role="status" aria-label={view.title} data-tone={view.tone}>{view.status}</span>
            {view.progress && <p>{view.progress}</p>}
            {view.showProgressBar && <progress max={op.total} value={op.processed} aria-label={view.title} />}
            {view.reason && <small>{view.reason}</small>}
          </div>
          {op.kind === 'external' ? <div className="flint-actions">
            {view.detailUrl && <a className="flint-button" href={view.detailUrl} aria-describedby={op.id + '-title'}>
              {t('View details')}
            </a>}
            {view.action && <button type="button" className="flint-button flint-button-secondary"
              aria-describedby={op.id + '-title'} aria-disabled={!!pending}
              onClick={() => void controller.runExternal(op)}>{view.action}</button>}
          </div> : <div className="flint-actions">
            {op.downloadUrl && <a className="flint-button" href={op.downloadUrl}>
              <Icon name="download" />{view.download}
            </a>}
            {view.canOpen && <button type="button" className="flint-button" aria-haspopup="dialog"
              onClick={event => setDialog({ operation: op, trigger: event.currentTarget })}>
              {t(op.previewUrl ? 'Review preview' : 'View report')}
            </button>}
            {op.unread && op.readUrl && <button type="button" className="flint-button flint-button-secondary" aria-disabled={!!pending}
              onClick={() => void controller.markRead(op)}>{t('Mark as read')}</button>}
            {op.stopUrl && <button type="button" className="flint-button flint-button-secondary" aria-disabled={!!pending}
              onClick={() => void controller.stop(op)}>{t('Stop batches')}</button>}
            {op.dismissUrl && <button type="button" className="flint-button flint-button-secondary" aria-disabled={!!pending}
              onClick={() => void controller.dismiss(op)}>{t('Remove from history')}</button>}
          </div>}
        </li>
      })}
    </ul> : !denied && !page.partial && !error && <p role="status">{t(pending ? 'Loading…' : 'No operations yet.')}</p>}
    {(previous || page.next) && <div className="flint-actions">
      <button type="button" className="flint-button flint-button-secondary" disabled={!!pending || !previous} onClick={controller.previous}>{t('Previous')}</button>
      <button type="button" className="flint-button flint-button-secondary" disabled={!!pending || !page.next} onClick={controller.next}>{t('Next')}</button>
    </div>}
    {!denied && dialog && <ImportDialog {...dialog} formats={[]} url={(dialog.operation.previewUrl ?? dialog.operation.reportUrl)!}
      applyUrl={dialog.operation.applyUrl} close={refresh => {
        setDialog(undefined)
        if (refresh) controller.refresh()
      }} />}
  </Shell>
}
