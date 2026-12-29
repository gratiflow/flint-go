export const fields = [
  { key: 'title', label: 'Title', kind: 'text', strictLimit: true, maxLength: 8 },
  { key: 'urgent', label: 'Urgent', kind: 'checkbox' },
] as const

export const grid = {
  columns: [{ key: 'title', label: 'Task' }, { key: 'status', label: 'Status' }],
  rows: [{
    id: '42', values: { title: 'Review', status: 'Open' },
    actions: [{ key: 'finish', label: 'Finish' }, { key: 'remind', label: 'Remind' }],
  }],
  summaryFields: ['title', 'status'],
  label: 'Tasks', emptyLabel: 'No tasks',
  onRowClick(row: { id: string }) { location.hash = 'task-' + row.id },
}
