import { useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Link } from '@inertiajs/react'
import {
  Alert, Badge, Button, Drawer, PageHeader, Panel, Select, Tabs, notify, panelRequest,
  refreshNavigationBadges, refreshNotificationCenter, useLocale, type PageProps,
} from '@gratiflow/flint-react'
import { createReviewQueue, reviewLabels, type Review } from '../reports'
import '../reports.css'

export default function Reviews({ page, data }: PageProps<Review[]>) {
  const { language } = useLocale()
  const labels = reviewLabels(language)
  const filter = useRef<HTMLLabelElement>(null)
  const queue = useMemo(() => createReviewQueue(data, {
    panelRequest, notify, refreshNavigationBadges, refreshNotificationCenter,
  }), [data])
  const [view, setView] = useState(queue.state)
  useLayoutEffect(() => queue.listen(setView), [queue])
  const { rows, selected, pending } = view

  function approval(row: Review) {
    return row.approveUrl
      ? <Button disabled={pending} onClick={() => void queue.approve(row, labels)}>{labels.approve}</Button>
      : <Badge tone={row.published ? 'success' : 'warning'}>{row.published ? labels.published : labels.pending}</Badge>
  }

  return <>
    <PageHeader title={page.title}>
      <label className="review-filter" ref={filter}>{labels.filter}
        <Select value={view.filter} onChange={event => queue.filter(event.target.value)}>
          {labels.filters.map(item => <option key={item.key} value={item.key}>{item.label}</option>)}
        </Select>
      </label>
    </PageHeader>
    {!rows.length ? <Alert tone="info">{data.length ? labels.noMatches : labels.empty}</Alert> :
      <Panel padded={false} className="review-queue">
        <table aria-label={labels.queue}>
          <thead><tr><th>{labels.review}</th><th>{labels.author}</th><th>{labels.publication}</th></tr></thead>
          <tbody>{rows.map(row => <tr key={row.url}>
            <th scope="row"><Link href={row.url}>{row.title}</Link></th>
            <td>{row.author}</td>
            <td><div className="review-actions">
              <Button variant="secondary" aria-haspopup="dialog" aria-label={labels.preview + ' · ' + row.title}
                onClick={() => queue.select(row)}>{labels.preview}</Button>
              {approval(row)}
            </div></td>
          </tr>)}</tbody>
        </table>
      </Panel>}
    <Drawer open={!!selected} title={selected?.title ?? ''} onClose={() => queue.select()}
      focusFallback={() => filter.current?.control} actions={selected && approval(selected)}>
      {selected && <div className="review-preview">
        <Tabs key={selected.url} items={labels.tabs} label={selected.title}>
          {item => item.key === 'review' ? <p>{selected.body}</p>
            : item.key === 'author' ? <p>{selected.author} · {selected.authorHandle}</p>
            : selected.fileUrl ? <a href={selected.fileUrl} download>{labels.download}</a>
            : <p>{labels.noFiles}</p>}
        </Tabs>
      </div>}
    </Drawer>
  </>
}
