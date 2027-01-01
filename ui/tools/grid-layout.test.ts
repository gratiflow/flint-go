import assert from 'node:assert/strict'
import { test } from 'node:test'
import { gridHeaders, gridMode, gridSummary, moveColumn, normalizeGridLayout, visibleGridColumns } from '../src/datagrid/layout.ts'

const columns = [{ key: 'id' }, { key: 'title' }, { key: 'store' }, { key: 'seller' }]

test('layouts follow current public field keys, pin groups and declaration order', () => {
  const layout = normalizeGridLayout(columns, { stickyHeader: true, columns: [
    { key: 'id', pin: 'right', width: 30 }, { key: 'title', hidden: true }, { key: 'unreadable' },
    { key: 'title' }, { key: 'seller', pin: 'left', width: 5000 },
  ] })
  assert.deepEqual(layout, { stickyHeader: true, columns: [
    { key: 'seller', pin: 'left', width: 960 }, { key: 'title', hidden: true },
    { key: 'store' }, { key: 'id', pin: 'right', width: 64 },
  ] })
  assert.deepEqual(visibleGridColumns(columns, layout), [columns[3], columns[2], columns[0]])
  assert.deepEqual(normalizeGridLayout(columns, layout), layout)
  assert.deepEqual(visibleGridColumns(columns, moveColumn(layout, 'id', 0)), [columns[0], columns[3], columns[2]])
  assert.deepEqual(visibleGridColumns(columns, layout), [columns[3], columns[2], columns[0]])
})

test('layout reconciles a change in available columns without hiding the entire table', () => {
  const hidden = { columns: columns.map(({ key }) => ({ key, hidden: true })) }
  assert.deepEqual(visibleGridColumns(columns, hidden), [columns[0]])
  assert.deepEqual(visibleGridColumns(columns.slice(2), hidden), [columns[2]])
  assert.deepEqual(visibleGridColumns([], hidden), [])
  assert.deepEqual(visibleGridColumns(columns), columns)
  assert.equal(normalizeGridLayout(columns).density, undefined)
})

test('automatic column minimums yield to explicit widths', () => {
  const visible = [{ key: 'name', label: 'Name', minWidth: 140 }, { key: 'id', label: 'ID' }]
  assert.deepEqual(gridHeaders(visible, undefined).map(({ header }) => header.minWidth), ['140px', '112px'])
  assert.equal(gridHeaders(visible, { columns: [{ key: 'name', width: 80 }] })[0]?.header.minWidth, '80px')
})

test('the default and custom breakpoints are independent of opt-in visible column fit', () => {
  const report = [
    { key: 'name', label: 'Name', minWidth: 360 },
    { key: 'team', label: 'Team', minWidth: 280 },
    { key: 'region', label: 'Region' },
    { key: 'private', label: 'Private', minWidth: 960 },
  ]
  const layout = { columns: [{ key: 'private', hidden: true }, { key: 'region', pin: 'left' as const }] }
  const headers = gridHeaders(report, layout)
  const fields = ['team', 'private', 'name']
  assert.equal(gridSummary(headers, fields).minimumWidth, 640)
  for (const width of [480, 960]) {
    assert.equal(gridSummary(headers, fields, undefined, width).minimumWidth, width)
  }
  for (const invalid of [-1, Number.NaN, Infinity]) {
    assert.equal(gridSummary(headers, fields, undefined, invalid).minimumWidth, 640)
  }
  const summary = gridSummary(headers, fields, undefined, 'fit')
  assert.equal(summary.minimumWidth, 752)
  assert.deepEqual(summary.primary.map(column => column.key), ['team', 'name'])
  assert.deepEqual(summary.details.map(column => column.key), ['region'])
  const resized = gridHeaders(report, { columns: [...layout.columns, { key: 'name', width: 120 }] })
  assert.equal(gridSummary(resized, fields).minimumWidth, 640)
  assert.equal(gridSummary(resized, fields, undefined, 'fit').minimumWidth, 512)
  assert.equal(gridSummary(headers, ['private', 'unknown']).minimumWidth, 0)
})

