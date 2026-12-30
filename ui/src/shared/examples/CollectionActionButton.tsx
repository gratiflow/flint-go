import { CollectionActionButton, type CollectionActionButtonProps } from '@gratiflow/flint-react'

// The gallery has no checked orders, so Calculate stays disabled.
// On a panel page, pass the descriptor from flint.DescribeCollectionAction,
// the checked row references and a callback that reloads the same list.
const emptyList: CollectionActionButtonProps = {
  action: {
    key: 'archive', label: 'Archive orders', url: 'archive', plan: true,
    selection: ['selected'], context: 'gallery',
    form: { fields: [{
      key: 'reason', label: 'Reason', kind: 'text',
      read: true, create: true, update: false, nullable: false, required: true, filter: false,
    }] },
  },
  selectedRecords: [],
  onRefresh: async () => {},
}

export default function Example({ list = emptyList }: { list?: CollectionActionButtonProps }) {
  return <CollectionActionButton action={list.action} selectedRecords={list.selectedRecords} onRefresh={list.onRefresh} />
}
