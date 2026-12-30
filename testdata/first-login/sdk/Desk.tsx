import { useState } from 'react'
import { useDraftGuard, type PageProps } from '@gratiflow/flint-react'
import { DataGrid } from '@gratiflow/flint-react/datagrid'
import { attachment, columns, rename, rows, signOut, site, type DeskData, type DocumentState } from '../desk'

export default function Desk({ page, data }: PageProps<DeskData>) {
  const [record, setRecord] = useState<DocumentState>(data.record)
  const [message, setMessage] = useState('')
  const [notes, setNotes] = useState('')
  const [draft, setDraft] = useState<string | null>(null)
  const [mode, setMode] = useState('standard')
  const [decision, setDecision] = useState<{ kind: string, finish: (allow: boolean) => void, fail: () => void }>()
  const dirty = draft !== null && draft !== record.title
  useDraftGuard(notes !== '')
  const standard = useDraftGuard(dirty && mode === 'standard')
  const save = useDraftGuard(dirty && mode === 'save', {
    revision: () => draft,
    save: () => rename(record.action, draft!, setRecord, setMessage),
  })
  const custom = useDraftGuard(dirty && mode === 'custom', {
    revision: () => draft,
    beforeLeave: ({ kind }) => new Promise<boolean>((resolve, reject) => {
      setDecision({
        kind,
        finish: allow => { setDecision(undefined); resolve(allow) },
        fail: () => { setDecision(undefined); reject(new Error('Decision failed')) },
      })
    }),
  })

  async function close() {
    const guard = mode === 'custom' ? custom : mode === 'save' ? save : standard
    if (await guard.requestLeave()) setDraft(null)
  }

  return <>
    <h1>{page.title}</h1>
    <button onClick={async () => setMessage(await attachment(data))}>Read attachment</button>
    <button onClick={async () => setMessage(await site(data))}>Check site</button>
    <button onClick={async () => setMessage(await signOut(data))}>Sign out of site</button>
    <output aria-label="Result">{message}</output>
    <label>Notes<input value={notes} onChange={event => setNotes(event.target.value)} /></label>
    <label>Exit rule<select value={mode} disabled={draft !== null} onChange={event => setMode(event.target.value)}>
      <option value="standard">Discard</option><option value="save">Save</option><option value="custom">Custom</option>
    </select></label>
    <output aria-label="Writes">{record.writes}</output>
    <DataGrid columns={columns} rows={rows(record.title)} emptyLabel="No documents"
      onAction={() => { if (draft === null) setDraft(record.title) }} />
    {draft !== null && <aside aria-label="Title editor">
      <label>Document title<input value={draft} onChange={event => setDraft(event.target.value)} /></label>
      <button onClick={close}>Close editor</button>
    </aside>}
    {decision && <fieldset>
      <legend>Allow {decision.kind}?</legend>
      <button onClick={() => decision.finish(false)}>Keep draft</button>
      <button onClick={decision.fail}>Fail decision</button>
      <button onClick={() => decision.finish(true)}>Allow exit</button>
    </fieldset>}
  </>
}
