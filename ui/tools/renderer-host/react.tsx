import { useState, type ReactNode } from 'react'
import { createRoot } from 'react-dom/client'
import { Form, type FieldRenderers } from '@gratiflow/flint-react-components/form'
import { DataGrid, type GridRenderers } from '@gratiflow/flint-react-components/datagrid'
import { fields, grid } from './tasks'

const controls: FieldRenderers<ReactNode> = {
  title: ({ attrs, field, edit }) => <input {...attrs} type="search" value={field.value}
    onChange={event => edit(event.currentTarget)} />,
}
const renderers: GridRenderers<typeof grid.rows[number], ReactNode> = {
  cellRenderers: { status: ({ row }) => <strong>Status · {row.values.status}</strong> },
  actionRenderers: { finish: ({ attrs }) => <button {...attrs}>Complete task</button> },
}

function Tasks() {
  const [values, setValues] = useState({ title: '', urgent: false })
  const [error, setError] = useState('')
  const [result, setResult] = useState('')
  const [custom, setCustom] = useState(true)
  const [busy, setBusy] = useState(false)
  return <>
    <button onClick={() => setCustom(!custom)}>Toggle renderers</button>
    <button onClick={() => setBusy(!busy)}>Toggle busy</button>
    <Form fields={fields} values={values} errors={{ title: error }} disabled={busy}
      fieldRenderers={custom ? controls : undefined}
      onChange={(key, value) => setValues({ ...values, [key]: value })}
      onSubmit={() => setError(values.title.trim() ? '' : 'Enter a title')}>
      <button type="submit">Save</button>
    </Form>
    <DataGrid {...grid} {...(custom ? renderers : {})} busy={busy}
      onAction={(row, action) => setResult(action.key + ':' + row.id)} />
    <output>{result}</output>
  </>
}

createRoot(document.getElementById('root')!).render(<Tasks />)
