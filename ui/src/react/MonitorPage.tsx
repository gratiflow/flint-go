import { Link, router } from '@inertiajs/react'
import { TableScroll } from './TableScroll.tsx'

import type { ShellProps } from '../shared/contracts.ts'
import { cellLabel, monitorTime, removeWake, runMonitorAction, type MonitorCell, type MonitorScreen, type MonitorTable } from '../shared/monitor.ts'
import { useLocale } from './locale.ts'
import { Shell } from './Shell.tsx'

function Value({ cell }: { cell: MonitorCell }) {
  const { t, language } = useLocale()
  const label = cellLabel(cell, t)
  return <>
    {cell.remove ? <button type="button" className="flint-button flint-button-secondary" onClick={() => void removeWake(cell, t, () => router.reload())}>{label}</button> : cell.action ? <button type="button" className="flint-button flint-button-secondary" onClick={() => void runMonitorAction(cell, t, () => router.reload())}>{label}</button> : cell.url ? <Link href={cell.url}>{label}</Link> : cell.time ? <>{label && label + ': '}<time dateTime={cell.time} title={cell.time}>{monitorTime(cell.time, true, language)}</time></> :
      <span className={cell.tone ? 'flint-monitor-status' : undefined} data-tone={cell.tone}>{label || '–'}</span>}
    {cell.note && !cell.history?.length && <small className="flint-monitor-note">{cellLabel(cell.note, t)}</small>}
    {cell.history?.length ? (
      <details className="flint-monitor-history">
        <summary className="flint-monitor-note">
          {cell.note ? cellLabel(cell.note, t) : t('Attempt history')}
        </summary>
        <ul>
          {cell.history.map((item, idx) => (
            <li key={`${item.attempt}-${idx}`}>
              <strong>#{item.attempt}</strong>
              {item.failedAt && <> · <time dateTime={item.failedAt} title={item.failedAt}>{monitorTime(item.failedAt, true, language)}</time></>}
              {item.error && <> — {item.error}</>}
            </li>
          ))}
        </ul>
      </details>
    ) : null}
  </>
}

export function MonitorPage({ monitor, ...shell }: ShellProps & { monitor: MonitorScreen }) {
  const { t } = useLocale()
  const title = cellLabel(monitor.title, t)
  return <Shell {...shell} title={title}>
    <header className="flint-heading flint-monitor-heading">
      <h1>{title}</h1>
      {monitor.links?.length ? <div className="flint-monitor-links">{monitor.links.map(link =>
        <Link key={link.url} href={link.url!} className="flint-button flint-button-secondary">{cellLabel(link, t)}</Link>)}</div> : null}
    </header>
    {monitor.highlights?.length ? <ul className="flint-monitor-highlights">{monitor.highlights.map((cell, i) =>
      <li key={i}><Value cell={cell} /></li>)}</ul> : null}
    {monitor.snapshots && <Table table={monitor.snapshots} id="flint-monitor-snapshots" />}
    <Table table={monitor} id="flint-monitor-description" />
  </Shell>
}

function Table({ table, id }: { table: MonitorTable, id: string }) {
  const { t } = useLocale()
  return (
    <section className="flint-panel flint-section flint-monitor" aria-labelledby={id}>
      <h2 id={id}>{t(table.description)}</h2>
      {table.rows.length ? <TableScroll><table className="flint-table">
        <thead><tr>{table.columns.map(column => <th scope="col" key={column} data-actions={column === 'Actions' || undefined}>{t(column)}</th>)}</tr></thead>
        <tbody>{table.rows.map((row, i) => <tr key={i}>{row.map((cell, j) =>
          <td key={j} data-actions={table.columns[j] === 'Actions' || undefined}><Value cell={cell} /></td>)}</tr>)}</tbody>
      </table></TableScroll> : <p>{table.empty && t(table.empty)}</p>}
    </section>
  )
}
