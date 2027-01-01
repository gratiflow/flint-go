import { useEffect, useRef, useState } from 'react'
import { Button, Checkbox, CollectionActionButton, Drawer, HistoryPanel, PageHeader, Panel, RecordActionButton, Select,
  panelRequest, type ActionDescriptor, type CollectionAction } from '@gratiflow/flint-react'
import { deskHistory, deskLabels, deskLink, remainingSelection, type DeskData } from './pages/actionDesk'
import './pages/actionDesk.css'

type Desk = DeskData<ActionDescriptor, CollectionAction>

export default function ActionDesk({ title, data, locale, tickets }: {
  title: string, data: Desk, locale?: string, tickets: boolean
}) {
  const [desk, setDesk] = useState(data)
  const [selected, setSelected] = useState<string[]>([])
  const [historyId, setHistoryId] = useState('')
  const history = deskHistory(desk.rows, historyId)
  const all = useRef<HTMLInputElement>(null)
  const active = useRef<AbortController | undefined>(undefined)
  useEffect(() => () => active.current?.abort(), [])
  const labels = deskLabels(tickets, locale)

  async function refreshPage(reason: string) {
    active.current?.abort()
    const request = new AbortController()
    active.current = request
    const result = await panelRequest<Desk>(desk.refreshUrl, { signal: request.signal })
    if (!result.response.ok || !Array.isArray(result.data?.rows) || request.signal.aborted) throw new Error()
    setDesk(result.data)
    setSelected(ids => remainingSelection(reason, ids, result.data.rows))
    return result.data.action
  }

  const actions = { action: desk.action, onRefresh: refreshPage, focusFallback: () => all.current }
  return <div className="action-desk">
    <PageHeader title={title} />
    <Panel padded={false}>
      <div className="desk-toolbar">
        <form action={desk.url}>
          <label>{labels.filter}
            <Select name="filter" defaultValue={desk.filter}>
              <option value="">{labels.all}</option>
              {labels.items.map(item => <option key={item.key} value={item.key}>{item.text}</option>)}
            </Select>
          </label>
          <label>{labels.sort}
            <Select name="sort" defaultValue={desk.descending ? 'desc' : 'asc'}>
              <option value="asc">{labels.oldest}</option><option value="desc">{labels.newest}</option>
            </Select>
          </label>
          <Button type="submit" variant="secondary">{labels.apply}</Button>
        </form>
        <RecordActionButton {...actions} selectedIds={selected} />
        <CollectionActionButton action={desk.collection} selectedRecords={desk.rows.filter(row => selected.includes(row.id))}
          onRefresh={async () => { await refreshPage('success') }} />
      </div>
      <div className="desk-scroll">
        <table aria-label={title}>
          <thead><tr>
            <th><Checkbox ref={all} aria-label={labels.selectAll}
              checked={!!desk.rows.length && selected.length === desk.rows.length}
              onChange={event => setSelected(event.target.checked ? desk.rows.map(row => row.id) : [])} /></th>
            <th>{labels.item}</th><th>{labels.filter}</th><th>{labels.action}</th>
          </tr></thead>
          <tbody>
            {!desk.rows.length && <tr><td colSpan={4}>{labels.empty}</td></tr>}
            {desk.rows.map(row => <tr key={row.id} data-selected={selected.includes(row.id)}>
              <td><Checkbox aria-label={labels.select + ' #' + row.id} checked={selected.includes(row.id)}
                onChange={event => setSelected(event.target.checked ? [...selected, row.id] : selected.filter(id => id !== row.id))} /></td>
              <th scope="row"><span>#{row.id}</span> {labels.description(row)}</th>
              <td>{labels.state(row)}</td>
              <td><div className="desk-actions">
                {row.historyUrl && <Button variant="secondary" onClick={() => setHistoryId(row.id)}>{labels.history}</Button>}
                <RecordActionButton {...actions} recordId={row.id} />
              </div></td>
            </tr>)}
          </tbody>
        </table>
      </div>
      <footer>
        {desk.page > 1 && <a href={deskLink(desk, desk.page - 1)}>{labels.previous}</a>}
        <span>{labels.page} {desk.page}</span>
        {desk.hasNext && <a href={deskLink(desk, desk.page + 1)}>{labels.next}</a>}
      </footer>
    </Panel>
    <Drawer title={labels.history} open={!!history.url} onClose={() => setHistoryId('')} focusFallback={actions.focusFallback}>
      {history.url && <>
        <label className="desk-history">{labels.item}
          <Select value={historyId} onChange={event => setHistoryId(event.currentTarget.value)}>
            {history.options.map(row => <option key={row.id} value={row.id}>#{row.id} · {labels.description(row)}</option>)}
          </Select>
        </label>
        <HistoryPanel url={history.url} />
      </>}
    </Drawer>
  </div>
}
