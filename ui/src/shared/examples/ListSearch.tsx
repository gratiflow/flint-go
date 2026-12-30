import { ListResults, ListSearch, ListTable } from '@gratiflow/flint-react'

// Render this layout inside ResourceListPage.
export default function Example() {
  return (
    <>
      <header><ListSearch /></header>
      <ListResults><ListTable /></ListResults>
    </>
  )
}
