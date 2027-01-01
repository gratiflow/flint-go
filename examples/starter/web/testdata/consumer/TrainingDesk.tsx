import { useState } from 'react'
import { Link } from '@inertiajs/react'
import {
  Button, PageHeader, Panel, SectionEditor, notify, panelRequest, readGridWorkspace, saveGridWorkspace,
  useCommandEditor, useDraftGuard, useTusUpload, type PageProps, type SectionDescriptor, type SectionForm,
} from '@gratiflow/flint-react'
import { DataGrid, type GridLayout } from '@gratiflow/flint-react/datagrid'
import {
  columns, materialLabels, materials, materialUpload, publication, sections, updateSession,
  type Attachment, type Material, type TrainingData,
} from './trainingSchedule'

export default function TrainingDesk({ data, page, workspace, locale }: PageProps<TrainingData<SectionForm>>) {
  const { target, gridKey } = data
  const [source] = useState({ workspace })
  const [layout, setLayout] = useState<GridLayout>(() => readGridWorkspace(source, gridKey)?.layout ?? {})
  const [rows, setRows] = useState(data.rows)
  const { state, preview, confirm, reset } = useCommandEditor({}, publication(panelRequest, target))
  const labels = materialLabels(locale)
  const [attachments, setAttachments] = useState<Partial<Record<Material, Attachment>>>({})
  const report = (kind: Material, result?: Attachment) => setAttachments(previous => ({ ...previous, [kind]: result }))
  const options = (kind: Material) => materialUpload(kind, workspace?.scope, target, panelRequest, result => report(kind, result))
  const uploads = { handout: useTusUpload(options('handout')), recording: useTusUpload(options('recording')) }
  useDraftGuard(state.busy || state.dirty)

  function syncRow(section: SectionDescriptor) {
    if (target) setRows(previous => updateSession(previous, target.id, section.values))
  }

  async function saveLayout() {
    try {
      await saveGridWorkspace(source, gridKey, { ...readGridWorkspace(source, gridKey), layout })
      notify({ type: 'success', message: 'Schedule layout saved.' })
    } catch (error) {
      notify({ type: 'error', message: String(error) })
    }
  }

  return <>
    <PageHeader title={page.title} />
    <Panel>
      <DataGrid label="Schedule" emptyLabel="No sessions" columns={columns} layout={layout} onLayoutChange={setLayout}
        rows={target && state.applied ? updateSession(rows, target.id, { status: 'Published' }) : rows}
        renderActions={row => <Link href={row.href}>Edit</Link>} />
      <Button variant="secondary" onClick={saveLayout}>Save schedule layout</Button>
    </Panel>
    {target && <>
      {target.handouts && <Panel title={labels.panel}>
        {materials.map(kind => {
          const upload = uploads[kind]
          const attachment = upload.status && attachments[kind]
          return <fieldset key={kind}>
            <legend>{labels[kind]}</legend>
            <input aria-label={labels[kind]} type="file" disabled={upload.uploading || upload.paused} onChange={event => {
              const file = event.target.files?.[0]
              event.target.value = ''
              if (!file) return
              report(kind)
              void upload.start(file)
            }} />
            {upload.status && <progress aria-label={labels.progress + ' ' + labels[kind]} value={upload.status.percent} max={100} />}
            {upload.uploading && <Button onClick={upload.pause}>{labels.pause}</Button>}
            {upload.paused && <Button onClick={() => void upload.resume()}>{labels.resume}</Button>}
            {(upload.paused || upload.uploading) && <Button variant="secondary" onClick={() => void upload.cancel()}>{labels.cancel}</Button>}
            <output>{attachment && labels.attachment(kind, attachment.status)}</output>
            {upload.receipt && <p role="status">{kind === 'handout' ? labels.complete : labels.transfer}</p>}
            {upload.receipt && attachment?.check && <Button onClick={() => void attachment.check?.()}>{labels.check}</Button>}
            {upload.error && <p role="alert">{labels.error}</p>}
          </fieldset>
        })}
      </Panel>}
      {sections.map(({ key, save }) =>
        <SectionEditor key={key} section={target.sections[key]} saveLabel={save}
          onSaved={syncRow} onRebased={syncRow} />)}
      <Panel>
        <h2>Publication</h2>
        {state.message && <p role="alert">{state.message}</p>}
        {state.applied ? <p role="status">Session published.</p> : state.confirmation ? <>
          <p>{state.confirmation.summary}</p>
          <div className="flint-actions">
            <Button onClick={() => void confirm()}>Confirm publication</Button>
            <Button variant="secondary" onClick={() => reset()}>Cancel</Button>
          </div>
        </> : <Button loading={state.busy} disabled={!state.canPreview} onClick={() => void preview()}>Preview publication</Button>}
      </Panel>
    </>}
  </>
}
