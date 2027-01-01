import { Link, router } from '@inertiajs/react'
import { useState } from 'react'
import { TableScroll } from './TableScroll.tsx'

import type { ShellProps } from '../shared/contracts.ts'
import {
  canStackMonitorRows, cellLabel, monitorLayoutKey, monitorTime, readMonitorLayout, removeWake, runMonitorAction,
  saveMonitorLayout, type MonitorCell, type MonitorLayout, type MonitorScreen, type MonitorTable,
} from '../shared/monitor.ts'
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
    <MonitorTables key={shell.workspace?.scope} monitor={monitor} scope={shell.workspace?.scope} />
  </Shell>
}

function MonitorTables({ monitor, scope }: { monitor: MonitorScreen, scope?: string }) {
  const key = monitorLayoutKey(scope)
  const [layout, setLayout] = useState(() => readMonitorLayout(key))
  function choose(mode: MonitorLayout) {
    setLayout(mode)
    saveMonitorLayout(key, mode)
  }
  return <>
    {monitor.snapshots && <Table table={monitor.snapshots} id="flint-monitor-snapshots" layout={layout} choose={choose} />}
    <Table table={monitor} id="flint-monitor-description" layout={layout} choose={choose} />
  </>
}

function Table({ table, id, layout, choose }: { table: MonitorTable, id: string, layout: MonitorLayout, choose: (mode: MonitorLayout) => void }) {
  const { t } = useLocale()
  const adaptive = canStackMonitorRows(table)
  return (
    <section className="flint-panel flint-section flint-monitor" aria-labelledby={id}>
      <h2 id={id}>{t(table.description)}</h2>
      {adaptive && <div className="flint-monitor-layout" role="group" aria-label={t('Table layout')}>
        <button className={layout === 'adaptive' ? 'flint-button' : 'flint-button flint-button-secondary'} type="button" aria-pressed={layout === 'adaptive'} onClick={() => choose('adaptive')}>{t('Adaptive')}</button>
        <button className={layout === 'table' ? 'flint-button' : 'flint-button flint-button-secondary'} type="button" aria-pressed={layout === 'table'} onClick={() => choose('table')}>{t('Table')}</button>
      </div>}
      {table.rows.length ? <TableScroll><table className="flint-table" role="table" data-layout={adaptive ? layout : undefined}>
        <thead role="rowgroup"><tr role="row">{table.columns.map(column =>
          <th role="columnheader" scope="col" key={column} data-actions={column === 'Actions' || undefined}>{t(column)}</th>)}</tr></thead>
        <tbody role="rowgroup">{table.rows.map((row, i) => <tr role="row" key={i}>{row.map((cell, j) =>
          <td role="cell" key={j} data-actions={table.columns[j] === 'Actions' || undefined}>
            {adaptive && <span className="flint-monitor-label" aria-hidden="true">{t(table.columns[j])}</span>}
            <Value cell={cell} />
          </td>)}</tr>)}</tbody>
      </table></TableScroll> : <p>{table.empty && t(table.empty)}</p>}
    </section>
  )
}
