import { ListResults, ListTable, ListTools } from '@gratiflow/flint-react'

// Render this layout inside ResourceListPage.
export default function Example() {
  return (
    <>
      <header><ListTools /></header>
      <ListResults><ListTable /></ListResults>
    </>
  )
}
