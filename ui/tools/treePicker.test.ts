import assert from 'node:assert/strict'
import test from 'node:test'

import { buildVisibleTreeRows, createTreePicker, type TreePage } from '../src/shared/treePicker.ts'

test('tree picker lazily loads branches, marks indeterminate without adding hidden kids, and guards cycles', async () => {
  const calls: Array<{ parent?: string, q?: string }> = []
  const picker = createTreePicker()
  picker.configure(async (query): Promise<TreePage> => {
    calls.push(query)
    if (query.q) {
      return {
        nodes: [{ id: '3', parentId: '2', label: 'Backend', hasChildren: false, selectable: true, path: ['Company', 'Engineering'] }],
      }
    }
    if (query.parent === '1') {
      return {
        nodes: [
          { id: '2', parentId: '1', label: 'Engineering', hasChildren: true, selectable: false },
          // Deliberate cycle node referencing ancestor '1'
          { id: '1', parentId: '1', label: 'Cycle Back', hasChildren: true, selectable: false },
        ],
      }
    }
    if (query.parent === '2') {
      return {
        nodes: [
          { id: '3', parentId: '2', label: 'Backend', hasChildren: false, selectable: true },
          { id: '4', parentId: '2', label: 'Frontend', hasChildren: false, selectable: true },
        ],
      }
    }
    return {
      nodes: [{ id: '1', label: 'Company', hasChildren: true, selectable: false }],
    }
  })

  await picker.open()
  assert.equal(calls.length, 1)
  assert.equal(picker.getState().roots.length, 1)

  await picker.toggleExpand('1')
  await picker.toggleExpand('2')
  // Cycle node '1' under '1' is filtered out by ancestor guard!
  const rows = buildVisibleTreeRows(picker.getState(), ['3'], true)
  assert.deepEqual(rows.map(r => [r.node.id, r.level, r.selected, r.indeterminate]), [
    ['1', 1, false, true],
    ['2', 2, false, true],
    ['3', 3, true, false],
    ['4', 3, false, false],
  ])

  // Selecting non-selectable branch returns undefined (leafOnly invariant).
  assert.equal(picker.selectNode(rows[1].node, ['3'], true, 10), undefined)
  // Selecting explicit leaf appends only that explicit ID.
  assert.deepEqual(picker.selectNode(rows[3].node, ['3'], true, 10), ['3', '4'])
  // Removing explicit ID keeps other IDs intact.
  assert.deepEqual(picker.removeId('3', ['3', '4'], true), ['4'])

  // Search returns flat results with ancestor path and remembers full path label.
  picker.setTerm('Back', 0)
  await new Promise(resolve => setTimeout(resolve, 10))
  const searchRows = buildVisibleTreeRows(picker.getState(), ['3'], true)
  assert.equal(searchRows.length, 1)
  assert.deepEqual(searchRows[0].node.path, ['Company', 'Engineering'])
  assert.equal(picker.getState().labels['3'], 'Company / Engineering / Backend')
  picker.dispose()
})

test('unavailable nodes keep the supplied explanation and reject malformed reasons', async () => {
  const picker = createTreePicker()
  const node = { id: '1', label: 'Pricing', selectable: false, hasChildren: false, disabledReason: 'Derived from services' }
  picker.configure(async () => ({ nodes: [node] }))
  await picker.open()
  assert.equal(picker.getState().roots[0].disabledReason, node.disabledReason)
  picker.dispose()
  const bad = createTreePicker()
  bad.configure(async () => ({ nodes: [{ ...node, disabledReason: 2 as unknown as string }] }))
  await bad.open()
  assert.ok(bad.getState().error)
  bad.dispose()
})

test('tree picker tracks root, child-branch, and search truncation independently', async () => {
  // Case 1: full root list + truncated child branch (100+ children).
  const picker = createTreePicker()
  picker.configure(async (query): Promise<TreePage> => {
    if (query.parent === '1') {
      return {
        nodes: [{ id: '10', parentId: '1', label: 'Child 1', hasChildren: false, selectable: true }],
        truncated: true,
      }
    }
    if (query.q) {
      return {
        nodes: [{ id: '10', parentId: '1', label: 'Child 1', hasChildren: false, selectable: true }],
        truncated: false,
      }
    }
    return {
      nodes: [{ id: '1', label: 'Root Branch', hasChildren: true, selectable: false }],
      truncated: false,
    }
  })

  await picker.open()
  assert.equal(picker.getState().truncated, false)

  await picker.toggleExpand('1')
  assert.equal(picker.getState().truncated, true)
  assert.equal(picker.getState().truncatedParents?.['1'], true)

  // Collapsing the truncated branch clears the visible tree truncation warning.
  await picker.toggleExpand('1')
  assert.equal(picker.getState().truncated, false)

  // Re-expanding the cached truncated branch restores the warning.
  await picker.toggleExpand('1')
  assert.equal(picker.getState().truncated, true)

  // Non-truncated search temporarily clears truncated; clearing search restores branch truncation.
  picker.setTerm('Child', 0)
  await new Promise(resolve => setTimeout(resolve, 10))
  assert.equal(picker.getState().truncated, false)
  picker.setTerm('', 0)
  assert.equal(picker.getState().truncated, true)
  picker.dispose()

  // Case 3: collapsing a visible ancestor clears truncation from hidden expanded descendants.
  const nestedPicker = createTreePicker()
  nestedPicker.configure(async (query): Promise<TreePage> => {
    if (query.parent === '1') {
      return {
        nodes: [{ id: '2', parentId: '1', label: 'Sub', hasChildren: true, selectable: false }],
        truncated: false,
      }
    }
    if (query.parent === '2') {
      return {
        nodes: [{ id: '3', parentId: '2', label: 'Leaf', hasChildren: false, selectable: true }],
        truncated: true,
      }
    }
    return {
      nodes: [{ id: '1', label: 'Top', hasChildren: true, selectable: false }],
      truncated: false,
    }
  })
  await nestedPicker.open()
  await nestedPicker.toggleExpand('1')
  assert.equal(nestedPicker.getState().truncated, false)
  await nestedPicker.toggleExpand('2')
  assert.equal(nestedPicker.getState().truncated, true)
  // Collapsing ancestor '1' hides expanded child '2', so visible tree is no longer truncated.
  await nestedPicker.toggleExpand('1')
  assert.equal(nestedPicker.getState().truncated, false)
  // Re-expanding ancestor '1' makes expanded truncated child '2' visible again.
  await nestedPicker.toggleExpand('1')
  assert.equal(nestedPicker.getState().truncated, true)
  nestedPicker.dispose()

  // Case 2: truncated root list survives exact search + clear.
  const rootPicker = createTreePicker()
  rootPicker.configure(async (query): Promise<TreePage> => {
    if (query.q) {
      return { nodes: [{ id: '1', label: 'Exact', hasChildren: false, selectable: true }], truncated: false }
    }
    return { nodes: [{ id: '1', label: 'Exact', hasChildren: false, selectable: true }], truncated: true }
  })
  await rootPicker.open()
  assert.equal(rootPicker.getState().truncated, true)
  rootPicker.setTerm('Exact', 0)
  await new Promise(resolve => setTimeout(resolve, 10))
  assert.equal(rootPicker.getState().truncated, false)
  rootPicker.setTerm('', 0)
  assert.equal(rootPicker.getState().truncated, true)
  rootPicker.dispose()
})
