import { useState } from 'react'
import { PageHeader, Panel, useDraftGuard, type PageProps } from '@gratiflow/flint-react'
import type { Detail } from '../reports'
import '../reports.css'

export default function ReviewDetail({ page, data }: PageProps<Detail>) {
  const [note, setNote] = useState('')
  useDraftGuard(note.length > 0, { revision: () => note })

  return <>
    <PageHeader title={page.title} back={page.back?.url ? { url: page.back.url, label: 'Back to reviews' } : undefined} />
    <Panel className="review-detail" title={data.title}>
      <p>{data.author} · {data.published ? 'Published' : 'Pending'}</p>
      <blockquote>{data.body}</blockquote>
      <label>Moderator note<input value={note} onChange={event => setNote(event.target.value)} /></label>
    </Panel>
  </>
}
