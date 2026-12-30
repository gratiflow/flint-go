import type { ReactNode } from 'react'
import { Button, ListResults, ListTable, ResourceListPage, type ResourceListProps } from '@gratiflow/flint-react'

export default function Example({ list, children, onBack }: {
  list: ResourceListProps, children?: ReactNode, onBack: () => void
}) {
  return (
    <ResourceListPage {...list}>
      <Button onClick={onBack}>Back to gallery</Button>
      {children ?? <ListResults><ListTable /></ListResults>}
    </ResourceListPage>
  )
}