test('only visible priorities opt into automatic fields, and equal ranks follow the layout', () => {
  const report = [
    { key: 'name', label: 'Name', priority: 2 },
    { key: 'team', label: 'Team', priority: 1 },
    { key: 'city', label: 'City', priority: 2 },
    { key: 'office', label: 'Office', sortable: true },
    { key: 'code', label: 'Code', priority: Number.NaN },
    { key: 'secret', label: 'Hidden', priority: 0, sortable: true },
  ]
  const headers = gridHeaders(report, { columns: [
    { key: 'city', pin: 'left' }, { key: 'secret', hidden: true }, { key: 'stale' },
  ] })
  const automatic = gridSummary(headers)
  assert.deepEqual(automatic.primary.map(column => column.key), ['team', 'city', 'name'])
  assert.deepEqual(automatic.details.map(column => column.key), ['office', 'code'])
  assert.deepEqual(automatic.sorts.map(sort => sort.key), ['office', 'office'])
  assert.deepEqual(headers.map(header => header.column.key), ['city', 'name', 'team', 'office', 'code'])
  const explicit = gridSummary(headers, ['office', 'name', 'secret', 'stale'])
  assert.deepEqual(explicit.primary.map(column => column.key), ['office', 'name'])
  assert.deepEqual(explicit.details.map(column => column.key), ['city', 'team', 'code'])
  for (const fields of [[], ['secret'], ['unknown']]) {
    assert.equal(gridSummary(headers, fields, undefined, 'fit').minimumWidth, 0)
  }
  const ordinary = gridHeaders(report.slice(3), { columns: [{ key: 'secret', hidden: true }] })
  assert.equal(gridSummary(ordinary).minimumWidth, 0)
  assert.equal(gridSummary(ordinary, undefined, undefined, 'fit').minimumWidth, 0)
})

test('a saved table stays a table, and a mounted editor keeps its view until it closes', () => {
  const report = Array.from({ length: 12 }, (_, i) => ({ key: String(i), label: String(i) }))
  const headers = gridHeaders(report, { columns: [{ key: '5', width: 240 }, { key: '9', hidden: true }] })
  const { minimumWidth } = gridSummary(headers, ['5', '9'], undefined, 'fit')
  assert.equal(minimumWidth, 1360)
  const constrained = { narrow: true }
  const fits = { narrow: false }
  assert.deepEqual(gridMode(minimumWidth, constrained, 'table'), { compact: false, showMode: true })
  assert.deepEqual(gridMode(minimumWidth, constrained, 'summary'), { compact: true, showMode: true })
  assert.deepEqual(gridMode(minimumWidth, fits, 'summary'), { compact: false, showMode: false })
  assert.deepEqual(gridMode(minimumWidth, { ...fits, editing: 'summary' }, 'table'), { compact: true, showMode: true })
  assert.deepEqual(gridMode(minimumWidth, { ...constrained, editing: 'table' }, 'summary'), { compact: false, showMode: true })
  assert.deepEqual(gridMode(0, constrained, 'summary'), { compact: false, showMode: false })
})

test('summary uses declared visible columns once and sorts only the available fields', () => {
  const headers = gridHeaders(columns.map(({ key }) => ({ key, label: key, sortable: key !== 'seller' })),
    { columns: [{ key: 'store', hidden: true }] })
  const view = gridSummary(headers, ['seller', 'store', 'private', 'seller', 'id'], { key: 'title', direction: 'descending' })
  assert.deepEqual(view.primary.map(({ key }) => key), ['seller', 'id'])
  assert.deepEqual(view.details.map(({ key }) => key), ['title'])
  assert.deepEqual(view.sorts.map(({ key }) => key), ['id', 'id', 'title', 'title'])
  assert.equal(view.sorts[view.selected].direction, 'descending')
  assert.equal(view.sorts[view.selected].key, 'title')
  assert.equal(gridSummary(headers, ['store', 'private']).primary.length, 0)
  assert.equal(gridSummary(headers).primary.length, 0)
})
